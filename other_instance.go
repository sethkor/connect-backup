package connect_backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// ErrOtherInstance is returned, wrapped, by a restore into another instance than the one the backup came from without
// IntoAnotherInstance: objects are matched by name there, so a mistaken instance ID would overwrite its objects
var ErrOtherInstance = errors.New("the backup came from another instance")

// checkOtherInstance refuses a restore of a backup from the instance source into another, unless IntoAnotherInstance
// is set. A dry run changes nothing, so it goes ahead and says the restore needs the flag. A source or target that
// isn't known ("") is taken to be the same instance, as the mapper takes it (sameInstance).
func (cr *ConnectRestore) checkOtherInstance(source string) error {
	target := aws.ToString(cr.ConnectInstanceId)
	if i, ok := parseInstanceARN(target); ok {
		target = i.id
	}
	if cr.IntoAnotherInstance || source == "" || target == "" || source == target {
		return nil
	}
	if cr.DryRun && !cr.checking {
		_, _ = fmt.Fprintf(cr.output(), "the backup came from instance %s, not %s: the restore needs --into-another-instance\n",
			source, target)
		return nil
	}
	return fmt.Errorf("%w: %s, not %s: check --instance, and add --into-another-instance if it's the one you mean "+
		"(objects of the same name there are overwritten)", ErrOtherInstance, source, target)
}

// checkSourceFile is checkOtherInstance for a restore of one file. The instance's own functions, bots and attributes
// are left to their own check, which refuses another instance's whatever the flag (readCommonList).
func (cr *ConnectRestore) checkSourceFile(ctx context.Context) error {
	switch cr.Element {
	case Lambdas, LexBots, LexV2Bots, Attributes:
		return nil
	}
	if cr.IntoAnotherInstance {
		return nil
	}
	source, err := cr.sourceInstance(ctx)
	if err != nil {
		return err
	}
	return cr.checkOtherInstance(source)
}

// sourceInstance is the ID of the instance the file cr.Source came from: from the object's own ARN, or for a file with
// none (the integration config, say) from the backup's common/instance.json. It's "" when neither says. A source that
// can't be read is left for the restore to report.
func (cr *ConnectRestore) sourceInstance(ctx context.Context) (string, error) {
	data, err := cr.readSource(ctx, cr.Source)
	if err != nil {
		return "", nil //nolint:nilerr // the restore reads it again and reports it, by a safe name where it needs one
	}
	var file any
	if err := json.Unmarshal(data, &file); err == nil {
		if i, ok := arnInstance(file, 3); ok {
			return i.id, nil
		}
	}
	var instance types.Instance
	err = cr.readJSON(ctx, joinSource(cr.backupRoot(), "common", "instance.json"), &instance)
	if isNotFound(err) || isForbidden(err) {
		return "", nil // a file on its own, or an older policy
	}
	if err != nil {
		return "", fmt.Errorf("could not tell which instance the backup came from: %w", err)
	}
	if i, ok := parseInstanceARN(aws.ToString(instance.Arn)); ok {
		return i.id, nil
	}
	return aws.ToString(instance.Id), nil
}

// arnInstance finds the instance in an object's ARN fields, its own before those of the objects in it, down to depth
// levels. Lists aren't searched, nor tags, whose keys are the user's.
func arnInstance(v any, depth int) (instanceARN, bool) {
	object, ok := v.(map[string]any)
	if !ok || depth == 0 {
		return instanceARN{}, false
	}
	keys := slices.Sorted(maps.Keys(object))
	for _, k := range keys {
		if s, ok := object[k].(string); ok && strings.HasSuffix(strings.ToLower(k), "arn") {
			if i, ok := parseInstanceARN(s); ok {
				return i, true
			}
		}
	}
	for _, k := range keys {
		if k == "Tags" {
			continue
		}
		if i, ok := arnInstance(object[k], depth-1); ok {
			return i, true
		}
	}
	return instanceARN{}, false
}
