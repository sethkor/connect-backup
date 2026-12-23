package connect_backup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// readHours backs up svc's instance into a new folder and gives the hours file's content
func readHours(t *testing.T, svc ConnectAPI) []byte {
	t.Helper()
	base := t.TempDir()
	cb := ConnectBackup{
		Svc:             svc,
		TheWriter:       &FileWriter{BasePath: base},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(base, testInstanceID, string(HoursOfOperation), "example-hours"+jsonExtn))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestBackupHoursReadBack backs up the fake instance and reads back the hours file, which holds the hours, every page
// of their overrides and every page of their child hours
func TestBackupHoursReadBack(t *testing.T) {
	var got hoursBackup
	if err := decodeBackup(readHours(t, &fakeConnect{}), &got); err != nil {
		t.Fatal(err)
	}
	if got.HoursOfOperation == nil || aws.ToString(got.HoursOfOperation.HoursOfOperationId) != testHoursID {
		t.Errorf("hours = %s, want ID %q", dump(reflect.ValueOf(got.HoursOfOperation)), testHoursID)
	}
	if want := slices.Concat(testHoursOverridePages()...); !reflect.DeepEqual(got.Overrides, want) {
		t.Errorf("overrides read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got.Overrides)), dump(reflect.ValueOf(want)))
	}
	if want := slices.Concat(testChildHoursPages()...); !reflect.DeepEqual(got.ChildHours, want) {
		t.Errorf("child hours read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got.ChildHours)), dump(reflect.ValueOf(want)))
	}
}

// noOverridesOrChildren is the fake instance with hours that have no overrides and no child hours
type noOverridesOrChildren struct{ *fakeConnect }

func (noOverridesOrChildren) ListHoursOfOperationOverrides(context.Context, *connect.ListHoursOfOperationOverridesInput, ...func(*connect.Options)) (*connect.ListHoursOfOperationOverridesOutput, error) {
	return &connect.ListHoursOfOperationOverridesOutput{}, nil
}

func (noOverridesOrChildren) ListChildHoursOfOperations(context.Context, *connect.ListChildHoursOfOperationsInput, ...func(*connect.Options)) (*connect.ListChildHoursOfOperationsOutput, error) {
	return &connect.ListChildHoursOfOperationsOutput{}, nil
}

// TestBackupHoursEmptyLists checks hours with no overrides or child hours are written with both lists empty, "[]", not
// left out, so a restore can tell them from a file that left them out
func TestBackupHoursEmptyLists(t *testing.T) {
	data := string(readHours(t, noOverridesOrChildren{&fakeConnect{}}))
	for _, want := range []string{`"Overrides":[]`, `"ChildHours":[]`} {
		if !strings.Contains(data, want) {
			t.Errorf("hours file %s has no %s", data, want)
		}
	}
}

// TestBackupHoursNoAnswer checks a describe that answers without hours fails them, counted as failed and written
// nowhere, and the backup goes on with everything else
func TestBackupHoursNoAnswer(t *testing.T) {
	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             &fakeConnect{noHours: true},
		TheWriter:       &FileWriter{BasePath: out},
		RawFlow:         true,
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	if err := cb.Backup(context.Background()); err == nil {
		t.Fatal("Backup() = nil, want the failure")
	}
	if cb.tally.failed[HoursOfOperation] != 1 || cb.tally.skipped[HoursOfOperation] != 0 {
		t.Errorf("%s: %d failed, %d skipped, want 1 and 0",
			HoursOfOperation, cb.tally.failed[HoursOfOperation], cb.tally.skipped[HoursOfOperation])
	}
	if got, want := listFiles(t, out), goldenWithout(t, string(HoursOfOperation)+"/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// restoreHoursInto restores the hours file data, in place, into dst
func restoreHoursInto(t *testing.T, data []byte, dst *fakeConnect) error {
	t.Helper()
	source := filepath.Join(t.TempDir(), "example-hours"+jsonExtn)
	if err := os.WriteFile(source, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: HoursOfOperation,
		ConnectSvc: dst}
	return cr.Restore(context.Background())
}

// driftedHours is the fake instance's hours after they drifted from the backup: an override changed, one deleted and one
// added, a parent added, and its children swapped for another
func driftedHours() *fakeHours {
	changed := slices.Concat(testHoursOverridePages()...)[0]
	changed.Description = aws.String("changed since the backup")
	extra := types.HoursOfOperationOverride{
		HoursOfOperationOverrideId: aws.String(testExtraOverrideID), HoursOfOperationId: aws.String(testHoursID),
		Name: aws.String("example-extra"), EffectiveFrom: aws.String("2099-01-01"), EffectiveTill: aws.String("2099-01-01"),
		OverrideType: types.OverrideTypeClosed,
	}
	return &fakeHours{
		hours: &types.HoursOfOperation{
			HoursOfOperationId: aws.String(testHoursID), Name: aws.String("example-hours"),
			ParentHoursOfOperations: []types.HoursOfOperationsIdentifier{{Id: aws.String(testParentHoursID)}},
		},
		overrides: [][]types.HoursOfOperationOverride{{extra}, {changed}},
		children:  [][]types.HoursOfOperationsIdentifier{{{Id: aws.String(testOtherChildID)}}},
	}
}

// TestRestoreHoursInPlace restores the fake instance's hours over driftedHours. The restore must put back exactly the
// backup's overrides, parents and children, and leave alone what already matches.
func TestRestoreHoursInPlace(t *testing.T) {
	data := readHours(t, &fakeConnect{})
	backedUp := slices.Concat(testHoursOverridePages()...)
	dst := &fakeConnect{hoursFake: driftedHours()}
	if err := restoreHoursInto(t, data, dst); err != nil {
		t.Fatal(err)
	}

	id, in := aws.String(testHoursID), aws.String(testInstanceID)
	update := func(o types.HoursOfOperationOverride) *connect.UpdateHoursOfOperationOverrideInput {
		return &connect.UpdateHoursOfOperationOverrideInput{
			HoursOfOperationId: id, HoursOfOperationOverrideId: o.HoursOfOperationOverrideId, InstanceId: in,
			Config: o.Config, Description: o.Description, EffectiveFrom: o.EffectiveFrom, EffectiveTill: o.EffectiveTill,
			Name: o.Name, OverrideType: o.OverrideType,
		}
	}
	o2 := backedUp[1]
	want := []interface{}{
		&connect.UpdateHoursOfOperationInput{HoursOfOperationId: id, InstanceId: in, Name: aws.String("example-hours"),
			TimeZone: aws.String("UTC")},
		&connect.DeleteHoursOfOperationOverrideInput{HoursOfOperationId: id,
			HoursOfOperationOverrideId: aws.String(testExtraOverrideID), InstanceId: in},
		update(backedUp[0]),
		&connect.CreateHoursOfOperationOverrideInput{Config: o2.Config, EffectiveFrom: o2.EffectiveFrom,
			EffectiveTill: o2.EffectiveTill, HoursOfOperationId: id, InstanceId: in, Name: o2.Name,
			OverrideType: o2.OverrideType},
		&connect.DisassociateHoursOfOperationsInput{HoursOfOperationId: id, InstanceId: in,
			ParentHoursOfOperationIds: []string{testParentHoursID}},
		&connect.DisassociateHoursOfOperationsInput{HoursOfOperationId: aws.String(testOtherChildID), InstanceId: in,
			ParentHoursOfOperationIds: []string{testHoursID}},
		&connect.AssociateHoursOfOperationsInput{HoursOfOperationId: aws.String(testChildHoursID), InstanceId: in,
			ParentHoursOfOperationConfigs: []types.ParentHoursOfOperationConfig{{HoursOfOperationId: id}}},
		&connect.AssociateHoursOfOperationsInput{HoursOfOperationId: aws.String(testChildHours2ID), InstanceId: in,
			ParentHoursOfOperationConfigs: []types.ParentHoursOfOperationConfig{{HoursOfOperationId: id}}},
	}
	if !reflect.DeepEqual(dst.calls, want) {
		t.Errorf("restore calls\ngot:  %s\nwant: %s", describeCalls(dst.calls), describeCalls(want))
	}
}

// TestRestoreHoursUnchanged restores hours over themselves: only the hours update is sent, no override, parent or
// child call
func TestRestoreHoursUnchanged(t *testing.T) {
	dst := &fakeConnect{}
	if err := restoreHoursInto(t, readHours(t, &fakeConnect{}), dst); err != nil {
		t.Fatal(err)
	}
	if len(dst.calls) != 1 {
		t.Errorf("restore calls %s, want only the hours update", describeCalls(dst.calls))
	} else if _, ok := dst.calls[0].(*connect.UpdateHoursOfOperationInput); !ok {
		t.Errorf("restore calls %s, want only the hours update", describeCalls(dst.calls))
	}
}

// TestRestoreHoursRefusesOldOrBrokenFiles checks an hours file from before v0.6.0 (the hours alone, at the top), one
// missing either list, or one with no hours ID is refused before any call
func TestRestoreHoursRefusesOldOrBrokenFiles(t *testing.T) {
	for name, data := range map[string]string{
		"before v0.6.0":    `{"HoursOfOperationId":"` + testHoursID + `","Name":"example-hours","TimeZone":"UTC"}`,
		"no overrides":     `{"HoursOfOperation":{"HoursOfOperationId":"` + testHoursID + `"},"ChildHours":[]}`,
		"no child hours":   `{"HoursOfOperation":{"HoursOfOperationId":"` + testHoursID + `"},"Overrides":[]}`,
		"no hours ID":      `{"HoursOfOperation":{"Name":"example-hours"},"Overrides":[],"ChildHours":[]}`,
		"not hours at all": `[]`,
	} {
		t.Run(name, func(t *testing.T) {
			dst := &fakeConnect{}
			if err := restoreHoursInto(t, []byte(data), dst); err == nil {
				t.Error("Restore() = nil, want an error")
			}
			if len(dst.calls) != 0 {
				t.Errorf("calls %s, want none", describeCalls(dst.calls))
			}
		})
	}
}

// TestRestoreHoursStopsAtFailure checks a failed override update stops the restore with an error naming the override,
// before the parents and children are touched
func TestRestoreHoursStopsAtFailure(t *testing.T) {
	changed := slices.Concat(testHoursOverridePages()...)
	changed[0].Description = aws.String("changed since the backup")
	dst := &fakeConnect{
		errs:      map[string]error{"UpdateHoursOfOperationOverride": errors.New("throttled")},
		hoursFake: &fakeHours{overrides: [][]types.HoursOfOperationOverride{changed}},
	}
	err := restoreHoursInto(t, readHours(t, &fakeConnect{}), dst)
	if err == nil || !strings.Contains(err.Error(), "example-closure") {
		t.Errorf("Restore() = %v, want an error naming override example-closure", err)
	}
	if n := len(dst.calls); n != 2 {
		t.Errorf("calls %s, want the hours update and the failed override update", describeCalls(dst.calls))
	}
}

// TestRestoreHoursEachFailure checks a failure of a call that changes hours, in place over driftedHours and with --create,
// stops the restore there, saying what it was doing: each such call but adding a parent, and updating an override
// (TestRestoreHoursStopsAtFailure). So does a describe that answers with no hours.
func TestRestoreHoursEachFailure(t *testing.T) {
	data := readHours(t, &fakeConnect{})
	for _, tt := range []struct {
		name, call, create string // create is --create's name, "" in place
		noHours            bool
		noParent           bool // the instance's hours have no parent to remove, so a child is the first removed
		calls              int  // made, the failed one included
		want               string
	}{
		{name: "update the hours", call: "UpdateHoursOfOperation", calls: 1, want: "update hours of operation:"},
		{name: "delete an override", call: "DeleteHoursOfOperationOverride", calls: 2, want: `delete hours of operation override "example-extra"`},
		{name: "make an override", call: "CreateHoursOfOperationOverride", calls: 4, want: "create hours of operation override"},
		{name: "no hours in the answer", noHours: true, calls: 4, want: "no hours of operation in the answer"},
		{name: "remove a parent", call: "DisassociateHoursOfOperations", calls: 5, want: "remove parent hours"},
		{name: "remove a child", call: "DisassociateHoursOfOperations", noParent: true, calls: 5, want: "remove child hours"},
		{name: "add a child", call: "AssociateHoursOfOperations", calls: 7, want: "add child hours"},
		{name: "make hours", call: "CreateHoursOfOperation", create: "example-copy", calls: 1, want: "create hours of operation:"},
		{name: "make new hours' override", call: "CreateHoursOfOperationOverride", create: "example-copy", calls: 2,
			want: "create hours of operation override"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "example-hours"+jsonExtn)
			if err := os.WriteFile(source, data, 0o600); err != nil {
				t.Fatal(err)
			}
			dst := &fakeConnect{hoursFake: driftedHours(), noHours: tt.noHours}
			if tt.noParent {
				dst.hoursFake.hours.ParentHoursOfOperations = nil
			}
			if tt.call != "" {
				dst.errs = map[string]error{tt.call: errBoom}
			}
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: HoursOfOperation,
				NewName: tt.create, ConnectSvc: dst}
			err := cr.Restore(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.want) || tt.call != "" && !errors.Is(err, errBoom) {
				t.Errorf("Restore() = %v, want %q in it", err, tt.want)
			}
			if len(dst.calls) != tt.calls {
				t.Errorf("calls %s, want %d", describeCalls(dst.calls), tt.calls)
			}
		})
	}
}

// TestRestoreHoursMatchesOverridesByName checks an override with the backup's name but another ID (as one an earlier
// restore made again has) is updated in place, not deleted and made again
func TestRestoreHoursMatchesOverridesByName(t *testing.T) {
	remade := slices.Concat(testHoursOverridePages()...)
	remade[0].HoursOfOperationOverrideId = aws.String(testExtraOverrideID)
	remade[0].Description = aws.String("changed since the backup")
	dst := &fakeConnect{hoursFake: &fakeHours{overrides: [][]types.HoursOfOperationOverride{remade}}}
	if err := restoreHoursInto(t, readHours(t, &fakeConnect{}), dst); err != nil {
		t.Fatal(err)
	}
	o := testHoursOverridePages()[0][0]
	want := &connect.UpdateHoursOfOperationOverrideInput{
		HoursOfOperationId: aws.String(testHoursID), HoursOfOperationOverrideId: aws.String(testExtraOverrideID),
		InstanceId: aws.String(testInstanceID), Config: o.Config, Description: o.Description,
		EffectiveFrom: o.EffectiveFrom, EffectiveTill: o.EffectiveTill, Name: o.Name, OverrideType: o.OverrideType,
	}
	if len(dst.calls) != 2 || !reflect.DeepEqual(dst.calls[1], want) {
		t.Errorf("restore calls %s\nwant the hours update, then %s", describeCalls(dst.calls), describeCalls([]interface{}{want}))
	}
}

// TestRestoreHoursEmptyRecurrence checks an override Connect listed with an empty RecurrenceConfig, as it lists one
// that doesn't recur, is sent back without one: Connect refuses a RecurrenceConfig with no RecurrencePattern
func TestRestoreHoursEmptyRecurrence(t *testing.T) {
	listed := slices.Concat(testHoursOverridePages()...)
	for i := range listed {
		listed[i].RecurrenceConfig = &types.RecurrenceConfig{}
	}
	data := readHours(t, &fakeConnect{hoursFake: &fakeHours{overrides: [][]types.HoursOfOperationOverride{listed}}})

	// In place over the same overrides, one changed: only that one is updated, with no RecurrenceConfig
	changed := slices.Clone(listed)
	changed[0].Description = aws.String("changed since the backup")
	dst := &fakeConnect{hoursFake: &fakeHours{overrides: [][]types.HoursOfOperationOverride{changed}}}
	if err := restoreHoursInto(t, data, dst); err != nil {
		t.Fatal(err)
	}
	if len(dst.calls) != 2 {
		t.Fatalf("restore calls %s, want the hours update and one override update", describeCalls(dst.calls))
	}
	if in, ok := dst.calls[1].(*connect.UpdateHoursOfOperationOverrideInput); !ok || in.RecurrenceConfig != nil {
		t.Errorf("override update %s, want one with no RecurrenceConfig", describeCalls(dst.calls[1:]))
	}

	// Made again where it's gone: no RecurrenceConfig either
	dst = &fakeConnect{hoursFake: &fakeHours{overrides: [][]types.HoursOfOperationOverride{}}}
	if err := restoreHoursInto(t, data, dst); err != nil {
		t.Fatal(err)
	}
	for _, c := range dst.calls[1:] {
		if in, ok := c.(*connect.CreateHoursOfOperationOverrideInput); !ok || in.RecurrenceConfig != nil {
			t.Errorf("call %s, want an override create with no RecurrenceConfig", describeCalls([]interface{}{c}))
		}
	}
	if len(dst.calls) != 1+len(listed) {
		t.Errorf("restore calls %s, want the hours update and %d creates", describeCalls(dst.calls), len(listed))
	}
}

// TestRestoreHoursCreateLeavesChildren makes new hours in an instance that lacks the backed-up hours' child: a copy has
// no children, so the child isn't looked for
func TestRestoreHoursCreateLeavesChildren(t *testing.T) {
	source := filepath.Join(backupWithReferences(t), string(HoursOfOperation), "example-hours.json")
	target := &fakeTarget{objects: map[ConnectElement][]objectRef{}}
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: HoursOfOperation,
		NewName: "example-copy", ConnectSvc: target}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if names := target.writeNames(); len(names) == 0 || names[0] != "CreateHoursOfOperation" {
		t.Errorf("calls %q, want the hours made", names)
	}
	// In place the child is needed
	target = targetFrom(t, HoursOfOperation)
	target.objects[HoursOfOperation] = target.objects[HoursOfOperation][:1]
	cr = ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: source, Element: HoursOfOperation, ConnectSvc: target}
	if err := cr.Restore(context.Background()); !errors.Is(err, ErrUnmapped) || len(target.writes) != 0 {
		t.Errorf("Restore() = %v with calls %q, want the missing child refused before any", err, target.writeNames())
	}
}

// TestRestoreHoursPastOverrideRefused checks an override Connect refuses to make again, or to update, is passed over
// when it's over, and the parents and children are still restored; and that a refusal of one still to come, in the
// backup or in the instance, or of one that recurs, stops the restore before them, as does another error
func TestRestoreHoursPastOverrideRefused(t *testing.T) {
	const past, toCome = "2001-12-25", "2099-12-25"
	invalid := &types.InvalidParameterException{Message: aws.String("the dates are past")}
	for name, tt := range map[string]struct {
		till    string // the backed-up override's day
		now     string // the day of the same override in the instance, "" when it's gone
		recurs  string // which of the two recurs yearly: "backup", "instance" or "" for neither
		err     error
		wantErr bool
	}{
		"gone, past, refused":                      {past, "", "", invalid, false},
		"gone, to come, refused":                   {toCome, "", "", invalid, true},
		"gone, past, another error":                {past, "", "", errors.New("throttled"), true},
		"changed, past, refused":                   {past, past, "", invalid, false},
		"changed, moved later, refused":            {past, toCome, "", invalid, true},
		"changed, to come, refused":                {toCome, past, "", invalid, true},
		"changed, past, another error":             {past, past, "", errors.New("throttled"), true},
		"gone, past, recurs, refused":              {past, "", "backup", invalid, true},
		"changed, recurs in the backup, refused":   {past, past, "backup", invalid, true},
		"changed, recurs in the instance, refused": {past, past, "instance", invalid, true},
	} {
		t.Run(name, func(t *testing.T) {
			var b hoursBackup
			if err := json.Unmarshal(readHours(t, &fakeConnect{}), &b); err != nil {
				t.Fatal(err)
			}
			b.Overrides = b.Overrides[:1]
			b.Overrides[0].EffectiveFrom, b.Overrides[0].EffectiveTill = aws.String(tt.till), aws.String(tt.till)
			yearly := &types.RecurrenceConfig{RecurrencePattern: &types.RecurrencePattern{
				Frequency: types.RecurrenceFrequencyYearly, Interval: aws.Int32(1), ByMonth: []int32{12}, ByMonthDay: []int32{25},
			}}
			if tt.recurs == "backup" {
				b.Overrides[0].RecurrenceConfig = yearly
			}
			data, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			current := []types.HoursOfOperationOverride{}
			if tt.now != "" {
				o := b.Overrides[0]
				o.Description = aws.String("changed since the backup")
				o.EffectiveFrom, o.EffectiveTill = aws.String(tt.now), aws.String(tt.now)
				o.RecurrenceConfig = nil
				if tt.recurs == "instance" {
					o.RecurrenceConfig = yearly
				}
				current = append(current, o)
			}
			// A parent and a child the backup doesn't have, to be unlinked after the overrides
			dst := &fakeConnect{
				errs: map[string]error{"CreateHoursOfOperationOverride": tt.err, "UpdateHoursOfOperationOverride": tt.err},
				hoursFake: &fakeHours{
					hours: &types.HoursOfOperation{
						HoursOfOperationId: aws.String(testHoursID), Name: aws.String("example-hours"),
						ParentHoursOfOperations: []types.HoursOfOperationsIdentifier{{Id: aws.String(testParentHoursID)}},
					},
					overrides: [][]types.HoursOfOperationOverride{current},
					children:  [][]types.HoursOfOperationsIdentifier{{{Id: aws.String(testOtherChildID)}}},
				},
			}
			err = restoreHoursInto(t, data, dst)
			if (err != nil) != tt.wantErr {
				t.Errorf("Restore() = %v, want an error: %t", err, tt.wantErr)
			}
			unlinked := 0
			for _, c := range dst.calls {
				if _, ok := c.(*connect.DisassociateHoursOfOperationsInput); ok {
					unlinked++
				}
			}
			want := 2
			if tt.wantErr {
				want = 0
			}
			if unlinked != want {
				t.Errorf("calls %s, want %d hours unlinked", describeCalls(dst.calls), want)
			}
		})
	}
}

func TestOverridePast(t *testing.T) {
	now := time.Date(2026, 6, 10, 13, 0, 0, 0, time.UTC)
	for till, want := range map[string]bool{"2026-06-08": true, "2026-06-09": true, "2026-06-10": false, "2026-06-11": false,
		"": false, "soon": false} {
		if got := overridePast(types.HoursOfOperationOverride{EffectiveTill: aws.String(till)}, now); got != want {
			t.Errorf("overridePast(%q) = %t, want %t", till, got, want)
		}
	}
	// Connect lists an override that doesn't recur with an empty RecurrenceConfig
	o := types.HoursOfOperationOverride{EffectiveTill: aws.String("2026-06-08"), RecurrenceConfig: &types.RecurrenceConfig{}}
	if !overridePast(o, now) {
		t.Error("overridePast = false for a past one with an empty RecurrenceConfig, want true")
	}
	o.RecurrenceConfig.RecurrencePattern = &types.RecurrencePattern{Frequency: types.RecurrenceFrequencyYearly}
	if overridePast(o, now) {
		t.Error("overridePast = true for one that recurs, want false")
	}
}
