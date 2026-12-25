package connect_backup

import (
	"context"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const (
	testMetricID       = "00000000-0000-0000-0000-0000000001c1"
	testSavedMetricID  = "00000000-0000-0000-0000-0000000001c2"
	testEditedMetricID = "00000000-0000-0000-0000-0000000001c3"
)

// fakeMetric is a custom metric's definitions: the published one (nil for one never published) and the saved one
type fakeMetric struct{ published, saved *types.MetricDefinition }

// testMetric is a metric's definition, the saved or the published one, dividing one of Connect's metrics by another
func testMetric(id, name, calculation string, status types.MetricStatus) *types.MetricDefinition {
	arn := testInstanceArn + "/metric/" + id
	if status == types.MetricStatusSaved {
		arn += metricSaved
	}
	return &types.MetricDefinition{
		Arn: aws.String(arn), Category: aws.String("CUSTOM"), CreatedTime: aws.Time(testTime),
		CreatedUser: &types.CreatedByInfoMemberConnectUserArn{Value: testInstanceArn + "/agent/" + testUserID},
		Filters:     []types.AvailableFilter{{Id: aws.String("QUEUE"), Type: types.AvailableFilterTypeResourceLevel}},
		Groupings:   []string{"QUEUE"}, Id: aws.String(id),
		LastModifiedUser: &types.CreatedByInfoMemberAWSIdentityArn{Value: "arn:aws:iam::000000000000:role/example-role"},
		MetricCalculation: &types.MetricCalculation{Calculation: aws.String(calculation), CalculationComponents: []types.CalculationComponent{
			{Alias: aws.String("M1"), MetricName: aws.String("CONTACTS_HANDLED")},
			{Alias: aws.String("M2"), MetricName: aws.String("CONTACTS_QUEUED")}}},
		Name: aws.String(name), Status: status, Tags: map[string]string{"team": "example"},
		Type: types.MetricTypeCustomerManaged, Unit: types.MetricUnitPercent,
	}
}

// testMetrics are the instance's custom metrics: one published, one only saved, and one published and then edited
func testMetrics() []fakeMetric {
	const calculation = "100 * SUM(M1) / SUM(M2)"
	return []fakeMetric{
		{testMetric(testMetricID, "example-metric", calculation, types.MetricStatusPublished),
			testMetric(testMetricID, "example-metric", calculation, types.MetricStatusSaved)},
		{nil, testMetric(testSavedMetricID, "example-saved-metric", calculation, types.MetricStatusSaved)},
		{testMetric(testEditedMetricID, "example-edited-metric", calculation, types.MetricStatusPublished),
			testMetric(testEditedMetricID, "example-edited-metric", "SUM(M1) / SUM(M2)", types.MetricStatusSaved)},
	}
}

// ListMetrics lists the metrics one to a page. Asked for more than the custom ones, it lists one of Connect's own too.
func (f *fakeConnect) ListMetrics(_ context.Context, in *connect.ListMetricsInput, _ ...func(*connect.Options)) (*connect.ListMetricsOutput, error) {
	if err := f.errs["ListMetrics"]; err != nil {
		return nil, err
	}
	if err := f.errs["ListMetrics later page"]; err != nil && in.NextToken != nil {
		return nil, err
	}
	if err := checkList(in.InstanceId, in.MaxResults); err != nil {
		return nil, err
	}
	var pages [][]types.MetricSummary
	for _, m := range testMetrics() {
		d := m.published
		if d == nil {
			d = m.saved
		}
		pages = append(pages, []types.MetricSummary{{Arn: d.Arn, Id: d.Id, Name: d.Name, Status: d.Status, Type: d.Type}})
	}
	if in.Type != types.MetricTypeCustomerManaged {
		pages = append(pages, []types.MetricSummary{{Id: aws.String("CONTACTS_HANDLED"), Name: aws.String("CONTACTS_HANDLED"),
			Status: types.MetricStatusPublished, Type: types.MetricTypeAwsManaged}})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListMetricsOutput{MetricSummaryList: page, NextToken: next}, nil
}

// DescribeMetric gives a metric's saved definition for <ID>:$SAVED, and its published one for the ID alone, refusing it
// for a metric never published. errs can fail either apart, as "DescribeMetric saved" and "DescribeMetric published".
func (f *fakeConnect) DescribeMetric(_ context.Context, in *connect.DescribeMetricInput, _ ...func(*connect.Options)) (*connect.DescribeMetricOutput, error) {
	if err := f.errs["DescribeMetric"]; err != nil {
		return nil, err
	}
	if err := inInstance(in.InstanceId); err != nil {
		return nil, err
	}
	id, saved := strings.CutSuffix(aws.ToString(in.MetricId), metricSaved)
	which := "DescribeMetric published"
	if saved {
		which = "DescribeMetric saved"
	}
	if err := f.errs[which]; err != nil {
		return nil, err
	}
	if f.noNewerTypeInAnswer {
		return &connect.DescribeMetricOutput{}, nil
	}
	for _, m := range testMetrics() {
		if aws.ToString(m.saved.Id) != id {
			continue
		}
		d := m.published
		if saved {
			d = m.saved
		}
		if d == nil {
			return nil, &types.InvalidRequestException{Message: aws.String("fake: the metric isn't published")}
		}
		if f.metricMadeBy != nil {
			d.CreatedUser, d.LastModifiedUser = f.metricMadeBy, f.metricMadeBy
		}
		return &connect.DescribeMetricOutput{Metric: d}, nil
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such metric")}
}
