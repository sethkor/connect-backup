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

// backupQuickConnect describes one listed quick connect and writes it.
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

// restoreQuickConnect restores a quick connect file (as DescribeQuickConnect gives it) in place, by the quick connect's
// ID (in another instance, the quick connect of its name there), or with --create as a new quick connect of that name.
// Its destination (a user or a queue) and the flow it uses are mapped to the instance restored into (remap.go), so
// they must exist there; a phone number destination is a number, restored as it is. Its tags are added (tags.go).
func (cr *ConnectRestore) restoreQuickConnect(ctx context.Context) error {
	var q types.QuickConnect
	if err := cr.readJSON(ctx, cr.Source, &q); err != nil {
		return err
	}
	if q.QuickConnectId == nil || q.Name == nil || q.QuickConnectConfig == nil {
		return fmt.Errorf("no QuickConnectId, Name and QuickConnectConfig in quick connect source %s", cr.Source)
	}
	m := cr.mapper(q.QuickConnectARN)
	config, err := cr.mapQuickConnectConfig(ctx, m, *q.QuickConnectConfig)
	if err != nil {
		return fmt.Errorf("could not map quick connect %q to instance %s: %w", aws.ToString(q.Name),
			aws.ToString(cr.ConnectInstanceId), err)
	}

	svc := cr.connectAPI()
	in := cr.ConnectInstanceId
	if cr.NewName != "" {
		out, err := svc.CreateQuickConnect(ctx, &connect.CreateQuickConnectInput{
			Description:        q.Description,
			InstanceId:         in,
			Name:               aws.String(cr.NewName),
			QuickConnectConfig: config,
			Tags:               restoredTags(q.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create quick connect: %w", err)
		}
		m.made(QuickConnects, objectRef{id: *q.QuickConnectId, name: cr.NewName, own: cr.NewName}, out.QuickConnectId)
		return nil
	}

	id, err := m.objectID(ctx, QuickConnects, q.QuickConnectId, aws.ToString(q.Name))
	if err != nil {
		return err
	}
	if _, err := svc.UpdateQuickConnectName(ctx, &connect.UpdateQuickConnectNameInput{
		InstanceId: in, QuickConnectId: id, Name: q.Name, Description: q.Description,
	}); err != nil {
		return fmt.Errorf("could not update quick connect name: %w", err)
	}
	if _, err := svc.UpdateQuickConnectConfig(ctx, &connect.UpdateQuickConnectConfigInput{
		InstanceId: in, QuickConnectId: id, QuickConnectConfig: config,
	}); err != nil {
		return fmt.Errorf("could not update quick connect config: %w", err)
	}
	return cr.restoreTags(ctx, svc, q.QuickConnectARN, id, q.Tags)
}

// mapQuickConnectConfig is a quick connect's config with its user, queue and flow mapped to the instance restored
// into, every one that can't be reported together
func (cr *ConnectRestore) mapQuickConnectConfig(ctx context.Context, m *mapper, c types.QuickConnectConfig) (*types.QuickConnectConfig, error) {
	var errs []error
	ref := func(element ConnectElement, id *string) *string {
		mapped, err := m.refID(ctx, element, id, "")
		if err != nil {
			errs = append(errs, err)
			return id
		}
		return mapped
	}
	if u := c.UserConfig; u != nil {
		c.UserConfig = &types.UserQuickConnectConfig{UserId: ref(Users, u.UserId), ContactFlowId: ref(Flows, u.ContactFlowId)}
	}
	if q := c.QueueConfig; q != nil {
		c.QueueConfig = &types.QueueQuickConnectConfig{QueueId: ref(Queues, q.QueueId), ContactFlowId: ref(Flows, q.ContactFlowId)}
	}
	if f := c.FlowConfig; f != nil {
		c.FlowConfig = &types.FlowQuickConnectConfig{ContactFlowId: ref(Flows, f.ContactFlowId)}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &c, nil
}
