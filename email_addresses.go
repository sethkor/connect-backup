package connect_backup

// The email channel (https://github.com/sethkor/connect-backup/issues/122): the instance's email addresses, each with
// its alias, and the addresses each queue's agents can send from. An address can name a person, so messages name one by
// its ID, not the address, but for errors from Connect or about reading its file, which can hold it.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"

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
		if aws.ToString(o.NextToken) == "" {
			return all, nil
		}
		if aws.ToString(o.NextToken) == aws.ToString(next) {
			return nil, errors.New("search email addresses: Connect gave the same page token twice")
		}
		next = o.NextToken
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
		if aws.ToString(o.NextToken) == "" {
			return all, nil
		}
		if aws.ToString(o.NextToken) == aws.ToString(next) {
			return nil, errors.New("list email addresses: Connect gave the same page token twice")
		}
		next = o.NextToken
	}
}

// emailSearch holds what one search for an instance's email addresses gave
type emailSearch struct {
	once   sync.Once
	listed []types.EmailAddressMetadata
	err    error
}

// searchEmails is every email address of the instance, searched for once in an instance's backup: the addresses' files
// and the queues' then name the same ones
func (cb ConnectBackup) searchEmails(ctx context.Context) ([]types.EmailAddressMetadata, error) {
	s := cb.emails
	if s == nil {
		s = &emailSearch{}
	}
	s.once.Do(func() { s.listed, s.err = searchEmailAddresses(ctx, cb.Svc, cb.ConnectInstance.Id) })
	return s.listed, s.err
}

// emailAddressIndex is each email address of the instance, by ID
func (cb ConnectBackup) emailAddressIndex(ctx context.Context) (map[string]*string, error) {
	all, err := cb.searchEmails(ctx)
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
	cb.start(EmailAddresses, "Email Addresses")
	listed, err := cb.searchEmails(ctx)
	if err != nil {
		return cb.done(EmailAddresses, err)
	}
	cb.seen.listed(EmailAddresses)
	var errs []error
	for _, v := range listed {
		id := aws.ToString(v.EmailAddressId)
		cb.saw(EmailAddresses, v.EmailAddressId)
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
		errs = append(errs, cb.wrote(EmailAddresses, withoutPath(cb.TheWriter.write(emailAddressBackup{
			AliasConfigurations: d.AliasConfigurations,
			CreateTimestamp:     d.CreateTimestamp,
			Description:         d.Description,
			DisplayName:         d.DisplayName,
			EmailAddress:        d.EmailAddress,
			EmailAddressArn:     d.EmailAddressArn,
			EmailAddressId:      d.EmailAddressId,
			ModifiedTimestamp:   d.ModifiedTimestamp,
			Tags:                d.Tags,
		})), "email address %s", id))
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

// errEmailAddressNotMade and errEmailAlias start the errors of an address Connect refused to make as an invalid request
// (what it answers when the address's domain isn't set up in the instance: "Invalid domain for email address") and of an
// alias that couldn't be put back. A whole-backup restore goes on without either, naming it (emailAddressSkippable). Any
// other failure to make one, such as access denied, a limit or throttling, stops it: it isn't about the address.
var (
	errEmailAddressNotMade = errors.New("could not create email address")
	errEmailAlias          = errors.New("could not restore the alias of email address")
)

func emailAddressSkippable(err error) bool {
	return errors.Is(err, errEmailAddressNotMade) || errors.Is(err, errEmailAlias)
}

// emailAddressID is the instance's ID for the backed-up email address id: that ID in the instance the backup came from,
// or else the same address there. address is the address where the backup holds it beside the ID, "" to look it up in
// the backup's files. One the instance doesn't have is ErrUnmapped, in the same instance too, so nothing is changed
// before a call naming it fails.
func (m *mapper) emailAddressID(ctx context.Context, id *string, address string) (*string, error) {
	if address == "" {
		r, err := m.sourceRef(ctx, EmailAddresses, aws.ToString(id))
		if err != nil && !m.sameInstance() {
			return nil, err
		}
		address = r.name
	}
	found, err := m.find(ctx, EmailAddresses, objectRef{id: aws.ToString(id), name: address})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%w: no email address with backup ID %s in instance %s", ErrUnmapped, aws.ToString(id),
			m.target.id)
	}
	return m.refID(ctx, EmailAddresses, id, address)
}

// restoreEmailAddress restores an email address file in place, to the address of the same ID in the instance the backup
// came from, or the same address in another: its display name and description (one the backup has none of is left as it
// is), its alias (restoreEmailAlias) and its tags. An address can't be renamed. With --create it makes the address
// NewName with the backup's settings, its domain already set up in the instance; the alias goes with the backed-up
// address only, as it can serve just one. A stub (RestoreBackup's first pass) is made without its alias, which may not
// be made yet. The flow that handles an address's mail isn't in the backup, so a new address has none.
func (cr *ConnectRestore) restoreEmailAddress(ctx context.Context) error {
	var b emailAddressBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	if b.EmailAddressId == nil || b.EmailAddress == nil {
		return errors.New("no EmailAddressId and EmailAddress in the email address file")
	}
	backupID := *b.EmailAddressId
	m := cr.mapper(b.EmailAddressArn)

	// Every reference is mapped before anything changes
	var id *string
	if cr.NewName == "" {
		var err error
		if id, err = m.emailAddressID(ctx, b.EmailAddressId, *b.EmailAddress); err != nil {
			if errors.Is(err, ErrUnmapped) {
				err = fmt.Errorf("%w: restore it with --create ADDRESS, or the whole backup with --all --create-missing", err)
			}
			return err
		}
	} else if i := strings.LastIndex(cr.NewName, "@"); i < 1 || i == len(cr.NewName)-1 {
		return errors.New("--create takes the email address to make, as name@domain")
	}
	alias, aliasErr := cr.mapEmailAlias(ctx, m, b)
	if aliasErr != nil && !cr.all {
		return aliasErr
	}

	svc := cr.connectAPI()
	if cr.NewName != "" {
		out, err := svc.CreateEmailAddress(ctx, &connect.CreateEmailAddressInput{
			InstanceId: cr.ConnectInstanceId, EmailAddress: aws.String(cr.NewName), Description: b.Description,
			DisplayName: b.DisplayName, Tags: restoredTags(b.Tags),
		})
		if err != nil {
			return emailAddressNotMade(backupID, m.target.id, cr.NewName[strings.LastIndex(cr.NewName, "@")+1:], err)
		}
		m.made(EmailAddresses, objectRef{id: backupID, name: cr.NewName, own: cr.NewName}, out.EmailAddressId)
		if err := cr.restoreEmailAlias(ctx, svc, backupID, out.EmailAddressId, alias); err != nil {
			return fmt.Errorf("the email address with backup ID %s was created as %s, but not finished: %w", backupID,
				aws.ToString(out.EmailAddressId), err)
		}
		return nil
	}

	if b.Description != nil || b.DisplayName != nil {
		// Whether Connect keeps or clears one of the two left out of the call isn't documented, so one the backup has
		// none of is sent as it is
		if b.Description == nil || b.DisplayName == nil {
			current, err := svc.DescribeEmailAddress(ctx, &connect.DescribeEmailAddressInput{
				InstanceId: cr.ConnectInstanceId, EmailAddressId: id,
			})
			if err != nil {
				return fmt.Errorf("could not describe email address %s: %w", backupID, err)
			}
			if b.Description == nil {
				b.Description = current.Description
			} else {
				b.DisplayName = current.DisplayName
			}
		}
		if _, err := svc.UpdateEmailAddressMetadata(ctx, &connect.UpdateEmailAddressMetadataInput{
			InstanceId: cr.ConnectInstanceId, EmailAddressId: id, Description: b.Description, DisplayName: b.DisplayName,
		}); err != nil {
			return fmt.Errorf("could not update email address %s: %w", backupID, err)
		}
	}
	// A failed alias doesn't keep the tags from being restored
	if aliasErr == nil {
		aliasErr = cr.restoreEmailAlias(ctx, svc, backupID, id, alias)
	}
	tagErr := wrapf(cr.restoreTags(ctx, svc, b.EmailAddressArn, id, b.Tags), "email address %s", backupID)
	if tagErr != nil && aliasErr != nil {
		// The alias is only text here: a whole-backup restore goes on after a failed alias, but not after failed tags
		return fmt.Errorf("%w; and %v", tagErr, aliasErr)
	}
	return errors.Join(aliasErr, tagErr)
}

// emailAddressNotMade is err, from making the address with backup ID id at domain in instance, saying what to do about it
func emailAddressNotMade(id, instance, domain string, err error) error {
	var request *types.InvalidRequestException
	var parameter *types.InvalidParameterException
	var denied *types.AccessDeniedException
	switch {
	case errors.As(err, &request) || errors.As(err, &parameter):
		return fmt.Errorf("%w with backup ID %s in instance %s, which must have its email domain, %s, set up: %w",
			errEmailAddressNotMade, id, instance, domain, err)
	case errors.As(err, &denied):
		return fmt.Errorf("denied making the email address with backup ID %s in instance %s: it needs more than "+
			"connect:CreateEmailAddress, as Connect calls SES and IAM for you (docs/iam-policy.md): %w", id, instance, err)
	}
	return fmt.Errorf("could not make the email address with backup ID %s in instance %s: %w", id, instance, err)
}

// mapEmailAlias is the instance's ID for the address the backup has as b's alias: nil when it has none, or it isn't to
// be restored
func (cr *ConnectRestore) mapEmailAlias(ctx context.Context, m *mapper, b emailAddressBackup) (*string, error) {
	if cr.stub || len(b.AliasConfigurations) == 0 || b.AliasConfigurations[0].EmailAddressId == nil {
		return nil, nil
	}
	alias := b.AliasConfigurations[0].EmailAddressId
	if cr.NewName != "" && cr.NewName != *b.EmailAddress {
		const notice = "email address %s's alias, %s, stays with the backed-up address: the new one has none"
		if cr.DryRun {
			m.logf(notice, *b.EmailAddressId, *alias)
		} else {
			log.Printf(notice, *b.EmailAddressId, *alias)
		}
		return nil, nil
	}
	id, err := m.emailAddressID(ctx, alias, "")
	if err != nil {
		return nil, fmt.Errorf("%w %s: %w", errEmailAlias, *b.EmailAddressId, err)
	}
	return id, nil
}

// restoreEmailAlias makes alias the alias of the address id, when it isn't yet. An address has one at most, so when the
// instance's has another, that one is kept and it's an error: removing it would stop the mail sent to it.
func (cr *ConnectRestore) restoreEmailAlias(ctx context.Context, svc ConnectAPI, backupID string, id, alias *string) error {
	if alias == nil {
		return nil
	}
	d, err := svc.DescribeEmailAddress(ctx, &connect.DescribeEmailAddressInput{
		InstanceId: cr.ConnectInstanceId, EmailAddressId: id,
	})
	if err != nil {
		return fmt.Errorf("%w %s: could not describe the address: %w", errEmailAlias, backupID, err)
	}
	if len(d.AliasConfigurations) > 0 {
		current := aws.ToString(d.AliasConfigurations[0].EmailAddressId)
		if current == *alias {
			return nil
		}
		return fmt.Errorf("%w %s: in the instance its alias is %s, not %s: that one is kept, so remove it first if the "+
			"backup's is wanted", errEmailAlias, backupID, current, *alias)
	}
	if _, err := svc.AssociateEmailAddressAlias(ctx, &connect.AssociateEmailAddressAliasInput{
		InstanceId: cr.ConnectInstanceId, EmailAddressId: id,
		AliasConfiguration: &types.AliasConfiguration{EmailAddressId: alias},
	}); err != nil {
		return fmt.Errorf("%w %s: %w", errEmailAlias, backupID, err)
	}
	return nil
}

// checkUnmadeAddresses refuses a whole-backup restore when a flow, flow module or rule names an email address the
// instance couldn't make, before anything but email addresses has changed: it would fail there, partway.
func (cr *ConnectRestore) checkUnmadeAddresses(ctx context.Context, m *mapper) error {
	x, err := m.sourceIndex(ctx, EmailAddresses)
	if err != nil {
		return err
	}
	var unmade []string
	for _, r := range x.list {
		found, err := m.find(ctx, EmailAddresses, r)
		if err != nil {
			return err
		}
		if !found {
			unmade = append(unmade, r.id)
		}
	}
	if len(unmade) == 0 {
		return nil
	}
	var named []string
	for _, element := range []ConnectElement{Flows, FlowModules, Rules} {
		x, err := m.sourceIndex(ctx, element)
		if err != nil {
			return err
		}
		for _, r := range x.list {
			data, err := cr.readSource(ctx, r.source)
			if err != nil {
				return err
			}
			for _, id := range unmade {
				if bytes.Contains(data, []byte(id)) {
					named = append(named, fmt.Sprintf("%s %s names the one with backup ID %s", elementLabel(element),
						refName(element, r.name, r.id), id))
				}
			}
		}
	}
	if len(named) == 0 {
		return nil
	}
	return fmt.Errorf("%w: email addresses the backup's content names couldn't be made, so nothing but email addresses "+
		"was restored: %s (%s)", ErrUnmapped, strings.Join(named, ", "), strings.Join(m.skipped, "; "))
}

// maxQueueEmailAddresses is the most email addresses a queue can have, its default outbound one included, and the most
// AssociateQueueEmailAddresses takes in one call. One place is the default's: with none, a queue can have one fewer.
const maxQueueEmailAddresses = 50

// queueEmail is the email addresses to give a queue, by the instance's IDs: its default outbound one, nil for none, and
// the others
type queueEmail struct {
	outbound *string
	others   []string
}

// mapQueueEmail maps a backed-up queue's email addresses to the instance. A file without EmailAddresses (from before
// v0.10.0, or their list failed) maps to none, which leaves the queue's as they are, as does a stub. An address the
// instance doesn't have is an error, but a whole-backup restore, which may not have been able to make it, goes on
// without it, naming it.
func (cr *ConnectRestore) mapQueueEmail(ctx context.Context, m *mapper, b queueBackup) (queueEmail, error) {
	var out queueEmail
	if cr.stub {
		return out, nil
	}
	var outbound string
	if c := b.Queue.OutboundEmailConfig; c != nil {
		outbound = aws.ToString(c.OutboundEmailAddressId)
	}
	if b.EmailAddresses == nil {
		if outbound != "" {
			const warning = "Warning: queue source %s doesn't hold the queue's email addresses (it's from before v0.10.0, " +
				"or the backup couldn't list them): they're left as they are"
			if cr.DryRun {
				m.logf(warning, cr.Source)
			} else {
				log.Printf(warning, cr.Source)
			}
		}
		return out, nil
	}
	addresses, listed := b.EmailAddresses, false
	for _, a := range addresses {
		if a.Id == nil {
			return out, fmt.Errorf("an email address with no Id in queue source %s", cr.Source)
		}
		if outbound == "" && a.IsDefaultOutboundEmail {
			outbound = *a.Id
		}
		listed = listed || *a.Id == outbound
	}
	if outbound != "" && !listed {
		addresses = append(slices.Clone(addresses),
			queueEmailAddress{EmailAddressSummary: types.EmailAddressSummary{Id: aws.String(outbound)}})
	}
	var errs []error
	for _, a := range addresses {
		id, err := m.emailAddressID(ctx, a.Id, aws.ToString(a.EmailAddress))
		switch {
		case errors.Is(err, ErrUnmapped) && cr.all:
			m.skip(fmt.Errorf("an email address of queue %q: %w", aws.ToString(b.Queue.Name), err))
		case err != nil:
			errs = append(errs, err)
		case *a.Id == outbound:
			out.outbound = id
		default:
			out.others = append(out.others, *id)
		}
	}
	return out, errors.Join(errs...)
}

// keepQueueEmail adds to email the addresses the queue has now, so that none is lost: whether Connect keeps an old
// default outbound address on the queue when another takes its place isn't documented. It's called before the queue is
// changed, and refuses more addresses than a queue can have; a whole-backup restore then leaves the queue's as they are,
// naming it.
func (cr *ConnectRestore) keepQueueEmail(ctx context.Context, svc ConnectAPI, m *mapper, queueID *string, name string, email queueEmail) (queueEmail, error) {
	if email.outbound == nil && len(email.others) == 0 {
		return email, nil
	}
	current, err := listQueueEmailAddresses(ctx, svc, cr.ConnectInstanceId, queueID)
	if err != nil {
		return queueEmail{}, fmt.Errorf("queue %q: %w", name, err)
	}
	all := slices.Clone(email.others)
	for _, c := range current {
		all = append(all, aws.ToString(c.Id))
	}
	total, limit := 0, queueEmailLimit(current)
	var outbound []string
	if email.outbound != nil {
		limit = maxQueueEmailAddresses
		outbound, total = []string{*email.outbound}, 1
	}
	email.others = setDifference(all, outbound)
	if total += len(email.others); total > limit {
		err := fmt.Errorf("queue %q would have %d email addresses, the backup's and those added since, and can have %d: "+
			"take some off it first", name, total, limit)
		if !cr.all {
			return queueEmail{}, err
		}
		m.skip(fmt.Errorf("%w; its email addresses are left as they are", err))
		return queueEmail{}, nil
	}
	return email, nil
}

// queueEmailLimit is how many addresses a queue that has current can have: one fewer when none is its default outbound one
func queueEmailLimit(current []types.EmailAddressSummary) int {
	if slices.ContainsFunc(current, func(c types.EmailAddressSummary) bool { return c.IsDefaultOutboundEmail }) {
		return maxQueueEmailAddresses
	}
	return maxQueueEmailAddresses - 1
}

// restoreQueueEmail makes email.outbound the queue's default outbound address, when the backup has one, and associates
// the others it doesn't have yet. The default is associated before it's set, when the queue doesn't have it: whether
// Connect takes a default the queue isn't associated with isn't documented. On a queue with no default that's full
// (queueEmailLimit) it's set alone. None is removed: one added since the backup is kept, and so is a default where the
// backup has none.
func (cr *ConnectRestore) restoreQueueEmail(ctx context.Context, svc ConnectAPI, queueID *string, email queueEmail) error {
	in := cr.ConnectInstanceId
	if email.outbound != nil {
		current, err := listQueueEmailAddresses(ctx, svc, in, queueID)
		if err != nil {
			return fmt.Errorf("could not list queue email addresses: %w", err)
		}
		if len(current) < queueEmailLimit(current) && !slices.ContainsFunc(current, func(c types.EmailAddressSummary) bool {
			return aws.ToString(c.Id) == *email.outbound
		}) {
			if _, err := svc.AssociateQueueEmailAddresses(ctx, &connect.AssociateQueueEmailAddressesInput{
				InstanceId: in, QueueId: queueID, EmailAddressesConfig: []types.EmailAddressConfig{{EmailAddressId: email.outbound}},
			}); err != nil {
				return fmt.Errorf("could not add the default outbound email address, %s in the instance, to the queue: %w",
					*email.outbound, err)
			}
		}
		if _, err := svc.UpdateQueueOutboundEmailConfig(ctx, &connect.UpdateQueueOutboundEmailConfigInput{
			InstanceId: in, QueueId: queueID,
			OutboundEmailConfig: &types.OutboundEmailConfig{OutboundEmailAddressId: email.outbound},
		}); err != nil {
			return fmt.Errorf("could not update queue outbound email config: %w", err)
		}
	}
	if len(email.others) == 0 {
		return nil
	}
	current, err := listQueueEmailAddresses(ctx, svc, in, queueID)
	if err != nil {
		return fmt.Errorf("could not list queue email addresses, so any of these it lacks aren't added (IDs in the instance): %s: %w",
			strings.Join(email.others, ", "), err)
	}
	have := make([]string, 0, len(current))
	for _, c := range current {
		have = append(have, aws.ToString(c.Id))
	}
	// The errors name the addresses: a default just replaced may be gone from the queue, so that a second restore
	// wouldn't know of it
	missing := setDifference(email.others, have)
	for chunk := range slices.Chunk(missing, maxQueueEmailAddresses) {
		var configs []types.EmailAddressConfig
		for _, id := range chunk {
			configs = append(configs, types.EmailAddressConfig{EmailAddressId: aws.String(id)})
		}
		if _, err := svc.AssociateQueueEmailAddresses(ctx, &connect.AssociateQueueEmailAddressesInput{
			InstanceId: in, QueueId: queueID, EmailAddressesConfig: configs,
		}); err != nil {
			return fmt.Errorf("could not add email addresses to the queue (IDs in the instance): %s: %w", strings.Join(missing, ", "), err)
		}
	}
	return nil
}
