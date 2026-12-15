package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

// ConnectBackup backs up Connect instances to TheWriter.
//
// A failed Connect call or write doesn't stop a backup: the item is skipped, the backup goes on with everything else,
// and the failures come back together from Backup (or BackupFlowByName, RenameFlows) as one error made with
// errors.Join, each wrapped with the item it was for. A caller that gets an error knows the backup is incomplete.
//
// Expected states aren't failures in a full backup: a flow that was saved but never published (DescribeContactFlow
// can't describe it), or an item deleted between being listed and described, is logged, skipped and counted as
// skipped. BackupFlowByName fails on them instead: the one flow asked for wasn't backed up.
type ConnectBackup struct {
	Svc             ConnectAPI
	TheWriter       Writer
	RawFlow         bool
	ConnectInstance types.Instance
	// tally counts the files written and failed per resource type, for the summary Backup logs. Nil is fine: the
	// backup functions then count nothing.
	tally *tally
}

// tally counts the files a backup wrote, failed to write and skipped, per resource type
type tally struct {
	order   []ConnectElement
	written map[ConnectElement]int
	failed  map[ConnectElement]int
	skipped map[ConnectElement]int
}

func newTally() *tally {
	return &tally{written: map[ConnectElement]int{}, failed: map[ConnectElement]int{}, skipped: map[ConnectElement]int{}}
}

func (t *tally) count(kind ConnectElement, counts map[ConnectElement]int) {
	if t.written[kind] == 0 && t.failed[kind] == 0 && t.skipped[kind] == 0 {
		t.order = append(t.order, kind)
	}
	counts[kind]++
}

func (t *tally) add(kind ConnectElement, err error) {
	if t == nil {
		return
	}
	if err != nil {
		t.count(kind, t.failed)
	} else {
		t.count(kind, t.written)
	}
}

func (t *tally) skip(kind ConnectElement) {
	if t == nil {
		return
	}
	t.count(kind, t.skipped)
}

// log prints the summary: written and failed per resource type, in the order they were backed up
func (t *tally) log() {
	if t == nil || len(t.order) == 0 {
		return
	}
	log.Println("Summary: written, failed and skipped per resource type")
	for _, kind := range t.order {
		log.Printf("  %-26s %5d written %5d failed %5d skipped", kind, t.written[kind], t.failed[kind], t.skipped[kind])
	}
}

// done counts one item of kind, written or failed, and returns err
func (cb ConnectBackup) done(kind ConnectElement, err error) error {
	cb.tally.add(kind, err)
	return err
}

// expected reports whether a describe error is an expected state rather than a failure: a flow that was saved but
// never published, or an item deleted since it was listed
func expected(err error) bool {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.ErrorCode() {
	case (&types.ContactFlowNotPublishedException{}).ErrorCode(), (&types.ResourceNotFoundException{}).ErrorCode():
		return true
	}
	return false
}

// describeFailed handles a failed describe of one listed item: an expected state is logged, counted as skipped and
// returns nil; anything else is counted as failed and returned, wrapped with what failed
func (cb ConnectBackup) describeFailed(kind ConnectElement, err error, format string, args ...interface{}) error {
	what := fmt.Sprintf(format, args...)
	if expected(err) {
		cb.tally.skip(kind)
		log.Printf("Skipped %s: %v", what, err)
		return nil
	}
	return cb.done(kind, fmt.Errorf("%s: %w", what, err))
}

// withoutPath drops the file name from a write error: a user's file is named for the username, which stays out of
// the logs (writers.go)
func withoutPath(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return fmt.Errorf("%s: %w", pathErr.Op, pathErr.Err)
	}
	return err
}

// wrapf wraps a non-nil err with what failed; a nil err stays nil
func wrapf(err error, format string, args ...interface{}) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", fmt.Sprintf(format, args...), err)
}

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

func (cb ConnectBackup) backupUsers(ctx context.Context) error {
	log.Println("Backing up Users")
	var errs []error
	err := eachPage(ctx, connect.NewListUsersPaginator(cb.Svc, &connect.ListUsersInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListUsersOutput) {
		for _, v := range output.UserSummaryList {
			// Users are named by ID: usernames stay out of the logs (writers.go)
			id := aws.ToString(v.Id)

			result, err := cb.Svc.DescribeUser(ctx, &connect.DescribeUserInput{
				InstanceId: cb.ConnectInstance.Id,
				UserId:     v.Id,
			})

			if err != nil {
				errs = append(errs, cb.describeFailed(Users, err, "describe user %s", id))
				continue
			}
			errs = append(errs, cb.done(Users, wrapf(withoutPath(cb.TheWriter.write(*result.User)), "write user %s", id)))

		}
	})

	if err != nil {
		errs = append(errs, cb.done(Users, wrapf(err, "list users")))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupUserHierarchyGroups(ctx context.Context) error {
	log.Println("Backing up user Hierarchy Groups")
	var errs []error
	err := eachPage(ctx, connect.NewListUserHierarchyGroupsPaginator(cb.Svc, &connect.ListUserHierarchyGroupsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListUserHierarchyGroupsOutput) {

		for _, v := range output.UserHierarchyGroupSummaryList {
			name := aws.ToString(v.Name)

			result, err := cb.Svc.DescribeUserHierarchyGroup(ctx, &connect.DescribeUserHierarchyGroupInput{
				InstanceId:       cb.ConnectInstance.Id,
				HierarchyGroupId: v.Id,
			})

			if err != nil {
				errs = append(errs, cb.describeFailed(UserHierarchyGroups, err, "describe user hierarchy group %q", name))
				continue
			}
			errs = append(errs, cb.done(UserHierarchyGroups,
				wrapf(cb.TheWriter.write(*result.HierarchyGroup), "write user hierarchy group %q", name)))

		}
	})
	if err != nil {
		errs = append(errs, cb.done(UserHierarchyGroups, wrapf(err, "list user hierarchy groups")))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupUserHierarchyStructure(ctx context.Context) error {
	log.Println("Backing up Hierarchy Structures")

	result, err := cb.Svc.DescribeUserHierarchyStructure(ctx, &connect.DescribeUserHierarchyStructureInput{
		InstanceId: cb.ConnectInstance.Id,
	})

	if err != nil {
		return cb.done(UserHierarchyStructure, wrapf(err, "describe user hierarchy structure"))
	}
	return cb.done(UserHierarchyStructure,
		wrapf(cb.TheWriter.write(*result.HierarchyStructure), "write user hierarchy structure"))

}

func (cb ConnectBackup) backupRoutingProfile(ctx context.Context) error {
	log.Println("Backing up Routing Profiles")
	var errs []error
	err := eachPage(ctx, connect.NewListRoutingProfilesPaginator(cb.Svc, &connect.ListRoutingProfilesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListRoutingProfilesOutput) {

		for _, v := range output.RoutingProfileSummaryList {
			name := aws.ToString(v.Name)

			result, err := cb.Svc.DescribeRoutingProfile(ctx, &connect.DescribeRoutingProfileInput{
				InstanceId:       cb.ConnectInstance.Id,
				RoutingProfileId: v.Id,
			})

			if err != nil {
				errs = append(errs, cb.describeFailed(RoutingProfiles, err, "describe routing profile %q", name))
				if expected(err) {
					continue // deleted since it was listed: it has no queues to back up
				}
			} else {
				errs = append(errs, cb.done(RoutingProfiles,
					wrapf(cb.TheWriter.write(*result.RoutingProfile), "write routing profile %q", name)))
			}

			// The profile's queues are listed by its ID, so they're backed up even when describing the profile failed otherwise
			errs = append(errs, wrapf(cb.backupRoutingProfileQueues(ctx, aws.ToString(v.Id)),
				"routing profile %q", name))

		}
	})

	if err != nil {
		errs = append(errs, cb.done(RoutingProfiles, wrapf(err, "list routing profiles")))
	}
	return errors.Join(errs...)
}

type backupRoutingProfileQueueSummary struct {
	routingProfile string
	//routingProfileQueueConfigSummary connect.RoutingProfileQueueConfigSummary
}

// backupRoutingProfileQueues writes a routing profile's queues, every page of them, to one file named for the profile
func (cb ConnectBackup) backupRoutingProfileQueues(ctx context.Context, routingProfileId string) error {
	log.Println("Backing up Routing Profile Queues")
	var allOutputs []types.RoutingProfileQueueConfigSummary
	err := eachPage(ctx, connect.NewListRoutingProfileQueuesPaginator(cb.Svc, &connect.ListRoutingProfileQueuesInput{
		InstanceId:       cb.ConnectInstance.Id,
		RoutingProfileId: aws.String(routingProfileId),
	}), func(output *connect.ListRoutingProfileQueuesOutput) {
		allOutputs = append(allOutputs, output.RoutingProfileQueueConfigSummaryList...)
	})

	if err != nil {
		return cb.done(RoutingProfileQueues, wrapf(err, "list routing profile queues"))
	}
	return cb.done(RoutingProfileQueues,
		wrapf(cb.TheWriter.writeList(routingProfileId, allOutputs), "write routing profile queues"))
}

// backupPrompts writes every page of prompts to one file
func (cb ConnectBackup) backupPrompts(ctx context.Context) error {
	log.Println("Backing up Prompts")
	var allOutputs []types.PromptSummary
	err := eachPage(ctx, connect.NewListPromptsPaginator(cb.Svc, &connect.ListPromptsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListPromptsOutput) {
		allOutputs = append(allOutputs, output.PromptSummaryList...)
	})

	if err != nil {
		return cb.done(Prompts, wrapf(err, "list prompts"))
	}
	return cb.done(Prompts, wrapf(cb.TheWriter.writeList(string(Prompts), allOutputs), "write prompts"))
}

func (cb ConnectBackup) backupHours(ctx context.Context) error {
	log.Println("Backing up Hours")
	var errs []error

	err := eachPage(ctx, connect.NewListHoursOfOperationsPaginator(cb.Svc, &connect.ListHoursOfOperationsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListHoursOfOperationsOutput) {

		for _, v := range output.HoursOfOperationSummaryList {
			name := aws.ToString(v.Name)
			result, err := cb.Svc.DescribeHoursOfOperation(ctx, &connect.DescribeHoursOfOperationInput{
				InstanceId:         cb.ConnectInstance.Id,
				HoursOfOperationId: v.Id,
			})
			if err != nil {
				errs = append(errs, cb.describeFailed(HoursOfOperation, err, "describe hours of operation %q", name))
				continue
			}

			errs = append(errs, cb.done(HoursOfOperation,
				wrapf(cb.TheWriter.write(*result.HoursOfOperation), "write hours of operation %q", name)))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(HoursOfOperation, wrapf(err, "list hours of operation")))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupQuickConnects(ctx context.Context) error {
	log.Println("Backing up QuickConnects")

	var allOutputs []types.QuickConnectSummary
	err := eachPage(ctx, connect.NewListQuickConnectsPaginator(cb.Svc, &connect.ListQuickConnectsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListQuickConnectsOutput) {

		allOutputs = append(allOutputs, output.QuickConnectSummaryList...)
	})

	if err != nil {
		return cb.done(QuickConnects, wrapf(err, "list quick connects"))
	}
	return cb.done(QuickConnects, wrapf(cb.TheWriter.write(allOutputs), "write quick connects"))
}

func (cb ConnectBackup) backupLambdas(ctx context.Context) error {
	log.Println("Backing up Lambdas")

	var allOutputs lambdaStrings
	err := eachPage(ctx, connect.NewListLambdaFunctionsPaginator(cb.Svc, &connect.ListLambdaFunctionsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListLambdaFunctionsOutput) {

		allOutputs = append(allOutputs, output.LambdaFunctions...)
	})

	if err != nil {
		return cb.done(Lambdas, wrapf(err, "list lambda functions"))
	}
	return cb.done(Lambdas, wrapf(cb.TheWriter.write(allOutputs), "write lambda functions"))
}

func (cb ConnectBackup) backupLex(ctx context.Context) error {
	log.Println("Backing up Lex Bots")

	// ListLexBots returns Lex V1 bots only
	var allOutputs []types.LexBot
	errV1 := eachPage(ctx, connect.NewListLexBotsPaginator(cb.Svc, &connect.ListLexBotsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListLexBotsOutput) {

		allOutputs = append(allOutputs, output.LexBots...)
	})
	if errV1 == nil {
		errV1 = wrapf(cb.TheWriter.write(allOutputs), "write lex bots")
	} else {
		errV1 = wrapf(errV1, "list lex bots")
	}
	errV1 = cb.done(LexBots, errV1)

	// Lex V2 bots come only from ListBots with LexVersion V2. A failure here (an IAM role without connect:ListBots,
	// say) doesn't stop the V1 bots being written: both errors are returned.
	var v2Outputs []types.LexV2Bot
	errV2 := eachPage(ctx, connect.NewListBotsPaginator(cb.Svc, &connect.ListBotsInput{
		InstanceId: cb.ConnectInstance.Id,
		LexVersion: types.LexVersionV2,
	}), func(output *connect.ListBotsOutput) {
		for _, v := range output.LexBots {
			if v.LexV2Bot != nil {
				v2Outputs = append(v2Outputs, *v.LexV2Bot)
			}
		}
	})
	if errV2 == nil {
		errV2 = wrapf(cb.TheWriter.write(v2Outputs), "write lex v2 bots")
	} else {
		errV2 = wrapf(errV2, "list lex v2 bots")
	}
	errV2 = cb.done(LexV2Bots, errV2)

	return errors.Join(errV1, errV2)
}

func (cb ConnectBackup) backupQueues(ctx context.Context) error {
	log.Println("Backing up Queue")
	var errs []error

	err := eachPage(ctx, connect.NewListQueuesPaginator(cb.Svc, &connect.ListQueuesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListQueuesOutput) {

		for _, v := range output.QueueSummaryList {
			if v.QueueType != types.QueueTypeAgent {
				name := aws.ToString(v.Name)
				result, err := cb.Svc.DescribeQueue(ctx, &connect.DescribeQueueInput{
					InstanceId: cb.ConnectInstance.Id,
					QueueId:    v.Id,
				})

				if err != nil {
					errs = append(errs, cb.describeFailed(Queues, err, "describe queue %q", name))
					continue
				}

				errs = append(errs, cb.done(Queues, wrapf(cb.TheWriter.write(*result.Queue), "write queue %q", name)))
			}
		}
	})
	if err != nil {
		errs = append(errs, cb.done(Queues, wrapf(err, "list queues")))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupInstance(ctx context.Context) error {
	log.Println("Backing up Instance")

	result, err := cb.Svc.DescribeInstance(ctx, &connect.DescribeInstanceInput{
		InstanceId: cb.ConnectInstance.Id,
	})

	if err != nil {
		return cb.done(Instance, wrapf(err, "describe instance"))
	}

	return cb.done(Instance, wrapf(cb.TheWriter.write(*result.Instance), "write instance"))
}

func (cb ConnectBackup) backupInstanceAttributes(ctx context.Context) error {
	log.Println("Backing up Instance Attributes")

	var allOutputs []types.Attribute
	err := eachPage(ctx, connect.NewListInstanceAttributesPaginator(cb.Svc, &connect.ListInstanceAttributesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListInstanceAttributesOutput) {
		//
		allOutputs = append(allOutputs, output.Attributes...)

	})

	if err != nil {
		return cb.done(Attributes, wrapf(err, "list instance attributes"))
	}

	return cb.done(Attributes, wrapf(cb.TheWriter.write(allOutputs), "write instance attributes"))
}

// backupItems backs up every resource type of the instance, whatever fails, and returns every failure
func (cb ConnectBackup) backupItems(ctx context.Context) error {
	return errors.Join(
		cb.backupInstanceAttributes(ctx),
		cb.backupInstance(ctx),
		cb.backupLambdas(ctx),
		cb.backupLex(ctx),
		cb.backupPrompts(ctx),
		cb.backupHours(ctx),
		cb.backupQuickConnects(ctx),
		cb.backupFlows(ctx),
		cb.backupFlowModules(ctx),
		cb.backupUsers(ctx),
		cb.backupRoutingProfile(ctx),
		cb.backupUserHierarchyGroups(ctx),
		cb.backupUserHierarchyStructure(ctx),
		cb.backupQueues(ctx),
	)
}

// backupOneInstance prepares the writer for instance id, then backs it up
func (cb ConnectBackup) backupOneInstance(ctx context.Context, id *string) error {
	cb.ConnectInstance.Id = id
	if err := cb.TheWriter.init(aws.ToString(id)); err != nil {
		return wrapf(err, "instance %s: prepare the destination", aws.ToString(id))
	}
	return wrapf(cb.backupItems(ctx), "instance %s", aws.ToString(id))
}

// Backup backs up the instance whose ID ConnectInstance holds, or every instance in the account and region when the ID
// is empty. It goes on past failures and returns them all, joined; an instance ID that isn't found is an error.
// It logs a summary at the end: the files written and failed per resource type.
func (cb ConnectBackup) Backup(ctx context.Context) error {
	if cb.tally == nil {
		cb.tally = newTally()
	}
	defer cb.tally.log()

	want := aws.ToString(cb.ConnectInstance.Id)
	var errs []error
	found := false
	err := eachPage(ctx, connect.NewListInstancesPaginator(cb.Svc, &connect.ListInstancesInput{}), func(output *connect.ListInstancesOutput) {
		for _, v := range output.InstanceSummaryList {
			if want != "" && want != aws.ToString(v.Id) {
				continue
			}
			found = true
			log.Println("Backing up instance " + aws.ToString(v.InstanceAlias) + ", " + aws.ToString(v.Id))
			errs = append(errs, cb.backupOneInstance(ctx, v.Id))
		}
	})

	if err != nil {
		errs = append(errs, wrapf(err, "list instances"))
	} else if want != "" && !found {
		errs = append(errs, fmt.Errorf("instance ID %s was not found in this account and region", want))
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
