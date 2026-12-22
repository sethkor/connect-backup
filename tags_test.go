package connect_backup

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
)

// testTags are a backed-up object's tags: one of the caller's and one AWS set, which restore can't set
func testTags() map[string]string {
	return map[string]string{"cost-centre": "example", "aws:cloudformation:stack-name": "example-stack"}
}

// testRestoredTags are testTags as restore puts them back
func testRestoredTags() map[string]string {
	return map[string]string{"cost-centre": "example"}
}

func TestRestoredTags(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   map[string]string
		want map[string]string
	}{
		{"none (an untagged object, or an old backup)", nil, nil},
		{"empty", map[string]string{}, nil},
		{"only AWS's own", map[string]string{"aws:cloudformation:logical-id": "x", "AWS:x": "y"}, nil},
		{"the caller's kept, AWS's dropped", testTags(), testRestoredTags()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := restoredTags(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("restoredTags(%v) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestTagTarget(t *testing.T) {
	const other = "00000000-0000-0000-0000-0000000000ff"
	queueARN := testInstanceArn + "/queue/" + testQueueID
	for _, tt := range []struct {
		name, instance, arn, id, want, err string
	}{
		{"in place", testInstanceID, queueARN, testQueueID, queueARN, ""},
		{"another object and instance", other, queueARN, other,
			"arn:aws:connect:us-east-1:000000000000:instance/" + other + "/queue/" + other, ""},
		{"the instance given as its ARN", testInstanceArn, queueARN, testQueueID, queueARN, ""},
		{"no ARN in the backup", testInstanceID, "", testQueueID, "", "the backup's ARN"},
		{"the instance's own ARN", testInstanceID, testInstanceArn, testQueueID, "", "isn't an instance's object's"},
		{"no ID", testInstanceID, queueARN, "", "", "no instance or object ID"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cr := ConnectRestore{ConnectInstanceId: aws.String(tt.instance)}
			got, err := cr.tagTarget(context.Background(), aws.String(tt.arn), aws.String(tt.id))
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("tagTarget: %v, want an error with %q", err, tt.err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("tagTarget = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

// TestTagTargetAnotherInstance tags the object in the instance restored into, in that instance's account and Region,
// not the backup's
func TestTagTargetAnotherInstance(t *testing.T) {
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true}
	cr.m = &mapper{target: instanceARN{partition: "aws", region: "eu-west-1", account: "111111111111", id: targetInstanceID},
		targetKnown: true, source: instanceARN{partition: "aws", region: "us-east-1", account: "000000000000", id: testInstanceID}}
	got, err := cr.tagTarget(context.Background(), aws.String(testInstanceArn+"/queue/"+testQueueID),
		aws.String(targetID(testQueueID)))
	if want := targetInstanceArn + "/queue/" + targetID(testQueueID); err != nil || got != want {
		t.Errorf("tagTarget = %q, %v, want %q", got, err, want)
	}
}

// TestTagTargetDescribesTarget reads the target's account and Region from Connect when they aren't known yet
func TestTagTargetDescribesTarget(t *testing.T) {
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), IntoAnotherInstance: true, Source: filepath.Join(goldenBackup, "flows", "x.json"),
		ConnectSvc: &fakeTarget{}}
	cr.mapper(aws.String(testInstanceArn))
	got, err := cr.tagTarget(context.Background(), aws.String(testInstanceArn+"/queue/"+testQueueID),
		aws.String(targetID(testQueueID)))
	if want := targetInstanceArn + "/queue/" + targetID(testQueueID); err != nil || got != want {
		t.Errorf("tagTarget = %q, %v, want %q", got, err, want)
	}
}

// TestMapperInstanceARN checks an --instance given as the instance's ARN counts as the backup's own instance when the
// IDs match, and as another one when they don't
func TestMapperInstanceARN(t *testing.T) {
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceArn)}
	if m := cr.mapper(aws.String(testInstanceArn)); !m.sameInstance() || m.target.id != testInstanceID {
		t.Errorf("--instance %s: sameInstance %v, target %q, want the backup's own instance", testInstanceArn,
			m.sameInstance(), m.target.id)
	}
	cr = ConnectRestore{ConnectInstanceId: aws.String(targetInstanceArn), IntoAnotherInstance: true, ConnectSvc: &fakeTarget{}}
	m := cr.mapper(aws.String(testInstanceArn))
	if m.sameInstance() {
		t.Errorf("--instance %s counts as the backup's instance %s", targetInstanceArn, testInstanceArn)
	}
	if got, err := m.targetInstance(context.Background()); err != nil || got.String() != targetInstanceArn {
		t.Errorf("targetInstance = %q, %v, want %q", got.String(), err, targetInstanceArn)
	}
}

// TestRestoreTags checks an in-place restore tags the object only when the backup holds tags of the caller's, never
// removes any, and returns TagResource's error
func TestRestoreTags(t *testing.T) {
	queueARN := aws.String(testInstanceArn + "/queue/" + testQueueID)
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID)}

	f := &fakeConnect{}
	for _, tags := range []map[string]string{nil, {}, {"aws:x": "y"}} {
		if err := cr.restoreTags(context.Background(), f, queueARN, aws.String(testQueueID), tags); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("no tags to put back made calls: %s", describeCalls(f.calls))
	}

	if err := cr.restoreTags(context.Background(), f, queueARN, aws.String(testQueueID), testTags()); err != nil {
		t.Fatal(err)
	}
	want := []interface{}{&connect.TagResourceInput{ResourceArn: queueARN, Tags: testRestoredTags()}}
	if !reflect.DeepEqual(f.calls, want) {
		t.Errorf("calls %s, want %s", describeCalls(f.calls), describeCalls(want))
	}

	f = &fakeConnect{errs: map[string]error{"TagResource": errBoom}}
	err := cr.restoreTags(context.Background(), f, queueARN, aws.String(testQueueID), testTags())
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), errTagsNotRestored) {
		t.Errorf("restoreTags: %v, want TagResource's error, wrapped", err)
	}
}

// undescribedTarget refuses DescribeInstance, as Connect does a role without the action
type undescribedTarget struct{ *fakeTarget }

func (undescribedTarget) DescribeInstance(context.Context, *connect.DescribeInstanceInput, ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error) {
	return nil, errBoom
}

// TestTagTargetNotDescribed fails, rather than tag an ARN in the backup's account, when another instance's own can't be
// read
func TestTagTargetNotDescribed(t *testing.T) {
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), Source: filepath.Join(goldenBackup, "flows", "x.json"),
		ConnectSvc: undescribedTarget{&fakeTarget{}}}
	cr.mapper(aws.String(testInstanceArn))
	got, err := cr.tagTarget(context.Background(), aws.String(testInstanceArn+"/queue/"+testQueueID),
		aws.String(targetID(testQueueID)))
	if !errors.Is(err, errBoom) || got != "" {
		t.Errorf("tagTarget = %q, %v, want DescribeInstance's error", got, err)
	}
}
