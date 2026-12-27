package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

// modulePages lists an instance's flow modules, the active ones and then the archived: asked for no state, Connect lists
// only the active ones, though its API reference doesn't say so
type modulePages struct {
	states []paginator[*connect.ListContactFlowModulesOutput]
}

func listModules(svc connect.ListContactFlowModulesAPIClient, instance *string) *modulePages {
	p := &modulePages{}
	for _, state := range []types.ContactFlowModuleState{types.ContactFlowModuleStateActive, types.ContactFlowModuleStateArchived} {
		p.states = append(p.states, connect.NewListContactFlowModulesPaginator(svc,
			&connect.ListContactFlowModulesInput{InstanceId: instance, ContactFlowModuleState: state}))
	}
	return p
}

func (p *modulePages) HasMorePages() bool {
	for len(p.states) > 0 && !p.states[0].HasMorePages() {
		p.states = p.states[1:]
	}
	return len(p.states) > 0
}

func (p *modulePages) NextPage(ctx context.Context, opts ...func(*connect.Options)) (*connect.ListContactFlowModulesOutput, error) {
	if !p.HasMorePages() {
		return nil, errors.New("no more pages of flow modules")
	}
	return p.states[0].NextPage(ctx, opts...)
}

func (cb ConnectBackup) backupFlowModules(ctx context.Context) error {
	cb.start(FlowModules, "Flow Modules")
	var errs []error
	err := eachPage(ctx, listModules(cb.Svc, cb.ConnectInstance.Id), func(output *connect.ListContactFlowModulesOutput) {
		for _, v := range output.ContactFlowModulesSummaryList {
			name := aws.ToString(v.Name)

			cb.saw(FlowModules, v.Id)
			result, err := cb.Svc.DescribeContactFlowModule(ctx, &connect.DescribeContactFlowModuleInput{
				InstanceId:          cb.ConnectInstance.Id,
				ContactFlowModuleId: v.Id,
			})

			if err != nil {
				errs = append(errs, cb.describeFailed(FlowModules, err, "describe flow module %q", name))
				continue
			}

			errs = append(errs, cb.wrote(FlowModules,
				cb.TheWriter.write(*result.ContactFlowModule), "flow module %q", name))

			if cb.RawFlow {
				errs = append(errs, cb.wrote(FlowsRaw, cb.TheWriter.writeFlowString(
					aws.ToString(result.ContactFlowModule.Name), aws.ToString(result.ContactFlowModule.Content)),
					"raw flow module %q", name))
			}

		}
	})
	return errors.Join(append(errs, cb.listed(FlowModules, err, "list flow modules"))...)
}

// backupFlow describes and writes one flow (and its raw form with RawFlow). A flow that can't be described because
// it's in an expected state (never published, deleted since it was listed) is skipped.
func (cb ConnectBackup) backupFlow(ctx context.Context, v types.ContactFlowSummary) error {
	name := aws.ToString(v.Name)
	cb.saw(Flows, v.Id)
	result, err := cb.describeFlow(ctx, v)
	if err != nil {
		return cb.describeFailed(Flows, err, "describe flow %q", name)
	}
	return cb.writeFlow(result.ContactFlow, name)
}

func (cb ConnectBackup) describeFlow(ctx context.Context, v types.ContactFlowSummary) (*connect.DescribeContactFlowOutput, error) {
	return cb.Svc.DescribeContactFlow(ctx, &connect.DescribeContactFlowInput{
		InstanceId:    cb.ConnectInstance.Id,
		ContactFlowId: v.Id,
	})
}

// writeFlow writes a described flow, and its raw form with RawFlow
func (cb ConnectBackup) writeFlow(flow *types.ContactFlow, name string) error {
	errs := []error{cb.wrote(Flows, cb.TheWriter.write(*flow), "flow %q", name)}

	if cb.RawFlow {
		errs = append(errs, cb.wrote(FlowsRaw, cb.TheWriter.writeFlowString(
			aws.ToString(flow.Name), aws.ToString(flow.Content)),
			"raw flow %q", name))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupFlows(ctx context.Context) error {
	cb.start(Flows, "Flows")
	var errs []error
	err := eachPage(ctx, connect.NewListContactFlowsPaginator(cb.Svc, &connect.ListContactFlowsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListContactFlowsOutput) {
		for _, v := range output.ContactFlowSummaryList {
			errs = append(errs, cb.backupFlow(ctx, v))
		}
	})
	return errors.Join(append(errs, cb.listed(Flows, err, "list flows"))...)
}

// BackupFlowByName backs up the flows named name, from the instance whose ID ConnectInstance holds, under the same
// path a full backup of that instance uses. Finding none is an error, and so is a flow it can't describe, an
// unpublished one included: unlike a full backup, which skips it, the flow asked for wasn't backed up. Its versions
// and aliases are backed up too, but by a StdoutWriter only with AllVersions: a flow's output there stays one JSON
// document.
func (cb ConnectBackup) BackupFlowByName(ctx context.Context, name string) error {
	if cb.tally == nil {
		cb.tally = newTally()
	}
	defer cb.finish()
	ctx, cancel := cb.stopOnFailure(ctx)
	defer cancel()

	id := aws.ToString(cb.ConnectInstance.Id)
	if id == "" {
		return errors.New("backing up a flow by name needs an instance ID")
	}
	if err := cb.prepare(id); err != nil {
		return wrapf(err, "instance %s: prepare the destination", id)
	}

	cb.infof("Backing up Flow %s", name)
	foundFlow := false
	var errs []error
	err := eachPage(ctx, connect.NewListContactFlowsPaginator(cb.Svc, &connect.ListContactFlowsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListContactFlowsOutput) {
		for _, v := range output.ContactFlowSummaryList {

			if aws.ToString(v.Name) != name {
				continue
			}
			foundFlow = true
			result, err := cb.describeFlow(ctx, v)
			if err != nil {
				errs = append(errs, cb.done(Flows, fmt.Errorf("describe flow %q: %w", name, err)))
				continue
			}
			errs = append(errs, cb.writeFlow(result.ContactFlow, name))
			if _, stdout := cb.TheWriter.(*StdoutWriter); stdout && !cb.AllVersions {
				cb.warnf("The flow's versions and aliases aren't printed: use --versions, --file or --s3 for them")
				continue
			}
			errs = append(errs, backupVersionsOf(ctx, cb, cb.flowVersionCalls(), v.Id, v.Arn, v.Name))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(Flows, wrapf(err, "list flows")))
	} else if !foundFlow {
		errs = append(errs, fmt.Errorf("did not find a contact flow named %q", name))
	}
	return cb.result(errs)
}

// FlowRename is one flow to rename, and its new name
type FlowRename struct {
	ID, From, To string
}

// RenameFlows adds prefix to the names of the AWS demo flows, or of every flow with allFlows: PlanRenameFlows, then
// ApplyRenameFlows
func (cb ConnectBackup) RenameFlows(ctx context.Context, prefix string, allFlows bool) error {
	renames, err := cb.PlanRenameFlows(ctx, prefix, allFlows)
	if err != nil {
		return err
	}
	return cb.ApplyRenameFlows(ctx, renames)
}

// PlanRenameFlows lists the renames that add prefix to the names of the AWS demo flows, or of every flow with allFlows,
// and changes nothing. A list that fails part way gives no renames.
func (cb ConnectBackup) PlanRenameFlows(ctx context.Context, prefix string, allFlows bool) ([]FlowRename, error) {
	var renames []FlowRename
	err := eachPage(ctx, connect.NewListContactFlowsPaginator(cb.Svc, &connect.ListContactFlowsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListContactFlowsOutput) {
		for _, v := range output.ContactFlowSummaryList {
			if name := aws.ToString(v.Name); allFlows || defaultFlows[name] {
				renames = append(renames, FlowRename{ID: aws.ToString(v.Id), From: name, To: prefix + name})
			}
		}
	})
	if err != nil {
		return nil, wrapf(err, "list flows")
	}
	if len(renames) == 0 {
		cb.infof("No flows to rename")
	}
	return renames, nil
}

// ApplyRenameFlows renames each flow. One that can't be renamed doesn't stop the others; the failures are returned,
// joined. A flow renamed since the plan was made gets the plan's name all the same.
func (cb ConnectBackup) ApplyRenameFlows(ctx context.Context, renames []FlowRename) error {
	var errs []error
	for _, r := range renames {
		_, err := cb.Svc.UpdateContactFlowName(ctx, &connect.UpdateContactFlowNameInput{
			InstanceId:    cb.ConnectInstance.Id,
			Name:          aws.String(r.To),
			ContactFlowId: aws.String(r.ID),
		})
		if err != nil {
			errs = append(errs, wrapf(err, "rename flow %q (ID %s)", r.From, r.ID))
			continue
		}
		cb.infof("Renamed from %s to %s", r.From, r.To)
	}
	return errors.Join(errs...)
}

// restoreFlow puts a backed-up flow's content back over the flow with its ID, or in another instance over the flow of
// its name there, or with NewName makes a new flow from it. The ARNs in its content are mapped to the instance
// restored into (remap.go).
func (cr *ConnectRestore) restoreFlow(ctx context.Context) error {

	var theFlow types.ContactFlow

	if err := cr.readJSON(ctx, cr.Source, &theFlow); err != nil {
		return err
	}

	// The flow's ARN must parse: it names the instance the backup came from
	_, err := arn.Parse(aws.ToString(theFlow.Arn))
	if err != nil {
		return fmt.Errorf("the flow's ARN: %w", err)
	}

	m := cr.mapper(theFlow.Arn)
	// A stub (RestoreBackup's first pass) is made with the content as backed up, saved, not published: Connect
	// doesn't check saved content, so flows that refer to each other can all exist before any is published
	content := theFlow.Content
	if !cr.stub {
		if content, err = m.mapContent(ctx, theFlow.Content); err != nil {
			return fmt.Errorf("could not map flow %q's content to instance %s: %w", aws.ToString(theFlow.Name),
				aws.ToString(cr.ConnectInstanceId), err)
		}
	}

	connectSvc := cr.connectAPI()

	//if we have a new flow name then we are creating a new flow with the backup, rather than restoring over the top of
	//the old flow.
	if cr.NewName != "" {
		status := theFlow.Status
		if cr.stub {
			status = types.ContactFlowStatusSaved
		}
		// The members aws-sdk-go v1's awsutil.Copy carried over from the backup
		newFlow := connect.CreateContactFlowInput{
			Content:     content,
			Description: theFlow.Description,
			InstanceId:  cr.ConnectInstanceId,
			Name:        aws.String(cr.NewName),
			Status:      status,
			Tags:        restoredTags(theFlow.Tags),
			Type:        theFlow.Type,
		}

		out, err := connectSvc.CreateContactFlow(ctx, &newFlow)
		if err != nil {
			return fmt.Errorf("could not restore contact flow: %w", err)
		}
		m.made(Flows, objectRef{id: aws.ToString(theFlow.Id), name: cr.NewName, own: cr.NewName}, out.ContactFlowId)
		return nil
	}

	id, err := m.objectID(ctx, Flows, theFlow.Id, aws.ToString(theFlow.Name))
	if err != nil {
		return err
	}
	_, err = connectSvc.UpdateContactFlowContent(ctx, &connect.UpdateContactFlowContentInput{
		ContactFlowId: id,
		Content:       content,
		InstanceId:    cr.ConnectInstanceId,
	})
	if err != nil {
		return fmt.Errorf("could not restore contact flow: %w", err)
	}
	m.publish(id, versionContent{content: content})
	return wrapf(cr.restoreTags(ctx, connectSvc, theFlow.Arn, id, theFlow.Tags), "flow %q", aws.ToString(theFlow.Name))
}

// errNotFlowModule is returned, wrapped, for a source that isn't a backed-up flow module
var errNotFlowModule = errors.New("not a flow module backup")

// checkFlowModule refuses a file that isn't a flow module backup (a flow's, a queue's, an empty one) before any call:
// a module's file is the module Connect describes, with its ID, name and content, and its ARN, when there is one, is a
// flow module's
func checkFlowModule(m types.ContactFlowModule) error {
	for _, f := range []struct{ name, value string }{
		{"Id", aws.ToString(m.Id)}, {"Name", aws.ToString(m.Name)}, {"Content", aws.ToString(m.Content)},
	} {
		if f.value == "" {
			return fmt.Errorf("%w: it has no %s", errNotFlowModule, f.name)
		}
	}
	if m.Arn != nil {
		a, err := arn.Parse(aws.ToString(m.Arn))
		if err != nil {
			return fmt.Errorf("%w: its ARN: %v", errNotFlowModule, err)
		}
		if !strings.Contains(a.Resource, "/flow-module/") {
			return fmt.Errorf("%w: its ARN %s isn't a flow module's", errNotFlowModule, aws.ToString(m.Arn))
		}
	}
	return nil
}

// isArchived reports whether Connect refused a change to a flow module because it's archived. It has no code of its own.
func isArchived(err error) bool {
	var apiErr smithy.APIError
	return errors.As(err, &apiErr) && apiErr.ErrorCode() == "InvalidRequestException" &&
		strings.Contains(apiErr.ErrorMessage(), "is archived")
}

// restoreFlowModule puts a backed-up flow module back over the module with its ID, or with NewName makes a new module
// from it. Its content and settings are put back with UpdateContactFlowModuleContent, its name, description and state
// with UpdateContactFlowModuleMetadata: the metadata first, unless the backup is archived, when the content goes first,
// while the module may still be active. Connect takes an archived module's content, but refuses its name, description and
// state together until it's active, so one that's refused is made active, alone, and asked again. If that fails too it's
// archived again, as it was.
func (cr *ConnectRestore) restoreFlowModule(ctx context.Context) error {
	var m types.ContactFlowModule
	if err := cr.readJSON(ctx, cr.Source, &m); err != nil {
		return err
	}
	if err := checkFlowModule(m); err != nil {
		return fmt.Errorf("%s: %w", cr.Source, err)
	}

	mp := cr.mapper(m.Arn)
	content, err := mp.mapContent(ctx, m.Content)
	if err != nil {
		return fmt.Errorf("could not map flow module %q's content to instance %s: %w", aws.ToString(m.Name),
			aws.ToString(cr.ConnectInstanceId), err)
	}

	connectSvc := cr.connectAPI()

	if cr.NewName != "" {
		out, err := connectSvc.CreateContactFlowModule(ctx, &connect.CreateContactFlowModuleInput{
			Content:                         content,
			Description:                     m.Description,
			ExternalInvocationConfiguration: m.ExternalInvocationConfiguration,
			InstanceId:                      cr.ConnectInstanceId,
			Name:                            aws.String(cr.NewName),
			Settings:                        m.Settings,
			Tags:                            restoredTags(m.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create flow module %q: %w", cr.NewName, err)
		}
		mp.made(FlowModules, objectRef{id: aws.ToString(m.Id), name: cr.NewName, own: cr.NewName}, out.Id)
		// A new module is active
		if m.State == types.ContactFlowModuleStateArchived {
			_, err = connectSvc.UpdateContactFlowModuleMetadata(ctx, &connect.UpdateContactFlowModuleMetadataInput{
				ContactFlowModuleId: out.Id, InstanceId: cr.ConnectInstanceId, State: m.State,
			})
			if err != nil {
				return fmt.Errorf("made flow module %q (ID %s) but could not archive it: archive it, or delete it before "+
					"restoring again: %w", cr.NewName, aws.ToString(out.Id), err)
			}
		}
		return nil
	}

	// The module written to: the backed-up one's ID, or in another instance the module of its name there
	moduleID, err := mp.objectID(ctx, FlowModules, m.Id, aws.ToString(m.Name))
	if err != nil {
		return err
	}
	updateContent := func() error {
		_, err := connectSvc.UpdateContactFlowModuleContent(ctx, &connect.UpdateContactFlowModuleContentInput{
			ContactFlowModuleId: moduleID, InstanceId: cr.ConnectInstanceId, Content: content, Settings: m.Settings,
		})
		return wrapf(err, "could not restore flow module %q's content", aws.ToString(m.Name))
	}
	update := func(name, description *string, state types.ContactFlowModuleState) error {
		_, err := connectSvc.UpdateContactFlowModuleMetadata(ctx, &connect.UpdateContactFlowModuleMetadataInput{
			ContactFlowModuleId: moduleID, InstanceId: cr.ConnectInstanceId, Name: name, Description: description, State: state,
		})
		return err
	}
	updateMetadata := func() error {
		err := update(m.Name, m.Description, m.State)
		if isArchived(err) {
			if err = update(nil, nil, types.ContactFlowModuleStateActive); err == nil {
				if err = update(m.Name, m.Description, m.State); err != nil {
					err = errors.Join(err, wrapf(update(nil, nil, types.ContactFlowModuleStateArchived),
						"it was archived, was made active to be changed, and couldn't be archived again"))
				}
			}
		}
		return wrapf(err, "could not restore flow module %q's name, description and state", aws.ToString(m.Name))
	}
	steps := []func() error{updateMetadata, updateContent}
	if m.State == types.ContactFlowModuleStateArchived {
		steps = []func() error{updateContent, updateMetadata}
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	mp.publish(moduleID, versionContent{content: content, settings: m.Settings})
	return wrapf(cr.restoreTags(ctx, connectSvc, m.Arn, moduleID, m.Tags), "flow module %q", aws.ToString(m.Name))
}
