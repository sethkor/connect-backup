package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// hoursBackup is one hours of operation's backup file: the hours as DescribeHoursOfOperation returns them (the hours
// they inherit from, if any, are in HoursOfOperation.ParentHoursOfOperations), their overrides (holidays and other
// one-off or recurring changes), every page of ListHoursOfOperationOverrides, and the hours that inherit from them,
// every page of ListChildHoursOfOperations. Overrides and ChildHours are always written, "[]" when there are none, so
// a restore can tell hours with none from a file that left them out. Each child is named by ID and name, so a restore
// into another instance can match it by name.
type hoursBackup struct {
	HoursOfOperation *types.HoursOfOperation
	Overrides        []types.HoursOfOperationOverride
	ChildHours       []types.HoursOfOperationsIdentifier
}

// backupHours writes each hours of operation, with its overrides and child hours, to one file named for the hours.
// Hours whose describe or either list fails aren't written: without their overrides they would restore as hours with
// none.
func (cb ConnectBackup) backupHours(ctx context.Context) error {
	cb.start(HoursOfOperation, "Hours")
	var errs []error

	err := eachPage(ctx, connect.NewListHoursOfOperationsPaginator(cb.Svc, &connect.ListHoursOfOperationsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListHoursOfOperationsOutput) {

		for _, v := range output.HoursOfOperationSummaryList {
			name := aws.ToString(v.Name)
			hours, err := cb.hours(ctx, v.Id)
			if err != nil {
				errs = append(errs, cb.describeFailed(HoursOfOperation, err, "hours of operation %q", name))
				continue
			}

			errs = append(errs, cb.wrote(HoursOfOperation,
				cb.TheWriter.write(*hours), "hours of operation %q", name))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(HoursOfOperation, wrapf(err, "list hours of operation")))
	}
	return errors.Join(errs...)
}

// hours describes the hours of operation id and lists their overrides and child hours
func (cb ConnectBackup) hours(ctx context.Context, id *string) (*hoursBackup, error) {
	in := cb.ConnectInstance.Id
	described, err := cb.Svc.DescribeHoursOfOperation(ctx, &connect.DescribeHoursOfOperationInput{
		InstanceId: in, HoursOfOperationId: id,
	})
	if err != nil {
		return nil, wrapf(err, "describe")
	}
	if described.HoursOfOperation == nil || described.HoursOfOperation.Name == nil {
		return nil, errors.New("describe: no hours of operation name in the answer")
	}
	b := &hoursBackup{
		HoursOfOperation: described.HoursOfOperation,
		Overrides:        []types.HoursOfOperationOverride{},
		ChildHours:       []types.HoursOfOperationsIdentifier{},
	}
	err = eachPage(ctx, connect.NewListHoursOfOperationOverridesPaginator(cb.Svc,
		&connect.ListHoursOfOperationOverridesInput{InstanceId: in, HoursOfOperationId: id},
	), func(o *connect.ListHoursOfOperationOverridesOutput) {
		b.Overrides = append(b.Overrides, o.HoursOfOperationOverrideList...)
	})
	if err != nil {
		return nil, wrapf(err, "list overrides")
	}
	err = eachPage(ctx, connect.NewListChildHoursOfOperationsPaginator(cb.Svc,
		&connect.ListChildHoursOfOperationsInput{InstanceId: in, HoursOfOperationId: id},
	), func(o *connect.ListChildHoursOfOperationsOutput) {
		b.ChildHours = append(b.ChildHours, o.ChildHoursOfOperationsSummaryList...)
	})
	if err != nil {
		return nil, wrapf(err, "list child hours")
	}
	return b, nil
}

// restoreHours restores an hours of operation file: the hours themselves, their overrides, the hours they inherit from
// and, in place, the hours that inherit from them. In place, overrides the backup doesn't hold are deleted, ones it
// holds (by ID, else by name) are updated when they differ and made again when they're gone (with a new ID), so the hours end with the
// backup's overrides, but for one already over that Connect refuses (overRefused). With --create, new hours are made under the new name, inheriting from the backup's parents, with
// the backup's overrides; the backup's child hours stay with the hours they were backed up from. In another instance
// the hours restored over are the hours of their name there, and the parent and child hours are matched by name
// (remap.go).
func (cr *ConnectRestore) restoreHours(ctx context.Context) error {
	var b hoursBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	// v0.6.0 and later write the hours under HoursOfOperation and both lists, "[]" when empty; an older file has the
	// hours at the top and decodes with none of them
	if b.HoursOfOperation == nil || b.Overrides == nil || b.ChildHours == nil {
		return fmt.Errorf("hours of operation source %s isn't a v0.6.0 or later backup ({HoursOfOperation, Overrides, "+
			"ChildHours}): back the instance up again", cr.Source)
	}
	h := b.HoursOfOperation
	if h.HoursOfOperationId == nil {
		return errors.New("no HoursOfOperationId in hours of operation source " + cr.Source)
	}
	// Every parent and child is mapped before anything changes, and every one that can't be is reported
	m := cr.mapper(h.HoursOfOperationArn)
	var errs []error
	var parents []types.ParentHoursOfOperationConfig
	for _, p := range h.ParentHoursOfOperations {
		id, err := m.refID(ctx, HoursOfOperation, p.Id, aws.ToString(p.Name))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		parents = append(parents, types.ParentHoursOfOperationConfig{HoursOfOperationId: id})
	}
	if cr.NewName != "" {
		b.ChildHours = nil // new hours have none: they stay with the hours they were backed up from
	}
	children := make([]types.HoursOfOperationsIdentifier, 0, len(b.ChildHours))
	for _, c := range b.ChildHours {
		id, err := m.refID(ctx, HoursOfOperation, c.Id, aws.ToString(c.Name))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		children = append(children, types.HoursOfOperationsIdentifier{Id: id, Name: c.Name})
	}
	// A stub (RestoreBackup's first pass) is made without its parents, children and overrides, which its restore in
	// place adds once every hours exists
	if cr.stub {
		parents, errs = nil, nil
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("could not map hours of operation %q to instance %s: %w", aws.ToString(h.Name),
			aws.ToString(cr.ConnectInstanceId), err)
	}
	svc := cr.connectAPI()

	if cr.NewName != "" {
		created, err := svc.CreateHoursOfOperation(ctx, &connect.CreateHoursOfOperationInput{
			Config: h.Config, Description: h.Description, InstanceId: cr.ConnectInstanceId,
			Name: aws.String(cr.NewName), TimeZone: h.TimeZone, ParentHoursOfOperationConfigs: parents,
			Tags: restoredTags(h.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create hours of operation: %w", err)
		}
		m.made(HoursOfOperation, objectRef{id: *h.HoursOfOperationId, name: cr.NewName, own: cr.NewName},
			created.HoursOfOperationId)
		if cr.stub {
			return nil
		}
		for _, o := range b.Overrides {
			if err := cr.createOverride(ctx, svc, created.HoursOfOperationId, o); err != nil {
				return err
			}
		}
		return nil
	}

	id, err := m.objectID(ctx, HoursOfOperation, h.HoursOfOperationId, aws.ToString(h.Name))
	if err != nil {
		return err
	}
	if _, err := svc.UpdateHoursOfOperation(ctx, &connect.UpdateHoursOfOperationInput{
		HoursOfOperationId: id, InstanceId: cr.ConnectInstanceId,
		Config: h.Config, Description: h.Description, Name: h.Name, TimeZone: h.TimeZone,
	}); err != nil {
		return fmt.Errorf("could not update hours of operation: %w", err)
	}
	if err := cr.restoreOverrides(ctx, svc, id, b.Overrides); err != nil {
		return err
	}
	if err := cr.restoreParentHours(ctx, svc, id, parents); err != nil {
		return err
	}
	if err := cr.restoreChildHours(ctx, svc, id, children); err != nil {
		return err
	}
	return wrapf(cr.restoreTags(ctx, svc, h.HoursOfOperationArn, id, h.Tags), "hours of operation %q",
		aws.ToString(h.Name))
}

// createOverride makes the backed-up override o on the hours id. One whose dates are past changes nothing any more, so
// when Connect refuses it as invalid it's left out with a warning, and the restore goes on.
func (cr *ConnectRestore) createOverride(ctx context.Context, svc ConnectAPI, id *string, o types.HoursOfOperationOverride) error {
	_, err := svc.CreateHoursOfOperationOverride(ctx, &connect.CreateHoursOfOperationOverrideInput{
		Config: o.Config, Description: o.Description, EffectiveFrom: o.EffectiveFrom, EffectiveTill: o.EffectiveTill,
		HoursOfOperationId: id, InstanceId: cr.ConnectInstanceId, Name: o.Name, OverrideType: o.OverrideType,
		RecurrenceConfig: recurrence(o),
	})
	if overRefused(err, o) {
		log.Printf("Warning: hours of operation override %q ended on %s and Connect won't make it again, so it's left out: %s",
			aws.ToString(o.Name), aws.ToString(o.EffectiveTill), err)
		return nil
	}
	return wrapf(err, "could not create hours of operation override %q", aws.ToString(o.Name))
}

// overRefused reports whether err is Connect refusing, as invalid, a change to an override that's over in every one of
// its versions given
func overRefused(err error, versions ...types.HoursOfOperationOverride) bool {
	var parameter *types.InvalidParameterException
	var request *types.InvalidRequestException
	return (errors.As(err, &parameter) || errors.As(err, &request)) &&
		!slices.ContainsFunc(versions, func(o types.HoursOfOperationOverride) bool { return !overridePast(o, time.Now()) })
}

// overridePast reports whether o's last day is over at now in every time zone. One with no last day, or one that can't
// be read, isn't past, nor is one that recurs: it may still apply every year, its dates being the first time's.
func overridePast(o types.HoursOfOperationOverride, now time.Time) bool {
	till, err := time.Parse(time.DateOnly, aws.ToString(o.EffectiveTill))
	return err == nil && recurrence(o) == nil && now.UTC().After(till.Add(36*time.Hour))
}

// overrideUpdate is the update that gives the hours id's override o's settings, the override named by its own ID
func (cr *ConnectRestore) overrideUpdate(id *string, o types.HoursOfOperationOverride) *connect.UpdateHoursOfOperationOverrideInput {
	return &connect.UpdateHoursOfOperationOverrideInput{
		HoursOfOperationId: id, HoursOfOperationOverrideId: o.HoursOfOperationOverrideId,
		InstanceId: cr.ConnectInstanceId, Config: o.Config, Description: o.Description,
		EffectiveFrom: o.EffectiveFrom, EffectiveTill: o.EffectiveTill, Name: o.Name, OverrideType: o.OverrideType,
		RecurrenceConfig: recurrence(o),
	}
}

// recurrence is o's recurrence to send back to Connect: Connect lists an override that doesn't recur with an empty
// RecurrenceConfig, which it then refuses in a create or update (RecurrencePattern is required), so that's left out
func recurrence(o types.HoursOfOperationOverride) *types.RecurrenceConfig {
	if o.RecurrenceConfig == nil || o.RecurrenceConfig.RecurrencePattern == nil {
		return nil
	}
	return o.RecurrenceConfig
}

// restoreOverrides gives the hours id the backed-up overrides: it deletes the ones the backup doesn't hold first (so a
// name or dates they hold are free; an override is matched by ID, else by name), then updates each backed-up override
// that's there but differs, leaving one that matches alone (an override already past can't always be written again),
// and makes again each one that's gone. One Connect refuses to update is left as it is, with a warning, when it's over
// both in the backup and in the instance: one moved to a later date since the backup is still in force, so that stops
// the restore
func (cr *ConnectRestore) restoreOverrides(ctx context.Context, svc ConnectAPI, id *string, backedUp []types.HoursOfOperationOverride) error {
	var listed []types.HoursOfOperationOverride
	current := map[string]types.HoursOfOperationOverride{}
	err := eachPage(ctx, connect.NewListHoursOfOperationOverridesPaginator(svc,
		&connect.ListHoursOfOperationOverridesInput{InstanceId: cr.ConnectInstanceId, HoursOfOperationId: id},
	), func(o *connect.ListHoursOfOperationOverridesOutput) {
		for _, v := range o.HoursOfOperationOverrideList {
			listed = append(listed, v)
			current[aws.ToString(v.HoursOfOperationOverrideId)] = v
		}
	})
	if err != nil {
		return fmt.Errorf("could not list hours of operation overrides: %w", err)
	}

	// Each backed-up override is matched by ID, or else by name to a listed one no backed-up ID matches: one a restore
	// made again has a new ID, and is matched by name from then on rather than deleted and made again each time
	wanted := make([]types.HoursOfOperationOverride, len(backedUp))
	ids := map[string]bool{}
	for i, o := range backedUp {
		wanted[i] = o
		ids[aws.ToString(o.HoursOfOperationOverrideId)] = true
	}
	claimed := map[string]bool{}
	for i, o := range wanted {
		if _, ok := current[aws.ToString(o.HoursOfOperationOverrideId)]; ok {
			continue
		}
		for _, l := range listed {
			lid := aws.ToString(l.HoursOfOperationOverrideId)
			if !ids[lid] && !claimed[lid] && aws.ToString(l.Name) == aws.ToString(o.Name) {
				claimed[lid] = true
				wanted[i].HoursOfOperationOverrideId = l.HoursOfOperationOverrideId
				break
			}
		}
	}
	for _, o := range listed {
		if lid := aws.ToString(o.HoursOfOperationOverrideId); ids[lid] || claimed[lid] {
			continue
		}
		if _, err := svc.DeleteHoursOfOperationOverride(ctx, &connect.DeleteHoursOfOperationOverrideInput{
			HoursOfOperationId: id, HoursOfOperationOverrideId: o.HoursOfOperationOverrideId,
			InstanceId: cr.ConnectInstanceId,
		}); err != nil {
			return fmt.Errorf("could not delete hours of operation override %q: %w", aws.ToString(o.Name), err)
		}
	}
	for _, o := range wanted {
		now, ok := current[aws.ToString(o.HoursOfOperationOverrideId)]
		if !ok {
			if err := cr.createOverride(ctx, svc, id, o); err != nil {
				return err
			}
			continue
		}
		update := cr.overrideUpdate(id, o)
		if reflect.DeepEqual(update, cr.overrideUpdate(id, now)) {
			continue
		}
		_, err := svc.UpdateHoursOfOperationOverride(ctx, update)
		if overRefused(err, o, now) {
			log.Printf("Warning: hours of operation override %q is over and Connect won't change it, so it's left as it is: %s",
				aws.ToString(o.Name), err)
			continue
		}
		if err != nil {
			return fmt.Errorf("could not update hours of operation override %q: %w", aws.ToString(o.Name), err)
		}
	}
	return nil
}

// restoreParentHours makes the hours id inherit from exactly the backed-up parents
func (cr *ConnectRestore) restoreParentHours(ctx context.Context, svc ConnectAPI, id *string, parents []types.ParentHoursOfOperationConfig) error {
	described, err := svc.DescribeHoursOfOperation(ctx, &connect.DescribeHoursOfOperationInput{
		InstanceId: cr.ConnectInstanceId, HoursOfOperationId: id,
	})
	if err != nil {
		return fmt.Errorf("could not describe hours of operation: %w", err)
	}
	if described.HoursOfOperation == nil {
		return errors.New("could not describe hours of operation: no hours of operation in the answer")
	}
	var current []string
	for _, p := range described.HoursOfOperation.ParentHoursOfOperations {
		current = append(current, aws.ToString(p.Id))
	}
	var want []string
	for _, p := range parents {
		want = append(want, aws.ToString(p.HoursOfOperationId))
	}

	var gone []string
	for _, p := range current {
		if !slices.Contains(want, p) {
			gone = append(gone, p)
		}
	}
	if len(gone) > 0 {
		if _, err := svc.DisassociateHoursOfOperations(ctx, &connect.DisassociateHoursOfOperationsInput{
			HoursOfOperationId: id, InstanceId: cr.ConnectInstanceId, ParentHoursOfOperationIds: gone,
		}); err != nil {
			return fmt.Errorf("could not remove parent hours of operation: %w", err)
		}
	}
	var missing []types.ParentHoursOfOperationConfig
	for _, p := range parents {
		if !slices.Contains(current, aws.ToString(p.HoursOfOperationId)) {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		if _, err := svc.AssociateHoursOfOperations(ctx, &connect.AssociateHoursOfOperationsInput{
			HoursOfOperationId: id, InstanceId: cr.ConnectInstanceId, ParentHoursOfOperationConfigs: missing,
		}); err != nil {
			return fmt.Errorf("could not add parent hours of operation: %w", err)
		}
	}
	return nil
}

// restoreChildHours makes exactly the child hours (already mapped to the instance) inherit from the hours id. A child is linked from its own
// side (it names its parents), so each one that's gone or extra is associated or disassociated there.
func (cr *ConnectRestore) restoreChildHours(ctx context.Context, svc ConnectAPI, id *string, children []types.HoursOfOperationsIdentifier) error {
	var current []string
	err := eachPage(ctx, connect.NewListChildHoursOfOperationsPaginator(svc,
		&connect.ListChildHoursOfOperationsInput{InstanceId: cr.ConnectInstanceId, HoursOfOperationId: id},
	), func(o *connect.ListChildHoursOfOperationsOutput) {
		for _, c := range o.ChildHoursOfOperationsSummaryList {
			current = append(current, aws.ToString(c.Id))
		}
	})
	if err != nil {
		return fmt.Errorf("could not list child hours of operation: %w", err)
	}
	var want []string
	for _, c := range children {
		want = append(want, aws.ToString(c.Id))
	}

	for _, c := range current {
		if slices.Contains(want, c) {
			continue
		}
		if _, err := svc.DisassociateHoursOfOperations(ctx, &connect.DisassociateHoursOfOperationsInput{
			HoursOfOperationId: aws.String(c), InstanceId: cr.ConnectInstanceId,
			ParentHoursOfOperationIds: []string{aws.ToString(id)},
		}); err != nil {
			return fmt.Errorf("could not remove child hours of operation %s: %w", c, err)
		}
	}
	for i, c := range want {
		if slices.Contains(current, c) {
			continue
		}
		if _, err := svc.AssociateHoursOfOperations(ctx, &connect.AssociateHoursOfOperationsInput{
			HoursOfOperationId: aws.String(c), InstanceId: cr.ConnectInstanceId,
			ParentHoursOfOperationConfigs: []types.ParentHoursOfOperationConfig{{HoursOfOperationId: id}},
		}); err != nil {
			return fmt.Errorf("could not add child hours of operation %q: %w", aws.ToString(children[i].Name), err)
		}
	}
	return nil
}
