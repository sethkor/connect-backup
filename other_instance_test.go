package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// TestRestoreIntoAnotherInstanceNeedsFlag checks a restore into another instance than the backup's is refused, with
// nothing written, unless IntoAnotherInstance is set
// (https://github.com/sethkor/connect-backup/issues/167): one file (its own ARN says where it came from, or for the
// integration config the backup's instance.json) and a whole backup
func TestRestoreIntoAnotherInstanceNeedsFlag(t *testing.T) {
	// On its own, away from the backup's instance.json
	noARNVersions := filepath.Join(t.TempDir(), "x", "flow-versions", "example-flow.json")
	if err := os.MkdirAll(filepath.Dir(noARNVersions), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noARNVersions, []byte(`{"Id":"`+testFlowID+`","Name":"example-flow","Aliases":[],"Versions":[{"Arn":"`+
		testInstanceArn+`/contact-flow/`+testFlowID+`","Version":1,"Content":"{}"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name    string
		element ConnectElement // "" for the whole backup
		source  string
		target  string
	}{
		{"flow", Flows, filepath.Join(goldenBackup, "flows", "example-flow.json"), targetInstanceID},
		{"flow versions", FlowVersions, filepath.Join(goldenBackup, "flow-versions", "example-flow.json"), targetInstanceID},
		{"flow versions, the ARN only in a version", FlowVersions, noARNVersions, targetInstanceID},
		{"vocabulary", Vocabularies, filepath.Join(goldenBackup, "vocabularies", "example-vocabulary.json"), targetInstanceID},
		{"default vocabularies", DefaultVocabularies, filepath.Join(goldenBackup, "common", "default-vocabularies.json"), targetInstanceID},
		{"flow, by the target's ARN", Flows, filepath.Join(goldenBackup, "flows", "example-flow.json"), targetInstanceArn},
		{"phone number", PhoneNumbers, goldenPhoneNumber, targetInstanceID},
		{"approved origins", ApprovedOrigins, filepath.Join(goldenBackup, "common", "approved-origins.json"), targetInstanceID},
		{"storage configs", StorageConfigs, filepath.Join(goldenBackup, "common", "instance-storage-configs.json"), targetInstanceID},
		{"attached files configurations", AttachedFilesConfigurations,
			filepath.Join(goldenBackup, "common", "attached-files-configurations.json"), targetInstanceID},
		{"predefined attribute", PredefinedAttributes, goldenPredefinedAttribute("example-language"), targetInstanceID},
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
		{"an ARN in a list of objects", `[{"Name":"x"},{"Arn":"` + otherArn + `/authentication-profile/x"}]`,
			`{"Arn":"` + testInstanceArn + `"}`, otherID},
		{"no ARN, its instance ID", `[{"InstanceId":"` + otherID + `"}]`, "", otherID},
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

// TestRestoreFromInsideTheBackup checks a file named from inside its own folder, with no folder in its path, is still
// traced to the backup's instance
func TestRestoreFromInsideTheBackup(t *testing.T) {
	target := targetFrom(t, notRestorable...) // reads the golden files, so before the folder changes
	t.Chdir(filepath.Join(goldenBackup, "common"))
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), Source: "approved-origins.json",
		Element: ApprovedOrigins, ConnectSvc: target}
	if err := cr.Restore(context.Background()); !errors.Is(err, ErrOtherInstance) || len(target.writes) > 0 {
		t.Errorf("Restore() = %v with writes %q, want ErrOtherInstance and none", err, target.writeNames())
	}
}

// TestRestoreBackupInstanceByID checks a whole backup whose instance.json holds only the instance's Id is refused too
func TestRestoreBackupInstanceByID(t *testing.T) {
	dir := filepath.Join(t.TempDir(), testInstanceID)
	if err := os.CopyFS(dir, os.DirFS(goldenBackup)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "common", "instance.json"), []byte(`{"Id":"`+testInstanceID+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	target := targetFrom(t, append(slices.Clone(restorable), notRestorable...)...)
	cr := ConnectRestore{ConnectInstanceId: aws.String(targetInstanceID), Source: dir, ConnectSvc: target}
	if err := cr.RestoreBackup(context.Background()); !errors.Is(err, ErrOtherInstance) || len(target.writes) > 0 {
		t.Errorf("RestoreBackup() = %v with writes %q, want ErrOtherInstance and none", err, target.writeNames())
	}
}

// deniedInstance is an S3 holding the golden backup's approved origins and predefined attribute, that denies reading
// common/instance.json
type deniedInstance struct{ S3API }

func (deniedInstance) GetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	key := aws.ToString(in.Key)
	if strings.HasSuffix(key, "/common/instance.json") {
		return nil, &smithy.GenericAPIError{Code: "AccessDenied", Message: "denied"}
	}
	data, err := os.ReadFile(filepath.Join(goldenBackup, filepath.FromSlash(strings.TrimPrefix(key, "backup/"))))
	if err != nil {
		return nil, err
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(data))}, nil
}

// TestSourceInstanceDenied checks a file that names no instance, where S3 denies the backup's instance.json: the types
// kept to their own instance are refused, and others go through unchecked
func TestSourceInstanceDenied(t *testing.T) {
	for _, tt := range []struct {
		element ConnectElement
		key     string
		refused bool
	}{
		{ApprovedOrigins, "common/approved-origins.json", true},
		{SecurityKeys, "common/security-keys.json", true},
		{StorageConfigs, "common/instance-storage-configs.json", true},
		{PredefinedAttributes, "predefined-attributes/example-language.json", false},
	} {
		cr := ConnectRestore{Source: "s3://" + testBucket + "/backup/" + tt.key, Element: tt.element, S3Svc: deniedInstance{}}
		got, err := cr.sourceInstance(context.Background())
		if got != "" || (err != nil) != tt.refused {
			t.Errorf("%s: sourceInstance() = %q, %v, want refused %v", tt.element, got, err, tt.refused)
		}
	}
}
