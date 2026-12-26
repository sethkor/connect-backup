package connect_backup

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestBackupExtractionDefinitionsReadBack reads the definitions of every page back, with what each extracts
func TestBackupExtractionDefinitionsReadBack(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{})
	if err != nil {
		t.Fatal(err)
	}
	checkNewer(t, out, cb, ExtractionDefinitions, nil, len(testExtractionDefinitions()), 0, 0)
	for _, want := range testExtractionDefinitions() {
		var got types.ExtractionDefinition
		readBackup(t, out, ExtractionDefinitions, aws.ToString(want.Name), &got)
		if aws.ToString(got.ExtractionDefinitionId) != aws.ToString(want.ExtractionDefinitionId) || got.ExtractionConfiguration == nil ||
			aws.ToString(got.ExtractionConfiguration.PromptHint) != aws.ToString(want.ExtractionConfiguration.PromptHint) {
			t.Errorf("read back %+v, want %+v", got, want)
		}
	}
}
