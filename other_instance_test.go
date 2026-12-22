package connect_backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// TestRestoreIntoAnotherInstanceNeedsFlag checks a restore into another instance than the backup's is refused, with
// nothing written, unless IntoAnotherInstance is set
// (https://github.com/sethkor/connect-backup/issues/167): one file (its own ARN says where it came from, or for the
// integration config the backup's instance.json) and a whole backup
func TestRestoreIntoAnotherInstanceNeedsFlag(t *testing.T) {
	for _, tt := range []struct {
		name    string
		element ConnectElement // "" for the whole backup
		source  string
		target  string
	}{
		{"flow", Flows, filepath.Join(goldenBackup, "flows", "example-flow.json"), targetInstanceID},
		{"flow, by the target's ARN", Flows, filepath.Join(goldenBackup, "flows", "example-flow.json"), targetInstanceArn},
		{"phone number", PhoneNumbers, goldenPhoneNumber, targetInstanceID},
		{"approved origins", ApprovedOrigins, filepath.Join(goldenBackup, "common", "approved-origins.json"), targetInstanceID},
		{"whole backup", "", goldenBackup, targetInstanceID},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
			cr := ConnectRestore{ConnectInstanceId: aws.String(tt.target), Source: tt.source, Element: tt.element,
				ConnectSvc: target}
			restore := cr.Restore
			if tt.element == "" {
				restore = cr.RestoreBackup
			}
			err := restore(context.Background())
			if !errors.Is(err, ErrOtherInstance) {
				t.Fatalf("restore = %v, want ErrOtherInstance", err)
			}
			for _, want := range []string{testInstanceID, targetInstanceID, "--into-another-instance"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
			if len(target.writes) > 0 {
				t.Errorf("a refused restore wrote %q", target.writeNames())
			}
		})
	}
}

// TestDryRunIntoAnotherInstance checks a dry run without the flag goes ahead, and says the restore needs it
func TestDryRunIntoAnotherInstance(t *testing.T) {
	var out strings.Builder
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), Source: goldenBackup, ConnectSvc: target,
		DryRun: true, Out: &out}
	if err := cr.RestoreBackup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "the restore needs --into-another-instance"); n != 1 {
		t.Errorf("the dry run says the restore needs the flag %d times, want once:\n%s", n, out.String())
	}
	if !strings.Contains(out.String(), "would call ") {
		t.Errorf("the dry run printed no calls:\n%s", out.String())
	}
}

// TestSourceInstance checks which instance a file is taken to come from
func TestSourceInstance(t *testing.T) {
	const otherID = "33333333-3333-3333-3333-333333333333"
	otherArn := "arn:aws:connect:us-east-1:000000000000:instance/" + otherID
	for _, tt := range []struct {
		name, file, instance, want string
	}{
		{"its own ARN, before the backup's", `{"Arn":"` + otherArn + `/queue/x"}`, `{"Arn":"` + testInstanceArn + `"}`, otherID},
		{"its own ARN, before one in it", `{"A":{"Arn":"` + testInstanceArn + `"},"QueueArn":"` + otherArn + `/queue/x"}`, "", otherID},
		{"an ARN in an object in it", `{"User":{"Arn":"` + otherArn + `/agent/x"}}`, "", otherID},
		{"no ARN, the backup's instance", `["https://example.com"]`, `{"Arn":"` + testInstanceArn + `"}`, testInstanceID},
		{"no ARN, the backup's instance by ID", `{}`, `{"Id":"` + testInstanceID + `"}`, testInstanceID},
		{"a tag isn't the object's ARN", `{"Tags":{"arn":"` + otherArn + `"}}`, "", ""},
		{"nothing says", `{"Name":"x"}`, "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range map[string]string{"queues/x.json": tt.file, "common/instance.json": tt.instance} {
				if content == "" {
					continue
				}
				path := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cr := ConnectRestore{Source: filepath.Join(dir, "queues", "x.json"), Element: Queues}
			got, err := cr.sourceInstance(context.Background())
			if err != nil || got != tt.want {
				t.Errorf("sourceInstance() = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}
