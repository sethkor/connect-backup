package connect_backup

// Published versions and aliases of flows and flow modules (https://github.com/sethkor/connect-backup/issues/123), in
// files of their own beside the flows' and modules', whose files hold the current content alone

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// flowVersionsBackup is one flow's aliases and versions: the flow's ID, ARN and name, as ListContactFlows gives them,
// its aliases as ListContactFlowAliases gives them, and as DescribeContactFlow gives them the versions they point at,
// or every version with ConnectBackup.AllVersions, lowest number first. A flow with none of either has no file.
type flowVersionsBackup struct {
	Id, Arn, Name *string
	Aliases       []types.ContactFlowAliasSummary
	Versions      []types.ContactFlow
}

// flowModuleVersionsBackup is flowVersionsBackup for a flow module
type flowModuleVersionsBackup struct {
	Id, Arn, Name *string
	Aliases       []types.ContactFlowModuleAliasSummary
	Versions      []types.ContactFlowModule
}

// qualified is a flow's or module's ID with a version number, as the describe calls take it
func qualified(id *string, version int64) *string {
	return aws.String(aws.ToString(id) + ":" + strconv.FormatInt(version, 10))
}

// versionCalls are the Connect calls behind one kind's versions and aliases: A is its alias, V its described version
type versionCalls[A, V any] struct {
	kind     ConnectElement
	label    string // "flow" or "flow module", for messages
	aliases  func(ctx context.Context, id *string) ([]A, error)
	version  func(A) *int64 // the version an alias points at
	versions func(ctx context.Context, id *string) ([]*int64, error)
	describe func(ctx context.Context, qualifiedID *string) (*V, error)
	backup   func(id, arn, name *string, aliases []A, versions []V) interface{}
}

func (cb ConnectBackup) flowVersionCalls() versionCalls[types.ContactFlowAliasSummary, types.ContactFlow] {
	in := cb.ConnectInstance.Id
	return versionCalls[types.ContactFlowAliasSummary, types.ContactFlow]{
		kind: FlowVersions, label: "flow",
		aliases: func(ctx context.Context, id *string) (list []types.ContactFlowAliasSummary, err error) {
			err = eachPage(ctx, connect.NewListContactFlowAliasesPaginator(cb.Svc, &connect.ListContactFlowAliasesInput{
				InstanceId: in, ContactFlowId: id,
			}), func(o *connect.ListContactFlowAliasesOutput) { list = append(list, o.ContactFlowAliasSummaryList...) })
			return list, err
		},
		version: func(a types.ContactFlowAliasSummary) *int64 { return a.Version },
		versions: func(ctx context.Context, id *string) (list []*int64, err error) {
			err = eachPage(ctx, connect.NewListContactFlowVersionsPaginator(versionLister{cb.Svc}, &connect.ListContactFlowVersionsInput{
				InstanceId: in, ContactFlowId: id,
			}), func(o *connect.ListContactFlowVersionsOutput) {
				for _, v := range o.ContactFlowVersionSummaryList {
					list = append(list, v.Version)
				}
			})
			return list, err
		},
		describe: func(ctx context.Context, id *string) (*types.ContactFlow, error) {
			o, err := cb.Svc.DescribeContactFlow(ctx, &connect.DescribeContactFlowInput{InstanceId: in, ContactFlowId: id})
			if err != nil {
				return nil, err
			}
			return o.ContactFlow, nil
		},
		backup: func(id, arn, name *string, a []types.ContactFlowAliasSummary, v []types.ContactFlow) interface{} {
			return flowVersionsBackup{Id: id, Arn: arn, Name: name, Aliases: a, Versions: v}
		},
	}
}

func (cb ConnectBackup) flowModuleVersionCalls() versionCalls[types.ContactFlowModuleAliasSummary, types.ContactFlowModule] {
	in := cb.ConnectInstance.Id
	return versionCalls[types.ContactFlowModuleAliasSummary, types.ContactFlowModule]{
		kind: FlowModuleVersions, label: "flow module",
		aliases: func(ctx context.Context, id *string) (list []types.ContactFlowModuleAliasSummary, err error) {
			err = eachPage(ctx, connect.NewListContactFlowModuleAliasesPaginator(cb.Svc,
				&connect.ListContactFlowModuleAliasesInput{InstanceId: in, ContactFlowModuleId: id}),
				func(o *connect.ListContactFlowModuleAliasesOutput) {
					list = append(list, o.ContactFlowModuleAliasSummaryList...)
				})
			return list, err
		},
		version: func(a types.ContactFlowModuleAliasSummary) *int64 { return a.Version },
		versions: func(ctx context.Context, id *string) (list []*int64, err error) {
			err = eachPage(ctx, connect.NewListContactFlowModuleVersionsPaginator(versionLister{cb.Svc},
				&connect.ListContactFlowModuleVersionsInput{InstanceId: in, ContactFlowModuleId: id}),
				func(o *connect.ListContactFlowModuleVersionsOutput) {
					for _, v := range o.ContactFlowModuleVersionSummaryList {
						list = append(list, v.Version)
					}
				})
			return list, err
		},
		describe: func(ctx context.Context, id *string) (*types.ContactFlowModule, error) {
			o, err := cb.Svc.DescribeContactFlowModule(ctx, &connect.DescribeContactFlowModuleInput{
				InstanceId: in, ContactFlowModuleId: id,
			})
			if err != nil {
				return nil, err
			}
			return o.ContactFlowModule, nil
		},
		backup: func(id, arn, name *string, a []types.ContactFlowModuleAliasSummary, v []types.ContactFlowModule) interface{} {
			return flowModuleVersionsBackup{Id: id, Arn: arn, Name: name, Aliases: a, Versions: v}
		},
	}
}

// isAccessDenied is a Connect call the caller has no permission for
func isAccessDenied(err error) bool {
	var denied *types.AccessDeniedException
	return errors.As(err, &denied)
}

// backupFlowVersions writes each flow's aliases and versions. A role without the calls' permissions fails once, not
// once per flow: the first denied call ends it.
func (cb ConnectBackup) backupFlowVersions(ctx context.Context) error {
	log.Println("Backing up Flow versions and aliases")
	calls := cb.flowVersionCalls()
	var errs []error
	denied := false
	pages := connect.NewListContactFlowsPaginator(cb.Svc, &connect.ListContactFlowsInput{InstanceId: cb.ConnectInstance.Id})
	err := eachPage(ctx, pagesUntil[*connect.ListContactFlowsOutput]{pages, &denied}, func(o *connect.ListContactFlowsOutput) {
		for _, v := range o.ContactFlowSummaryList {
			if denied {
				return
			}
			err := backupVersionsOf(ctx, cb, calls, v.Id, v.Arn, v.Name)
			if denied = isAccessDenied(err); denied {
				log.Printf("Denied %s %q's versions and aliases: no later %s's are tried", calls.label, aws.ToString(v.Name),
					calls.label)
			}
			errs = append(errs, err)
		}
	})
	if err != nil {
		errs = append(errs, cb.done(FlowVersions, wrapf(err, "list flows for their versions")))
	}
	return errors.Join(errs...)
}

// backupFlowModuleVersions is backupFlowVersions for flow modules
func (cb ConnectBackup) backupFlowModuleVersions(ctx context.Context) error {
	log.Println("Backing up Flow Module versions and aliases")
	calls := cb.flowModuleVersionCalls()
	var errs []error
	denied := false
	pages := connect.NewListContactFlowModulesPaginator(cb.Svc, &connect.ListContactFlowModulesInput{InstanceId: cb.ConnectInstance.Id})
	err := eachPage(ctx, pagesUntil[*connect.ListContactFlowModulesOutput]{pages, &denied}, func(o *connect.ListContactFlowModulesOutput) {
		for _, v := range o.ContactFlowModulesSummaryList {
			if denied {
				return
			}
			err := backupVersionsOf(ctx, cb, calls, v.Id, v.Arn, v.Name)
			if denied = isAccessDenied(err); denied {
				log.Printf("Denied %s %q's versions and aliases: no later %s's are tried", calls.label, aws.ToString(v.Name),
					calls.label)
			}
			errs = append(errs, err)
		}
	})
	if err != nil {
		errs = append(errs, cb.done(FlowModuleVersions, wrapf(err, "list flow modules for their versions")))
	}
	return errors.Join(errs...)
}

// backupVersionsOf writes one flow's or module's aliases and versions. One with neither gets no file. A failed call
// writes nothing, so the last backup's file isn't replaced by one missing a version; a version deleted since it was
// listed is left out, logged and counted as skipped.
func backupVersionsOf[A, V any](ctx context.Context, cb ConnectBackup, c versionCalls[A, V], id, arn, name *string) error {
	label := fmt.Sprintf("%s %q", c.label, aws.ToString(name))
	aliases, err := c.aliases(ctx, id)
	if err != nil {
		return cb.describeFailed(c.kind, err, "list %s's aliases", label)
	}
	var numbers []int64
	add := func(n *int64) {
		if n != nil && !slices.Contains(numbers, *n) {
			numbers = append(numbers, *n)
		}
	}
	for _, a := range aliases {
		add(c.version(a))
	}
	if cb.AllVersions {
		all, err := c.versions(ctx, id)
		if err != nil {
			return cb.describeFailed(c.kind, err, "list %s's versions", label)
		}
		for _, n := range all {
			add(n)
		}
	}
	slices.Sort(numbers)
	var versions []V
	for _, n := range numbers {
		v, err := c.describe(ctx, qualified(id, n))
		switch {
		case err != nil && expected(err):
			cb.tally.skip(c.kind)
			log.Printf("Skipped version %d of %s: %v", n, label, err)
			continue
		case err != nil:
			return cb.done(c.kind, fmt.Errorf("describe version %d of %s: %w", n, label, err))
		case v == nil:
			return cb.done(c.kind, fmt.Errorf("describe version %d of %s: Connect returned none", n, label))
		}
		versions = append(versions, *v)
	}
	if len(aliases) == 0 && len(versions) == 0 {
		return nil
	}
	return cb.done(c.kind, wrapf(cb.TheWriter.write(c.backup(id, arn, name, aliases, versions)),
		"write %s's versions and aliases", label))
}
