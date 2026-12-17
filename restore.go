package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/sethvargo/go-password/password"
)

type ConnectRestore struct {
	ConnectInstanceId *string
	Config            aws.Config
	Source            string
	Element           ConnectElement
	NewName           string
	// ConnectSvc and S3Svc, when set, replace the clients made from Config (a caller's own clients, or fakes in tests)
	ConnectSvc ConnectAPI
	S3Svc      S3API
}

// connectAPI returns the Connect client to restore with: ConnectSvc when set, otherwise one made from Config
func (cr *ConnectRestore) connectAPI() ConnectAPI {
	if cr.ConnectSvc != nil {
		return cr.ConnectSvc
	}
	return connect.NewFromConfig(cr.Config)
}

// s3API returns the S3 client to read sources with: S3Svc when set, otherwise one made from Config
func (cr *ConnectRestore) s3API() S3API {
	if cr.S3Svc != nil {
		return cr.S3Svc
	}
	return s3.NewFromConfig(cr.Config)
}

// RestoreTypes are the elements Restore handles, in the order restore --type lists them. restore --type's values and
// help text are built from it, so they can't drift from Restore's switch (TestRestoreHandlesEveryType).
var RestoreTypes = []ConnectElement{Flows, RoutingProfiles, Users}

// RestoreTypeNames is RestoreTypes as strings, for restore --type
func RestoreTypeNames() []string {
	names := make([]string, len(RestoreTypes))
	for i, t := range RestoreTypes {
		names[i] = string(t)
	}
	return names
}

// ErrUnsupportedRestoreType is returned, wrapped, by Restore for an element it can't restore
var ErrUnsupportedRestoreType = errors.New("restore type not supported")

func (cr *ConnectRestore) Restore(ctx context.Context) error {

	switch cr.Element {
	case Flows:
		return cr.restoreFlow(ctx)
	case RoutingProfiles:
		return cr.restoreRoutingProfile(ctx)
	case Users:
		return cr.restoreUser(ctx)

	default:
		return fmt.Errorf("%w: %q, the supported types are %s", ErrUnsupportedRestoreType, cr.Element,
			strings.Join(RestoreTypeNames(), ", "))
	}
}

func (cr *ConnectRestore) restoreUser(ctx context.Context) error {
	var theUser types.User

	if err := cr.readJSON(ctx, cr.Source, &theUser); err != nil {
		return err
	}

	connectSvc := cr.connectAPI()

	var err error

	//if we have a new user name then we are creating a new flow with the backup, rather than restoring over the top of
	//the old flow.
	if cr.NewName != "" {
		// The members aws-sdk-go v1's awsutil.Copy carried over from the backup, less DirectoryUserId and Tags
		newProfile := connect.CreateUserInput{
			HierarchyGroupId:   theUser.HierarchyGroupId,
			IdentityInfo:       theUser.IdentityInfo,
			InstanceId:         cr.ConnectInstanceId,
			PhoneConfig:        theUser.PhoneConfig,
			RoutingProfileId:   theUser.RoutingProfileId,
			SecurityProfileIds: theUser.SecurityProfileIds,
			Username:           aws.String(cr.NewName),
		}

		res, err := password.Generate(64, 10, 10, false, false)
		if err != nil {
			return fmt.Errorf("could not generate new temporary password: %w", err)
		}
		newProfile.Password = aws.String(res)

		_, err = connectSvc.CreateUser(ctx, &newProfile)

		if err != nil {
			return fmt.Errorf("could not create user: %w", err)

		}

	} else {
		//Update the existing flow in place, this requires several operations.

		//First update the profile name and description
		_, err = connectSvc.UpdateUserIdentityInfo(ctx, &connect.UpdateUserIdentityInfoInput{
			InstanceId:   cr.ConnectInstanceId,
			UserId:       theUser.Id,
			IdentityInfo: theUser.IdentityInfo,
		})

		if err != nil {
			return fmt.Errorf("could not update user identity info: %w", err)

		}

		_, err = connectSvc.UpdateUserSecurityProfiles(ctx, &connect.UpdateUserSecurityProfilesInput{
			InstanceId:         cr.ConnectInstanceId,
			UserId:             theUser.Id,
			SecurityProfileIds: theUser.SecurityProfileIds,
		})

		if err != nil {
			return fmt.Errorf("could not update user security profile: %w", err)
		}

		_, err = connectSvc.UpdateUserPhoneConfig(ctx, &connect.UpdateUserPhoneConfigInput{
			InstanceId:  cr.ConnectInstanceId,
			UserId:      theUser.Id,
			PhoneConfig: theUser.PhoneConfig,
		})

		if err != nil {
			return fmt.Errorf("could not update user phone config: %w", err)
		}

		_, err = connectSvc.UpdateUserRoutingProfile(ctx, &connect.UpdateUserRoutingProfileInput{
			InstanceId:       cr.ConnectInstanceId,
			UserId:           theUser.Id,
			RoutingProfileId: theUser.RoutingProfileId,
		})

		if err != nil {
			return fmt.Errorf("could not update user routing profile: %w", err)
		}

		if theUser.HierarchyGroupId != nil {
			_, err = connectSvc.UpdateUserHierarchy(ctx, &connect.UpdateUserHierarchyInput{
				InstanceId:       cr.ConnectInstanceId,
				UserId:           theUser.Id,
				HierarchyGroupId: theUser.HierarchyGroupId,
			})
			if err != nil {
				return fmt.Errorf("could not update user hierarchy: %w", err)
			}

		}

	}
	return err
}

func (cr *ConnectRestore) restoreRoutingProfile(ctx context.Context) error {

	var theProfile types.RoutingProfile

	if err := cr.readJSON(ctx, cr.Source, &theProfile); err != nil {
		return err
	}
	if theProfile.RoutingProfileId == nil {
		return errors.New("no RoutingProfileId in routing profile source " + cr.Source)
	}

	// The backup writes the profile's queues beside it, in routing-profile-queues/ under a file named for the profile's
	// ID. Read them before changing anything, so a missing or broken queues file leaves the profile as it was.
	queuesSource := cr.siblingSource(RoutingProfileQueues, safeFileName(*theProfile.RoutingProfileId))
	queueConfigs, err := cr.readQueueConfigs(ctx, queuesSource)
	if err != nil {
		return err
	}

	connectSvc := cr.connectAPI()
	routingProfileId := theProfile.RoutingProfileId

	//if we have a new name then we are creating a new routing profile with the backup, rather than restoring over the
	//top of the old one.
	if cr.NewName != "" {
		// The members aws-sdk-go v1's awsutil.Copy carried over from the backup, less Tags
		newProfile := connect.CreateRoutingProfileInput{
			AgentAvailabilityTimer: theProfile.AgentAvailabilityTimer,
			DefaultOutboundQueueId: theProfile.DefaultOutboundQueueId,
			Description:            theProfile.Description,
			InstanceId:             cr.ConnectInstanceId,
			MediaConcurrencies:     theProfile.MediaConcurrencies,
			Name:                   aws.String(cr.NewName),
		}

		result, err := connectSvc.CreateRoutingProfile(ctx, &newProfile)
		if err != nil {
			return fmt.Errorf("could not create routing profile: %w", err)
		}

		routingProfileId = result.RoutingProfileId

	} else {
		//Update the existing profile in place, this requires several operations.

		//First update the profile name and description
		_, err := connectSvc.UpdateRoutingProfileName(ctx, &connect.UpdateRoutingProfileNameInput{
			RoutingProfileId: routingProfileId,
			InstanceId:       cr.ConnectInstanceId,
			Name:             theProfile.Name,
			Description:      theProfile.Description,
		})
		if err != nil {
			return fmt.Errorf("could not update routing profile name: %w", err)
		}

		//Then the concurrency
		_, err = connectSvc.UpdateRoutingProfileConcurrency(ctx, &connect.UpdateRoutingProfileConcurrencyInput{
			RoutingProfileId:   routingProfileId,
			InstanceId:         cr.ConnectInstanceId,
			MediaConcurrencies: theProfile.MediaConcurrencies,
		})
		if err != nil {
			return fmt.Errorf("could not update routing profile concurrency: %w", err)
		}

		//Now the default outbound queue
		_, err = connectSvc.UpdateRoutingProfileDefaultOutboundQueue(ctx, &connect.UpdateRoutingProfileDefaultOutboundQueueInput{
			RoutingProfileId:       routingProfileId,
			InstanceId:             cr.ConnectInstanceId,
			DefaultOutboundQueueId: theProfile.DefaultOutboundQueueId,
		})
		if err != nil {
			return fmt.Errorf("could not update routing profile default outbound queue: %w", err)
		}
	}

	return cr.restoreRoutingProfileQueues(ctx, connectSvc, routingProfileId, queueConfigs)
}

// readQueueConfigs reads a routing profile's backed-up queues and turns them into the configs Connect takes
func (cr *ConnectRestore) readQueueConfigs(ctx context.Context, source string) ([]types.RoutingProfileQueueConfig, error) {
	data, err := cr.readSource(ctx, source)
	if err != nil {
		return nil, err
	}

	var items []types.RoutingProfileQueueConfigSummary
	if err := decodeBackup(data, &items); err != nil {
		return nil, fmt.Errorf("could not unmarshal routing profile queues %s: %w", source, err)
	}

	var queueConfigs []types.RoutingProfileQueueConfig
	for _, v := range items {
		queueConfigs = append(queueConfigs, types.RoutingProfileQueueConfig{
			Priority: v.Priority,
			Delay:    &v.Delay,
			QueueReference: &types.RoutingProfileQueueReference{
				QueueId: v.QueueId,
				Channel: v.Channel,
			},
		})
	}
	return queueConfigs, nil
}

func (cr *ConnectRestore) restoreRoutingProfileQueues(ctx context.Context, connectSvc ConnectAPI, routingProfileId *string, queueConfigs []types.RoutingProfileQueueConfig) error {
	// Connect takes at least one queue config, and a profile backed up with no queues has none to restore
	if len(queueConfigs) == 0 {
		return nil
	}

	//For routing profile queues if the queue is not associated you must associate it.  If it's associated then you
	//must update it.  We just use brute force here and call both
	associateQueueProfile := connect.AssociateRoutingProfileQueuesInput{
		RoutingProfileId: routingProfileId,
		InstanceId:       cr.ConnectInstanceId,
		QueueConfigs:     queueConfigs,
	}

	// An error here is expected when the queues are already associated: the update below covers that case.
	_, _ = connectSvc.AssociateRoutingProfileQueues(ctx, &associateQueueProfile)

	updateQueueProfile := connect.UpdateRoutingProfileQueuesInput{
		RoutingProfileId: routingProfileId,
		InstanceId:       cr.ConnectInstanceId,
		QueueConfigs:     queueConfigs,
	}

	if _, err := connectSvc.UpdateRoutingProfileQueues(ctx, &updateQueueProfile); err != nil {
		return fmt.Errorf("could not update routing profile queues: %w", err)
	}
	return nil
}

// s3Object splits an s3://bucket/key source. The key is taken as written, not URL-decoded, as the aws CLI does:
// backup keys hold percent-escapes for unsafe characters in object names (safeFileName), which decoding would turn
// back into "/" and the like, and a "%", "?" or "#" in a key is part of it.
func s3Object(source string) (bucket, key string, ok bool) {
	if len(source) < len("s3://") || !strings.EqualFold(source[:len("s3://")], "s3://") {
		return "", "", false
	}
	bucket, key, _ = strings.Cut(source[len("s3://"):], "/")
	return bucket, key, true
}

// siblingSource is another file of the backup cr.Source came from: fileName (a safeFileName) in element's folder,
// beside the folder holding cr.Source. An s3:// source gives an s3:// key, built with "/" whatever the OS.
func (cr *ConnectRestore) siblingSource(element ConnectElement, fileName string) string {
	if bucket, key, ok := s3Object(cr.Source); ok {
		return "s3://" + bucket + "/" + path.Join(path.Dir(path.Dir(key)), string(element), fileName)
	}
	return filepath.Join(filepath.Dir(filepath.Dir(cr.Source)), string(element), fileName)
}

// cleanS3Key cleans an s3:// source's key as aws-sdk-go v1 did when it cleaned the request path (path.Clean of the key
// under "/", then no leading "/", and a trailing "/" kept), so a "//", "." or leading "/" in the source still names the
// object, and a ".." stops at the bucket. v2 sends a key as given. A trailing "/" is kept because v1 put it back after
// cleaning: "prefix/flows/a.json/" asks for that key, normally missing, not for "prefix/flows/a.json". It reports false
// when no object key is left, such as for "", "/" or ".", rather than ask S3 for one.
func cleanS3Key(key string) (string, bool) {
	cleaned := strings.TrimPrefix(path.Clean("/"+key), "/")
	if cleaned == "" {
		return "", false
	}
	if strings.HasSuffix(key, "/") {
		cleaned += "/"
	}
	return cleaned, true
}

// readSource reads a backup file: an s3:// object, its key cleaned (cleanS3Key), or otherwise a file
func (cr *ConnectRestore) readSource(ctx context.Context, source string) ([]byte, error) {
	if bucket, key, ok := s3Object(source); ok {
		key, ok = cleanS3Key(key)
		if !ok {
			return nil, fmt.Errorf("could not read source %s from S3: no object key", source)
		}
		result, err := cr.s3API().GetObject(ctx, &s3.GetObjectInput{
			Bucket: aws.String(bucket),
			Key:    aws.String(key),
		})
		if err != nil {
			return nil, fmt.Errorf("could not read source %s from S3: %w", source, err)
		}
		data, err := io.ReadAll(result.Body)
		_ = result.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("could not read source %s from S3: %w", source, err)
		}
		return data, nil
	}

	data, err := os.ReadFile(source)
	if err != nil {
		return nil, fmt.Errorf("could not read source from file: %w", err)
	}
	return data, nil
}

// readJSON reads a backup file into destination, a pointer to a Connect struct, in the backup format (backupjson.go):
// encoding/json refuses its timestamps, epoch seconds.
func (cr *ConnectRestore) readJSON(ctx context.Context, source string, destination interface{}) error {
	data, err := cr.readSource(ctx, source)
	if err != nil {
		return err
	}
	if err := decodeBackup(data, destination); err != nil {
		return fmt.Errorf("could not unmarshal json source %s: %w", source, err)
	}
	return nil
}

func (cr *ConnectRestore) restoreFlow(ctx context.Context) error {

	var theFlow types.ContactFlow

	if err := cr.readJSON(ctx, cr.Source, &theFlow); err != nil {
		return err
	}

	// The flow's ARN must parse; the value itself isn't used yet
	_, err := arn.Parse(aws.ToString(theFlow.Arn))
	if err != nil {
		return fmt.Errorf("the flow's ARN: %w", err)
	}

	connectSvc := cr.connectAPI()

	//if we have a new flow name then we are creating a new flow with the backup, rather than restoring over the top of
	//the old flow.
	if cr.NewName != "" {
		// The members aws-sdk-go v1's awsutil.Copy carried over from the backup, less Tags
		newFlow := connect.CreateContactFlowInput{
			Content:     theFlow.Content,
			Description: theFlow.Description,
			InstanceId:  cr.ConnectInstanceId,
			Name:        aws.String(cr.NewName),
			Status:      theFlow.Status,
			Type:        theFlow.Type,
		}

		_, err = connectSvc.CreateContactFlow(ctx, &newFlow)

	} else {

		_, err = connectSvc.UpdateContactFlowContent(ctx, &connect.UpdateContactFlowContentInput{
			ContactFlowId: theFlow.Id,
			Content:       theFlow.Content,
			InstanceId:    cr.ConnectInstanceId,
		})
	}

	if err != nil {
		return fmt.Errorf("could not restore contact flow: %w", err)
	}

	return err
}
