package connect_backup

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// metricUnions are the unions a metric holds: who made it, and who changed it last
var metricUnions = []unionType{
	unionOf((*types.CreatedByInfo)(nil),
		&types.CreatedByInfoMemberAWSIdentityArn{}, &types.CreatedByInfoMemberConnectUserArn{}),
}

// metricSaved qualifies a metric's ID to name its saved definition: DescribeMetric without a qualifier gives the
// published one
const metricSaved = ":$SAVED"

// metricBackup is one custom metric's backup file, its members at the top of the file: the metric's newest definition,
// the published one when that's what it is, else the saved one, with the definition last published, if there is one,
// under Published
type metricBackup struct {
	types.MetricDefinition
	Published *types.MetricDefinition
}

// backupMetrics writes each custom metric to its own file, named for the metric's ID, as Connect doesn't say names are
// unique. Connect's own metrics (AWS_MANAGED) are the same in every instance and can't be made, so they aren't listed.
func (cb ConnectBackup) backupMetrics(ctx context.Context) error {
	return backupListed(cb, Metrics, "Metrics", func() ([]types.MetricSummary, error) {
		return allPages(ctx, connect.NewListMetricsPaginator(cb.Svc, &connect.ListMetricsInput{
			InstanceId: cb.ConnectInstance.Id, Type: types.MetricTypeCustomerManaged, MaxResults: aws.Int32(listPage),
		}), func(o *connect.ListMetricsOutput) []types.MetricSummary { return o.MetricSummaryList })
	}, func(m types.MetricSummary) error { return cb.backupMetric(ctx, m) })
}

// backupMetric writes one listed metric. One Connect lists as published but won't give the published definition of is
// counted as failed, and written without it only where it has no file yet (writeItem).
func (cb ConnectBackup) backupMetric(ctx context.Context, m types.MetricSummary) error {
	name := aws.ToString(m.Name)
	cb.saw(Metrics, m.Id)
	both, err := describeBoth(func(saved bool) (*types.MetricDefinition, error) {
		id, status := aws.ToString(m.Id), types.MetricStatusPublished
		if saved {
			id, status = id+metricSaved, types.MetricStatusSaved
		}
		d, err := cb.metric(ctx, id)
		if err == nil {
			d.Status = status // the one asked for, as for a test case (backupTestCase)
		}
		return d, err
	}, m.Status == types.MetricStatusPublished, sameMetric)
	if err != nil {
		return cb.describeFailed(Metrics, err, "describe metric %q", name)
	}
	cb.logUnpublished(both.unpublished, fmt.Sprintf("Metric %q", name))
	b := metricBackup{MetricDefinition: *both.newest, Published: both.published}
	return cb.item(Metrics, errors.Join(
		wrapf(both.refused, "metric %q is published, but describing its published definition failed", name),
		wrapf(cb.writeItem(b, both.refused == nil), "write metric %q", name)), "metric %q", name)
}

// metric describes the metric of that ID, qualified or not
func (cb ConnectBackup) metric(ctx context.Context, id string) (*types.MetricDefinition, error) {
	o, err := cb.Svc.DescribeMetric(ctx, &connect.DescribeMetricInput{InstanceId: cb.ConnectInstance.Id, MetricId: aws.String(id)})
	if err != nil {
		return nil, err
	}
	if o.Metric == nil || o.Metric.Id == nil {
		return nil, errors.New("no metric in the answer")
	}
	// Who made and last changed a metric is only for the record, so a kind of either this version doesn't know (which
	// encodeUnion refuses) is left out rather than failing the metric
	for _, by := range []*types.CreatedByInfo{&o.Metric.CreatedUser, &o.Metric.LastModifiedUser} {
		if _, unknown := (*by).(*types.UnknownUnionMember); unknown {
			*by = nil
		}
	}
	return o.Metric, nil
}

// sameMetric reports whether a metric's saved definition is what's published, whenever and by whom each was changed
func sameMetric(saved, published types.MetricDefinition) bool {
	return sameBut(saved, published, func(m *types.MetricDefinition) {
		m.Arn, m.Status = nil, ""
		m.LastModifiedTime, m.LastModifiedUser, m.LastModifiedRegion = nil, nil, nil
	})
}
