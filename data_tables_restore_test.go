package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// secretValue is a table's value no output may hold
const secretValue = "Alex Example 0400"

// testTable is example-table as the backup writes it, changed by edit when it's set
func testTable(edit func(*dataTableBackup)) dataTableBackup {
	b := dataTableBackup{DataTable: testDataTables()[0], Attributes: slices.Concat(testDataTableAttributes()...),
		PrimaryValues: slices.Concat(testDataTablePrimaryValues()...), Values: slices.Concat(testDataTableValues()...)}
	if edit != nil {
		edit(&b)
	}
	return b
}

// setValue sets the value of "open" for the record whose key is site, "" for its default
func setValue(b *dataTableBackup, site, value string) {
	want := valueKey("open", nil)
	if site != "" {
		want = valueKey("open", sentPrimary(testRecord(site)))
	}
	for i := range b.Values {
		if v := &b.Values[i]; valueKey(*v.AttributeName, sentPrimary(v.PrimaryValues)) == want {
			v.Value = aws.String(value)
		}
	}
}

// writeTables writes a backup holding tables and nothing else, and gives its folder
func writeTables(t *testing.T, tables ...dataTableBackup) string {
	t.Helper()
	root := t.TempDir()
	write := func(name string, v any) {
		data, err := encodeBackup(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("common/instance.json", types.Instance{Id: aws.String(testInstanceID), Arn: aws.String(testInstanceArn)})
	for _, b := range tables {
		write("data-tables/"+safeFileName(*b.Name), b)
	}
	write("hours-of-operation/example-hours.json", testHoursFile())
	return root
}

// testHoursFile is the backed-up hours of operation an expression can name
func testHoursFile() any {
	return struct{ HoursOfOperation types.HoursOfOperation }{types.HoursOfOperation{HoursOfOperationId: aws.String(testHoursID),
		HoursOfOperationArn: aws.String(testInstanceArn + "/operating-hours/" + testHoursID), Name: aws.String("example-hours")}}
}

// restoreTable restores example-table of the backup at root into f, and gives what it logged and printed too
func restoreTable(t *testing.T, f *fakeTables, root string, edit func(*ConnectRestore)) (string, error) {
	t.Helper()
	logged := captureLog(t)
	var out bytes.Buffer
	cr := ConnectRestore{ConnectInstanceId: aws.String(f.id), Source: filepath.Join(root, "data-tables", "example-table.json"),
		Element: DataTables, ConnectSvc: f, Out: &out}
	if edit != nil {
		edit(&cr)
	}
	err := cr.Restore(context.Background())
	return logged.String() + out.String(), err
}

func withTableValues(cr *ConnectRestore) { cr.RestoreDataTableValues = true }

// sourceTables is the instance the backup came from, holding tables
func sourceTables(tables ...dataTableBackup) *fakeTables {
	f := &fakeTables{id: testInstanceID, errs: map[string]error{}}
	for _, b := range tables {
		f.tables = append(f.tables, &fakeTable{dataTableBackup: b, version: 1})
	}
	return f
}

// otherTable is example-table in the other instance: every ID its own
func otherTable(edit func(*dataTableBackup)) dataTableBackup {
	return testTable(func(b *dataTableBackup) {
		b.Id, b.Arn = aws.String(targetID(testDataTableID)), aws.String(targetInstanceArn+"/data-table/"+targetID(testDataTableID))
		for i := range b.Attributes {
			b.Attributes[i].AttributeId = aws.String(targetID(*b.Attributes[i].AttributeId))
		}
		if edit != nil {
			edit(b)
		}
	})
}

func otherTables(tables ...dataTableBackup) *fakeTables {
	f := sourceTables(tables...)
	f.id = targetInstanceID
	f.hours = []objectRef{{id: targetID(testHoursID), name: "example-hours"}}
	return f
}

// valueOf is the table's value of "open" for a record, "" being its default, and "(none)" when there's none
func valueOf(f *fakeTable, site string) string {
	v := types.DataTableValue{AttributeName: aws.String("open")}
	if site != "" {
		v.PrimaryValues = sentPrimary(testRecord(site))
	}
	if i := f.find(v); i >= 0 {
		return aws.ToString(f.Values[i].Value)
	}
	return "(none)"
}

func wantNames(t *testing.T, f *fakeTables, want ...string) {
	t.Helper()
	if got := f.writeNames(); !slices.Equal(got, want) {
		t.Errorf("writes %q, want %q", got, want)
	}
}

// TestRestoreDataTableUnchanged writes nothing to a table that's as backed up, its values included
func TestRestoreDataTableUnchanged(t *testing.T) {
	f := sourceTables(testTable(nil))
	out, err := restoreTable(t, f, writeTables(t, testTable(nil)), withTableValues)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, f)
	if want := "values: 0 to add, 0 to change and 3 the same; 0 that aren't in the backup"; !strings.Contains(out, want) {
		t.Errorf("output %q lacks %q", out, want)
	}
}

// TestRestoreDataTableDefinition puts a changed table's definition back in place: a renamed attribute found by its ID, a
// missing one made, one added since kept, a missing tag put back, and the values left
func TestRestoreDataTableDefinition(t *testing.T) {
	backup := testTable(func(b *dataTableBackup) {
		b.Attributes = append(b.Attributes, types.DataTableAttribute{AttributeId: aws.String("gone"), Name: aws.String("notes"),
			ValueType: types.DataTableAttributeValueTypeText})
	})
	f := sourceTables(testTable(func(b *dataTableBackup) {
		b.Description, b.Tags = aws.String("changed"), map[string]string{"other": "kept"}
		b.Attributes[1].Name = aws.String("is-open")
		b.Attributes = append(b.Attributes, types.DataTableAttribute{AttributeId: aws.String("new"), Name: aws.String("added"),
			ValueType: types.DataTableAttributeValueTypeText})
		setValue(b, "north", "no")
	}))
	out, err := restoreTable(t, f, writeTables(t, backup), nil)
	if err != nil {
		t.Fatal(err)
	}
	in, id := aws.String(testInstanceID), aws.String(testDataTableID)
	open := testDataTableAttributes()[1][0]
	want := []any{
		&connect.UpdateDataTableMetadataInput{InstanceId: in, DataTableId: id, Name: aws.String("example-table"),
			Description: aws.String("example table description"), TimeZone: aws.String("Etc/UTC"), ValueLockLevel: types.DataTableLockLevelNone},
		&connect.UpdateDataTableAttributeInput{InstanceId: in, DataTableId: id, AttributeName: aws.String("is-open"), Name: open.Name,
			ValueType: open.ValueType, Validation: open.Validation},
		&connect.CreateDataTableAttributeInput{InstanceId: in, DataTableId: id, Name: aws.String("notes"),
			ValueType: types.DataTableAttributeValueTypeText},
		&connect.TagResourceInput{ResourceArn: aws.String(testInstanceArn + "/data-table/" + testDataTableID),
			Tags: map[string]string{"team": "example"}},
	}
	if got := describeCalls(f.writes); got != describeCalls(want) {
		t.Errorf("writes\ngot:  %s\nwant: %s", got, describeCalls(want))
	}
	for _, s := range []string{`attribute "added" isn't in the backup, and is kept`, "the backup's 3 values aren't restored", "--data-table-values"} {
		if !strings.Contains(out, s) {
			t.Errorf("output %q lacks %q", out, s)
		}
	}
	if got := f.tables[0].Values[1].Value; *got != "no" {
		t.Errorf("a value was restored without being asked for: %s", *got)
	}
}

// TestRestoreDataTableCreate makes a table under a new name, its primary attribute first whatever the backup's order,
// and its values, an attribute's default among them, only when asked to
func TestRestoreDataTableCreate(t *testing.T) {
	root := writeTables(t, testTable(func(b *dataTableBackup) { slices.Reverse(b.Attributes) }))
	for _, values := range []bool{false, true} {
		f := sourceTables(testTable(nil))
		if _, err := restoreTable(t, f, root, func(cr *ConnectRestore) {
			cr.NewName, cr.RestoreDataTableValues = "copy", values
		}); err != nil {
			t.Fatal(err)
		}
		want := []string{"CreateDataTable", "CreateDataTableAttribute", "CreateDataTableAttribute"}
		if values {
			want = append(want, "BatchCreateDataTableValue")
		}
		wantNames(t, f, want...)
		made := f.tables[1]
		if *made.Name != "copy" || made.Status != types.DataTableStatusPublished || made.Tags["team"] != "example" ||
			!made.Attributes[0].Primary {
			t.Errorf("made %+v with attributes %+v", made.DataTable, made.Attributes)
		}
		for site, value := range map[string]string{"": "no", "north": "yes", "south": "no"} {
			if !values {
				value = "(none)"
			}
			if got := valueOf(made, site); got != value {
				t.Errorf("values %v: record %q has %q, want %q", values, site, got, value)
			}
		}
	}
}

// TestRestoreDataTableCreatePartial says the table is made when one of its attributes can't be
func TestRestoreDataTableCreatePartial(t *testing.T) {
	f := sourceTables()
	f.errs["CreateDataTableAttribute"] = errBoom
	_, err := restoreTable(t, f, writeTables(t, testTable(nil)), func(cr *ConnectRestore) { cr.NewName = "copy" })
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "is made, but not all its attributes") ||
		!strings.Contains(err.Error(), retryCreate) {
		t.Errorf("Restore() = %v, want it to say the table is made, and how to try again", err)
	}

	// Made whole, but not its values: restoring without --create would overwrite the table that was backed up
	f = sourceTables()
	f.errs["BatchCreateDataTableValue"] = &types.InvalidRequestException{Message: aws.String("refused")}
	_, err = restoreTable(t, f, writeTables(t, testTable(nil)), func(cr *ConnectRestore) {
		cr.RestoreDataTableValues, cr.NewName = true, "copy"
	})
	if !errors.Is(err, errValues) || !strings.Contains(err.Error(), retryCreate) {
		t.Errorf("Restore() = %v, want the values' failure, and how to try again", err)
	}
}

// changedTables is an instance whose table lacks a value of the backup's, has one that differs (the default) and has one
// added since
func changedTables() *fakeTables {
	return sourceTables(testTable(func(b *dataTableBackup) {
		b.Values = slices.Delete(b.Values, 1, 2) // north's
		setValue(b, "", "yes")
		b.Values = append(b.Values, types.DataTableValueSummary{AttributeName: aws.String("open"), PrimaryValues: testRecord("east"),
			Value: aws.String(secretValue)})
	}))
}

// TestRestoreDataTableValues adds the missing value and changes the one that differs, keeps the one added since, and does
// nothing the second time. No value is printed or logged.
func TestRestoreDataTableValues(t *testing.T) {
	f := changedTables()
	root := writeTables(t, testTable(func(b *dataTableBackup) { setValue(b, "north", secretValue) }))
	out, err := restoreTable(t, f, root, withTableValues)
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, f, "BatchUpdateDataTableValue", "BatchCreateDataTableValue")
	if in := f.writes[0].(*connect.BatchUpdateDataTableValueInput); len(in.Values) != 1 || in.Values[0].PrimaryValues != nil ||
		in.Values[0].LockVersion == nil {
		t.Errorf("changed %s, want the default alone, with its lock version", describeCalls([]any{in}))
	}
	for site, want := range map[string]string{"": "no", "north": secretValue, "south": "no", "east": secretValue} {
		if got := valueOf(f.tables[0], site); got != want {
			t.Errorf("record %q has %q, want %q", site, got, want)
		}
	}
	if want := "values: 1 to add, 1 to change and 1 the same; 1 that aren't in the backup"; !strings.Contains(out, want) {
		t.Errorf("output %q lacks %q", out, want)
	}
	if strings.Contains(out, secretValue) {
		t.Errorf("output holds a value: %q", out)
	}
	f.writes = nil
	if _, err := restoreTable(t, f, root, withTableValues); err != nil {
		t.Fatal(err)
	}
	wantNames(t, f)
}

// TestRestoreDataTableValuesDryRun prints how many values it would add and change, and neither writes nor shows any
func TestRestoreDataTableValuesDryRun(t *testing.T) {
	f := changedTables()
	out, err := restoreTable(t, f, writeTables(t, testTable(func(b *dataTableBackup) { setValue(b, "north", secretValue) })),
		func(cr *ConnectRestore) { cr.RestoreDataTableValues, cr.DryRun = true, true })
	if err != nil {
		t.Fatal(err)
	}
	wantNames(t, f)
	for _, want := range []string{"values: 1 to add, 1 to change", "would call BatchUpdateDataTableValue", `"Values":"(1, not shown)"`} {
		if !strings.Contains(out, want) {
			t.Errorf("output %q lacks %q", out, want)
		}
	}
	if strings.Contains(out, secretValue) || strings.Contains(out, "north") {
		t.Errorf("output holds a value: %q", out)
	}

	// A new table's attributes and values, none of which are there to read
	f = sourceTables()
	out, err = restoreTable(t, f, writeTables(t, testTable(nil)), func(cr *ConnectRestore) {
		cr.RestoreDataTableValues, cr.DryRun, cr.NewName = true, true, "copy"
	})
	if err != nil || !strings.Contains(out, "values: 3 to add") {
		t.Errorf("Restore() = %v, printing %q, want 3 to add", err, out)
	}
	wantNames(t, f)
}

// TestRestoreDataTableValueConflict doesn't overwrite a value somebody changes or adds once the restore has read them:
// each is a failure, named without its value, and the rest are restored
func TestRestoreDataTableValueConflict(t *testing.T) {
	backup := testTable(func(b *dataTableBackup) {
		b.ValueLockLevel = types.DataTableLockLevelValue
		setValue(b, "north", secretValue)
	})
	f := sourceTables(testTable(func(b *dataTableBackup) {
		b.ValueLockLevel = types.DataTableLockLevelValue
		for i := range b.Values {
			b.Values[i].LockVersion = &types.DataTableLockVersion{Value: aws.String("1")}
		}
		setValue(b, "", "old")
		setValue(b, "south", "old")
		b.Values = slices.Delete(b.Values, 1, 2) // north's
	}))
	f.before = func(update bool) {
		values := &f.tables[0].Values
		if update {
			(*values)[0].Value, (*values)[0].LockVersion = aws.String("theirs"), &types.DataTableLockVersion{Value: aws.String("2")}
		} else {
			*values = append(*values, types.DataTableValueSummary{AttributeName: aws.String("open"), PrimaryValues: testRecord("north"),
				Value: aws.String("theirs")})
		}
	}
	out, err := restoreTable(t, f, writeTables(t, backup), withTableValues)
	if !errors.Is(err, errValues) {
		t.Fatalf("Restore() = %v, want errValues", err)
	}
	for _, want := range []string{"2 of 3 values weren't restored", `the default of "open": refused, as it looks to have been changed`,
		`"open" of record record-1: refused`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error()+out, secretValue) {
		t.Errorf("a value is shown: %v %q", err, out)
	}
	for site, want := range map[string]string{"": "theirs", "north": "theirs", "south": "no"} {
		if got := valueOf(f.tables[0], site); got != want {
			t.Errorf("record %q has %q, want %q", site, got, want)
		}
	}
	wantNames(t, f, "BatchUpdateDataTableValue", "BatchCreateDataTableValue")
}

// manyValues is a table of n records, each holding value, with one lock version for the whole table
func manyValues(n int, value string) dataTableBackup {
	return testTable(func(b *dataTableBackup) {
		b.ValueLockLevel = types.DataTableLockLevelDataTable
		b.PrimaryValues, b.Values = nil, nil
		for i := range n {
			record, id := testRecord(fmt.Sprintf("site %d", i)), aws.String(fmt.Sprintf("record-%d", i))
			b.PrimaryValues = append(b.PrimaryValues, types.RecordPrimaryValue{PrimaryValues: record, RecordId: id})
			b.Values = append(b.Values, types.DataTableValueSummary{AttributeName: aws.String("open"), PrimaryValues: record,
				RecordId: id, Value: aws.String(value)})
		}
	})
}

// TestRestoreDataTableValuesBatches changes more values than one call takes, in a table with one lock version: each call
// names the version the one before moved it to, and a change by somebody else in between still conflicts
func TestRestoreDataTableValuesBatches(t *testing.T) {
	const n = 2*tableValueBatch + 1
	root := writeTables(t, manyValues(n, "yes"))
	f := sourceTables(manyValues(n, "no"))
	if _, err := restoreTable(t, f, root, withTableValues); err != nil {
		t.Fatal(err)
	}
	wantNames(t, f, "BatchUpdateDataTableValue", "BatchUpdateDataTableValue", "BatchUpdateDataTableValue")
	for i := range n {
		if got := valueOf(f.tables[0], fmt.Sprintf("site %d", i)); got != "yes" {
			t.Errorf("site %d has %q, want yes", i, got)
		}
	}

	f = sourceTables(manyValues(n, "no"))
	calls := 0
	f.before = func(bool) {
		if calls++; calls == 2 {
			f.tables[0].version++
		}
	}
	_, err := restoreTable(t, f, root, withTableValues)
	if want := fmt.Sprintf("%d of %d values weren't restored", tableValueBatch+1, n); err == nil || !strings.Contains(err.Error(), want) ||
		!strings.Contains(err.Error(), fmt.Sprintf("and %d more", tableValueBatch+1-10)) {
		t.Errorf("Restore() = %v, want %q, with the rest counted", err, want)
	}
}

// TestRestoreDataTableValuesFail counts as failed a value the answer leaves out and those of a call that fails, without
// Connect's message, which can quote a value; only a denied call stops the rest
func TestRestoreDataTableValuesFail(t *testing.T) {
	root := writeTables(t, testTable(func(b *dataTableBackup) { setValue(b, "north", secretValue) }))
	f := changedTables()
	f.silent = map[string]bool{"open": true}
	if _, err := restoreTable(t, f, root, withTableValues); err == nil ||
		strings.Count(err.Error(), "Connect didn't say it was written") != 2 {
		t.Errorf("no answer for the values: Restore() = %v, want both named", err)
	}

	for refusal, calls := range map[error]int{
		&types.InvalidRequestException{Message: aws.String("bad value " + secretValue)}:    2,
		&types.AccessDeniedException{Message: aws.String("not authorised " + secretValue)}: 1,
	} {
		f := changedTables()
		f.errs["BatchUpdateDataTableValue"] = refusal
		out, err := restoreTable(t, f, root, withTableValues)
		if !errors.Is(err, refusal) || strings.Contains(err.Error()+out, secretValue) {
			t.Errorf("Restore() = %v, want it to wrap %T, without its message", err, refusal)
		}
		if len(f.writes) != calls {
			t.Errorf("%T: writes %q, want %d", refusal, f.writeNames(), calls)
		}
	}
}

// TestRestoreDataTableDenied returns a definition call that's denied, and reads everything before the first write
func TestRestoreDataTableDenied(t *testing.T) {
	denied := &types.AccessDeniedException{Message: aws.String("not authorised")}
	root := writeTables(t, testTable(nil))
	for call, writes := range map[string]int{"DescribeDataTable": 0, "ListDataTableAttributes": 0, "UpdateDataTableMetadata": 1} {
		f := sourceTables(testTable(func(b *dataTableBackup) { b.Description = aws.String("changed") }))
		f.errs[call] = denied
		if _, err := restoreTable(t, f, root, nil); !errors.Is(err, denied) || len(f.writes) != writes {
			t.Errorf("%s denied: Restore() = %v with writes %q, want it returned and %d", call, err, f.writeNames(), writes)
		}
	}
}

// TestRestoreDataTableIntoAnotherInstance maps what the values refer to, by ARN or in an expression by ID, a record's
// primary value included
func TestRestoreDataTableIntoAnotherInstance(t *testing.T) {
	table := testInstanceArn + "/data-table/" + testDataTableID
	root := writeTables(t, testTable(func(b *dataTableBackup) {
		setValue(b, "", `=XLOOKUP("`+testDataTableID+`:$LATEST", "x") + hoop( '`+testHoursID+`') + ALOOKUP("`+table+`","y")`)
		setValue(b, "south", testInstanceArn+"/operating-hours/"+testHoursID)
		b.Values[1].PrimaryValues[0].Value = aws.String(table)
	}))
	f := otherTables(otherTable(nil))
	if _, err := restoreTable(t, f, root, func(cr *ConnectRestore) {
		cr.RestoreDataTableValues, cr.IntoAnotherInstance = true, true
	}); err != nil {
		t.Fatal(err)
	}
	mapped := targetInstanceArn + "/data-table/" + targetID(testDataTableID)
	for site, want := range map[string]string{
		"": `=XLOOKUP("` + targetID(testDataTableID) + `:$LATEST", "x") + hoop( '` + targetID(testHoursID) + `') + ALOOKUP("` +
			mapped + `","y")`,
		mapped:  "yes",
		"south": targetInstanceArn + "/operating-hours/" + targetID(testHoursID),
	} {
		if got := valueOf(f.tables[0], site); got != want {
			t.Errorf("record %q has %q, want %q", site, got, want)
		}
	}
}

// TestRestoreDataTableUnmapped refuses, before any write, a value naming what the other instance doesn't have, or that
// can't be told, without showing the value
func TestRestoreDataTableUnmapped(t *testing.T) {
	for _, value := range []string{testInstanceArn + "/operating-hours/" + testHoursID, `=HOOP("` + testHoursID + `")`,
		"=XLOOKUP(" + secretValue + ")"} {
		root := writeTables(t, testTable(func(b *dataTableBackup) {
			b.Description = aws.String("changed")
			setValue(b, "north", value)
		}))
		f := otherTables(otherTable(nil))
		f.hours = nil
		out, err := restoreTable(t, f, root, func(cr *ConnectRestore) {
			cr.RestoreDataTableValues, cr.IntoAnotherInstance = true, true
		})
		if !errors.Is(err, ErrUnmapped) || !strings.Contains(err.Error(), "record-1") {
			t.Errorf("Restore() = %v, want ErrUnmapped naming the record", err)
		} else if s := err.Error() + out; strings.Contains(s, testHoursID) || strings.Contains(s, secretValue) {
			t.Errorf("the value is shown: %q", s)
		}
		wantNames(t, f)
	}
}

// TestRestoreDataTableLookupDenied shows neither the value nor the name of what it refers to when that can't be looked up,
// nor, in a dry run, when it can
func TestRestoreDataTableLookupDenied(t *testing.T) {
	root := writeTables(t, testTable(func(b *dataTableBackup) { setValue(b, "north", testInstanceArn+"/operating-hours/"+testHoursID) }))
	for _, denied := range []error{&types.AccessDeniedException{Message: aws.String("not authorised")}, nil} {
		f := otherTables(otherTable(nil))
		if denied != nil {
			f.errs["ListHoursOfOperations"] = denied
		}
		out, err := restoreTable(t, f, root, func(cr *ConnectRestore) {
			cr.RestoreDataTableValues, cr.IntoAnotherInstance, cr.DryRun = true, true, true
		})
		if !errors.Is(err, denied) {
			t.Errorf("Restore() = %v, want %v", err, denied)
		}
		if err != nil {
			if !strings.Contains(err.Error(), "record-1") || !strings.Contains(err.Error(), "AccessDeniedException") {
				t.Errorf("Restore() = %v, want it to name the record and the refusal", err)
			}
			out += err.Error()
		}
		if strings.Contains(out, testHoursID) || strings.Contains(out, "example-hours") {
			t.Errorf("what the value refers to is shown: %q", out)
		}
		wantNames(t, f)
	}
}

// TestRestoreDataTableNameTwice refuses a table the other instance has none of, or two of
func TestRestoreDataTableNameTwice(t *testing.T) {
	root := writeTables(t, testTable(nil))
	for _, f := range []*fakeTables{otherTables(), otherTables(otherTable(nil), otherTable(nil))} {
		if _, err := restoreTable(t, f, root, func(cr *ConnectRestore) { cr.IntoAnotherInstance = true }); !errors.Is(err, ErrUnmapped) {
			t.Errorf("%d tables: Restore() = %v, want ErrUnmapped", len(f.tables), err)
		}
		wantNames(t, f)
	}
}

// TestRestoreDataTableBadBackup refuses a backup whose attributes or values can't be told apart, or that lacks its
// values, and an instance whose records are keyed otherwise
func TestRestoreDataTableBadBackup(t *testing.T) {
	for want, edit := range map[string]func(*dataTableBackup){
		"more than one attribute":     func(b *dataTableBackup) { b.Attributes[1].Name = aws.String("SITE") },
		"more than once":              func(b *dataTableBackup) { b.Values = append(b.Values, b.Values[1]) },
		"couldn't be listed":          func(b *dataTableBackup) { b.Values = nil },
		"no AttributeName and Value":  func(b *dataTableBackup) { b.Values[0].Value = nil },
		"primary attributes in the i": func(b *dataTableBackup) { b.Attributes[1].Primary, b.Values = true, []types.DataTableValueSummary{} },
	} {
		f := sourceTables(testTable(nil))
		if want == "primary attributes in the i" {
			// Connect doesn't make the attribute primary while the table has values, which a dry run finds
			root := writeTables(t, testTable(edit))
			_, err := restoreTable(t, f, root, func(cr *ConnectRestore) { cr.RestoreDataTableValues, cr.DryRun = true, true })
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("Restore() = %v, want it to say %q", err, want)
			}
			continue
		}
		if _, err := restoreTable(t, f, writeTables(t, testTable(edit)), withTableValues); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Restore() = %v, want it to say %q", err, want)
		}
		wantNames(t, f)
	}
}

// TestTableValidation checks no rule the backup doesn't show set is sent, and that a numeric bound which may have been 0
// is warned of, and one the others rule out isn't
func TestTableValidation(t *testing.T) {
	if got := sentValidation(&types.Validation{Enum: &types.ValidationEnum{}}); got != nil {
		t.Errorf("sentValidation() of no rule = %+v, want nil", got)
	}
	if !sameValidation(nil, &types.Validation{}) || sameValidation(nil, &types.Validation{MaxLength: 1}) {
		t.Error("sameValidation() doesn't take no rules as no validation, or a rule as one")
	}
	number, text := types.DataTableAttributeValueTypeNumber, types.DataTableAttributeValueTypeText
	for _, tt := range []struct {
		kind types.DataTableAttributeValueType
		v    *types.Validation
		want string
	}{
		{number, nil, ""},
		{text, &types.Validation{}, ""},
		{number, &types.Validation{}, "no lower or upper bound"},
		{number, &types.Validation{Maximum: 9}, "no lower bound"},
		{number, &types.Validation{ExclusiveMinimum: -1}, "no upper bound"},
		{number, &types.Validation{Minimum: 1}, ""},
		{number, &types.Validation{Maximum: -1}, ""},
		{number, &types.Validation{Minimum: -1, Maximum: 1}, ""},
	} {
		var out bytes.Buffer
		warnZeroBounds(&mapper{out: &out}, "t", types.DataTableAttribute{Name: aws.String("a"), ValueType: tt.kind, Validation: tt.v})
		if got := out.String(); (got == "") != (tt.want == "") || !strings.Contains(got, tt.want) {
			t.Errorf("%s %+v: warned %q, want %q", tt.kind, tt.v, got, tt.want)
		}
	}
}

// restoreTableBackup restores a whole backup of tables
func restoreTableBackup(t *testing.T, f *fakeTables, root string, edit func(*ConnectRestore)) (string, error) {
	t.Helper()
	logged := captureLog(t)
	cr := ConnectRestore{ConnectInstanceId: aws.String(f.id), Source: root, ConnectSvc: f}
	edit(&cr)
	err := cr.RestoreBackup(context.Background())
	return logged.String(), err
}

// TestRestoreBackupDataTables restores the tables of a whole backup, without its hours, which the fake can't make:
// definitions alone by default, saying so, and with the values when asked to, a value that isn't written being passed
// over and one that can't be mapped refusing the restore
func TestRestoreBackupDataTables(t *testing.T) {
	tables := func(edit func(*dataTableBackup)) string {
		root := writeTables(t, testTable(edit))
		if err := os.RemoveAll(filepath.Join(root, "hours-of-operation")); err != nil {
			t.Fatal(err)
		}
		return root
	}
	root := tables(nil)
	f := changedTables()
	out, err := restoreTableBackup(t, f, root, func(*ConnectRestore) {})
	if err != nil || strings.Count(out, "3 values aren't restored") != 1 {
		t.Errorf("RestoreBackup() = %v, logging %q, want it to say once the values are left", err, out)
	}
	wantNames(t, f)

	if out, err = restoreTableBackup(t, f, root, withTableValues); err != nil || strings.Contains(out, "aren't restored") {
		t.Errorf("with values: RestoreBackup() = %v, logging %q", err, out)
	}
	wantNames(t, f, "BatchUpdateDataTableValue", "BatchCreateDataTableValue")

	f = otherTables()
	if _, err = restoreTableBackup(t, f, root, func(cr *ConnectRestore) {
		cr.RestoreDataTableValues, cr.IntoAnotherInstance, cr.CreateMissing = true, true, true
		cr.IncludeOlderFiles = true // the backup has no manifest
	}); err != nil {
		t.Fatal(err)
	}
	wantNames(t, f, "CreateDataTable", "CreateDataTableAttribute", "CreateDataTableAttribute", "BatchCreateDataTableValue")

	f = changedTables()
	f.silent = map[string]bool{"open": true}
	if _, err = restoreTableBackup(t, f, root, withTableValues); !errors.Is(err, ErrSkipped) || !strings.Contains(err.Error(), "2 of 2 values") {
		t.Errorf("values not written: RestoreBackup() = %v, want ErrSkipped counting them", err)
	}

	f = otherTables(otherTable(func(b *dataTableBackup) { b.Description = aws.String("changed") }))
	_, err = restoreTableBackup(t, f, tables(func(b *dataTableBackup) {
		setValue(b, "north", testInstanceArn+"/operating-hours/"+testHoursID)
	}), func(cr *ConnectRestore) { cr.RestoreDataTableValues, cr.IntoAnotherInstance = true, true })
	if !errors.Is(err, ErrUnmapped) {
		t.Errorf("a value naming missing hours: RestoreBackup() = %v, want ErrUnmapped", err)
	}
	wantNames(t, f)
}

// TestBareRecords checks only a record with a key and no value is counted: the defaults' record has no key, and is there
// without being made
func TestBareRecords(t *testing.T) {
	b := testTable(func(b *dataTableBackup) {
		b.PrimaryValues = append(b.PrimaryValues, types.RecordPrimaryValue{PrimaryValues: testRecord("east"), RecordId: aws.String("record-3")})
	})
	values := []tableValue{{record: "record-1"}, {record: "record-2"}}
	if got := bareRecords(b, values); got != 1 {
		t.Errorf("bareRecords() = %d, want 1", got)
	}
}
