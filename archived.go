package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

// Archived flows and flow modules. Connect leaves them out of a list that doesn't ask for them, and refuses every change
// to one but making it active, though its API reference says neither (seen in the integration tests).

// chainedPages is several lists of the same thing, one after the other
type chainedPages[O any] []paginator[O]

func (p *chainedPages[O]) HasMorePages() bool {
	for len(*p) > 0 && !(*p)[0].HasMorePages() {
		*p = (*p)[1:]
	}
	return len(*p) > 0
}

func (p *chainedPages[O]) NextPage(ctx context.Context, opts ...func(*connect.Options)) (O, error) {
	if !p.HasMorePages() {
		var none O
		return none, errors.New("no more pages")
	}
	return (*p)[0].NextPage(ctx, opts...)
}

// listModules lists an instance's flow modules, the active ones and then the archived
func listModules(svc connect.ListContactFlowModulesAPIClient, instance *string) paginator[*connect.ListContactFlowModulesOutput] {
	p := &chainedPages[*connect.ListContactFlowModulesOutput]{}
	for _, state := range []types.ContactFlowModuleState{types.ContactFlowModuleStateActive, types.ContactFlowModuleStateArchived} {
		*p = append(*p, connect.NewListContactFlowModulesPaginator(svc,
			&connect.ListContactFlowModulesInput{InstanceId: instance, ContactFlowModuleState: state}))
	}
	return p
}

// listFlows lists an instance's flows, the active ones and then the archived, which only a search finds. When it's the
// search that fails the error is errArchivedFlows, and every active flow has been listed.
func listFlows(svc interface {
	connect.ListContactFlowsAPIClient
	connect.SearchContactFlowsAPIClient
}, instance *string) paginator[*connect.ListContactFlowsOutput] {
	return &chainedPages[*connect.ListContactFlowsOutput]{
		connect.NewListContactFlowsPaginator(svc, &connect.ListContactFlowsInput{InstanceId: instance}),
		archivedFlows{connect.NewSearchContactFlowsPaginator(svc, &connect.SearchContactFlowsInput{InstanceId: instance,
			SearchCriteria: &types.ContactFlowSearchCriteria{StateCondition: types.ContactFlowStateArchived}})},
	}
}

// errArchivedFlows is a search for archived flows that failed
var errArchivedFlows = errors.New("search for archived flows (connect:SearchContactFlows)")

// archivedFlows gives a search's flows as a list's
type archivedFlows struct {
	paginator[*connect.SearchContactFlowsOutput]
}

func (p archivedFlows) NextPage(ctx context.Context, opts ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	page, err := p.paginator.NextPage(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errArchivedFlows, err)
	}
	out := &connect.ListContactFlowsOutput{}
	for _, f := range page.ContactFlows {
		out.ContactFlowSummaryList = append(out.ContactFlowSummaryList, types.ContactFlowSummary{Id: f.Id, Arn: f.Arn, Name: f.Name,
			ContactFlowState: f.State, ContactFlowStatus: f.Status, ContactFlowType: f.Type})
	}
	return out, nil
}

// onlyArchivedDenied reports whether err is a list of flows that's whole but for the archived ones, which the role may not
// search for
func onlyArchivedDenied(err error) bool {
	return errors.Is(err, errArchivedFlows) && isAccessDenied(err)
}

// stateArchived reports whether a flow's or module's state is archived. Connect gives a module's in lower case.
func stateArchived[S ~string](state S) bool { return strings.EqualFold(string(state), "ARCHIVED") }

// refusedArchived reports whether Connect refused a change because the flow or module is archived. It has no code of its
// own.
func refusedArchived(err error) bool {
	var apiErr smithy.APIError
	return errors.As(err, &apiErr) && apiErr.ErrorCode() == "InvalidRequestException" &&
		strings.Contains(apiErr.ErrorMessage(), "archived")
}

// setArchived archives the target flow or module id, or makes it active, and changes nothing else of it. One that's
// archived already is left so.
func (m *mapper) setArchived(ctx context.Context, element ConnectElement, id *string, archived bool) error {
	in := aws.String(m.target.id)
	var err error
	if element == FlowModules {
		state := types.ContactFlowModuleStateActive
		if archived {
			state = types.ContactFlowModuleStateArchived
		}
		_, err = m.svc.UpdateContactFlowModuleMetadata(ctx, &connect.UpdateContactFlowModuleMetadataInput{
			InstanceId: in, ContactFlowModuleId: id, State: state})
	} else {
		state := types.ContactFlowStateActive
		if archived {
			state = types.ContactFlowStateArchived
		}
		_, err = m.svc.UpdateContactFlowMetadata(ctx, &connect.UpdateContactFlowMetadataInput{
			InstanceId: in, ContactFlowId: id, ContactFlowState: state})
	}
	if archived {
		if refusedArchived(err) {
			return nil
		}
		return wrapf(err, "archive it")
	}
	return wrapf(err, "make it active, as it's archived")
}

// whileActive makes a change to the target flow or module id. If Connect refuses it as that's archived, it's made active
// and the change is made again from its start. It reports whether it did that. A change that then fails leaves it archived
// again, as it was.
func (m *mapper) whileActive(ctx context.Context, element ConnectElement, id *string, change func() error) (activated bool, err error) {
	if err = change(); !refusedArchived(err) {
		return false, err
	}
	if err = m.setArchived(ctx, element, id, false); err != nil {
		return false, err
	}
	// It may take Connect a moment to see it's active
	for try := 0; ; try++ {
		if err = change(); !refusedArchived(err) || try == archivedTries {
			break
		}
		if waitErr := sleepContext(ctx, archivedPoll); waitErr != nil {
			err = errors.Join(err, waitErr)
			break
		}
	}
	if err != nil {
		err = errors.Join(err, m.archiveAgain(ctx, element, id))
	}
	return true, err
}

// archiveAgain archives one that whileActive made active, even once ctx has ended
func (m *mapper) archiveAgain(ctx context.Context, element ConnectElement, id *string) error {
	return wrapf(m.setArchived(context.WithoutCancel(ctx), element, id, true), "it was archived, and is left active")
}

// keepArchived is whileActive for a change that leaves the flow or module archived if it was
func (m *mapper) keepArchived(ctx context.Context, element ConnectElement, id *string, change func() error) error {
	activated, err := m.whileActive(ctx, element, id, change)
	if activated && err == nil {
		err = m.archiveAgain(ctx, element, id)
	}
	return err
}

const archivedTries = 5

// archivedPoll is how long whileActive waits between tries. Tests make it shorter.
var archivedPoll = 2 * time.Second
