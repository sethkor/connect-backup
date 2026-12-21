package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (cb ConnectBackup) backupFlowModules(ctx context.Context) error {
	log.Println("Backing up Flow Modules")
	var errs []error
	err := eachPage(ctx, connect.NewListContactFlowModulesPaginator(cb.Svc, &connect.ListContactFlowModulesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListContactFlowModulesOutput) {
		for _, v := range output.ContactFlowModulesSummaryList {
			name := aws.ToString(v.Name)

			result, err := cb.Svc.DescribeContactFlowModule(ctx, &connect.DescribeContactFlowModuleInput{
				InstanceId:          cb.ConnectInstance.Id,
				ContactFlowModuleId: v.Id,
			})

			if err != nil {
				errs = append(errs, cb.describeFailed(FlowModules, err, "describe flow module %q", name))
				continue
			}

			errs = append(errs, cb.done(FlowModules,
				wrapf(cb.TheWriter.write(*result.ContactFlowModule), "write flow module %q", name)))

			if cb.RawFlow {
				errs = append(errs, cb.done(FlowsRaw, wrapf(cb.TheWriter.writeFlowString(
					aws.ToString(result.ContactFlowModule.Name), aws.ToString(result.ContactFlowModule.Content)),
					"write raw flow module %q", name)))
			}

		}
	})

	if err != nil {
		errs = append(errs, cb.done(FlowModules, wrapf(err, "list flow modules")))
	}
	return errors.Join(errs...)
}

// backupFlow describes and writes one flow (and its raw form with RawFlow). A flow that can't be described because
// it's in an expected state (never published, deleted since it was listed) is skipped.
func (cb ConnectBackup) backupFlow(ctx context.Context, v types.ContactFlowSummary) error {
	name := aws.ToString(v.Name)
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
	errs := []error{cb.done(Flows, wrapf(cb.TheWriter.write(*flow), "write flow %q", name))}

	if cb.RawFlow {
		errs = append(errs, cb.done(FlowsRaw, wrapf(cb.TheWriter.writeFlowString(
			aws.ToString(flow.Name), aws.ToString(flow.Content)),
			"write raw flow %q", name)))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupFlows(ctx context.Context) error {
	log.Println("Backing up Flows")
	var errs []error
	err := eachPage(ctx, connect.NewListContactFlowsPaginator(cb.Svc, &connect.ListContactFlowsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListContactFlowsOutput) {
		for _, v := range output.ContactFlowSummaryList {
			errs = append(errs, cb.backupFlow(ctx, v))
		}
	})

	if err != nil {
		errs = append(errs, cb.done(Flows, wrapf(err, "list flows")))
	}
	return errors.Join(errs...)
}

// BackupFlowByName backs up the flows named name, from the instance whose ID ConnectInstance holds, under the same
// path a full backup of that instance uses. Finding none is an error, and so is a flow it can't describe, an
// unpublished one included: unlike a full backup, which skips it, the flow asked for wasn't backed up.
func (cb ConnectBackup) BackupFlowByName(ctx context.Context, name string) error {
	if cb.tally == nil {
		cb.tally = newTally()
	}
	defer cb.tally.log()

	id := aws.ToString(cb.ConnectInstance.Id)
	if id == "" {
		return errors.New("backing up a flow by name needs an instance ID")
	}
	if err := cb.TheWriter.init(id); err != nil {
		return wrapf(err, "instance %s: prepare the destination", id)
	}

	log.Println("Backing up Flow " + name)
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
		}
	})
	if err != nil {
		errs = append(errs, cb.done(Flows, wrapf(err, "list flows")))
	} else if !foundFlow {
		errs = append(errs, fmt.Errorf("did not find a contact flow named %q", name))
	}
	return errors.Join(errs...)
}

// RenameFlows adds prefix to the names of the AWS demo flows, or of every flow with allFlows. A flow that can't be
// renamed doesn't stop the others; the failures are returned, joined.
func (cb ConnectBackup) RenameFlows(ctx context.Context, prefix string, allFlows bool) error {
	var errs []error

	//List all flows
	err := eachPage(ctx, connect.NewListContactFlowsPaginator(cb.Svc, &connect.ListContactFlowsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListContactFlowsOutput) {

		for _, v := range output.ContactFlowSummaryList {
			name := aws.ToString(v.Name)
			if !allFlows {
				if !defaultFlows[name] {
					continue
				}
			}

			_, err := cb.Svc.UpdateContactFlowName(ctx, &connect.UpdateContactFlowNameInput{
				InstanceId:    cb.ConnectInstance.Id,
				Name:          aws.String(prefix + name),
				ContactFlowId: v.Id,
			})

			if err == nil {
				log.Println("Renamed from " + name + " to " + prefix + name)
			} else {
				errs = append(errs, wrapf(err, "rename flow %q (ID %s)", name, aws.ToString(v.Id)))
			}
		}

	})

	if err != nil {
		errs = append(errs, wrapf(err, "list flows"))
	}
	return errors.Join(errs...)
}

func (cr *ConnectRestore) restoreFlow(ctx context.Context) error {

	var theFlow types.ContactFlow

	if err := cr.readJSON(ctx, cr.Source, &theFlow); err != nil {
		return err
	}

	// The flow's ARN must parse; the value itself isn't used yet
	_, err := arn.Parse(aws.ToString(theFlow.Arn))
	if err != nil {
		return fmt.Errorf("the flow's ARN: %w", err)
	}

	connectSvc := cr.connectAPI()

	//if we have a new flow name then we are creating a new flow with the backup, rather than restoring over the top of
	//the old flow.
	if cr.NewName != "" {
		// The members aws-sdk-go v1's awsutil.Copy carried over from the backup, less Tags
		newFlow := connect.CreateContactFlowInput{
			Content:     theFlow.Content,
			Description: theFlow.Description,
			InstanceId:  cr.ConnectInstanceId,
			Name:        aws.String(cr.NewName),
			Status:      theFlow.Status,
			Type:        theFlow.Type,
		}

		_, err = connectSvc.CreateContactFlow(ctx, &newFlow)

	} else {

		_, err = connectSvc.UpdateContactFlowContent(ctx, &connect.UpdateContactFlowContentInput{
			ContactFlowId: theFlow.Id,
			Content:       theFlow.Content,
			InstanceId:    cr.ConnectInstanceId,
		})
	}

	if err != nil {
		return fmt.Errorf("could not restore contact flow: %w", err)
	}

	return err
}
