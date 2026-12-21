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

// backupAgentStatuses describes every agent status and writes each to its own file, named for the status. The
// instance's own statuses (Available, of type ROUTABLE, and Offline, of type OFFLINE) are backed up too: their Type
// lets a restore tell them from the CUSTOM ones it can create
func (cb ConnectBackup) backupAgentStatuses(ctx context.Context) error {
	log.Println("Backing up Agent Statuses")
	var errs []error
	err := eachPage(ctx, connect.NewListAgentStatusesPaginator(cb.Svc, &connect.ListAgentStatusesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListAgentStatusesOutput) {
		for _, v := range output.AgentStatusSummaryList {
			errs = append(errs, cb.backupAgentStatus(ctx, v))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(AgentStatuses, wrapf(err, "list agent statuses")))
	}
	return errors.Join(errs...)
}

// backupAgentStatus describes one listed agent status and writes it
func (cb ConnectBackup) backupAgentStatus(ctx context.Context, v types.AgentStatusSummary) error {
	name := aws.ToString(v.Name)
	result, err := cb.Svc.DescribeAgentStatus(ctx, &connect.DescribeAgentStatusInput{
		InstanceId:    cb.ConnectInstance.Id,
		AgentStatusId: v.Id,
	})
	if err != nil {
		return cb.describeFailed(AgentStatuses, err, "describe agent status %q", name)
	}
	if result.AgentStatus == nil || result.AgentStatus.Name == nil {
		return cb.done(AgentStatuses, fmt.Errorf("describe agent status %q: Connect returned no agent status", name))
	}
	return cb.done(AgentStatuses, wrapf(cb.TheWriter.write(*result.AgentStatus), "write agent status %q", name))
}
