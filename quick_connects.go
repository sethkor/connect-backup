package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// backupQuickConnects describes every quick connect and writes each to its own file, named for the quick connect:
// its destination (a user, a queue, a phone number or a flow) and the flow it uses are only in the describe's
// answer, not the list's
func (cb ConnectBackup) backupQuickConnects(ctx context.Context) error {
	log.Println("Backing up QuickConnects")
	var errs []error
	err := eachPage(ctx, connect.NewListQuickConnectsPaginator(cb.Svc, &connect.ListQuickConnectsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListQuickConnectsOutput) {
		for _, v := range output.QuickConnectSummaryList {
			errs = append(errs, cb.backupQuickConnect(ctx, v))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(QuickConnects, wrapf(err, "list quick connects")))
	}
	return errors.Join(errs...)
}

// backupQuickConnect describes one listed quick connect and writes it
func (cb ConnectBackup) backupQuickConnect(ctx context.Context, v types.QuickConnectSummary) error {
	name := aws.ToString(v.Name)
	result, err := cb.Svc.DescribeQuickConnect(ctx, &connect.DescribeQuickConnectInput{
		InstanceId:     cb.ConnectInstance.Id,
		QuickConnectId: v.Id,
	})
	if err != nil {
		return cb.describeFailed(QuickConnects, err, "describe quick connect %q", name)
	}
	if result.QuickConnect == nil || result.QuickConnect.Name == nil {
		return cb.done(QuickConnects, fmt.Errorf("describe quick connect %q: Connect returned no quick connect", name))
	}
	return cb.done(QuickConnects, wrapf(cb.TheWriter.write(*result.QuickConnect), "write quick connect %q", name))
}
