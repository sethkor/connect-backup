package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/sethvargo/go-password/password"
)

// userBackup is one user's backup file: the user as DescribeUser returns it, its members at the top of the file as
// before, and the user's proficiencies (ListUserProficiencies, every page; "[]" when it has none) under Proficiencies.
// A file without Proficiencies is from an older version, or one whose proficiencies couldn't be listed.
type userBackup struct {
	types.User
	Proficiencies []types.UserProficiency
}

func (cb ConnectBackup) backupUsers(ctx context.Context) error {
	cb.start(Users, "Users")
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
			if result.User == nil || result.User.Username == nil {
				errs = append(errs, cb.done(Users, fmt.Errorf("describe user %s: Connect returned no user", id)))
				continue
			}
			// A user whose proficiencies can't be listed is counted as failed. Where it has no file yet (writeItem) it's
			// written without them: the rest of the user is worth keeping, and its restore then leaves the user's
			// proficiencies as they are. A user deleted since it was described is skipped, as one deleted before is.
			b := userBackup{User: *result.User}
			listErr := cb.userProficiencies(ctx, v.Id, &b)
			if listErr != nil && expected(listErr) {
				errs = append(errs, cb.describeFailed(Users, listErr, "list user %s's proficiencies", id))
				continue
			}
			listErr = wrapf(listErr, "list user %s's proficiencies", id)
			errs = append(errs, cb.item(Users, errors.Join(listErr,
				wrapf(withoutPath(cb.writeItem(b, listErr == nil)), "write user %s", id)), "user %s", id))
		}
	})

	if err != nil {
		errs = append(errs, cb.done(Users, wrapf(err, "list users")))
	}
	return errors.Join(errs...)
}

// userProficiencies lists the user's proficiencies, every page, into b. On a failure b gets none.
func (cb ConnectBackup) userProficiencies(ctx context.Context, userID *string, b *userBackup) error {
	list := []types.UserProficiency{}
	err := eachPage(ctx, connect.NewListUserProficienciesPaginator(cb.Svc, &connect.ListUserProficienciesInput{
		InstanceId: cb.ConnectInstance.Id, UserId: userID,
	}), func(o *connect.ListUserProficienciesOutput) {
		list = append(list, o.UserProficiencyList...)
	})
	if err != nil {
		return err
	}
	b.Proficiencies = list
	return nil
}

// restoreUser restores a user in place, by the user's ID (in another instance, the user of the username there), or with
// --create as a new user of that username, with a generated password only where Connect manages the instance's
// identity. The user's routing profile, hierarchy group and security profiles are mapped to the instance restored into
// (remap.go). Its proficiencies, when the file has them, are restored last (restoreUserProficiencies).
func (cr *ConnectRestore) restoreUser(ctx context.Context) error {
	var b userBackup

	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	theUser := b.User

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
			RoutingProfileId:   theUser.RoutingProfileId,
			SecurityProfileIds: theUser.SecurityProfileIds,
			Tags:               restoredTags(theUser.Tags),
			Username:           aws.String(cr.NewName),
		}

		// Connect refuses the per-channel settings together with PhoneConfig, which gives the voice ones again
		if hasChannelSettings(theUser) {
			newProfile.AfterContactWorkConfigs = theUser.AfterContactWorkConfigs
			newProfile.AutoAcceptConfigs = theUser.AutoAcceptConfigs
			newProfile.PersistentConnectionConfigs = theUser.PersistentConnectionConfigs
			newProfile.PhoneNumberConfigs = theUser.PhoneNumberConfigs
			newProfile.VoiceEnhancementConfigs = voiceEnhancement(theUser)
		} else {
			newProfile.PhoneConfig = theUser.PhoneConfig
		}

		// Connect wants a password where it manages identity itself, and refuses one anywhere else
		identity, err := m.targetIdentity(ctx)
		if err != nil {
			return err
		}
		if identity == types.DirectoryTypeConnectManaged {
			res, err := password.Generate(64, 10, 10, false, false)
			if err != nil {
				return fmt.Errorf("could not generate new temporary password: %w", err)
			}
			newProfile.Password = aws.String(res)
		}
		newProfile.IdentityInfo = identityFor(identity, theUser.IdentityInfo)

		out, err := connectSvc.CreateUser(ctx, &newProfile, sendZeroTimes)

		if err != nil {
			return fmt.Errorf("could not create user: %w", err)

		}
		m.made(Users, objectRef{id: aws.ToString(theUser.Id), name: cr.NewName, own: cr.NewName}, out.UserId)
		return madeButFailed("user", cr.NewName, out.UserId,
			cr.restoreUserProficiencies(ctx, connectSvc, out.UserId, b.Proficiencies, proficiencyKeys{}))

	} else {
		//Update the existing user in place, this requires several operations.
		if theUser.Id, err = m.objectID(ctx, Users, theUser.Id, aws.ToString(theUser.Username)); err != nil {
			return err
		}
		if m.isMadeFrom(theUser.Id, cr.Source) {
			return nil // just made from this file (restore --all --create-missing), with everything
		}
		// The user's proficiencies are listed before anything changes, so a failed list leaves the user as it was
		var has proficiencyKeys
		if has, err = cr.userProficiencies(ctx, connectSvc, theUser.Id, b.Proficiencies); err != nil {
			return err
		}

		// The backup of a SAML instance has no email addresses, so only another instance needs asking
		if i := theUser.IdentityInfo; i != nil && i.Email != nil && !m.sameInstance() {
			identity, err := m.targetIdentity(ctx)
			if err != nil {
				return err
			}
			theUser.IdentityInfo = identityFor(identity, i)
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

		// Not both: UpdateUserPhoneConfig would set every channel's after contact work time to the voice one
		if hasChannelSettings(theUser) {
			_, err = connectSvc.UpdateUserConfig(ctx, &connect.UpdateUserConfigInput{
				InstanceId:                  cr.ConnectInstanceId,
				UserId:                      theUser.Id,
				AfterContactWorkConfigs:     theUser.AfterContactWorkConfigs,
				AutoAcceptConfigs:           theUser.AutoAcceptConfigs,
				PersistentConnectionConfigs: theUser.PersistentConnectionConfigs,
				PhoneNumberConfigs:          theUser.PhoneNumberConfigs,
				VoiceEnhancementConfigs:     voiceEnhancement(theUser),
			}, sendZeroTimes)
			if err != nil {
				return fmt.Errorf("could not update the user's per-channel settings: %w", err)
			}
		} else {
			_, err = connectSvc.UpdateUserPhoneConfig(ctx, &connect.UpdateUserPhoneConfigInput{
				InstanceId:  cr.ConnectInstanceId,
				UserId:      theUser.Id,
				PhoneConfig: theUser.PhoneConfig,
			})
			if err != nil {
				return fmt.Errorf("could not update user phone config: %w", err)
			}
		}

		_, err = connectSvc.UpdateUserRoutingProfile(ctx, &connect.UpdateUserRoutingProfileInput{
			InstanceId:       cr.ConnectInstanceId,
			UserId:           theUser.Id,
			RoutingProfileId: theUser.RoutingProfileId,
		})

		if err != nil {
			return fmt.Errorf("could not update user routing profile: %w", err)
		}

		// With no group in the backup, this takes the user out of the one it's in
		_, err = connectSvc.UpdateUserHierarchy(ctx, &connect.UpdateUserHierarchyInput{
			InstanceId:       cr.ConnectInstanceId,
			UserId:           theUser.Id,
			HierarchyGroupId: theUser.HierarchyGroupId,
		})
		if err != nil {
			return fmt.Errorf("could not update user hierarchy: %w", err)
		}
		if err := cr.restoreUserProficiencies(ctx, connectSvc, theUser.Id, b.Proficiencies, has); err != nil {
			return err
		}
		// The user is named by its ID here, not its username
		err = wrapf(cr.restoreTags(ctx, connectSvc, theUser.Arn, theUser.Id, theUser.Tags), "user %s",
			aws.ToString(theUser.Id))

	}
	return err
}

// identityFor is a user's details as an instance that manages identity that way takes them: Connect refuses an email
// address where users sign in with SAML. The secondary email address is kept.
func identityFor(identity types.DirectoryType, i *types.UserIdentityInfo) *types.UserIdentityInfo {
	if identity != types.DirectoryTypeSaml || i == nil {
		return i
	}
	without := *i
	without.Email = nil
	return &without
}

// hasChannelSettings says whether the backup holds the user's per-channel settings, as Connect gives them for every
// user. A backup made before Connect had them holds PhoneConfig alone.
func hasChannelSettings(u types.User) bool {
	return len(u.AfterContactWorkConfigs)+len(u.AutoAcceptConfigs)+len(u.PersistentConnectionConfigs)+
		len(u.PhoneNumberConfigs)+len(u.VoiceEnhancementConfigs) > 0
}

// voiceEnhancement is the user's voice enhancement settings as Connect takes them: it gives a user with none an empty
// mode, which it doesn't take back, for NONE
func voiceEnhancement(u types.User) []types.VoiceEnhancementConfig {
	configs := slices.Clone(u.VoiceEnhancementConfigs)
	for i := range configs {
		if configs[i].VoiceEnhancementMode == "" {
			configs[i].VoiceEnhancementMode = types.VoiceEnhancementModeNone
		}
	}
	return configs
}

// sendZeroTimes is a request option for CreateUser and UpdateUserConfig: it puts back each channel's after contact work
// time of 0 (no limit), which the SDK leaves out and Connect then takes as no change
func sendZeroTimes(o *connect.Options) { editBody(o, "connectBackupZeroTimes", addZeroTimes) }

// addZeroTimes adds "AfterContactWorkTimeLimit": 0 to each after contact work setting in body, a request's JSON, that
// has no time
func addZeroTimes(body []byte) ([]byte, error) {
	return editJSON(body, func(request map[string]any) {
		channels, _ := request["AfterContactWorkConfigs"].([]any)
		for _, c := range channels {
			channel, _ := c.(map[string]any)
			for _, k := range []string{"AfterContactWorkConfig", "AgentFirstCallbackAfterContactWorkConfig"} {
				if config, ok := channel[k].(map[string]any); ok && config["AfterContactWorkTimeLimit"] == nil {
					config["AfterContactWorkTimeLimit"] = 0
				}
			}
		}
	})
}

// maxUserProficiencies is the most proficiencies AssociateUserProficiencies and UpdateUserProficiencies take in one
// call
const maxUserProficiencies = 20

// proficiencyKey is a proficiency's attribute and value, which name it
type proficiencyKey struct{ name, value string }

// proficiencyKeys is the set of proficiencies a user has
type proficiencyKeys map[proficiencyKey]bool

// userProficiencies lists the proficiencies the user has, when the backup has any to restore (else there's nothing to
// list them for)
func (cr *ConnectRestore) userProficiencies(ctx context.Context, svc ConnectAPI, userID *string, want []types.UserProficiency) (proficiencyKeys, error) {
	has := proficiencyKeys{}
	if len(want) == 0 {
		return has, nil
	}
	err := eachPage(ctx, connect.NewListUserProficienciesPaginator(svc, &connect.ListUserProficienciesInput{
		InstanceId: cr.ConnectInstanceId, UserId: userID,
	}), func(o *connect.ListUserProficienciesOutput) {
		for _, p := range o.UserProficiencyList {
			has[proficiencyKey{aws.ToString(p.AttributeName), aws.ToString(p.AttributeValue)}] = true
		}
	})
	if err != nil {
		return nil, fmt.Errorf("could not list user proficiencies: %w", err)
	}
	return has, nil
}

// restoreUserProficiencies gives the user the backed-up proficiencies: it associates those not in has, the user's
// own (userProficiencies; none for a user just made), by attribute name and value, and updates the level of those in
// it. Proficiencies the user has that the backup doesn't are left. A file without Proficiencies (an older version's,
// or one whose proficiencies couldn't be listed) leaves them all as they are. Attributes are named, not mapped: the
// target needs predefined attributes of the same names (restore --all restores them first).
func (cr *ConnectRestore) restoreUserProficiencies(ctx context.Context, svc ConnectAPI, userID *string, want []types.UserProficiency, has proficiencyKeys) error {
	var associate, update []types.UserProficiency
	for _, p := range want {
		if has[proficiencyKey{aws.ToString(p.AttributeName), aws.ToString(p.AttributeValue)}] {
			update = append(update, p)
		} else {
			associate = append(associate, p)
		}
	}
	for chunk := range slices.Chunk(associate, maxUserProficiencies) {
		if _, err := svc.AssociateUserProficiencies(ctx, &connect.AssociateUserProficienciesInput{
			InstanceId: cr.ConnectInstanceId, UserId: userID, UserProficiencies: chunk,
		}); err != nil {
			return fmt.Errorf("could not add user proficiencies: %w", err)
		}
	}
	for chunk := range slices.Chunk(update, maxUserProficiencies) {
		if _, err := svc.UpdateUserProficiencies(ctx, &connect.UpdateUserProficienciesInput{
			InstanceId: cr.ConnectInstanceId, UserId: userID, UserProficiencies: chunk,
		}); err != nil {
			return fmt.Errorf("could not update user proficiencies: %w", err)
		}
	}
	return nil
}
