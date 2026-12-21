package connect_backup

import (
	"context"
	"errors"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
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
// names can't be listed, each number is still written with its flow's ID, and the failure is returned. Errors name a
// number by its ID, not the number.
func (cb ConnectBackup) backupPhoneNumbers(ctx context.Context) error {
	log.Println("Backing up Phone Numbers")
	var numbers []types.ListPhoneNumbersSummary
	err := eachPage(ctx, connect.NewListPhoneNumbersV2Paginator(cb.Svc, &connect.ListPhoneNumbersV2Input{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListPhoneNumbersV2Output) {
		numbers = append(numbers, output.ListPhoneNumbersSummaryList...)
	})
	if err != nil {
		return cb.done(PhoneNumbers, wrapf(err, "list phone numbers"))
	}
	if len(numbers) == 0 {
		return nil
	}

	var errs []error
	flows, err := cb.phoneNumberFlows(ctx)
	if flows == nil {
		return cb.done(PhoneNumbers, err)
	}
	if err != nil {
		errs = append(errs, cb.done(PhoneNumbers, err))
	}
	for _, v := range numbers {
		id := aws.ToString(v.PhoneNumberId)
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
		errs = append(errs, cb.done(PhoneNumbers,
			wrapf(withoutPath(cb.TheWriter.write(b)), "write phone number %s", id)))
	}
	return errors.Join(errs...)
}

// phoneNumberFlows lists the instance's voice phone number flow associations, keyed by the association's resource
// ID, with each flow's ARN and name from the instance's flows. The API reference doesn't say whether a resource ID is
// the number's ID or its ARN, or whether a flow ID is the flow's ID or its ARN, so the caller looks a number up by
// both and a flow is matched on either. A flow that isn't listed (deleted since) keeps its ID only.
//
// It returns a nil map, and the error, when the associations can't be listed; the map, with the flows' IDs only, and
// the error when the flows can't be listed for their names.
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
