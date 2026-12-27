package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// phoneNumberBackup is one claimed phone number's backup file: the number as DescribePhoneNumber returns it, and the
// inbound flow it's routed to (https://github.com/sethkor/connect-backup/issues/116)
type phoneNumberBackup struct {
	PhoneNumber *types.ClaimedPhoneNumberSummary
	// FlowAssociation is unset when the number isn't routed to a flow
	FlowAssociation *phoneNumberFlow
}

// phoneNumberFlow is the flow a phone number is routed to: its ID as ListFlowAssociations gives it, and the flow's
// ARN and name when the instance lists it, so a restore into another instance can find the flow by name
type phoneNumberFlow struct {
	FlowId   *string
	FlowArn  *string
	FlowName *string
}

// backupPhoneNumbers writes each phone number claimed to the instance, with the flow it's routed to, to one file named
// for the number. The flow associations are listed once for the instance and joined to the numbers. If they can't be
// listed, no number is written: a number without its flow would restore as one routed nowhere. If only the flows'
// names can't be listed, that failure is returned, counted against no number, and a number whose flow has no name for it
// is written with the flow's ID alone where it has no file yet (writeItem); one that has a file keeps it and is counted
// as failed. Errors name a number by its ID, not the number.
func (cb ConnectBackup) backupPhoneNumbers(ctx context.Context) error {
	cb.start(PhoneNumbers, "Phone Numbers")
	var numbers []types.ListPhoneNumbersSummary
	err := eachPage(ctx, connect.NewListPhoneNumbersV2Paginator(cb.Svc, &connect.ListPhoneNumbersV2Input{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListPhoneNumbersV2Output) {
		numbers = append(numbers, output.ListPhoneNumbersSummaryList...)
	})
	if err != nil {
		return cb.done(PhoneNumbers, wrapf(err, "list phone numbers"))
	}
	cb.seen.listed(PhoneNumbers)
	for _, v := range numbers {
		cb.saw(PhoneNumbers, v.PhoneNumberId)
	}
	if len(numbers) == 0 {
		return nil
	}

	var errs []error
	flows, namesErr := cb.phoneNumberFlows(ctx)
	if flows == nil {
		return cb.done(PhoneNumbers, namesErr)
	}
	if namesErr != nil {
		errs = append(errs, namesErr)
	}
	for _, v := range numbers {
		id := aws.ToString(v.PhoneNumberId)
		cb.saw(PhoneNumbers, v.PhoneNumberId)
		described, err := cb.Svc.DescribePhoneNumber(ctx, &connect.DescribePhoneNumberInput{PhoneNumberId: v.PhoneNumberId})
		if err == nil && (described.ClaimedPhoneNumberSummary == nil || described.ClaimedPhoneNumberSummary.PhoneNumber == nil) {
			err = errors.New("no phone number in the answer")
		}
		if err != nil {
			errs = append(errs, cb.describeFailed(PhoneNumbers, err, "phone number %s", id))
			continue
		}
		number := described.ClaimedPhoneNumberSummary
		b := phoneNumberBackup{PhoneNumber: number, FlowAssociation: flows[aws.ToString(number.PhoneNumberId)]}
		if b.FlowAssociation == nil {
			b.FlowAssociation = flows[aws.ToString(number.PhoneNumberArn)]
		}
		complete := namesErr == nil || b.FlowAssociation == nil || b.FlowAssociation.FlowName != nil
		errs = append(errs, cb.wrote(PhoneNumbers,
			withoutPath(cb.writeItem(b, complete)), "phone number %s", id))
	}
	return errors.Join(errs...)
}

// phoneNumberFlows lists the instance's voice phone number flow associations, keyed by the association's resource
// ID, with each flow's ARN and name from the instance's flows. The API reference doesn't say whether a resource ID is
// the number's ID or its ARN, or whether a flow ID is the flow's ID or its ARN, so the caller looks a number up by
// both and a flow is matched on either. A flow that isn't listed (deleted since) keeps its ID only.
//
// It returns a nil map, and the error, when the associations can't be listed. When the flows can't be listed for their
// names, it returns the error and the map, with the names of the flows listed before the failure and the others' IDs
// only.
func (cb ConnectBackup) phoneNumberFlows(ctx context.Context) (map[string]*phoneNumberFlow, error) {
	in := cb.ConnectInstance.Id
	byNumber := map[string]*phoneNumberFlow{}
	err := eachPage(ctx, connect.NewListFlowAssociationsPaginator(cb.Svc, &connect.ListFlowAssociationsInput{
		InstanceId: in, ResourceType: types.ListFlowAssociationResourceTypeVoicePhoneNumber,
	}), func(o *connect.ListFlowAssociationsOutput) {
		for _, a := range o.FlowAssociationSummaryList {
			if a.ResourceId != nil && a.FlowId != nil {
				byNumber[*a.ResourceId] = &phoneNumberFlow{FlowId: a.FlowId}
			}
		}
	})
	if err != nil {
		return nil, wrapf(err, "list phone number flow associations")
	}
	if len(byNumber) == 0 {
		return byNumber, nil
	}

	byFlow := map[string]types.ContactFlowSummary{}
	err = eachPage(ctx, connect.NewListContactFlowsPaginator(cb.Svc, &connect.ListContactFlowsInput{InstanceId: in}),
		func(o *connect.ListContactFlowsOutput) {
			for _, f := range o.ContactFlowSummaryList {
				for _, k := range []*string{f.Id, f.Arn} {
					if k != nil {
						byFlow[*k] = f
					}
				}
			}
		})
	for _, a := range byNumber {
		if f, ok := byFlow[*a.FlowId]; ok {
			a.FlowArn, a.FlowName = f.Arn, f.Name
		}
	}
	return byNumber, wrapf(err, "list flows for the phone numbers' flow names")
}

// errPhoneNumberCreate is returned, wrapped, for restore --create of a phone number: a number is claimed, not made
var errPhoneNumberCreate = errors.New("a phone number can't be created: claim it to the instance in Connect, then restore it in place")

// restorePhoneNumber restores a phone number file ({PhoneNumber, FlowAssociation}) in place, to the number claimed to
// the instance: in the instance the backup came from the one with its ID, or else (released and claimed again since)
// the same number, in another the same number. It puts back
// the number's description (UpdatePhoneNumberMetadata) and the flow it's routed to (AssociatePhoneNumberContactFlow),
// the flow mapped by name into another instance (remap.go), and adds its tags (tags.go). It never claims or releases
// a number, so a number the instance doesn't hold is refused, and --create too. A backup routed to no flow, or with no
// description, leaves the number's flow, or description, as it is.
func (cr *ConnectRestore) restorePhoneNumber(ctx context.Context) error {
	if cr.NewName != "" {
		return fmt.Errorf("%w (https://github.com/sethkor/connect-backup/issues/116)", errPhoneNumberCreate)
	}
	var b phoneNumberBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	n := b.PhoneNumber
	if n == nil || n.PhoneNumberId == nil || n.PhoneNumber == nil {
		return fmt.Errorf("no PhoneNumber with a PhoneNumberId and PhoneNumber in the phone number file")
	}
	// A number's ARN isn't under its instance: TargetArn, the instance it's claimed to, names the backup's instance
	m := cr.mapper(n.TargetArn)
	// Every reference is mapped before anything changes, and every one that can't be is reported
	var errs []error
	var id *string
	// In the same instance too: a number released, or moved to another instance, since the backup is refused before
	// UpdatePhoneNumberMetadata, which names no instance, could change it there
	found, err := m.find(ctx, PhoneNumbers, objectRef{id: *n.PhoneNumberId, name: *n.PhoneNumber})
	if err == nil && !found {
		err = fmt.Errorf("%w: instance %s hasn't claimed phone number %s", ErrUnmapped,
			aws.ToString(cr.ConnectInstanceId), *n.PhoneNumberId)
	}
	if err == nil {
		id, err = m.refID(ctx, PhoneNumbers, n.PhoneNumberId, *n.PhoneNumber)
	}
	if errors.Is(err, ErrUnmapped) {
		err = fmt.Errorf("%w: restore doesn't claim numbers: claim it to the instance in Connect first", err)
	}
	if err != nil {
		errs = append(errs, err)
	}
	var flow *string
	if f := b.FlowAssociation; f != nil && f.FlowId != nil {
		if flow, err = m.refID(ctx, Flows, flowID(f.FlowId), aws.ToString(f.FlowName)); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		// A number's ID, not the number, names it in errors, as in the backup's (refName)
		return fmt.Errorf("could not map phone number %s to instance %s: %w", aws.ToString(n.PhoneNumberId),
			aws.ToString(cr.ConnectInstanceId), err)
	}

	svc := cr.connectAPI()
	if n.PhoneNumberDescription != nil {
		if _, err := svc.UpdatePhoneNumberMetadata(ctx, &connect.UpdatePhoneNumberMetadataInput{
			PhoneNumberId: id, PhoneNumberDescription: n.PhoneNumberDescription,
		}); err != nil {
			return fmt.Errorf("could not update phone number description: %w", err)
		}
	}
	if flow != nil {
		if _, err := svc.AssociatePhoneNumberContactFlow(ctx, &connect.AssociatePhoneNumberContactFlowInput{
			InstanceId: cr.ConnectInstanceId, PhoneNumberId: id, ContactFlowId: flow,
		}); err != nil {
			return fmt.Errorf("could not route phone number to its flow: %w", err)
		}
	}
	return cr.restorePhoneNumberTags(ctx, svc, m, n, id)
}

// flowID is a flow association's flow as a flow ID: ListFlowAssociations may give the flow's ARN
// (phoneNumberFlows), whose last part is the ID
func flowID(id *string) *string {
	if s := aws.ToString(id); arn.IsARN(s) {
		return aws.String(s[strings.LastIndex(s, "/")+1:])
	}
	return id
}

// restorePhoneNumberTags puts the backup's tags on the number id, as the restore's last step. A number's ARN is
// phone-number/<id> in its account and Region, not under its instance, so tagTarget doesn't apply: in the instance the
// backup came from it's the backed-up ARN, in another the target's ARN for the number, as the target lists it.
func (cr *ConnectRestore) restorePhoneNumberTags(ctx context.Context, svc ConnectAPI, m *mapper, n *types.ClaimedPhoneNumberSummary, id *string) error {
	want := restoredTags(n.Tags)
	if len(want) == 0 {
		return nil
	}
	// The ARN the instance lists for the number restored: in the same instance too, a number released and claimed
	// again since the backup has a new ID and ARN
	x, err := m.targetIndex(ctx, PhoneNumbers)
	if err != nil {
		return fmt.Errorf("%s: %w", errTagsNotRestored, err)
	}
	target := x.byID[aws.ToString(id)].arn
	if target == "" {
		return fmt.Errorf("%s: no ARN for phone number %s", errTagsNotRestored, aws.ToString(id))
	}
	if _, err := svc.TagResource(ctx, &connect.TagResourceInput{ResourceArn: aws.String(target), Tags: want}); err != nil {
		return fmt.Errorf("%s: %w", errTagsNotRestored, err)
	}
	return nil
}
