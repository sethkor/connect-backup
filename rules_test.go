package connect_backup

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestBackupRulesReadBack reads back each rule's file as the rule DescribeRule gave: its trigger, function, actions
// (and the flow and user they name) and tags
func TestBackupRulesReadBack(t *testing.T) {
	out, _, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range testRules() {
		t.Run(aws.ToString(want.Name), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(out, testInstanceID, string(Rules), aws.ToString(want.Name)+jsonExtn))
			if err != nil {
				t.Fatal(err)
			}
			var got types.Rule
			if err := decodeBackup(data, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("rule read back\ngot:  %s\nwant: %s", dump(reflect.ValueOf(got)), dump(reflect.ValueOf(want)))
			}
		})
	}
}

// TestBackupRuleNoAnswer checks a describe that answers without a rule fails each rule, counted as failed and written
// nowhere, and the backup goes on
func TestBackupRuleNoAnswer(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{noRule: true})
	if want := "Connect returned no rule"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Backup() = %v, want an error saying %q", err, want)
	}
	if n := len(testRules()); cb.tally.failed[Rules] != n {
		t.Errorf("rules: %d failed, want %d", cb.tally.failed[Rules], n)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "rules/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}

// TestBackupRuleDeleted checks rules gone between being listed and described are skipped, not failed: the backup
// succeeds without them
func TestBackupRuleDeleted(t *testing.T) {
	out, cb, err := backupFake(t, failing("DescribeRule",
		&types.ResourceNotFoundException{Message: aws.String("the resource was not found")}))
	if err != nil {
		t.Fatalf("Backup() = %v, want nil: the rules are skipped", err)
	}
	if n := len(testRules()); cb.tally.skipped[Rules] != n || cb.tally.failed[Rules] != 0 {
		t.Errorf("rules: %d skipped, %d failed, want %d and 0", cb.tally.skipped[Rules], cb.tally.failed[Rules], n)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "rules/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}
