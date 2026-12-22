package connect_backup

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// restoreGolden restores the golden backup's file name of type element into svc's instance, as newName when set
func restoreGolden(instance string, svc ConnectAPI, element ConnectElement, name, newName string) error {
	cr := ConnectRestore{ConnectInstanceId: aws.String(instance), ConnectSvc: svc, Element: element, NewName: newName,
		Source: filepath.Join(goldenBackup, string(element), name+jsonExtn)}
	return cr.Restore(context.Background())
}

// wantWrites checks the target's recorded changes
func wantWrites(t *testing.T, target *fakeTarget, want ...any) {
	t.Helper()
	if !reflect.DeepEqual(target.writes, want) {
		t.Errorf("writes\ngot:  %s\nwant: %s", describeCalls(target.writes), describeCalls(want))
	}
}

// TestRestoreEmailAddressIntoAnotherInstance restores an address over the target's same address, with its alias and tags,
// and refuses one the target doesn't have, or whose alias it doesn't have, before any change and without the address
func TestRestoreEmailAddressIntoAnotherInstance(t *testing.T) {
	target := targetFrom(t, EmailAddresses)
	if err := restoreGolden(targetInstanceID, target, EmailAddresses, "support@example.com", ""); err != nil {
		t.Fatal(err)
	}
	a, in, id := testEmailAddresses()[0], aws.String(targetInstanceID), aws.String(targetID(testEmailID))
	wantWrites(t, target,
		&connect.UpdateEmailAddressMetadataInput{InstanceId: in, EmailAddressId: id, Description: a.Description,
			DisplayName: a.DisplayName},
		&connect.AssociateEmailAddressAliasInput{InstanceId: in, EmailAddressId: id,
			AliasConfiguration: &types.AliasConfiguration{EmailAddressId: aws.String(targetID(testAliasEmailID))}},
		&connect.TagResourceInput{ResourceArn: aws.String(targetInstanceArn + "/email-address/" + *id), Tags: a.Tags})

	for name, missing := range map[string]string{"address": "support@example.com", "alias": "help@example.com"} {
		target = targetFrom(t, EmailAddresses)
		target.objects[EmailAddresses] = slices.DeleteFunc(target.objects[EmailAddresses],
			func(r objectRef) bool { return r.name == missing })
		err := restoreGolden(targetInstanceID, target, EmailAddresses, "support@example.com", "")
		if !errors.Is(err, ErrUnmapped) || strings.Contains(err.Error(), "@") {
			t.Errorf("no %s: Restore() = %v, want ErrUnmapped and no address", name, err)
		}
		wantWrites(t, target)
	}
}

// TestRestoreEmailAddressAlias leaves an alias the target already has right, and keeps a different one, saying so, with
// the rest restored
func TestRestoreEmailAddressAlias(t *testing.T) {
	for alias, kept := range map[string]bool{testAliasEmailID: false, testOtherEmailID: true} {
		target := targetFrom(t, EmailAddresses)
		target.aliases = map[string]string{targetID(testEmailID): targetID(alias)}
		err := restoreGolden(targetInstanceID, target, EmailAddresses, "support@example.com", "")
		if errors.Is(err, errEmailAlias) != kept || (err != nil) != kept {
			t.Errorf("alias %s: Restore() = %v, want an error %v", alias, err, kept)
		}
		if got, want := target.writeNames(), []string{"UpdateEmailAddressMetadata", "TagResource"}; !slices.Equal(got, want) {
			t.Errorf("alias %s: writes %q, want %q", alias, got, want)
		}
	}
}

// TestRestoreEmailAddressCreate makes the backed-up address, with its alias, or another, without it, and refuses a name
// that isn't an address
func TestRestoreEmailAddressCreate(t *testing.T) {
	a := testEmailAddresses()[0]
	in, id := aws.String(targetInstanceID), aws.String("22222222-2222-2222-2222-000000000001")
	for _, address := range []string{"support@example.com", "support@other.example.com"} {
		target := targetFrom(t, EmailAddresses)
		target.objects[EmailAddresses] = slices.DeleteFunc(target.objects[EmailAddresses],
			func(r objectRef) bool { return r.name == "support@example.com" })
		if err := restoreGolden(targetInstanceID, target, EmailAddresses, "support@example.com", address); err != nil {
			t.Fatal(err)
		}
		want := []any{&connect.CreateEmailAddressInput{InstanceId: in, EmailAddress: aws.String(address),
			Description: a.Description, DisplayName: a.DisplayName, Tags: a.Tags}}
		if address == "support@example.com" {
			want = append(want, &connect.AssociateEmailAddressAliasInput{InstanceId: in, EmailAddressId: id,
				AliasConfiguration: &types.AliasConfiguration{EmailAddressId: aws.String(targetID(testAliasEmailID))}})
		}
		wantWrites(t, target, want...)
	}

	for _, name := range []string{"example-copy", "@example.com", "support@"} {
		target := targetFrom(t, EmailAddresses)
		if err := restoreGolden(targetInstanceID, target, EmailAddresses, "support@example.com", name); err == nil {
			t.Errorf("--create %q: no error", name)
		}
		wantWrites(t, target)
	}

	// Made, but its alias failed: the error names the new address by its ID
	target := targetFrom(t, EmailAddresses)
	target.emailErrs = map[string]error{"AssociateEmailAddressAlias": errBoom}
	err := restoreGolden(targetInstanceID, target, EmailAddresses, "support@example.com", "support@example.com")
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), *id) || strings.Contains(err.Error(), "@") {
		t.Errorf("alias failing: Restore() = %v, want it to name the address made by its ID, %s", err, *id)
	}
}

// TestRestoreEmailAddressGone refuses, in the same instance, an address deleted since the backup, before any change
func TestRestoreEmailAddressGone(t *testing.T) {
	dst := &fakeConnect{noEmailAddresses: true}
	if err := restoreGolden(testInstanceID, dst, EmailAddresses, "support@example.com", ""); !errors.Is(err, ErrUnmapped) ||
		!strings.Contains(err.Error(), "--create ADDRESS") {
		t.Errorf("Restore() = %v, want ErrUnmapped saying how to make it", err)
	}
	if len(dst.calls) != 0 {
		t.Errorf("calls %s, want none", describeCalls(dst.calls))
	}
}

// TestRestoreBackupWithoutEmailDomain restores a whole backup into an instance that can't make its email addresses: it
// says which, by ID, and restores everything else, the queue without them
func TestRestoreBackupWithoutEmailDomain(t *testing.T) {
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	target.objects[EmailAddresses] = nil
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), Source: goldenBackup, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); !errors.Is(err, ErrUnmapped) ||
		!strings.Contains(err.Error(), "email addresses with backup ID "+testEmailID) || strings.Contains(err.Error(), "@") {
		t.Errorf("without --create-missing: RestoreBackup() = %v, want ErrUnmapped naming the address by its ID", err)
	}
	wantWrites(t, target)

	cr.CreateMissing = true
	target.emailErrs = map[string]error{"CreateEmailAddress": errBoom}
	err := cr.RestoreBackup(context.Background())
	if !errors.Is(err, ErrSkipped) {
		t.Fatalf("RestoreBackup() = %v, want ErrSkipped", err)
	}
	for _, want := range []string{testEmailID, testAliasEmailID, testOtherEmailID, "its email domain, example.com, set up",
		`an email address of queue "example-queue"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("RestoreBackup() = %v, want it to say %q", err, want)
		}
	}
	names := target.writeNames()
	for _, want := range []string{"UpdateQueueName", "UpdateContactFlowContent", "UpdatePhoneNumberMetadata"} {
		if !slices.Contains(names, want) {
			t.Errorf("no %s in %q", want, names)
		}
	}
	for _, n := range names {
		if strings.Contains(n, "Email") {
			t.Errorf("%s called with no email address in the instance", n)
		}
	}
}

// TestRestoreQueueEmail makes the default outbound address the backup's and adds the others the queue lacks, keeping one
// it has gained, and refuses a queue naming an address the instance doesn't have before any change
func TestRestoreQueueEmail(t *testing.T) {
	target := targetFrom(t, Queues, EmailAddresses, QuickConnects)
	target.queueEmail = []string{targetID(testEmailID), targetID(testAliasEmailID)}
	if err := restoreGolden(targetInstanceID, target, Queues, "example-queue", ""); err != nil {
		t.Fatal(err)
	}
	var got []any
	for _, w := range target.writes {
		if strings.Contains(reflect.TypeOf(w).String(), "Email") {
			got = append(got, w)
		}
	}
	in, queue := aws.String(targetInstanceID), aws.String(targetID(testQueueID))
	want := []any{
		&connect.UpdateQueueOutboundEmailConfigInput{InstanceId: in, QueueId: queue,
			OutboundEmailConfig: &types.OutboundEmailConfig{OutboundEmailAddressId: aws.String(targetID(testEmailID))}},
		&connect.AssociateQueueEmailAddressesInput{InstanceId: in, QueueId: queue,
			EmailAddressesConfig: []types.EmailAddressConfig{{EmailAddressId: aws.String(targetID(testOtherEmailID))}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("email changes\ngot:  %s\nwant: %s", describeCalls(got), describeCalls(want))
	}

	target = targetFrom(t, Queues, QuickConnects)
	if err := restoreGolden(targetInstanceID, target, Queues, "example-queue", ""); !errors.Is(err, ErrUnmapped) ||
		!strings.Contains(err.Error(), testOtherEmailID) || strings.Contains(err.Error(), "@") {
		t.Errorf("no addresses in the target: Restore() = %v, want ErrUnmapped naming both by ID", err)
	}
	wantWrites(t, target)
}

// TestRestoreQueueEmailUnknown leaves a queue's email settings as they are when its file has no EmailAddresses, and when
// they're none: no email address call is made, not even a list
func TestRestoreQueueEmailUnknown(t *testing.T) {
	q := testRestoreQueue()
	q.OutboundEmailConfig = &types.OutboundEmailConfig{OutboundEmailAddressId: aws.String(testEmailID)}
	for name, b := range map[string]queueBackup{"unknown": {Queue: q},
		"none": {Queue: testRestoreQueue(), EmailAddresses: []queueEmailAddress{}}} {
		dst := &fakeConnect{errs: map[string]error{"SearchEmailAddresses": errBoom, "ListQueueEmailAddresses": errBoom,
			"UpdateQueueOutboundEmailConfig": errBoom, "AssociateQueueEmailAddresses": errBoom}}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeQueueSource(t, b), Element: Queues,
			ConnectSvc: dst}
		if err := cr.Restore(context.Background()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
