package connect_backup

// The email channel (https://github.com/sethkor/connect-backup/issues/122): the instance's email addresses, each with
// its alias, and the addresses each queue's agents can send from. An address can name a person, so messages name one by
// its ID, never the address, as they do phone numbers.

import (
	"context"
	"errors"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// emailAddressBackup is one email address's backup file: the address as DescribeEmailAddress gives it, whose answer has
// no struct of its own for the address. AliasConfigurations names, by ID, the address that forwards to this one (Connect
// allows one at most).
type emailAddressBackup struct {
	AliasConfigurations []types.AliasConfiguration
	CreateTimestamp     *string
	Description         *string
	DisplayName         *string
	EmailAddress        *string
	EmailAddressArn     *string
	EmailAddressId      *string
	ModifiedTimestamp   *string
	Tags                map[string]string
}

// queueEmailAddress is one address in a queue's file: as ListQueueEmailAddresses gives it, by ID and ARN, with the
// address itself added, so a restore into another instance can find it there. EmailAddress is unset for one the
// instance's search didn't list (made since).
type queueEmailAddress struct {
	types.EmailAddressSummary
	EmailAddress *string
}

// The SDK has no paginators for the two email address lists, so these follow NextToken themselves

// The page sizes the two lists ask for, the most Connect allows each. The API reference has them optional, but Connect
// takes a SearchEmailAddresses without one as asking for 0 and refuses it. It refuses a ListQueueEmailAddresses asking
// for over 50, which the reference doesn't say.
const (
	emailAddressPage      = 100
	queueEmailAddressPage = 50
)

// searchEmailAddresses is every email address of instance in
func searchEmailAddresses(ctx context.Context, svc ConnectAPI, in *string) ([]types.EmailAddressMetadata, error) {
	var all []types.EmailAddressMetadata
	var next *string
	for {
		o, err := svc.SearchEmailAddresses(ctx, &connect.SearchEmailAddressesInput{InstanceId: in, NextToken: next,
			MaxResults: aws.Int32(emailAddressPage)})
		if err != nil {
			return nil, wrapf(err, "search email addresses")
		}
		all = append(all, o.EmailAddresses...)
		if next = o.NextToken; aws.ToString(next) == "" {
			return all, nil
		}
	}
}

// listQueueEmailAddresses is every email address associated with queue id, its default outbound one included
func listQueueEmailAddresses(ctx context.Context, svc ConnectAPI, in, id *string) ([]types.EmailAddressSummary, error) {
	var all []types.EmailAddressSummary
	var next *string
	for {
		o, err := svc.ListQueueEmailAddresses(ctx, &connect.ListQueueEmailAddressesInput{InstanceId: in, QueueId: id,
			NextToken: next, MaxResults: aws.Int32(queueEmailAddressPage)})
		if err != nil {
			return nil, wrapf(err, "list email addresses")
		}
		all = append(all, o.EmailAddressMetadataList...)
		if next = o.NextToken; aws.ToString(next) == "" {
			return all, nil
		}
	}
}

// emailAddressIndex is each email address of the instance, by ID
func (cb ConnectBackup) emailAddressIndex(ctx context.Context) (map[string]*string, error) {
	all, err := searchEmailAddresses(ctx, cb.Svc, cb.ConnectInstance.Id)
	if err != nil {
		return nil, err
	}
	byID := map[string]*string{}
	for _, v := range all {
		byID[aws.ToString(v.EmailAddressId)] = v.EmailAddress
	}
	return byID, nil
}

// backupEmailAddresses writes each email address, with its tags and alias, to one file named for the address
func (cb ConnectBackup) backupEmailAddresses(ctx context.Context) error {
	log.Println("Backing up Email Addresses")
	listed, err := searchEmailAddresses(ctx, cb.Svc, cb.ConnectInstance.Id)
	if err != nil {
		return cb.done(EmailAddresses, err)
	}
	var errs []error
	for _, v := range listed {
		id := aws.ToString(v.EmailAddressId)
		d, err := cb.Svc.DescribeEmailAddress(ctx, &connect.DescribeEmailAddressInput{
			InstanceId: cb.ConnectInstance.Id, EmailAddressId: v.EmailAddressId,
		})
		if err == nil && (d.EmailAddress == nil || d.EmailAddressId == nil) {
			err = errors.New("no email address in the answer")
		}
		if err != nil {
			errs = append(errs, cb.describeFailed(EmailAddresses, err, "email address %s", id))
			continue
		}
		errs = append(errs, cb.done(EmailAddresses, wrapf(withoutPath(cb.TheWriter.write(emailAddressBackup{
			AliasConfigurations: d.AliasConfigurations,
			CreateTimestamp:     d.CreateTimestamp,
			Description:         d.Description,
			DisplayName:         d.DisplayName,
			EmailAddress:        d.EmailAddress,
			EmailAddressArn:     d.EmailAddressArn,
			EmailAddressId:      d.EmailAddressId,
			ModifiedTimestamp:   d.ModifiedTimestamp,
			Tags:                d.Tags,
		})), "write email address %s", id)))
	}
	return errors.Join(errs...)
}

// queueEmailAddresses are the addresses associated with queue id, each with its address from byID, the instance's. When
// that's empty (the email channel isn't set up, say) no queue can have any, so Connect isn't asked.
func (cb ConnectBackup) queueEmailAddresses(ctx context.Context, id *string, byID map[string]*string) ([]queueEmailAddress, error) {
	all := []queueEmailAddress{}
	if len(byID) == 0 {
		return all, nil
	}
	listed, err := listQueueEmailAddresses(ctx, cb.Svc, cb.ConnectInstance.Id, id)
	if err != nil {
		return nil, err
	}
	for _, v := range listed {
		all = append(all, queueEmailAddress{EmailAddressSummary: v, EmailAddress: byID[aws.ToString(v.Id)]})
	}
	return all, nil
}
