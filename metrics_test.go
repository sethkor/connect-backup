package connect_backup

import (
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestBackupMetricsReadBack reads each metric's file back: the published definition of one that's published, the saved
// one of one that never was, and both of one edited since
func TestBackupMetricsReadBack(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	checkNewer(t, out, cb, Metrics, nil, len(testMetrics()), 0, 0)
	for id, want := range map[string]struct {
		status    types.MetricStatus
		published bool
	}{
		testMetricID:       {types.MetricStatusPublished, false},
		testSavedMetricID:  {types.MetricStatusSaved, false},
		testEditedMetricID: {types.MetricStatusSaved, true},
	} {
		var got metricBackup
		readBackup(t, out, Metrics, id, &got)
		if aws.ToString(got.Id) != id || got.Status != want.status || (got.Published != nil) != want.published {
			t.Errorf("metric %s: read back %+v", id, got)
		}
		if by, ok := got.CreatedUser.(*types.CreatedByInfoMemberConnectUserArn); !ok || !strings.HasSuffix(by.Value, testUserID) {
			t.Errorf("metric %s: made by %v", id, got.CreatedUser)
		}
		if want.published && (got.Published.Status != types.MetricStatusPublished ||
			aws.ToString(got.Published.MetricCalculation.Calculation) == aws.ToString(got.MetricCalculation.Calculation)) {
			t.Errorf("metric %s: published definition read back as %+v", id, got.Published)
		}
	}
}

// TestBackupMetricMadeByUnknown checks a metric made by a kind of identity this version doesn't know is written without it
func TestBackupMetricMadeByUnknown(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{metricMadeBy: &types.UnknownUnionMember{Tag: "New"}})
	if err != nil {
		t.Fatal(err)
	}
	checkNewer(t, out, cb, Metrics, nil, len(testMetrics()), 0, 0)
	var got metricBackup
	readBackup(t, out, Metrics, testEditedMetricID, &got)
	if got.CreatedUser != nil || got.Published == nil || got.Published.LastModifiedUser != nil {
		t.Errorf("read back made by %v, published %+v", got.CreatedUser, got.Published)
	}
}

// TestBackupMetricPublishedRefused checks a metric listed as published, whose published definition Connect refuses, is a
// failure, and its saved one doesn't replace the last backup's file
func TestBackupMetricPublishedRefused(t *testing.T) {
	refused := &types.InvalidRequestException{Message: aws.String("refused")}
	out, cb, err := backupFake(t, failing("DescribeMetric published", refused))
	if !errors.Is(err, refused) || errors.Is(err, errKept) {
		t.Errorf("Backup() = %v, want %v", err, refused)
	}
	checkNewer(t, out, cb, Metrics, nil, 1, 2, 0)

	if _, err = backupTo(&FileWriter{BasePath: out}, &fakeConnect{}); err != nil {
		t.Fatal(err)
	}
	if _, err = backupTo(&FileWriter{BasePath: out}, failing("DescribeMetric published", refused)); !errors.Is(err, errKept) {
		t.Errorf("Backup() = %v, want %v", err, errKept)
	}
	var got metricBackup
	readBackup(t, out, Metrics, testEditedMetricID, &got)
	if got.Published == nil {
		t.Error("the metric's file was replaced by one without its published definition")
	}
}
