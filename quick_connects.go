package connect_backup

import (
	"context"
	"log"

	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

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
