package connect_backup

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const (
	testDataTableID      = "00000000-0000-0000-0000-0000000001a1"
	testEmptyDataTableID = "00000000-0000-0000-0000-0000000001a2"
	testKeyAttributeID   = "00000000-0000-0000-0000-0000000001b1"
	testHoursAttributeID = "00000000-0000-0000-0000-0000000001b2"
)

// testTime is when the newer types' fixtures were made
var testTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// testDataTables are the instance's tables: one with a key column, another column and two records, and an empty one
func testDataTables() []types.DataTable {
	return []types.DataTable{
		{
			Arn: aws.String(testInstanceArn + "/data-table/" + testDataTableID), CreatedTime: aws.Time(testTime),
			Description: aws.String("example table description"), Id: aws.String(testDataTableID), LastModifiedTime: aws.Time(testTime),
			LockVersion: &types.DataTableLockVersion{DataTable: aws.String("1")}, Name: aws.String("example-table"),
			Status: types.DataTableStatusPublished, Tags: map[string]string{"team": "example"},
			TimeZone: aws.String("Etc/UTC"), ValueLockLevel: types.DataTableLockLevelNone,
		},
		{
			Arn: aws.String(testInstanceArn + "/data-table/" + testEmptyDataTableID), Id: aws.String(testEmptyDataTableID),
			LastModifiedTime: aws.Time(testTime), Name: aws.String("example/empty table"), Status: types.DataTableStatusPublished,
			TimeZone: aws.String("UTC"), ValueLockLevel: types.DataTableLockLevelNone,
		},
	}
}

// testDataTableAttributes are example-table's columns, a page each
func testDataTableAttributes() [][]types.DataTableAttribute {
	return [][]types.DataTableAttribute{
		{{AttributeId: aws.String(testKeyAttributeID), DataTableId: aws.String(testDataTableID), Name: aws.String("site"),
			Primary: true, ValueType: types.DataTableAttributeValueTypeText}},
		{{AttributeId: aws.String(testHoursAttributeID), DataTableId: aws.String(testDataTableID), Name: aws.String("open"),
			ValueType:  types.DataTableAttributeValueTypeText,
			Validation: &types.Validation{MaxLength: 20, Enum: &types.ValidationEnum{Values: []string{"yes", "no"}}}}},
	}
}

// testRecord is the primary value of the record whose key is site
func testRecord(site string) []types.PrimaryValueResponse {
	return []types.PrimaryValueResponse{{AttributeId: aws.String(testKeyAttributeID), AttributeName: aws.String("site"),
		Value: aws.String(site)}}
}

// testDataTablePrimaryValues are example-table's records, a page each: as Connect does, the one of the columns' defaults
// too, with no primary values
func testDataTablePrimaryValues() [][]types.RecordPrimaryValue {
	return [][]types.RecordPrimaryValue{
		{{RecordId: aws.String("default")}},
		{{PrimaryValues: testRecord("north"), RecordId: aws.String("record-1")}},
		{{PrimaryValues: testRecord("south"), RecordId: aws.String("record-2")}},
	}
}

// testDataTableValues are example-table's values, a page each: a column's default, then each record's. Connect gives no
// value's type, though its API reference says it always does.
func testDataTableValues() [][]types.DataTableValueSummary {
	value := func(record, value string, primary []types.PrimaryValueResponse) []types.DataTableValueSummary {
		return []types.DataTableValueSummary{{AttributeId: aws.String(testHoursAttributeID), AttributeName: aws.String("open"),
			PrimaryValues: primary, RecordId: aws.String(record), Value: aws.String(value)}}
	}
	return [][]types.DataTableValueSummary{
		value("default", "no", nil),
		value("record-1", "yes", testRecord("north")),
		value("record-2", "no", testRecord("south")),
	}
}

// inInstance is Connect's answer to a call about another instance than the fake's
func inInstance(id *string) error {
	if aws.ToString(id) != testInstanceID {
		return &types.ResourceNotFoundException{Message: aws.String("fake: no such instance")}
	}
	return nil
}

// checkList is Connect's answer to a bad list of a newer type's items: about another instance, or, as it has done for
// other lists, without a page size
func checkList(instance *string, size *int32) error {
	if err := inInstance(instance); err != nil {
		return err
	}
	return checkEmailPage(size, 100)
}

// describedAgain is what method, a describe, fails with for an item it has described before: errs's "<method> again", for
// an item deleted while it was backed up
func (f *fakeConnect) describedAgain(method string, id *string) error {
	key := method + " " + aws.ToString(id)
	if f.described[key] {
		return f.errs[method+" again"]
	}
	if f.described == nil {
		f.described = map[string]bool{}
	}
	f.described[key] = true
	return nil
}

// ListDataTables lists the tables one to a page, so the backup must follow NextToken
func (f *fakeConnect) ListDataTables(_ context.Context, in *connect.ListDataTablesInput, _ ...func(*connect.Options)) (*connect.ListDataTablesOutput, error) {
	if err := f.errs["ListDataTables"]; err != nil {
		return nil, err
	}
	if err := f.errs["ListDataTables later page"]; err != nil && in.NextToken != nil {
		return nil, err
	}
	if err := checkList(in.InstanceId, in.MaxResults); err != nil {
		return nil, err
	}
	var pages [][]types.DataTableSummary
	for _, t := range testDataTables() {
		pages = append(pages, []types.DataTableSummary{{Arn: t.Arn, Id: t.Id, LastModifiedTime: t.LastModifiedTime, Name: t.Name}})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListDataTablesOutput{DataTableSummaryList: page, NextToken: next}, nil
}

func (f *fakeConnect) DescribeDataTable(_ context.Context, in *connect.DescribeDataTableInput, _ ...func(*connect.Options)) (*connect.DescribeDataTableOutput, error) {
	if err := f.errs["DescribeDataTable"]; err != nil {
		return nil, err
	}
	if err := f.describedAgain("DescribeDataTable", in.DataTableId); err != nil {
		return nil, err
	}
	if f.noNewerTypeInAnswer {
		return &connect.DescribeDataTableOutput{}, nil
	}
	for _, t := range testDataTables() {
		if aws.ToString(t.Id) == aws.ToString(in.DataTableId) {
			return &connect.DescribeDataTableOutput{DataTable: &t}, inInstance(in.InstanceId)
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such data table")}
}

func (f *fakeConnect) ListDataTableAttributes(_ context.Context, in *connect.ListDataTableAttributesInput, _ ...func(*connect.Options)) (*connect.ListDataTableAttributesOutput, error) {
	page, next, err := tablePage(f.errs["ListDataTableAttributes"], in.InstanceId, in.DataTableId, in.NextToken, in.MaxResults, testDataTableAttributes())
	if err != nil {
		return nil, err
	}
	return &connect.ListDataTableAttributesOutput{Attributes: page, NextToken: next}, nil
}

func (f *fakeConnect) ListDataTablePrimaryValues(_ context.Context, in *connect.ListDataTablePrimaryValuesInput, _ ...func(*connect.Options)) (*connect.ListDataTablePrimaryValuesOutput, error) {
	page, next, err := tablePage(f.errs["ListDataTablePrimaryValues"], in.InstanceId, in.DataTableId, in.NextToken, in.MaxResults, testDataTablePrimaryValues())
	if err != nil {
		return nil, err
	}
	return &connect.ListDataTablePrimaryValuesOutput{PrimaryValuesList: page, NextToken: next}, nil
}

func (f *fakeConnect) ListDataTableValues(_ context.Context, in *connect.ListDataTableValuesInput, _ ...func(*connect.Options)) (*connect.ListDataTableValuesOutput, error) {
	page, next, err := tablePage(f.errs["ListDataTableValues"], in.InstanceId, in.DataTableId, in.NextToken, in.MaxResults, testDataTableValues())
	if err != nil {
		return nil, err
	}
	return &connect.ListDataTableValuesOutput{Values: page, NextToken: next}, nil
}

// tablePage is the answer of a list of a table's content: fail, or the page of pages token names for example-table, and
// nothing for the empty table
func tablePage[T any](fail error, instance, table, token *string, size *int32, pages [][]T) ([]T, *string, error) {
	if fail != nil {
		return nil, nil, fail
	}
	if err := checkList(instance, size); err != nil {
		return nil, nil, err
	}
	if aws.ToString(table) != testDataTableID {
		return nil, nil, nil
	}
	return pageOf(pages, token)
}
