package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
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
type chainedPages[O any] struct {
	lists []paginator[O]
	// page is given each page before it's returned
	page func(O)
}

func (p *chainedPages[O]) HasMorePages() bool {
	for len(p.lists) > 0 && !p.lists[0].HasMorePages() {
		p.lists = p.lists[1:]
	}
	return len(p.lists) > 0
}

func (p *chainedPages[O]) NextPage(ctx context.Context, opts ...func(*connect.Options)) (O, error) {
	var none O
	if !p.HasMorePages() {
		return none, errors.New("no more pages")
	}
	page, err := p.lists[0].NextPage(ctx, opts...)
	if err != nil {
		return none, err
	}
	p.page(page)
	return page, nil
}

// notListed drops the archived items whose ID an active one had: one whose state changed since, or that a search still
// has as it was. It returns what's left of a page.
func notListed[T any](seen map[string]bool, page []T, archived func(T) bool, id func(T) *string) []T {
	return slices.DeleteFunc(page, func(v T) bool {
		if !archived(v) {
			seen[aws.ToString(id(v))] = true
			return false
		}
		return seen[aws.ToString(id(v))]
	})
}

// listModules lists an instance's flow modules, the active ones and then the archived
func listModules(svc connect.ListContactFlowModulesAPIClient, instance *string) paginator[*connect.ListContactFlowModulesOutput] {
	seen := map[string]bool{}
	p := &chainedPages[*connect.ListContactFlowModulesOutput]{page: func(o *connect.ListContactFlowModulesOutput) {
		o.ContactFlowModulesSummaryList = notListed(seen, o.ContactFlowModulesSummaryList,
			func(v types.ContactFlowModuleSummary) bool { return stateArchived(v.State) },
			func(v types.ContactFlowModuleSummary) *string { return v.Id })
	}}
	for _, state := range []types.ContactFlowModuleState{types.ContactFlowModuleStateActive, types.ContactFlowModuleStateArchived} {
		p.lists = append(p.lists, connect.NewListContactFlowModulesPaginator(svc,
			&connect.ListContactFlowModulesInput{InstanceId: instance, ContactFlowModuleState: state}))
	}
	return p
}

// listFlows lists an instance's flows, the active ones and then the archived, which only a search finds. A search may miss
// one archived moments ago. When it's the search that fails the error is errArchivedFlows, and every active flow has been
// listed.
func listFlows(svc interface {
	connect.ListContactFlowsAPIClient
	connect.SearchContactFlowsAPIClient
}, instance *string) paginator[*connect.ListContactFlowsOutput] {
	seen := map[string]bool{}
	return &chainedPages[*connect.ListContactFlowsOutput]{
		page: func(o *connect.ListContactFlowsOutput) {
			o.ContactFlowSummaryList = notListed(seen, o.ContactFlowSummaryList,
				func(v types.ContactFlowSummary) bool { return stateArchived(v.ContactFlowState) },
				func(v types.ContactFlowSummary) *string { return v.Id })
		},
		lists: []paginator[*connect.ListContactFlowsOutput]{
			connect.NewListContactFlowsPaginator(svc, &connect.ListContactFlowsInput{InstanceId: instance}),
			archivedFlows{connect.NewSearchContactFlowsPaginator(svc, &connect.SearchContactFlowsInput{InstanceId: instance,
				SearchCriteria: &types.ContactFlowSearchCriteria{StateCondition: types.ContactFlowStateArchived}})},
		},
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
			ContactFlowState: types.ContactFlowStateArchived, ContactFlowStatus: f.Status, ContactFlowType: f.Type})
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

// isArchived reads whether the target flow or module id is archived
func (m *mapper) isArchived(ctx context.Context, element ConnectElement, id *string) (bool, error) {
	in := aws.String(m.target.id)
	if element == FlowModules {
		o, err := m.svc.DescribeContactFlowModule(ctx, &connect.DescribeContactFlowModuleInput{InstanceId: in, ContactFlowModuleId: id})
		if err != nil || o.ContactFlowModule == nil {
			return false, err
		}
		return stateArchived(o.ContactFlowModule.State), nil
	}
	o, err := m.svc.DescribeContactFlow(ctx, &connect.DescribeContactFlowInput{InstanceId: in, ContactFlowId: id})
	if err != nil || o.ContactFlow == nil {
		return false, err
	}
	return stateArchived(o.ContactFlow.State), nil
}

// setState archives the target flow or module id, or makes it active, and changes nothing else of it
func (m *mapper) setState(ctx context.Context, element ConnectElement, id *string, archived bool) error {
	in := aws.String(m.target.id)
	if element == FlowModules {
		state := types.ContactFlowModuleStateActive
		if archived {
			state = types.ContactFlowModuleStateArchived
		}
		_, err := m.svc.UpdateContactFlowModuleMetadata(ctx, &connect.UpdateContactFlowModuleMetadataInput{
			InstanceId: in, ContactFlowModuleId: id, State: state})
		return err
	}
	state := types.ContactFlowStateActive
	if archived {
		state = types.ContactFlowStateArchived
	}
	_, err := m.svc.UpdateContactFlowMetadata(ctx, &connect.UpdateContactFlowMetadataInput{
		InstanceId: in, ContactFlowId: id, ContactFlowState: state})
	return err
}

// archive archives the target flow or module id, even once ctx has ended, so none is left active. One that's archived
// already is left so.
func (m *mapper) archive(ctx context.Context, element ConnectElement, id *string) error {
	ctx = context.WithoutCancel(ctx)
	if err := m.setState(ctx, element, id, true); err != nil {
		if archived, readErr := m.isArchived(ctx, element, id); readErr != nil || !archived {
			return fmt.Errorf("%s %s couldn't be archived, and is left active: %w", elementLabel(element), aws.ToString(id), err)
		}
	}
	delete(m.woken, aws.ToString(id))
	return nil
}

// whileActive makes a change to the target flow or module id. If Connect refuses it and that's archived, it's made active
// and the change is made again from its start: woken has its ID until it's archived again. A change that then fails has it
// archived again here; after one that doesn't, that's the caller's to do.
func (m *mapper) whileActive(ctx context.Context, element ConnectElement, id *string, change func() error) error {
	m.sayIfArchived(ctx, element, id)
	err := change()
	if refusedArchived(err) && !m.woken[aws.ToString(id)] {
		// The refusal may be of something else archived, which the change names
		archived, readErr := m.isArchived(ctx, element, id)
		if readErr != nil {
			return errors.Join(err, wrapf(readErr, "read whether it's archived"))
		}
		if !archived {
			return err
		}
		if m.woken == nil {
			m.woken = map[string]bool{}
		}
		m.woken[aws.ToString(id)] = true
		if err = wrapf(m.setState(ctx, element, id, false), "make it active, as it's archived"); err == nil {
			err = m.untilActive(ctx, change)
		}
	}
	if err != nil && m.woken[aws.ToString(id)] {
		err = errors.Join(err, m.archive(ctx, element, id))
	}
	return err
}

// untilActive makes the change, and again while Connect takes a moment to see that what it's to is active
func (m *mapper) untilActive(ctx context.Context, change func() error) error {
	for try := 0; ; try++ {
		err := change()
		if !refusedArchived(err) || try == archivedTries {
			return err
		}
		if waitErr := sleepContext(ctx, archivedPoll); waitErr != nil {
			return errors.Join(err, waitErr)
		}
	}
}

// sayIfArchived has a dry run, which nothing refuses, say that an archived flow or module would be active for a while. The
// silent check of a whole-backup restore reads nothing for it.
func (m *mapper) sayIfArchived(ctx context.Context, element ConnectElement, id *string) {
	if m.out == nil || m.out == io.Discard || isDryRunID(id) {
		return
	}
	if archived, err := m.isArchived(ctx, element, id); err == nil && archived {
		m.logf("%s %s is archived: it would be made active while it's restored", elementLabel(element), aws.ToString(id))
	}
}

// keepArchived is whileActive for a change that leaves the flow or module archived if it was
func (m *mapper) keepArchived(ctx context.Context, element ConnectElement, id *string, change func() error) error {
	if err := m.whileActive(ctx, element, id, change); err != nil {
		return err
	}
	if m.woken[aws.ToString(id)] {
		return m.archive(ctx, element, id)
	}
	return nil
}

const archivedTries = 5

// archivedPoll is how long whileActive waits between tries. Tests make it shorter.
var archivedPoll = 2 * time.Second
