package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/sethvargo/go-password/password"
)

func (cb ConnectBackup) backupUsers(ctx context.Context) error {
	log.Println("Backing up Users")
	var errs []error
	err := eachPage(ctx, connect.NewListUsersPaginator(cb.Svc, &connect.ListUsersInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListUsersOutput) {
		for _, v := range output.UserSummaryList {
			// Users are named by ID: usernames stay out of the logs (writers.go)
			id := aws.ToString(v.Id)

			result, err := cb.Svc.DescribeUser(ctx, &connect.DescribeUserInput{
				InstanceId: cb.ConnectInstance.Id,
				UserId:     v.Id,
			})

			if err != nil {
				errs = append(errs, cb.describeFailed(Users, err, "describe user %s", id))
				continue
			}
			errs = append(errs, cb.done(Users, wrapf(withoutPath(cb.TheWriter.write(*result.User)), "write user %s", id)))

		}
	})

	if err != nil {
		errs = append(errs, cb.done(Users, wrapf(err, "list users")))
	}
	return errors.Join(errs...)
}

// restoreUser restores a user in place, by the user's ID (in another instance, the user of the username there), or with
// --create as a new user of that username. The user's routing profile, hierarchy group and security profiles are
// mapped to the instance restored into (remap.go).
func (cr *ConnectRestore) restoreUser(ctx context.Context) error {
	var theUser types.User

	if err := cr.readJSON(ctx, cr.Source, &theUser); err != nil {
		return err
	}

	// Every reference is mapped before anything changes, and every one that can't be is reported
	m := cr.mapper(theUser.Arn)
	var errs []error
	var err error
	if theUser.RoutingProfileId, err = m.refID(ctx, RoutingProfiles, theUser.RoutingProfileId, ""); err != nil {
		errs = append(errs, err)
	}
	if theUser.HierarchyGroupId, err = m.refID(ctx, UserHierarchyGroups, theUser.HierarchyGroupId, ""); err != nil {
		errs = append(errs, err)
	}
	if theUser.SecurityProfileIds, err = m.refIDs(ctx, SecurityProfiles, theUser.SecurityProfileIds); err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("could not map user %q to instance %s: %w", aws.ToString(theUser.Username),
			aws.ToString(cr.ConnectInstanceId), err)
	}

	connectSvc := cr.connectAPI()

	//if we have a new user name then we are creating a new flow with the backup, rather than restoring over the top of
	//the old flow.
	if cr.NewName != "" {
		// The members aws-sdk-go v1's awsutil.Copy carried over from the backup, less DirectoryUserId
		newProfile := connect.CreateUserInput{
			HierarchyGroupId:   theUser.HierarchyGroupId,
			IdentityInfo:       theUser.IdentityInfo,
			InstanceId:         cr.ConnectInstanceId,
			PhoneConfig:        theUser.PhoneConfig,
			RoutingProfileId:   theUser.RoutingProfileId,
			SecurityProfileIds: theUser.SecurityProfileIds,
			Tags:               restoredTags(theUser.Tags),
			Username:           aws.String(cr.NewName),
		}

		res, err := password.Generate(64, 10, 10, false, false)
		if err != nil {
			return fmt.Errorf("could not generate new temporary password: %w", err)
		}
		newProfile.Password = aws.String(res)

		out, err := connectSvc.CreateUser(ctx, &newProfile)

		if err != nil {
			return fmt.Errorf("could not create user: %w", err)

		}
		m.made(Users, objectRef{id: aws.ToString(theUser.Id), name: cr.NewName, own: cr.NewName}, out.UserId)

	} else {
		//Update the existing user in place, this requires several operations.
		if theUser.Id, err = m.objectID(ctx, Users, theUser.Id, aws.ToString(theUser.Username)); err != nil {
			return err
		}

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
		err = cr.restoreTags(ctx, connectSvc, theUser.Arn, theUser.Id, theUser.Tags)

	}
	return err
}
