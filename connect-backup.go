package connect_backup

import (
	"errors"
	"fmt"
	"io/fs"
	"log"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"

	"github.com/aws/aws-sdk-go/service/connect"
	"github.com/aws/aws-sdk-go/service/connect/connectiface"
)

// ConnectBackup backs up Connect instances to TheWriter.
//
// A failed Connect call or write doesn't stop a backup: the item is skipped, the backup goes on with everything else,
// and the failures come back together from Backup (or BackupFlowByName, RenameFlows) as one error made with
// errors.Join, each wrapped with the item it was for. A caller that gets an error knows the backup is incomplete.
//
// Expected states aren't failures: a flow that was saved but never published (DescribeContactFlow can't describe it),
// or an item deleted between being listed and described, is logged, skipped and counted as skipped.
type ConnectBackup struct {
	Svc             connectiface.ConnectAPI
	TheWriter       Writer
	RawFlow         bool
	ConnectInstance connect.Instance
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
	var aerr awserr.Error
	if !errors.As(err, &aerr) {
		return false
	}
	switch aerr.Code() {
	case connect.ErrCodeContactFlowNotPublishedException, connect.ErrCodeResourceNotFoundException:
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

func (cb ConnectBackup) backupFlowModules() error {
	log.Println("Backing up Flow Modules")
	var errs []error
	err := cb.Svc.ListContactFlowModulesPages(&connect.ListContactFlowModulesInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListContactFlowModulesOutput, b bool) bool {
		for _, v := range output.ContactFlowModulesSummaryList {
			name := aws.StringValue(v.Name)

			result, err := cb.Svc.DescribeContactFlowModule(&connect.DescribeContactFlowModuleInput{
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
					aws.StringValue(result.ContactFlowModule.Name), aws.StringValue(result.ContactFlowModule.Content)),
					"write raw flow module %q", name)))
			}

		}
		return true
	})

	if err != nil {
		errs = append(errs, cb.done(FlowModules, wrapf(err, "list flow modules")))
	}
	return errors.Join(errs...)
}

// backupFlow describes and writes one flow (and its raw form with RawFlow)
func (cb ConnectBackup) backupFlow(v *connect.ContactFlowSummary) error {
	name := aws.StringValue(v.Name)
	result, err := cb.Svc.DescribeContactFlow(&connect.DescribeContactFlowInput{
		InstanceId:    cb.ConnectInstance.Id,
		ContactFlowId: v.Id,
	})

	if err != nil {
		return cb.describeFailed(Flows, err, "describe flow %q", name)
	}

	errs := []error{cb.done(Flows, wrapf(cb.TheWriter.write(*result.ContactFlow), "write flow %q", name))}

	if cb.RawFlow {
		errs = append(errs, cb.done(FlowsRaw, wrapf(cb.TheWriter.writeFlowString(
			aws.StringValue(result.ContactFlow.Name), aws.StringValue(result.ContactFlow.Content)),
			"write raw flow %q", name)))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupFlows() error {
	log.Println("Backing up Flows")
	var errs []error
	err := cb.Svc.ListContactFlowsPages(&connect.ListContactFlowsInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListContactFlowsOutput, b bool) bool {
		for _, v := range output.ContactFlowSummaryList {
			errs = append(errs, cb.backupFlow(v))
		}
		return true
	})

	if err != nil {
		errs = append(errs, cb.done(Flows, wrapf(err, "list flows")))
	}
	return errors.Join(errs...)
}

// BackupFlowByName backs up the flows named name. Finding none is an error.
func (cb ConnectBackup) BackupFlowByName(name string) error {
	if cb.tally == nil {
		cb.tally = newTally()
	}
	defer cb.tally.log()

	log.Println("Backing up Flow " + name)
	foundFlow := false
	var errs []error
	err := cb.Svc.ListContactFlowsPages(&connect.ListContactFlowsInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListContactFlowsOutput, b bool) bool {
		for _, v := range output.ContactFlowSummaryList {

			if aws.StringValue(v.Name) != name {
				continue
			}
			foundFlow = true
			errs = append(errs, cb.backupFlow(v))
		}
		return true
	})
	if err != nil {
		errs = append(errs, cb.done(Flows, wrapf(err, "list flows")))
	} else if !foundFlow {
		errs = append(errs, fmt.Errorf("did not find a contact flow named %q", name))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupUsers() error {
	log.Println("Backing up Users")
	var errs []error
	err := cb.Svc.ListUsersPages(&connect.ListUsersInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListUsersOutput, b bool) bool {
		for _, v := range output.UserSummaryList {
			// Users are named by ID: usernames stay out of the logs (writers.go)
			id := aws.StringValue(v.Id)

			result, err := cb.Svc.DescribeUser(&connect.DescribeUserInput{
				InstanceId: cb.ConnectInstance.Id,
				UserId:     v.Id,
			})

			if err != nil {
				errs = append(errs, cb.describeFailed(Users, err, "describe user %s", id))
				continue
			}
			errs = append(errs, cb.done(Users, wrapf(withoutPath(cb.TheWriter.write(*result.User)), "write user %s", id)))

		}
		return true
	})

	if err != nil {
		errs = append(errs, cb.done(Users, wrapf(err, "list users")))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupUserHierarchyGroups() error {
	log.Println("Backing up user Hierarchy Groups")
	var errs []error
	err := cb.Svc.ListUserHierarchyGroupsPages(&connect.ListUserHierarchyGroupsInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListUserHierarchyGroupsOutput, b bool) bool {

		for _, v := range output.UserHierarchyGroupSummaryList {
			name := aws.StringValue(v.Name)

			result, err := cb.Svc.DescribeUserHierarchyGroup(&connect.DescribeUserHierarchyGroupInput{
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
		return true
	})
	if err != nil {
		errs = append(errs, cb.done(UserHierarchyGroups, wrapf(err, "list user hierarchy groups")))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupUserHierarchyStructure() error {
	log.Println("Backing up Hierarchy Structures")

	result, err := cb.Svc.DescribeUserHierarchyStructure(&connect.DescribeUserHierarchyStructureInput{
		InstanceId: cb.ConnectInstance.Id,
	})

	if err != nil {
		return cb.done(UserHierarchyStructure, wrapf(err, "describe user hierarchy structure"))
	}
	return cb.done(UserHierarchyStructure,
		wrapf(cb.TheWriter.write(*result.HierarchyStructure), "write user hierarchy structure"))

}

func (cb ConnectBackup) backupRoutingProfile() error {
	log.Println("Backing up Routing Profiles")
	var errs []error
	err := cb.Svc.ListRoutingProfilesPages(&connect.ListRoutingProfilesInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListRoutingProfilesOutput, b bool) bool {

		for _, v := range output.RoutingProfileSummaryList {
			name := aws.StringValue(v.Name)

			result, err := cb.Svc.DescribeRoutingProfile(&connect.DescribeRoutingProfileInput{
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
			errs = append(errs, wrapf(cb.backupRoutingProfileQueues(aws.StringValue(v.Id)),
				"routing profile %q", name))

		}
		return true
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
func (cb ConnectBackup) backupRoutingProfileQueues(routingProfileId string) error {
	log.Println("Backing up Routing Profile Queues")
	var allOutputs []*connect.RoutingProfileQueueConfigSummary
	err := cb.Svc.ListRoutingProfileQueuesPages(&connect.ListRoutingProfileQueuesInput{
		InstanceId:       cb.ConnectInstance.Id,
		RoutingProfileId: aws.String(routingProfileId),
	}, func(output *connect.ListRoutingProfileQueuesOutput, b bool) bool {
		allOutputs = append(allOutputs, output.RoutingProfileQueueConfigSummaryList...)
		return true
	})

	if err != nil {
		return cb.done(RoutingProfileQueues, wrapf(err, "list routing profile queues"))
	}
	return cb.done(RoutingProfileQueues,
		wrapf(cb.TheWriter.writeList(routingProfileId, allOutputs), "write routing profile queues"))
}

// backupPrompts writes every page of prompts to one file
func (cb ConnectBackup) backupPrompts() error {
	log.Println("Backing up Prompts")
	var allOutputs []*connect.PromptSummary
	err := cb.Svc.ListPromptsPages(&connect.ListPromptsInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListPromptsOutput, b bool) bool {
		allOutputs = append(allOutputs, output.PromptSummaryList...)
		return true
	})

	if err != nil {
		return cb.done(Prompts, wrapf(err, "list prompts"))
	}
	return cb.done(Prompts, wrapf(cb.TheWriter.writeList(string(Prompts), allOutputs), "write prompts"))
}

func (cb ConnectBackup) backupHours() error {
	log.Println("Backing up Hours")
	var errs []error

	err := cb.Svc.ListHoursOfOperationsPages(&connect.ListHoursOfOperationsInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListHoursOfOperationsOutput, b bool) bool {

		for _, v := range output.HoursOfOperationSummaryList {
			name := aws.StringValue(v.Name)
			result, err := cb.Svc.DescribeHoursOfOperation(&connect.DescribeHoursOfOperationInput{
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
		return true
	})
	if err != nil {
		errs = append(errs, cb.done(HoursOfOperation, wrapf(err, "list hours of operation")))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupQuickConnects() error {
	log.Println("Backing up QuickConnects")

	var allOutputs []*connect.QuickConnectSummary
	err := cb.Svc.ListQuickConnectsPages(&connect.ListQuickConnectsInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListQuickConnectsOutput, b bool) bool {

		allOutputs = append(allOutputs, output.QuickConnectSummaryList...)
		return true
	})

	if err != nil {
		return cb.done(QuickConnects, wrapf(err, "list quick connects"))
	}
	return cb.done(QuickConnects, wrapf(cb.TheWriter.write(allOutputs), "write quick connects"))
}

func (cb ConnectBackup) backupLambdas() error {
	log.Println("Backing up Lambdas")

	var allOutputs lambdaStrings
	err := cb.Svc.ListLambdaFunctionsPages(&connect.ListLambdaFunctionsInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListLambdaFunctionsOutput, b bool) bool {

		allOutputs = append(allOutputs, output.LambdaFunctions...)
		return true
	})

	if err != nil {
		return cb.done(Lambdas, wrapf(err, "list lambda functions"))
	}
	return cb.done(Lambdas, wrapf(cb.TheWriter.write(allOutputs), "write lambda functions"))
}

func (cb ConnectBackup) backupLex() error {
	log.Println("Backing up Lex Bots")

	// ListLexBots returns Lex V1 bots only
	var allOutputs []*connect.LexBot
	errV1 := cb.Svc.ListLexBotsPages(&connect.ListLexBotsInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListLexBotsOutput, b bool) bool {

		allOutputs = append(allOutputs, output.LexBots...)
		return true
	})
	if errV1 == nil {
		errV1 = wrapf(cb.TheWriter.write(allOutputs), "write lex bots")
	} else {
		errV1 = wrapf(errV1, "list lex bots")
	}
	errV1 = cb.done(LexBots, errV1)

	// Lex V2 bots come only from ListBots with LexVersion V2. A failure here (an IAM role without connect:ListBots,
	// say) doesn't stop the V1 bots being written: both errors are returned.
	var v2Outputs []*connect.LexV2Bot
	errV2 := cb.Svc.ListBotsPages(&connect.ListBotsInput{
		InstanceId: cb.ConnectInstance.Id,
		LexVersion: aws.String(connect.LexVersionV2),
	}, func(output *connect.ListBotsOutput, b bool) bool {
		for _, v := range output.LexBots {
			if v.LexV2Bot != nil {
				v2Outputs = append(v2Outputs, v.LexV2Bot)
			}
		}
		return true
	})
	if errV2 == nil {
		errV2 = wrapf(cb.TheWriter.write(v2Outputs), "write lex v2 bots")
	} else {
		errV2 = wrapf(errV2, "list lex v2 bots")
	}
	errV2 = cb.done(LexV2Bots, errV2)

	return errors.Join(errV1, errV2)
}

func (cb ConnectBackup) backupQueues() error {
	log.Println("Backing up Queue")
	var errs []error

	err := cb.Svc.ListQueuesPages(&connect.ListQueuesInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListQueuesOutput, b bool) bool {

		for _, v := range output.QueueSummaryList {
			if aws.StringValue(v.QueueType) != connect.QueueTypeAgent {
				name := aws.StringValue(v.Name)
				result, err := cb.Svc.DescribeQueue(&connect.DescribeQueueInput{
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
		return true
	})
	if err != nil {
		errs = append(errs, cb.done(Queues, wrapf(err, "list queues")))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupInstance() error {
	log.Println("Backing up Instance")

	result, err := cb.Svc.DescribeInstance(&connect.DescribeInstanceInput{
		InstanceId: cb.ConnectInstance.Id,
	})

	if err != nil {
		return cb.done(Instance, wrapf(err, "describe instance"))
	}

	return cb.done(Instance, wrapf(cb.TheWriter.write(*result.Instance), "write instance"))
}

func (cb ConnectBackup) backupInstanceAttributes() error {
	log.Println("Backing up Instance Attributes")

	var allOutputs []*connect.Attribute
	err := cb.Svc.ListInstanceAttributesPages(&connect.ListInstanceAttributesInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListInstanceAttributesOutput, b bool) bool {
		//
		allOutputs = append(allOutputs, output.Attributes...)

		return true
	})

	if err != nil {
		return cb.done(Attributes, wrapf(err, "list instance attributes"))
	}

	return cb.done(Attributes, wrapf(cb.TheWriter.write(allOutputs), "write instance attributes"))
}

// backupItems backs up every resource type of the instance, whatever fails, and returns every failure
func (cb ConnectBackup) backupItems() error {
	return errors.Join(
		cb.backupInstanceAttributes(),
		cb.backupInstance(),
		cb.backupLambdas(),
		cb.backupLex(),
		cb.backupPrompts(),
		cb.backupHours(),
		cb.backupQuickConnects(),
		cb.backupFlows(),
		cb.backupFlowModules(),
		cb.backupUsers(),
		cb.backupRoutingProfile(),
		cb.backupUserHierarchyGroups(),
		cb.backupUserHierarchyStructure(),
		cb.backupQueues(),
	)
}

// backupOneInstance prepares the writer for instance id, then backs it up
func (cb ConnectBackup) backupOneInstance(id *string) error {
	cb.ConnectInstance.Id = id
	if err := cb.TheWriter.init(aws.StringValue(id)); err != nil {
		return wrapf(err, "instance %s: prepare the destination", aws.StringValue(id))
	}
	return wrapf(cb.backupItems(), "instance %s", aws.StringValue(id))
}

// Backup backs up the instance whose ID ConnectInstance holds, or every instance in the account and region when the ID
// is empty. It goes on past failures and returns them all, joined; an instance ID that isn't found is an error.
// It logs a summary at the end: the files written and failed per resource type.
func (cb ConnectBackup) Backup() error {
	if cb.tally == nil {
		cb.tally = newTally()
	}
	defer cb.tally.log()

	want := aws.StringValue(cb.ConnectInstance.Id)
	var errs []error
	found := false
	err := cb.Svc.ListInstancesPages(&connect.ListInstancesInput{}, func(output *connect.ListInstancesOutput, b bool) bool {
		for _, v := range output.InstanceSummaryList {
			if want != "" && want != aws.StringValue(v.Id) {
				continue
			}
			found = true
			log.Println("Backing up instance " + aws.StringValue(v.InstanceAlias) + ", " + aws.StringValue(v.Id))
			errs = append(errs, cb.backupOneInstance(v.Id))
		}
		return true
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
func (cb ConnectBackup) RenameFlows(prefix string, allFlows bool) error {
	var errs []error

	//List all flows
	err := cb.Svc.ListContactFlowsPages(&connect.ListContactFlowsInput{
		InstanceId: cb.ConnectInstance.Id,
	}, func(output *connect.ListContactFlowsOutput, b bool) bool {

		for _, v := range output.ContactFlowSummaryList {
			name := aws.StringValue(v.Name)
			if !allFlows {
				if !defaultFlows[name] {
					continue
				}
			}

			_, err := cb.Svc.UpdateContactFlowName(&connect.UpdateContactFlowNameInput{
				InstanceId:    cb.ConnectInstance.Id,
				Name:          aws.String(prefix + name),
				ContactFlowId: v.Id,
			})

			if err == nil {
				log.Println("Renamed from " + name + " to " + prefix + name)
			} else {
				errs = append(errs, wrapf(err, "rename flow %q (ID %s)", name, aws.StringValue(v.Id)))
			}
		}

		return true
	})

	if err != nil {
		errs = append(errs, wrapf(err, "list flows"))
	}
	return errors.Join(errs...)
}
