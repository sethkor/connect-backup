package connect_backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"path/filepath"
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

// sourceInstance is the ID of the instance the file cr.Source came from: from the object's own ARN or instance ID, or for
// a file with neither (approved origins, say) from the backup's common/instance.json. It's "" when neither says. A
// source that can't be read is left for the restore to report.
func (cr *ConnectRestore) sourceInstance(ctx context.Context) (string, error) {
	data, err := cr.readSource(ctx, cr.Source)
	if err != nil {
		return "", nil //nolint:nilerr // the restore reads it again, and reports it
	}
	var file any
	if err := json.Unmarshal(data, &file); err == nil {
		if id := fileInstance(file); id != "" {
			return id, nil
		}
		// A flow versions file whose flow was listed without an ARN: its versions, a list, have it (restoreFlowVersions)
		if o, ok := file.(map[string]any); ok && (cr.Element == FlowVersions || cr.Element == FlowModuleVersions) {
			if id := fileInstance(o["Versions"]); id != "" {
				return id, nil
			}
		}
	}
	// A relative path may not name the backup's folder (a file given from inside common/)
	c := *cr
	if _, _, ok := s3Object(c.Source); !ok {
		if c.Source, err = filepath.Abs(c.Source); err != nil {
			return "", fmt.Errorf("could not tell which instance the backup came from: %w", err)
		}
	}
	var instance types.Instance
	err = cr.readJSON(ctx, joinSource(c.backupRoot(), "common", "instance.json"), &instance)
	if isForbidden(err) {
		// Also S3's answer for a missing object, to a role that may not list the bucket. The types a whole-backup restore
		// keeps to their own instance aren't let through unchecked.
		if sameInstanceOnly[cr.Element] {
			return "", fmt.Errorf("could not tell which instance the backup came from: %w: let the role read "+
				"common/instance.json, or give --into-another-instance to restore without the check", err)
		}
		log.Printf("Could not read the backup's common/instance.json, so which instance it came from isn't checked: %v", err)
		return "", nil
	}
	if isNotFound(err) {
		return "", nil // a file on its own
	}
	if err != nil {
		return "", fmt.Errorf("could not tell which instance the backup came from: %w", err)
	}
	return instanceID(instance), nil
}

// instanceID is the ID of a backed-up instance (common/instance.json), from its ARN or else its Id
func instanceID(instance types.Instance) string {
	if i, ok := parseInstanceARN(aws.ToString(instance.Arn)); ok {
		return i.id
	}
	return aws.ToString(instance.Id)
}

// fileInstance is the ID of the instance a backup file's object names, or the first object to name one in a file that
// holds a list ("" for none)
func fileInstance(file any) string {
	list, ok := file.([]any)
	if !ok {
		list = []any{file}
	}
	for _, v := range list {
		if id := objectInstance(v, 3); id != "" {
			return id
		}
	}
	return ""
}

// objectInstance finds the instance in an object's ARN fields or its InstanceId, its own before those of the objects in
// it, down to depth levels. Lists in it aren't searched, nor tags, whose keys are the user's.
func objectInstance(v any, depth int) string {
	object, ok := v.(map[string]any)
	if !ok || depth == 0 {
		return ""
	}
	keys := slices.Sorted(maps.Keys(object))
	for _, k := range keys {
		if s, ok := object[k].(string); ok && strings.HasSuffix(strings.ToLower(k), "arn") {
			if i, ok := parseInstanceARN(s); ok {
				return i.id
			}
		}
	}
	if id, ok := object["InstanceId"].(string); ok && id != "" {
		return id
	}
	for _, k := range keys {
		if k == "Tags" {
			continue
		}
		if id := objectInstance(object[k], depth-1); id != "" {
			return id
		}
	}
	return ""
}
