package connect_backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go/aws/arn"

	"github.com/aws/aws-sdk-go/aws/awsutil"

	"github.com/aws/aws-sdk-go/private/protocol/json/jsonutil"

	"github.com/aws/aws-sdk-go/service/connect"
	"github.com/aws/aws-sdk-go/service/connect/connectiface"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/aws/aws-sdk-go/service/s3/s3iface"

	"github.com/sethvargo/go-password/password"
)

type ConnectRestore struct {
	ConnectInstanceId *string
	Session           session.Session
	Source            string
	Element           ConnectElement
	NewName           string
	//destinationArn    arn.ARN
	// connectSvc and s3Svc replace the clients made from Session when set (tests)
	connectSvc connectiface.ConnectAPI
	s3Svc      s3iface.S3API
}

// connectAPI returns the Connect client to restore with: connectSvc when set, otherwise one made from Session
func (cr *ConnectRestore) connectAPI() connectiface.ConnectAPI {
	if cr.connectSvc != nil {
		return cr.connectSvc
	}
	return connect.New(&cr.Session)
}

// s3API returns the S3 client to read sources with: s3Svc when set, otherwise one made from Session
func (cr *ConnectRestore) s3API() s3iface.S3API {
	if cr.s3Svc != nil {
		return cr.s3Svc
	}
	return s3.New(&cr.Session)
}

func (cr *ConnectRestore) Restore() error {

	switch cr.Element {
	case Flows:
		return cr.restoreFlow()
	case RoutingProfiles:
		return cr.restoreRoutingProfile()
	case Users:
		return cr.restoreUser()

	default:
		return errors.New("only restoration of contact flows is supported for now")
	}
}

func (cr *ConnectRestore) restoreUser() error {
	var theUser connect.User

	if err := cr.readJSON(cr.Source, &theUser); err != nil {
		return err
	}

	connectSvc := cr.connectAPI()

	var err error

	//if we have a new user name then we are creating a new flow with the backup, rather than restoring over the top of
	//the old flow.
	if cr.NewName != "" {
		var newProfile connect.CreateUserInput
		awsutil.Copy(&newProfile, &theUser)
		newProfile.Username = aws.String(cr.NewName)
		newProfile.InstanceId = cr.ConnectInstanceId
		newProfile.DirectoryUserId = nil

		res, err := password.Generate(64, 10, 10, false, false)
		if err != nil {
			return fmt.Errorf("could not generate new temporary password: %w", err)
		}
		newProfile.Password = aws.String(res)
		newProfile.Tags = nil

		_, err = connectSvc.CreateUser(&newProfile)

		if err != nil {
			return fmt.Errorf("could not create user: %w", err)

		}

	} else {
		//Update the existing flow in place, this requires several operations.

		//First update the profile name and description
		_, err = connectSvc.UpdateUserIdentityInfo(&connect.UpdateUserIdentityInfoInput{
			InstanceId:   cr.ConnectInstanceId,
			UserId:       theUser.Id,
			IdentityInfo: theUser.IdentityInfo,
		})

		if err != nil {
			return fmt.Errorf("could not update user identity info: %w", err)

		}

		_, err = connectSvc.UpdateUserSecurityProfiles(&connect.UpdateUserSecurityProfilesInput{
			InstanceId:         cr.ConnectInstanceId,
			UserId:             theUser.Id,
			SecurityProfileIds: theUser.SecurityProfileIds,
		})

		if err != nil {
			return fmt.Errorf("could not update user security profile: %w", err)
		}

		_, err = connectSvc.UpdateUserPhoneConfig(&connect.UpdateUserPhoneConfigInput{
			InstanceId:  cr.ConnectInstanceId,
			UserId:      theUser.Id,
			PhoneConfig: theUser.PhoneConfig,
		})

		if err != nil {
			return fmt.Errorf("could not update user phone config: %w", err)
		}

		_, err = connectSvc.UpdateUserRoutingProfile(&connect.UpdateUserRoutingProfileInput{
			InstanceId:       cr.ConnectInstanceId,
			UserId:           theUser.Id,
			RoutingProfileId: theUser.RoutingProfileId,
		})

		if err != nil {
			return fmt.Errorf("could not update user routing profile: %w", err)
		}

		if theUser.HierarchyGroupId != nil {
			_, err = connectSvc.UpdateUserHierarchy(&connect.UpdateUserHierarchyInput{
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

func (cr *ConnectRestore) restoreRoutingProfile() error {

	var theProfile connect.RoutingProfile

	if err := cr.readJSON(cr.Source, &theProfile); err != nil {
		return err
	}
	if theProfile.RoutingProfileId == nil {
		return errors.New("no RoutingProfileId in routing profile source " + cr.Source)
	}

	// The backup writes the profile's queues beside it, in routing-profile-queues/ under a file named for the profile's
	// ID. Read them before changing anything, so a missing or broken queues file leaves the profile as it was.
	queuesSource := cr.siblingSource(RoutingProfileQueues, safeFileName(*theProfile.RoutingProfileId))
	queueConfigs, err := cr.readQueueConfigs(queuesSource)
	if err != nil {
		return err
	}

	connectSvc := cr.connectAPI()
	routingProfileId := theProfile.RoutingProfileId

	//if we have a new name then we are creating a new routing profile with the backup, rather than restoring over the
	//top of the old one.
	if cr.NewName != "" {
		var newProfile connect.CreateRoutingProfileInput
		awsutil.Copy(&newProfile, &theProfile)
		newProfile.Name = aws.String(cr.NewName)
		newProfile.InstanceId = cr.ConnectInstanceId
		newProfile.Tags = nil

		result, err := connectSvc.CreateRoutingProfile(&newProfile)
		if err != nil {
			return fmt.Errorf("could not create routing profile: %w", err)
		}

		routingProfileId = result.RoutingProfileId

	} else {
		//Update the existing profile in place, this requires several operations.

		//First update the profile name and description
		_, err := connectSvc.UpdateRoutingProfileName(&connect.UpdateRoutingProfileNameInput{
			RoutingProfileId: routingProfileId,
			InstanceId:       cr.ConnectInstanceId,
			Name:             theProfile.Name,
			Description:      theProfile.Description,
		})
		if err != nil {
			return fmt.Errorf("could not update routing profile name: %w", err)
		}

		//Then the concurrency
		_, err = connectSvc.UpdateRoutingProfileConcurrency(&connect.UpdateRoutingProfileConcurrencyInput{
			RoutingProfileId:   routingProfileId,
			InstanceId:         cr.ConnectInstanceId,
			MediaConcurrencies: theProfile.MediaConcurrencies,
		})
		if err != nil {
			return fmt.Errorf("could not update routing profile concurrency: %w", err)
		}

		//Now the default outbound queue
		_, err = connectSvc.UpdateRoutingProfileDefaultOutboundQueue(&connect.UpdateRoutingProfileDefaultOutboundQueueInput{
			RoutingProfileId:       routingProfileId,
			InstanceId:             cr.ConnectInstanceId,
			DefaultOutboundQueueId: theProfile.DefaultOutboundQueueId,
		})
		if err != nil {
			return fmt.Errorf("could not update routing profile default outbound queue: %w", err)
		}
	}

	return cr.restoreRoutingProfileQueues(connectSvc, routingProfileId, queueConfigs)
}

// readQueueConfigs reads a routing profile's backed-up queues and turns them into the configs Connect takes
func (cr *ConnectRestore) readQueueConfigs(source string) ([]*connect.RoutingProfileQueueConfig, error) {
	data, err := cr.readSource(source)
	if err != nil {
		return nil, err
	}

	// jsonutil can't fill a top-level list, so split the list here and read each entry with it
	var items []json.RawMessage
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("could not unmarshal routing profile queues %s: %w", source, err)
	}

	var queueConfigs []*connect.RoutingProfileQueueConfig
	for _, item := range items {
		var v connect.RoutingProfileQueueConfigSummary
		if err := jsonutil.UnmarshalJSON(&v, bytes.NewReader(item)); err != nil {
			return nil, fmt.Errorf("could not unmarshal routing profile queues %s: %w", source, err)
		}
		queueConfigs = append(queueConfigs, &connect.RoutingProfileQueueConfig{
			Priority: v.Priority,
			Delay:    v.Delay,
			QueueReference: &connect.RoutingProfileQueueReference{
				QueueId: v.QueueId,
				Channel: v.Channel,
			},
		})
	}
	return queueConfigs, nil
}

func (cr *ConnectRestore) restoreRoutingProfileQueues(connectSvc connectiface.ConnectAPI, routingProfileId *string, queueConfigs []*connect.RoutingProfileQueueConfig) error {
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
	_, _ = connectSvc.AssociateRoutingProfileQueues(&associateQueueProfile)

	updateQueueProfile := connect.UpdateRoutingProfileQueuesInput{
		RoutingProfileId: routingProfileId,
		InstanceId:       cr.ConnectInstanceId,
		QueueConfigs:     queueConfigs,
	}

	if _, err := connectSvc.UpdateRoutingProfileQueues(&updateQueueProfile); err != nil {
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

// readSource reads a backup file: an s3:// object, its key as written, or otherwise a file
func (cr *ConnectRestore) readSource(source string) ([]byte, error) {
	if bucket, key, ok := s3Object(source); ok {
		result, err := cr.s3API().GetObject(&s3.GetObjectInput{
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

// readJSON reads a backup file into destination, a pointer to a Connect struct. The backup writes with jsonutil
// (timestamps as epoch seconds), so it's read back with jsonutil wherever it lives: encoding/json refuses those
// timestamps.
func (cr *ConnectRestore) readJSON(source string, destination interface{}) error {
	data, err := cr.readSource(source)
	if err != nil {
		return err
	}
	if err := jsonutil.UnmarshalJSON(destination, bytes.NewReader(data)); err != nil {
		return fmt.Errorf("could not unmarshal json source %s: %w", source, err)
	}
	return nil
}

//func (cr ConnectRestore) checkSourceConnectInstance(sourceArn string) bool {
//
//	//check to see if the arn and the instance id passed on the command line are the same
//	decodedSourceArn, err := arn.Parse(sourceArn)
//
//	if err != nil {
//		log.Fatal(err)
//	}
//	found := false
//	//different := false
//	//decodedDestinationArn := decodedSourceArn
//	//decodedDestinationArn.Resource = "instance/" + *cr.ConnectInstanceId
//
//	//We need the account id, use sts to obtain this and build the destination arn
//
//	stsSvc := sts.New(&cr.Session)
//
//	result, err := stsSvc.GetCallerIdentity(&sts.GetCallerIdentityInput{})
//	if err != nil {
//		log.Fatal(err)
//	}
//
//	cr.destinationArn, err = arn.Parse(*result.Arn)
//
//	if err != nil {
//		log.Fatal(err)
//	}
//
//	cr.destinationArn.Resource = "instance/" + *cr.ConnectInstanceId
//
//	//check the account id, want to make sure it's a match otherwise we can exit from here
//	//there may be a better way to do this but it will do for now.
//	if cr.destinationArn.AccountID != decodedSourceArn.AccountID {
//		//source and destination account id are different
//		return found
//	}
//
//	if !strings.HasPrefix(decodedSourceArn.Resource, cr.destinationArn.Resource+"/") {
//		//source and destination instance id are different
//		return found
//	}
//
//	//List all connect instances
//	connectSvc := connect.New(&cr.Session)
//
//	_ = connectSvc.ListInstancesPages(&connect.ListInstancesInput{}, func(output *connect.ListInstancesOutput, b bool) bool {
//
//		//iterate through the instances
//
//		for _, v := range output.InstanceSummaryList {
//
//			decodeReturnedArn, _ := arn.Parse(*v.Arn)
//
//			if strings.HasPrefix(decodeReturnedArn.Resource, cr.destinationArn.Resource) {
//				found = true
//				break
//			}
//		}
//		return found
//	})
//
//	return found
//}

func (cr *ConnectRestore) restoreFlow() error {

	var theFlow connect.ContactFlow

	if err := cr.readJSON(cr.Source, &theFlow); err != nil {
		return err
	}

	// The flow's ARN must parse; the value itself isn't used yet
	_, err := arn.Parse(aws.StringValue(theFlow.Arn))
	if err != nil {
		return fmt.Errorf("the flow's ARN: %w", err)
	}

	connectSvc := cr.connectAPI()

	//Check to see if the source is from the same connect account, instance or region.
	//if !cr.checkSourceConnectInstance(*theFlow.Arn) {
	//	//the source is from a different connect account, instance or region to the destination.  The flow can only be
	//	//restored if there are no ARNS in flow for things like queues, announcements etc.
	//	log.Fatal("Restoration of flow is only possible to same connect account, instance and region at this time")
	//
	//}

	//if we have a new flow name then we are creating a new flow with the backup, rather than restoring over the top of
	//the old flow.
	if cr.NewName != "" {
		var newFlow connect.CreateContactFlowInput
		awsutil.Copy(&newFlow, &theFlow)
		newFlow.Name = aws.String(cr.NewName)
		newFlow.InstanceId = cr.ConnectInstanceId
		newFlow.Tags = nil

		_, err = connectSvc.CreateContactFlow(&newFlow)

	} else {

		_, err = connectSvc.UpdateContactFlowContent(&connect.UpdateContactFlowContentInput{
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
