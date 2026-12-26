package connect_backup

// The fakes a restore of data tables writes to: fakeTables, an instance whose tables change as they're written, and the
// calls fakeConnect and fakeTarget record

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// fakeTable is one table, as a backup holds it. version is its lock version, which a write of its values moves.
type fakeTable struct {
	dataTableBackup
	version int
}

// fakeTables is an instance, id, holding tables and hours of operation and nothing else. It embeds the interface, so any
// other call panics. It checks lock versions as Connect documents them for the levels DATA_TABLE and VALUE.
type fakeTables struct {
	ConnectAPI
	id     string
	tables []*fakeTable
	hours  []objectRef
	writes []any
	errs   map[string]error
	// before, when set, is called before each values call, to change a table as somebody else would
	before func(update bool)
	// silent holds the attributes whose values the fake neither writes nor answers for
	silent map[string]bool
	n      int
}

func (f *fakeTables) table(id *string) (*fakeTable, error) {
	for _, t := range f.tables {
		if aws.ToString(t.Id) == aws.ToString(id) {
			return t, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such data table")}
}

// write records a change, and gives its error
func (f *fakeTables) write(call string, in any) error {
	f.writes = append(f.writes, in)
	return f.errs[call]
}

func (f *fakeTables) writeNames() []string { return (&fakeTarget{writes: f.writes}).writeNames() }

func (f *fakeTables) made() *string {
	f.n++
	return aws.String(fmt.Sprintf("22222222-2222-2222-2222-%012d", f.n))
}

func (f *fakeTables) DescribeInstance(context.Context, *connect.DescribeInstanceInput, ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error) {
	return &connect.DescribeInstanceOutput{Instance: &types.Instance{Id: aws.String(targetInstanceID), Arn: aws.String(targetInstanceArn)}}, nil
}

func (f *fakeTables) ListHoursOfOperations(context.Context, *connect.ListHoursOfOperationsInput, ...func(*connect.Options)) (*connect.ListHoursOfOperationsOutput, error) {
	out := &connect.ListHoursOfOperationsOutput{}
	for _, h := range f.hours {
		out.HoursOfOperationSummaryList = append(out.HoursOfOperationSummaryList, types.HoursOfOperationSummary{
			Id: aws.String(h.id), Name: aws.String(h.name)})
	}
	return out, f.errs["ListHoursOfOperations"]
}

func (f *fakeTables) ListDataTables(_ context.Context, in *connect.ListDataTablesInput, _ ...func(*connect.Options)) (*connect.ListDataTablesOutput, error) {
	if err := checkEmailPage(in.MaxResults, 100); err != nil {
		return nil, err
	}
	out := &connect.ListDataTablesOutput{}
	for _, t := range f.tables {
		out.DataTableSummaryList = append(out.DataTableSummaryList, types.DataTableSummary{Id: t.Id, Arn: t.Arn, Name: t.Name})
	}
	return out, f.errs["ListDataTables"]
}

func (f *fakeTables) DescribeDataTable(_ context.Context, in *connect.DescribeDataTableInput, _ ...func(*connect.Options)) (*connect.DescribeDataTableOutput, error) {
	t, err := f.table(in.DataTableId)
	if err != nil {
		return nil, err
	}
	d := t.DataTable
	return &connect.DescribeDataTableOutput{DataTable: &d}, f.errs["DescribeDataTable"]
}

func (f *fakeTables) ListDataTableAttributes(_ context.Context, in *connect.ListDataTableAttributesInput, _ ...func(*connect.Options)) (*connect.ListDataTableAttributesOutput, error) {
	t, err := f.table(in.DataTableId)
	if err != nil {
		return nil, err
	}
	return &connect.ListDataTableAttributesOutput{Attributes: append([]types.DataTableAttribute(nil), t.Attributes...)},
		f.errs["ListDataTableAttributes"]
}

func (f *fakeTables) ListDataTableValues(_ context.Context, in *connect.ListDataTableValuesInput, _ ...func(*connect.Options)) (*connect.ListDataTableValuesOutput, error) {
	t, err := f.table(in.DataTableId)
	if err != nil {
		return nil, err
	}
	out := &connect.ListDataTableValuesOutput{}
	for _, v := range t.Values {
		lock := types.DataTableLockVersion{DataTable: aws.String(strconv.Itoa(t.version))}
		if v.LockVersion != nil {
			lock.Value = v.LockVersion.Value
		}
		v.LockVersion = &lock
		out.Values = append(out.Values, v)
	}
	return out, f.errs["ListDataTableValues"]
}

func (f *fakeTables) TagResource(_ context.Context, in *connect.TagResourceInput, _ ...func(*connect.Options)) (*connect.TagResourceOutput, error) {
	return &connect.TagResourceOutput{}, f.write("TagResource", in)
}

func (f *fakeTables) CreateDataTable(_ context.Context, in *connect.CreateDataTableInput, _ ...func(*connect.Options)) (*connect.CreateDataTableOutput, error) {
	if err := f.write("CreateDataTable", in); err != nil {
		return nil, err
	}
	id := f.made()
	f.tables = append(f.tables, &fakeTable{dataTableBackup: dataTableBackup{DataTable: types.DataTable{Id: id, Name: in.Name,
		Description: in.Description, TimeZone: in.TimeZone, ValueLockLevel: in.ValueLockLevel, Status: in.Status, Tags: in.Tags}}})
	return &connect.CreateDataTableOutput{Id: id}, nil
}

func (f *fakeTables) UpdateDataTableMetadata(_ context.Context, in *connect.UpdateDataTableMetadataInput, _ ...func(*connect.Options)) (*connect.UpdateDataTableMetadataOutput, error) {
	if err := f.write("UpdateDataTableMetadata", in); err != nil {
		return nil, err
	}
	t, err := f.table(in.DataTableId)
	if err != nil {
		return nil, err
	}
	t.Name, t.Description, t.TimeZone, t.ValueLockLevel = in.Name, in.Description, in.TimeZone, in.ValueLockLevel
	return &connect.UpdateDataTableMetadataOutput{}, nil
}

func (f *fakeTables) CreateDataTableAttribute(_ context.Context, in *connect.CreateDataTableAttributeInput, _ ...func(*connect.Options)) (*connect.CreateDataTableAttributeOutput, error) {
	if err := f.write("CreateDataTableAttribute", in); err != nil {
		return nil, err
	}
	t, err := f.table(in.DataTableId)
	if err != nil {
		return nil, err
	}
	id := f.made()
	t.Attributes = append(t.Attributes, types.DataTableAttribute{AttributeId: id, Name: in.Name, Description: in.Description,
		ValueType: in.ValueType, Primary: in.Primary, Validation: in.Validation})
	return &connect.CreateDataTableAttributeOutput{Name: in.Name, AttributeId: id}, nil
}

func (f *fakeTables) UpdateDataTableAttribute(_ context.Context, in *connect.UpdateDataTableAttributeInput, _ ...func(*connect.Options)) (*connect.UpdateDataTableAttributeOutput, error) {
	if err := f.write("UpdateDataTableAttribute", in); err != nil {
		return nil, err
	}
	t, err := f.table(in.DataTableId)
	if err != nil {
		return nil, err
	}
	old := aws.ToString(in.AttributeName)
	for i := range t.Attributes {
		if a := &t.Attributes[i]; aws.ToString(a.Name) == old {
			a.Name, a.Description, a.ValueType, a.Primary, a.Validation = in.Name, in.Description, in.ValueType, in.Primary, in.Validation
		}
	}
	for i := range t.Values {
		if v := &t.Values[i]; aws.ToString(v.AttributeName) == old {
			v.AttributeName = in.Name
		}
	}
	return &connect.UpdateDataTableAttributeOutput{Name: in.Name}, nil
}

// find is the index of the table's value with v's attribute and record, -1 for none
func (t *fakeTable) find(v types.DataTableValue) int {
	for i, s := range t.Values {
		if valueKey(aws.ToString(s.AttributeName), sentPrimary(s.PrimaryValues)) == valueKey(aws.ToString(v.AttributeName), v.PrimaryValues) {
			return i
		}
	}
	return -1
}

func sentPrimary(values []types.PrimaryValueResponse) []types.PrimaryValue {
	var out []types.PrimaryValue
	for _, p := range values {
		out = append(out, types.PrimaryValue{AttributeName: p.AttributeName, Value: p.Value})
	}
	return out
}

func (f *fakeTables) BatchCreateDataTableValue(_ context.Context, in *connect.BatchCreateDataTableValueInput, _ ...func(*connect.Options)) (*connect.BatchCreateDataTableValueOutput, error) {
	if f.before != nil {
		f.before(false)
	}
	if err := f.write("BatchCreateDataTableValue", in); err != nil {
		return nil, err
	}
	t, err := f.table(in.DataTableId)
	if err != nil {
		return nil, err
	}
	out := &connect.BatchCreateDataTableValueOutput{}
	for _, v := range in.Values {
		if f.silent[aws.ToString(v.AttributeName)] {
			continue
		}
		if t.find(v) >= 0 {
			out.Failed = append(out.Failed, types.BatchCreateDataTableValueFailureResult{AttributeName: v.AttributeName,
				PrimaryValues: v.PrimaryValues, Message: aws.String("duplicate of " + aws.ToString(v.Value))})
			continue
		}
		var primary []types.PrimaryValueResponse
		for _, p := range v.PrimaryValues {
			primary = append(primary, types.PrimaryValueResponse{AttributeName: p.AttributeName, Value: p.Value})
		}
		t.Values = append(t.Values, types.DataTableValueSummary{AttributeName: v.AttributeName, PrimaryValues: primary, Value: v.Value,
			LockVersion: &types.DataTableLockVersion{Value: aws.String("1")}})
		out.Successful = append(out.Successful, types.BatchCreateDataTableValueSuccessResult{AttributeName: v.AttributeName,
			PrimaryValues: v.PrimaryValues})
	}
	t.version++
	return out, nil
}

func (f *fakeTables) BatchUpdateDataTableValue(_ context.Context, in *connect.BatchUpdateDataTableValueInput, _ ...func(*connect.Options)) (*connect.BatchUpdateDataTableValueOutput, error) {
	if f.before != nil {
		f.before(true)
	}
	if err := f.write("BatchUpdateDataTableValue", in); err != nil {
		return nil, err
	}
	t, err := f.table(in.DataTableId)
	if err != nil {
		return nil, err
	}
	out := &connect.BatchUpdateDataTableValueOutput{}
	version := strconv.Itoa(t.version)
	for _, v := range in.Values {
		if f.silent[aws.ToString(v.AttributeName)] {
			continue
		}
		i := t.find(v)
		stale := i < 0
		if !stale && t.ValueLockLevel != types.DataTableLockLevelNone {
			lock := v.LockVersion
			switch {
			case lock == nil:
				stale = true
			case t.ValueLockLevel == types.DataTableLockLevelDataTable:
				stale = aws.ToString(lock.DataTable) != version
			case t.Values[i].LockVersion != nil:
				stale = aws.ToString(lock.Value) != aws.ToString(t.Values[i].LockVersion.Value)
			}
		}
		if stale {
			out.Failed = append(out.Failed, types.BatchUpdateDataTableValueFailureResult{AttributeName: v.AttributeName,
				PrimaryValues: v.PrimaryValues, Message: aws.String("lock conflict writing " + aws.ToString(v.Value))})
			continue
		}
		t.Values[i].Value = v.Value
		out.Successful = append(out.Successful, types.BatchUpdateDataTableValueSuccessResult{AttributeName: v.AttributeName,
			PrimaryValues: v.PrimaryValues, LockVersion: &types.DataTableLockVersion{DataTable: aws.String(strconv.Itoa(t.version + 1))}})
	}
	if len(out.Successful) > 0 {
		t.version++
	}
	return out, nil
}

// The writes fakeConnect records: the tables it answers with don't change

func (f *fakeConnect) CreateDataTable(_ context.Context, in *connect.CreateDataTableInput, _ ...func(*connect.Options)) (*connect.CreateDataTableOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.CreateDataTableOutput{Id: aws.String(testNewDataTableID)}, f.errs["CreateDataTable"]
}

func (f *fakeConnect) CreateDataTableAttribute(_ context.Context, in *connect.CreateDataTableAttributeInput, _ ...func(*connect.Options)) (*connect.CreateDataTableAttributeOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.CreateDataTableAttributeOutput{Name: in.Name}, f.errs["CreateDataTableAttribute"]
}

// testNewDataTableID is the ID of the table fakeConnect makes
const testNewDataTableID = "00000000-0000-0000-0000-0000000001a9"

// fakeTarget's tables are the source's of the same name, with the target's IDs

func (f *fakeTarget) ListDataTables(context.Context, *connect.ListDataTablesInput, ...func(*connect.Options)) (*connect.ListDataTablesOutput, error) {
	return &connect.ListDataTablesOutput{DataTableSummaryList: summaries(f, DataTables, func(id, arn, name *string) types.DataTableSummary {
		return types.DataTableSummary{Id: id, Arn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) DescribeDataTable(_ context.Context, in *connect.DescribeDataTableInput, _ ...func(*connect.Options)) (*connect.DescribeDataTableOutput, error) {
	for _, r := range f.objects[DataTables] {
		for _, t := range testDataTables() {
			if r.id == aws.ToString(in.DataTableId) && r.own == aws.ToString(t.Name) {
				t.Id, t.Arn = in.DataTableId, aws.String(targetInstanceArn+"/data-table/"+r.id)
				return &connect.DescribeDataTableOutput{DataTable: &t}, nil
			}
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such data table")}
}

func (f *fakeTarget) ListDataTableAttributes(_ context.Context, in *connect.ListDataTableAttributesInput, _ ...func(*connect.Options)) (*connect.ListDataTableAttributesOutput, error) {
	out := &connect.ListDataTableAttributesOutput{}
	if strings.HasSuffix(aws.ToString(in.DataTableId), testDataTableID[8:]) {
		for _, page := range testDataTableAttributes() {
			for _, a := range page {
				a.DataTableId, a.AttributeId = in.DataTableId, aws.String(targetID(*a.AttributeId))
				out.Attributes = append(out.Attributes, a)
			}
		}
	}
	return out, nil
}

func (f *fakeTarget) CreateDataTable(_ context.Context, in *connect.CreateDataTableInput, _ ...func(*connect.Options)) (*connect.CreateDataTableOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateDataTableOutput{Id: f.made()}, nil
}

func (f *fakeTarget) CreateDataTableAttribute(_ context.Context, in *connect.CreateDataTableAttributeInput, _ ...func(*connect.Options)) (*connect.CreateDataTableAttributeOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateDataTableAttributeOutput{Name: in.Name, AttributeId: f.made()}, nil
}
