package connect_backup

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestPermissionHint checks a denied Connect call, alone or among other failures, gets the hint, naming the release's
// README, and nothing else does
func TestPermissionHint(t *testing.T) {
	denied := fmt.Errorf("list vocabularies: %w", &types.AccessDeniedException{})
	for _, tt := range []struct {
		name    string
		err     error
		version string
		want    string // in the hint, "" for none
	}{
		{"denied", denied, "0.10.0", "/blob/v0.10.0/README.md#upgrading"},
		{"denied among others", errors.Join(errBoom, denied), "0.10.0", "/blob/v0.10.0/README.md#upgrading"},
		{"denied by Lex", errors.Join(&types.ResourceNotFoundException{}, fmt.Errorf("describe bot: %w", errLexDenied)),
			"0.10.0", "/blob/v0.10.0/README.md#upgrading"},
		{"a local build", denied, "dev-local-version", "/blob/master/README.md#upgrading"},
		{"a snapshot", denied, "0.10.1-next", "/blob/master/README.md#upgrading"},
		{"another failure", errBoom, "0.10.0", ""},
		{"none", nil, "0.10.0", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := PermissionHint(tt.err, tt.version)
			if (got == "") != (tt.want == "") || !strings.Contains(got, tt.want) {
				t.Errorf("PermissionHint() = %q, want %q in it", got, tt.want)
			}
		})
	}
}
