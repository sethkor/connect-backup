package connect_backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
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

type sourceType int

const (
	fileSource sourceType = iota
	s3Source
)

type ConnectRestore struct {
	ConnectInstanceId *string
	Session           session.Session
	Source            string
	location          sourceType
	url               url.URL
	Element           ConnectElement
	NewName           string
	//destinationArn    arn.ARN
	// connectSvc and s3Svc replace the clients made from Session when set (tests)
	connectSvc connectiface.ConnectAPI
	s3Svc      s3iface.S3API
}

// connectAPI returns the Connect client to restore with: connectSvc when set, otherwise one made from Session
func (cr ConnectRestore) connectAPI() connectiface.ConnectAPI {
	if cr.connectSvc != nil {
		return cr.connectSvc
	}
	return connect.New(&cr.Session)
}

// s3API returns the S3 client to read sources with: s3Svc when set, otherwise one made from Session
func (cr ConnectRestore) s3API() s3iface.S3API {
	if cr.s3Svc != nil {
		return cr.s3Svc
	}
	return s3.New(&cr.Session)
}

func (cr ConnectRestore) Restore() error {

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

func (cr ConnectRestore) restoreUser() error {
	var theUser connect.User

	if err := cr.readSource(&theUser); err != nil {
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

func (cr ConnectRestore) restoreRoutingProfile() error {

	var theProfile connect.RoutingProfile

	if err := cr.readSource(&theProfile); err != nil {
		return err
	}

	connectSvc := cr.connectAPI()
	var err error
	//if we have a new flow name then we are creating a new routing profile with the backup, rather than restoring over the top of
	//the old flow.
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

		cr.NewName = *result.RoutingProfileId

	} else {
		//Update the existing flow in place, this requires several operations.

		//First update the profile name and description
		_, err := connectSvc.UpdateRoutingProfileName(&connect.UpdateRoutingProfileNameInput{
			RoutingProfileId: theProfile.RoutingProfileId,
			InstanceId:       cr.ConnectInstanceId,
			Name:             theProfile.Name,
			Description:      theProfile.Description,
		})

		if err != nil {
			return fmt.Errorf("could not update routing profile name: %w", err)
		}

		//Then the concurrency
		_, err = connectSvc.UpdateRoutingProfileConcurrency(&connect.UpdateRoutingProfileConcurrencyInput{
			RoutingProfileId:   theProfile.RoutingProfileId,
			InstanceId:         cr.ConnectInstanceId,
			MediaConcurrencies: theProfile.MediaConcurrencies,
		})

		if err != nil {
			return fmt.Errorf("could not update routing profile concurrency: %w", err)
		}

		//Now the default outbound queue
		//First update the flow name
		_, err = connectSvc.UpdateRoutingProfileDefaultOutboundQueue(&connect.UpdateRoutingProfileDefaultOutboundQueueInput{
			RoutingProfileId:       theProfile.RoutingProfileId,
			InstanceId:             cr.ConnectInstanceId,
			DefaultOutboundQueueId: theProfile.DefaultOutboundQueueId,
		})

		if err != nil {
			return fmt.Errorf("could not update routing profile default outbound queue: %w", err)
		}

		cr.NewName = *theProfile.RoutingProfileId
		if cr.location == fileSource {
			cr.Source = filepath.Dir(filepath.Dir(cr.Source)) + string(os.PathSeparator) + string(RoutingProfileQueues) + "s/" + *theProfile.RoutingProfileId + jsonExtn
		} else {
			newPath := filepath.Dir(filepath.Dir(cr.url.Path)) + string(RoutingProfileQueues) + "s/" + *theProfile.RoutingProfileId + jsonExtn
			cr.Source = "s3://" + cr.url.Host + newPath
		}

	}

	err = cr.restoreRoutingProfileQueue(connectSvc)

	return err
}

func (cr ConnectRestore) restoreRoutingProfileQueue(connectSvc connectiface.ConnectAPI) error {

	theProfileQueueConfig := make([]connect.RoutingProfileQueueConfigSummary, 0)

	if err := cr.readSource(&theProfileQueueConfig); err != nil {
		return err
	}

	var err error

	var queueConfigs []*connect.RoutingProfileQueueConfig

	for _, v := range theProfileQueueConfig {
		queueConfigs = append(queueConfigs, &connect.RoutingProfileQueueConfig{
			Priority: v.Priority,
			Delay:    v.Delay,
			QueueReference: &connect.RoutingProfileQueueReference{
				QueueId: v.QueueId,
				Channel: v.Channel,
			},
		})
	}

	//For routing profiel queues if there queue is not associated you must associate it.  If it's associated then you
	//must update it.  We just use brute force here and call both
	associateQueueProfile := connect.AssociateRoutingProfileQueuesInput{
		RoutingProfileId: aws.String(cr.NewName),
		InstanceId:       cr.ConnectInstanceId,
		QueueConfigs:     queueConfigs,
	}

	// An error here is expected when the queues are already associated: the update below covers that case.
	_, _ = connectSvc.AssociateRoutingProfileQueues(&associateQueueProfile)

	updateQueueProfile := connect.UpdateRoutingProfileQueuesInput{
		RoutingProfileId: aws.String(cr.NewName),
		InstanceId:       cr.ConnectInstanceId,
		QueueConfigs:     queueConfigs,
	}
	//First update the flow name

	_, err = connectSvc.UpdateRoutingProfileQueues(&updateQueueProfile)
	return err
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

func (cr *ConnectRestore) readSource(destination interface{}) error {
	if bucket, key, ok := s3Object(cr.Source); ok {
		cr.location = s3Source
		cr.url = url.URL{Scheme: "s3", Host: bucket, Path: "/" + key}
		var stream io.ReadCloser
		s3Svc := cr.s3API()

		result, err := s3Svc.GetObject(&s3.GetObjectInput{
			Bucket: aws.String(bucket),
			Key:    aws.String(key),
		})

		if err != nil {
			return fmt.Errorf("could not read source from S3: %w", err)
		}
		stream = result.Body
		err = jsonutil.UnmarshalJSON(destination, stream)
		if err != nil {
			return fmt.Errorf("could not unmarshal JSON source: %w", err)
		}
	} else {
		cr.location = fileSource
		//Assume it's a file, try opening it
		fileByte, err := os.ReadFile(cr.Source)
		if err != nil {
			return fmt.Errorf("could not read source from file: %w", err)
		}
		err = json.Unmarshal(fileByte, destination)
		if err != nil {
			return fmt.Errorf("could not unmarshal JSON source: %w", err)
		}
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

func (cr ConnectRestore) restoreFlow() error {

	//is the location S3 or file?
	var theFlow connect.ContactFlow

	if err := cr.readSource(&theFlow); err != nil {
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
