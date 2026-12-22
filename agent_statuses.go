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

// systemAgentStatus reports whether an agent status of type t is the instance's own, which restore can't make or change
func systemAgentStatus(t types.AgentStatusType) bool { return t != types.AgentStatusTypeCustom }

// restoreAgentStatus restores an agent status file: its name, description, state (enabled or disabled) and display
// order, then its tags. Only a CUSTOM status is restored: the instance's own Available (ROUTABLE) and Offline
// (OFFLINE) can't be made or changed this way, so their files are left alone. With --create, a new status is made under
// the new name. In another instance the status restored over is the one of its name there (remap.go). Connect can't
// delete an agent status, so one made by mistake can only be disabled.
func (cr *ConnectRestore) restoreAgentStatus(ctx context.Context) error {
	var s types.AgentStatus
	if err := cr.readJSON(ctx, cr.Source, &s); err != nil {
		return err
	}
	if s.AgentStatusId == nil || s.Name == nil {
		return errors.New("no AgentStatusId and Name in agent status source " + cr.Source)
	}
	name := aws.ToString(s.Name)
	m := cr.mapper(s.AgentStatusARN)
	if systemAgentStatus(s.Type) {
		m.say("agent status %q is of type %q, not CUSTOM: restore can't make or change it, so it's left as it is",
			name, s.Type)
		return nil
	}
	svc := cr.connectAPI()

	if cr.NewName != "" {
		created, err := svc.CreateAgentStatus(ctx, &connect.CreateAgentStatusInput{
			InstanceId: cr.ConnectInstanceId, Name: aws.String(cr.NewName), Description: s.Description,
			DisplayOrder: s.DisplayOrder, State: s.State, Tags: restoredTags(s.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create agent status: %w", err)
		}
		m.made(AgentStatuses, objectRef{id: *s.AgentStatusId, name: cr.NewName, own: cr.NewName}, created.AgentStatusId)
		return nil
	}

	id, err := m.objectID(ctx, AgentStatuses, s.AgentStatusId, name)
	if err != nil {
		return err
	}
	if _, err := svc.UpdateAgentStatus(ctx, &connect.UpdateAgentStatusInput{
		AgentStatusId: id, InstanceId: cr.ConnectInstanceId, Name: s.Name, Description: s.Description,
		DisplayOrder: s.DisplayOrder, State: s.State,
	}); err != nil {
		return fmt.Errorf("could not update agent status: %w", err)
	}
	return cr.restoreTags(ctx, svc, s.AgentStatusARN, id, s.Tags)
}
