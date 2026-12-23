package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"os"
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
	cr := ConnectRestore{ConnectInstanceId: aws.String(instance), IntoAnotherInstance: instance != testInstanceID, ConnectSvc: svc, Element: element, NewName: newName,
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

// TestRestoreEmailAddressAliasAndTagsFail checks a failed tag call isn't passed over because the alias failed too: a
// whole-backup restore goes on after the alias alone
func TestRestoreEmailAddressAliasAndTagsFail(t *testing.T) {
	target := targetFrom(t, EmailAddresses)
	target.aliases = map[string]string{targetID(testEmailID): targetID(testOtherEmailID)}
	target.emailErrs = map[string]error{"TagResource": errBoom}
	err := restoreGolden(targetInstanceID, target, EmailAddresses, "support@example.com", "")
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), errEmailAlias.Error()) {
		t.Errorf("Restore() = %v, want both failures in it", err)
	}
	if skippable(context.Background(), EmailAddresses, err) {
		t.Errorf("%v is skippable, want the restore stopped", err)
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

// TestRestoreEmailAddressMadeAgain restores, in the same instance, over an address deleted since the backup and made
// again, which has a new ID: it's found by the address, and so is its alias
func TestRestoreEmailAddressMadeAgain(t *testing.T) {
	target := targetFrom(t, EmailAddresses)
	if err := restoreGolden(testInstanceID, target, EmailAddresses, "support@example.com", ""); err != nil {
		t.Fatal(err)
	}
	if len(target.writes) == 0 {
		t.Fatal("nothing was restored")
	}
	a := testEmailAddresses()[0]
	want := &connect.UpdateEmailAddressMetadataInput{InstanceId: aws.String(testInstanceID),
		EmailAddressId: aws.String(targetID(testEmailID)), Description: a.Description, DisplayName: a.DisplayName}
	if !reflect.DeepEqual(target.writes[0], any(want)) {
		t.Errorf("first write\ngot:  %s\nwant: %s", describeCalls(target.writes[:1]), describeCalls([]any{want}))
	}
}

// errNoEmailDomain is Connect's answer to making an address on a domain the instance hasn't set up (seen 2026-12-23)
var errNoEmailDomain = &types.InvalidRequestException{Message: aws.String("Invalid domain for email address")}

// TestRestoreBackupEmailAddressDenied stops a whole-backup restore, before it changes anything, at an address it's denied
// making or that's throttled: neither is the domain's, so the error doesn't blame it
func TestRestoreBackupEmailAddressDenied(t *testing.T) {
	for want, refusal := range map[string]error{
		"docs/iam-policy.md":    &types.AccessDeniedException{Message: aws.String("not authorized to perform: ses:GetEmailIdentity")},
		"could not make the em": &types.ThrottlingException{Message: aws.String("slow down")},
	} {
		target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
		target.objects[EmailAddresses] = nil
		target.emailErrs = map[string]error{"CreateEmailAddress": refusal}
		cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup,
			ConnectSvc: target, CreateMissing: true}
		err := cr.RestoreBackup(context.Background())
		if !errors.Is(err, refusal) || errors.Is(err, ErrSkipped) || !strings.Contains(err.Error(), want) ||
			strings.Contains(err.Error(), "domain") || strings.Contains(err.Error(), "@") {
			t.Errorf("RestoreBackup() = %v, want it stopped by %v, saying %q", err, refusal, want)
		}
		wantWrites(t, target)
	}
}

// TestEmailAddressFileErrorsHideAddress checks an error reading or parsing an email address's file, which is named for
// the address, doesn't hold it: restoring that file, and looking an address up in the backup
func TestEmailAddressFileErrorsHideAddress(t *testing.T) {
	folder := filepath.Join(t.TempDir(), string(EmailAddresses))
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(folder, safeFileName("support@example.com"))
	if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{broken, filepath.Join(folder, safeFileName("gone@example.com"))} {
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: EmailAddresses, ConnectSvc: &fakeConnect{}}
		if err := cr.Restore(context.Background()); err == nil || strings.Contains(err.Error(), "@") ||
			!strings.Contains(err.Error(), "(address)") {
			t.Errorf("Restore() = %v, want an error with the address hidden", err)
		}
	}
	err := hideAddress("s3://bucket/email-addresses/support@example.com.json",
		errors.New("GET /email-addresses/support%40example.com.json: no such key support@example.com.json"))
	if got, want := err.Error(), "GET /email-addresses/(address).json: no such key (address).json"; got != want {
		t.Errorf("hideAddress() = %q, want %q", got, want)
	}
}

// TestRestoreBackupWithoutEmailDomain restores a whole backup into an instance that can't make its email addresses: it
// says which, by ID, and restores everything else, the queue without them
func TestRestoreBackupWithoutEmailDomain(t *testing.T) {
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	target.objects[EmailAddresses] = nil
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); !errors.Is(err, ErrUnmapped) ||
		!strings.Contains(err.Error(), "email addresses with backup ID "+testEmailID) || strings.Contains(err.Error(), "@") {
		t.Errorf("without --create-missing: RestoreBackup() = %v, want ErrUnmapped naming the address by its ID", err)
	}
	wantWrites(t, target)

	cr.CreateMissing = true
	target.emailErrs = map[string]error{"CreateEmailAddress": errNoEmailDomain}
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

// TestRestoreBackupFlowNamesUnmadeAddress refuses a whole backup whose flow names an address the instance couldn't make,
// naming both, with nothing changed
func TestRestoreBackupFlowNamesUnmadeAddress(t *testing.T) {
	source := copyBackupWith(t, Flows, "example-flow", func(f *types.ContactFlow) {
		f.Content = aws.String(`{"Version":"2019-10-30","Actions":[{"Parameters":{"EmailAddress":"` + testInstanceArn +
			"/email-address/" + testOtherEmailID + `"}}]}`)
	})
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	target.objects[EmailAddresses] = slices.DeleteFunc(target.objects[EmailAddresses],
		func(r objectRef) bool { return r.name == "sales@example.com" })
	target.emailErrs = map[string]error{"CreateEmailAddress": errNoEmailDomain}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: filepath.Dir(filepath.Dir(source)),
		ConnectSvc: target, CreateMissing: true}
	err := cr.RestoreBackup(context.Background())
	if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), `flows "example-flow" names the one with backup ID `+
		testOtherEmailID) || strings.Contains(err.Error(), "@") {
		t.Errorf("RestoreBackup() = %v, want ErrUnmapped naming the flow and the address's ID", err)
	}
	wantWrites(t, target)

	// Once the instance can make it, the flow is restored naming the address made
	target.emailErrs = nil
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := targetInstanceArn + "/email-address/22222222-2222-2222-2222-000000000001"
	if !slices.ContainsFunc(target.writes, func(w any) bool {
		in, ok := w.(*connect.UpdateContactFlowContentInput)
		return ok && strings.Contains(aws.ToString(in.Content), want)
	}) {
		t.Errorf("no flow restored naming %s: %s", want, describeCalls(target.writes))
	}
}

// restoreEmailQueue restores the golden backup's queue, given the ARN that names its instance, into target
func restoreEmailQueue(t *testing.T, target *fakeTarget) error {
	t.Helper()
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, ConnectSvc: target, Element: Queues,
		Source: copyBackupWith(t, Queues, "example-queue", func(b *queueBackup) {
			b.Queue.QueueArn = aws.String(testInstanceArn + "/queue/" + testQueueID)
		})}
	return cr.Restore(context.Background())
}

// TestRestoreQueueEmail makes the default outbound address the backup's and adds the others the queue lacks, keeping
// those it has gained, a default the backup's replaces included
func TestRestoreQueueEmail(t *testing.T) {
	in, queue := aws.String(targetInstanceID), aws.String(targetID(testQueueID))
	support, help, sales := targetID(testEmailID), targetID(testAliasEmailID), targetID(testOtherEmailID)
	for name, tt := range map[string]struct {
		current  []string
		fallback string   // the queue's default outbound address before the restore
		first    []string // what's added before the default is set
		add      []string
	}{
		"gained an address": {[]string{support, help}, support, nil, []string{sales}},
		"gained a default":  {[]string{sales, help}, help, []string{support}, []string{help}},
	} {
		target := targetFrom(t, Queues, EmailAddresses, QuickConnects)
		target.queueEmail, target.queueDefault = tt.current, tt.fallback
		if err := restoreEmailQueue(t, target); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got []any
		for _, w := range target.writes {
			if strings.Contains(reflect.TypeOf(w).String(), "Email") {
				got = append(got, w)
			}
		}
		add := func(ids []string) *connect.AssociateQueueEmailAddressesInput {
			c := &connect.AssociateQueueEmailAddressesInput{InstanceId: in, QueueId: queue}
			for _, id := range ids {
				c.EmailAddressesConfig = append(c.EmailAddressesConfig, types.EmailAddressConfig{EmailAddressId: aws.String(id)})
			}
			return c
		}
		var want []any
		if tt.first != nil {
			want = append(want, add(tt.first))
		}
		want = append(want, &connect.UpdateQueueOutboundEmailConfigInput{InstanceId: in, QueueId: queue,
			OutboundEmailConfig: &types.OutboundEmailConfig{OutboundEmailAddressId: aws.String(support)}}, add(tt.add))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: email changes\ngot:  %s\nwant: %s", name, describeCalls(got), describeCalls(want))
		}
	}
}

// TestRestoreQueueEmailNamesLost checks that when a queue's addresses can't be put back after its default was replaced,
// the error names the old default: Connect may have dropped it, and a second restore wouldn't know of it
func TestRestoreQueueEmailNamesLost(t *testing.T) {
	target := targetFrom(t, Queues, EmailAddresses, QuickConnects)
	old := targetID(testAliasEmailID)
	target.queueEmail, target.queueDefault = []string{targetID(testEmailID), targetID(testOtherEmailID), old}, old
	target.emailErrs = map[string]error{"AssociateQueueEmailAddresses": errBoom}
	if err := restoreEmailQueue(t, target); !errors.Is(err, errBoom) || !strings.Contains(err.Error(), old) {
		t.Errorf("Restore() = %v, want errBoom naming %s", err, old)
	}
}

// TestRestoreQueueEmailFirst checks when a new default is added to the queue before it's set: whenever there's room, and
// a queue that already has a default has room for one more than one without
func TestRestoreQueueEmailFirst(t *testing.T) {
	others := make([]string, maxQueueEmailAddresses-1)
	for i := range others {
		others[i] = fmt.Sprintf("33333333-3333-3333-3333-%012d", i)
	}
	cr := &ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID)}
	for _, tt := range []struct {
		current  []string
		fallback string // the queue's default outbound address
		want     []string
	}{
		{others[:48], "", []string{"AssociateQueueEmailAddresses", "UpdateQueueOutboundEmailConfig"}},
		{others, "", []string{"UpdateQueueOutboundEmailConfig"}},
		{others, others[0], []string{"AssociateQueueEmailAddresses", "UpdateQueueOutboundEmailConfig"}},
	} {
		target := targetFrom(t, Queues, EmailAddresses)
		target.queueEmail, target.queueDefault = tt.current, tt.fallback
		if err := cr.restoreQueueEmail(context.Background(), target, aws.String(targetID(testQueueID)),
			queueEmail{outbound: aws.String(targetID(testEmailID))}); err != nil {
			t.Fatal(err)
		}
		if got := target.writeNames(); !slices.Equal(got, tt.want) {
			t.Errorf("%d addresses, default %q: writes %q, want %q", len(tt.current), tt.fallback, got, tt.want)
		}
	}
}

// TestKeepQueueEmailLimit checks a queue with no default outbound address can have one address fewer
func TestKeepQueueEmailLimit(t *testing.T) {
	others := make([]string, maxQueueEmailAddresses)
	for i := range others {
		others[i] = fmt.Sprintf("33333333-3333-3333-3333-%012d", i)
	}
	cr := &ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID)}
	for _, tt := range []struct {
		n       int
		current string // the queue's default outbound address
		refused bool
	}{{49, "", false}, {50, "", true}, {50, others[0], false}} {
		target := targetFrom(t, Queues, EmailAddresses)
		if tt.current != "" {
			target.queueEmail, target.queueDefault = []string{tt.current}, tt.current
		}
		_, err := cr.keepQueueEmail(context.Background(), target, nil, aws.String(targetID(testQueueID)), "example-queue",
			queueEmail{others: others[:tt.n]})
		if (err != nil) != tt.refused {
			t.Errorf("%d addresses, default %q: %v, want refused %v", tt.n, tt.current, err, tt.refused)
		}
	}
}

// TestRestoreEmailAddressHalfDescribed sends the instance's display name with the backup's description when the backup
// has no display name
func TestRestoreEmailAddressHalfDescribed(t *testing.T) {
	a := testEmailAddresses()[0]
	name := a.DisplayName
	a.DisplayName, a.Description = nil, aws.String("backed up")
	data, err := encodeBackup(a)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "address.json")
	if err := os.WriteFile(source, data, 0o600); err != nil {
		t.Fatal(err)
	}
	dst := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: EmailAddresses, ConnectSvc: dst}
	_ = cr.Restore(context.Background()) // its alias isn't this test's
	want := &connect.UpdateEmailAddressMetadataInput{InstanceId: aws.String(testInstanceID), EmailAddressId: a.EmailAddressId,
		Description: aws.String("backed up"), DisplayName: name}
	if name == nil || len(dst.calls) == 0 || !reflect.DeepEqual(dst.calls[0], want) {
		t.Errorf("calls %s, want first %s", describeCalls(dst.calls), describeCalls([]any{want}))
	}
}

// TestRestoreQueueEmailRefused refuses, before any change, a queue naming an address the instance doesn't have, and one
// that would have more addresses than a queue can: a whole-backup restore leaves that one's as they are, and says so
func TestRestoreQueueEmailRefused(t *testing.T) {
	target := targetFrom(t, Queues, QuickConnects)
	if err := restoreEmailQueue(t, target); !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), testEmailID) ||
		!strings.Contains(err.Error(), testOtherEmailID) || strings.Contains(err.Error(), "@") {
		t.Errorf("no addresses in the target: Restore() = %v, want ErrUnmapped naming both by ID", err)
	}
	wantWrites(t, target)

	full := make([]string, maxQueueEmailAddresses-1)
	for i := range full {
		full[i] = fmt.Sprintf("33333333-3333-3333-3333-%012d", i)
	}
	target = targetFrom(t, Queues, EmailAddresses, QuickConnects)
	target.queueEmail = full
	if err := restoreEmailQueue(t, target); err == nil || !strings.Contains(err.Error(), "would have 51 email addresses") {
		t.Errorf("full queue: Restore() = %v, want it refused", err)
	}
	wantWrites(t, target)

	target = targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	target.queueEmail = full
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: goldenBackup, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); !errors.Is(err, ErrSkipped) ||
		!strings.Contains(err.Error(), "would have 51 email addresses") {
		t.Errorf("full queue: RestoreBackup() = %v, want ErrSkipped naming the queue", err)
	}
	names := target.writeNames()
	if !slices.Contains(names, "UpdateQueueName") || !slices.Contains(names, "UpdateContactFlowContent") ||
		slices.Contains(names, "AssociateQueueEmailAddresses") || slices.Contains(names, "UpdateQueueOutboundEmailConfig") {
		t.Errorf("full queue: writes %q, want all but its email addresses restored", names)
	}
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
