package connect_backup

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// dataTableBackup is one data table's backup file: the table as DescribeDataTable gives it, its members at the top of
// the file, then its attributes (its columns), the primary values that identify each record, and every value, each list
// "[]" when it has none and left out when it couldn't be listed. A value names its record by ID and by primary values. The
// attributes' defaults are a record of their own, with no primary values.
type dataTableBackup struct {
	types.DataTable
	Attributes    []types.DataTableAttribute
	PrimaryValues []types.RecordPrimaryValue
	Values        []types.DataTableValueSummary
}

// backupDataTables writes each data table, with its attributes and values, to its own file, named for the table
// (Connect keeps table names unique in an instance)
func (cb ConnectBackup) backupDataTables(ctx context.Context) error {
	return backupListed(cb, DataTables, "Data Tables", func() ([]types.DataTableSummary, error) {
		return allPages(ctx, connect.NewListDataTablesPaginator(cb.Svc, &connect.ListDataTablesInput{
			InstanceId: cb.ConnectInstance.Id, MaxResults: aws.Int32(listPage),
		}),
			func(o *connect.ListDataTablesOutput) []types.DataTableSummary { return o.DataTableSummaryList })
	}, func(t types.DataTableSummary) error { return cb.backupDataTable(ctx, t) })
}

// backupDataTable writes one listed table. A table deleted since it was listed, whichever call says so, is skipped. One
// with a list that failed is counted as failed, and written without it only where it has no file yet (writeItem).
func (cb ConnectBackup) backupDataTable(ctx context.Context, t types.DataTableSummary) error {
	name := aws.ToString(t.Name)
	instance := cb.ConnectInstance.Id
	describe := &connect.DescribeDataTableInput{InstanceId: instance, DataTableId: t.Id}
	cb.saw(DataTables, t.Id)
	o, err := cb.Svc.DescribeDataTable(ctx, describe)
	if err != nil {
		return cb.describeFailed(DataTables, err, "describe data table %q", name)
	}
	if o.DataTable == nil || o.DataTable.Id == nil || o.DataTable.Name == nil {
		return cb.done(DataTables, fmt.Errorf("describe data table %q: Connect returned no data table", name))
	}

	b := dataTableBackup{DataTable: *o.DataTable}
	var attributesErr, primaryErr, valuesErr error
	b.Attributes, attributesErr = wholeList(ctx, connect.NewListDataTableAttributesPaginator(cb.Svc,
		&connect.ListDataTableAttributesInput{InstanceId: instance, DataTableId: t.Id, MaxResults: aws.Int32(contentPage)}),
		func(o *connect.ListDataTableAttributesOutput) []types.DataTableAttribute { return o.Attributes })
	b.PrimaryValues, primaryErr = wholeList(ctx, connect.NewListDataTablePrimaryValuesPaginator(cb.Svc,
		&connect.ListDataTablePrimaryValuesInput{InstanceId: instance, DataTableId: t.Id, MaxResults: aws.Int32(contentPage)}),
		func(o *connect.ListDataTablePrimaryValuesOutput) []types.RecordPrimaryValue {
			return o.PrimaryValuesList
		})
	b.Values, valuesErr = wholeList(ctx, connect.NewListDataTableValuesPaginator(cb.Svc,
		&connect.ListDataTableValuesInput{InstanceId: instance, DataTableId: t.Id, MaxResults: aws.Int32(contentPage)}),
		func(o *connect.ListDataTableValuesOutput) []types.DataTableValueSummary { return o.Values })

	if err := deletedSince(func() error {
		_, err := cb.Svc.DescribeDataTable(ctx, describe)
		return err
	}, attributesErr, primaryErr, valuesErr); err != nil {
		return cb.describeFailed(DataTables, err, "describe data table %q again", name)
	}
	listErr := errors.Join(
		wrapf(attributesErr, "data table %q: list its attributes", name),
		wrapf(primaryErr, "data table %q: list its primary values", name),
		wrapf(valuesErr, "data table %q: list its values", name))
	return cb.item(DataTables, errors.Join(listErr,
		wrapf(cb.writeItem(b, listErr == nil), "write data table %q", name)), "data table %q", name)
}
