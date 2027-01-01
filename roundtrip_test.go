package connect_backup

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// wantRestore gives, for each type Restore handles, the calls restoring it should make: built from what the source
// instance holds (its Describe and List answers), not from the backup files, so a field the backup or the restore drops
// shows up. Only the fields restore sends are compared (a user's DirectoryUserId is left out by design), and
// roundTripSource sets every one of them, tags included: AWS's own ("aws:") are left out, and an in-place restore puts
// the others back with TagResource. newName is restore --create's name, "" for an in-place restore. Each
// function describes the source's one item of its type: a fixture with two would need the expected item picked by
// file.
var wantRestore = map[ConnectElement]func(t *testing.T, src *fakeConnect, newName string) []interface{}{
	// The fresh instance holds the prompt with the same audio and its own description: only the description and the
	// tags are put back. A copy needs the audio in S3 (noCreate; TestRestorePromptCreate).
	Prompts: func(t *testing.T, src *fakeConnect, newName string) []interface{} {
		return []interface{}{
			&connect.UpdatePromptInput{InstanceId: aws.String(testInstanceID), PromptId: aws.String(testPromptID),
				Description: src.promptDescription},
			tagged(aws.String(testInstanceArn + "/prompt/" + testPromptID)),
		}
	},
	PhoneNumbers: wantPhoneNumber,
	// The fresh instance's flow and module have the backed-up versions and aliases already: nothing is made
	FlowVersions:       func(*testing.T, *fakeConnect, string) []interface{} { return nil },
	FlowModuleVersions: func(*testing.T, *fakeConnect, string) []interface{} { return nil },
	Flows: func(t *testing.T, src *fakeConnect, newName string) []interface{} {
		out, err := src.DescribeContactFlow(context.Background(), &connect.DescribeContactFlowInput{})
		if err != nil {
			t.Fatal(err)
		}
		flow := out.ContactFlow
		if newName != "" {
			return []interface{}{&connect.CreateContactFlowInput{
				Content: flow.Content, Description: flow.Description, InstanceId: aws.String(testInstanceID),
				Name: aws.String(newName), Status: flow.Status, Tags: testRestoredTags(), Type: flow.Type,
			}}
		}
		return []interface{}{&connect.UpdateContactFlowContentInput{
			ContactFlowId: flow.Id, Content: flow.Content, InstanceId: aws.String(testInstanceID),
		}, tagged(flow.Arn)}
	},
	FlowModules: func(t *testing.T, src *fakeConnect, newName string) []interface{} {
		out, err := src.DescribeContactFlowModule(context.Background(), &connect.DescribeContactFlowModuleInput{})
		if err != nil {
			t.Fatal(err)
		}
		m, id := out.ContactFlowModule, aws.String(testInstanceID)
		if newName != "" {
			return []interface{}{&connect.CreateContactFlowModuleInput{
				Content: m.Content, Description: m.Description,
				ExternalInvocationConfiguration: m.ExternalInvocationConfiguration, InstanceId: id,
				Name: aws.String(newName), Settings: m.Settings, Tags: testRestoredTags(),
			}}
		}
		return []interface{}{
			&connect.UpdateContactFlowModuleMetadataInput{ContactFlowModuleId: m.Id, InstanceId: id, Name: m.Name,
				Description: m.Description, State: m.State},
			&connect.UpdateContactFlowModuleContentInput{ContactFlowModuleId: m.Id, InstanceId: id, Content: m.Content,
				Settings: m.Settings},
			tagged(m.Arn),
		}
	},
	Users: func(t *testing.T, src *fakeConnect, newName string) []interface{} {
		out, err := src.DescribeUser(context.Background(), &connect.DescribeUserInput{})
		if err != nil {
			t.Fatal(err)
		}
		u, id := out.User, aws.String(testInstanceID)
		if newName != "" {
			return []interface{}{&connect.CreateUserInput{
				HierarchyGroupId: u.HierarchyGroupId, IdentityInfo: u.IdentityInfo, InstanceId: id,
				PhoneConfig: u.PhoneConfig, RoutingProfileId: u.RoutingProfileId, SecurityProfileIds: u.SecurityProfileIds,
				Tags: testRestoredTags(), Username: aws.String(newName),
				Password: aws.String(maskedPassword),
			}, &connect.AssociateUserProficienciesInput{InstanceId: id, UserId: aws.String(testNewUserID),
				UserProficiencies: joinPages(testUserProficiencyPages())}}
		}
		calls := []interface{}{
			&connect.UpdateUserIdentityInfoInput{InstanceId: id, UserId: u.Id, IdentityInfo: u.IdentityInfo},
			&connect.UpdateUserSecurityProfilesInput{InstanceId: id, UserId: u.Id, SecurityProfileIds: u.SecurityProfileIds},
			&connect.UpdateUserPhoneConfigInput{InstanceId: id, UserId: u.Id, PhoneConfig: u.PhoneConfig},
			&connect.UpdateUserRoutingProfileInput{InstanceId: id, UserId: u.Id, RoutingProfileId: u.RoutingProfileId},
			&connect.UpdateUserHierarchyInput{InstanceId: id, UserId: u.Id, HierarchyGroupId: u.HierarchyGroupId},
		}
		// The fresh instance's user has every backed-up proficiency already: their levels are updated
		calls = append(calls, &connect.UpdateUserProficienciesInput{InstanceId: id, UserId: u.Id,
			UserProficiencies: joinPages(testUserProficiencyPages())})
		return append(calls, tagged(u.Arn))
	},
	Queues: func(t *testing.T, src *fakeConnect, newName string) []interface{} {
		out, err := src.DescribeQueue(context.Background(), &connect.DescribeQueueInput{})
		if err != nil {
			t.Fatal(err)
		}
		q, id := out.Queue, aws.String(testInstanceID)
		if newName != "" {
			var ids []string
			err := eachPage(context.Background(), connect.NewListQueueQuickConnectsPaginator(src,
				&connect.ListQueueQuickConnectsInput{}), func(o *connect.ListQueueQuickConnectsOutput) {
				ids = append(ids, quickConnectIDs(o.QuickConnectSummaryList)...)
			})
			if err != nil {
				t.Fatal(err)
			}
			newID := aws.String(testNewQueueID)
			return []interface{}{
				&connect.CreateQueueInput{Description: q.Description, HoursOfOperationId: q.HoursOfOperationId,
					InstanceId: id, MaxContacts: q.MaxContacts, Name: aws.String(newName),
					OutboundCallerConfig: q.OutboundCallerConfig, Tags: testRestoredTags()},
				// A new queue is enabled, and the source's is disabled
				&connect.UpdateQueueStatusInput{InstanceId: id, QueueId: newID, Status: q.Status},
				&connect.AssociateQueueQuickConnectsInput{InstanceId: id, QueueId: newID, QuickConnectIds: ids},
				&connect.UpdateQueueOutboundEmailConfigInput{InstanceId: id, QueueId: newID,
					OutboundEmailConfig: &types.OutboundEmailConfig{OutboundEmailAddressId: aws.String(testEmailID)}},
			}
		}
		// The fresh instance's queue has the source's quick connects and email addresses already, so they aren't changed
		return []interface{}{
			&connect.UpdateQueueNameInput{InstanceId: id, QueueId: q.QueueId, Name: q.Name, Description: q.Description},
			&connect.UpdateQueueHoursOfOperationInput{InstanceId: id, QueueId: q.QueueId,
				HoursOfOperationId: q.HoursOfOperationId},
			&connect.UpdateQueueMaxContactsInput{InstanceId: id, QueueId: q.QueueId, MaxContacts: q.MaxContacts},
			&connect.UpdateQueueOutboundCallerConfigInput{InstanceId: id, QueueId: q.QueueId,
				OutboundCallerConfig: q.OutboundCallerConfig},
			&connect.UpdateQueueStatusInput{InstanceId: id, QueueId: q.QueueId, Status: q.Status},
			&connect.UpdateQueueOutboundEmailConfigInput{InstanceId: id, QueueId: q.QueueId,
				OutboundEmailConfig: &types.OutboundEmailConfig{OutboundEmailAddressId: aws.String(testEmailID)}},
			tagged(q.QueueArn),
		}
	},
	RoutingProfiles: func(t *testing.T, src *fakeConnect, newName string) []interface{} {
		out, err := src.DescribeRoutingProfile(context.Background(), &connect.DescribeRoutingProfileInput{})
		if err != nil {
			t.Fatal(err)
		}
		p, id := out.RoutingProfile, aws.String(testInstanceID)
		queues, err := src.ListRoutingProfileQueues(context.Background(), &connect.ListRoutingProfileQueuesInput{})
		if err != nil {
			t.Fatal(err)
		}
		var configs []types.RoutingProfileQueueConfig
		for _, q := range queues.RoutingProfileQueueConfigSummaryList {
			configs = append(configs, types.RoutingProfileQueueConfig{
				Priority: q.Priority, Delay: aws.Int32(q.Delay),
				QueueReference: &types.RoutingProfileQueueReference{QueueId: q.QueueId, Channel: q.Channel},
			})
		}

		var calls []interface{}
		profileID := p.RoutingProfileId
		if newName != "" {
			calls = append(calls, &connect.CreateRoutingProfileInput{
				AgentAvailabilityTimer: p.AgentAvailabilityTimer, DefaultOutboundQueueId: p.DefaultOutboundQueueId,
				Description: p.Description, InstanceId: id, MediaConcurrencies: p.MediaConcurrencies,
				Name: aws.String(newName), Tags: testRestoredTags(),
			})
			// The queues go to the profile Connect just created
			profileID = aws.String(testNewProfileID)
		} else {
			calls = append(calls,
				&connect.UpdateRoutingProfileNameInput{RoutingProfileId: profileID, InstanceId: id, Name: p.Name,
					Description: p.Description},
				&connect.UpdateRoutingProfileConcurrencyInput{RoutingProfileId: profileID, InstanceId: id,
					MediaConcurrencies: p.MediaConcurrencies},
				&connect.UpdateRoutingProfileDefaultOutboundQueueInput{RoutingProfileId: profileID, InstanceId: id,
					DefaultOutboundQueueId: p.DefaultOutboundQueueId},
			)
		}
		// Queues the restored-into profile has (a new one has none; in place, what the fake restored into lists) are
		// updated, the rest associated first
		has := map[string]bool{}
		if newName == "" {
			current, err := (&fakeConnect{}).ListRoutingProfileQueues(context.Background(), &connect.ListRoutingProfileQueuesInput{})
			if err != nil {
				t.Fatal(err)
			}
			for _, q := range current.RoutingProfileQueueConfigSummaryList {
				has[aws.ToString(q.QueueId)+"/"+string(q.Channel)] = true
			}
		}
		var associate, update []types.RoutingProfileQueueConfig
		for _, c := range configs {
			if has[aws.ToString(c.QueueReference.QueueId)+"/"+string(c.QueueReference.Channel)] {
				update = append(update, c)
			} else {
				associate = append(associate, c)
			}
		}
		if associate != nil {
			calls = append(calls, &connect.AssociateRoutingProfileQueuesInput{RoutingProfileId: profileID, InstanceId: id,
				QueueConfigs: associate})
		}
		if update != nil {
			calls = append(calls, &connect.UpdateRoutingProfileQueuesInput{RoutingProfileId: profileID, InstanceId: id,
				QueueConfigs: update})
		}
		// The manual assignment queue goes to a new profile; the fresh instance's has it already
		if newName != "" {
			manual, err := src.ListRoutingProfileManualAssignmentQueues(context.Background(),
				&connect.ListRoutingProfileManualAssignmentQueuesInput{})
			if err != nil {
				t.Fatal(err)
			}
			var configs []types.RoutingProfileManualAssignmentQueueConfig
			for _, q := range manual.RoutingProfileManualAssignmentQueueConfigSummaryList {
				configs = append(configs, types.RoutingProfileManualAssignmentQueueConfig{
					QueueReference: &types.RoutingProfileQueueReference{QueueId: q.QueueId, Channel: q.Channel}})
			}
			calls = append(calls, &connect.AssociateRoutingProfileQueuesInput{RoutingProfileId: profileID, InstanceId: id,
				ManualAssignmentQueueConfigs: configs})
		}
		// In place, the timer comes after the queues
		if newName == "" {
			calls = append(calls,
				&connect.UpdateRoutingProfileAgentAvailabilityTimerInput{RoutingProfileId: profileID, InstanceId: id,
					AgentAvailabilityTimer: p.AgentAvailabilityTimer},
				tagged(p.RoutingProfileArn))
		}
		return calls
	},
	// --create doesn't apply to the structure: noCreate skips it
	UserHierarchyStructure: func(t *testing.T, src *fakeConnect, _ string) []interface{} {
		out, err := src.DescribeUserHierarchyStructure(context.Background(), &connect.DescribeUserHierarchyStructureInput{})
		if err != nil {
			t.Fatal(err)
		}
		h := out.HierarchyStructure
		level := func(l *types.HierarchyLevel) *types.HierarchyLevelUpdate {
			if l == nil {
				return nil
			}
			return &types.HierarchyLevelUpdate{Name: l.Name}
		}
		return []interface{}{&connect.UpdateUserHierarchyStructureInput{
			InstanceId: aws.String(testInstanceID),
			HierarchyStructure: &types.HierarchyStructureUpdate{LevelOne: level(h.LevelOne),
				LevelTwo: level(h.LevelTwo), LevelThree: level(h.LevelThree), LevelFour: level(h.LevelFour),
				LevelFive: level(h.LevelFive)},
		}}
	},
	UserHierarchyGroups: func(t *testing.T, src *fakeConnect, newName string) []interface{} {
		out, err := src.DescribeUserHierarchyGroup(context.Background(), &connect.DescribeUserHierarchyGroupInput{})
		if err != nil {
			t.Fatal(err)
		}
		g, id := out.HierarchyGroup, aws.String(testInstanceID)
		if newName != "" {
			// The new group goes under the source group's parent, the group at the level above it
			return []interface{}{&connect.CreateUserHierarchyGroupInput{InstanceId: id, Name: aws.String(newName),
				ParentGroupId: g.HierarchyPath.LevelOne.Id, Tags: testRestoredTags()}}
		}
		return []interface{}{&connect.UpdateUserHierarchyGroupNameInput{InstanceId: id, HierarchyGroupId: g.Id,
			Name: g.Name}, tagged(g.Arn)}
	},
	HoursOfOperation: func(t *testing.T, src *fakeConnect, newName string) []interface{} {
		ctx := context.Background()
		out, err := src.DescribeHoursOfOperation(ctx, &connect.DescribeHoursOfOperationInput{})
		if err != nil {
			t.Fatal(err)
		}
		h, id := out.HoursOfOperation, aws.String(testInstanceID)
		var overrides []types.HoursOfOperationOverride
		for _, page := range src.hoursFake.overrides {
			overrides = append(overrides, page...)
		}
		var parents []types.ParentHoursOfOperationConfig
		for _, p := range h.ParentHoursOfOperations {
			parents = append(parents, types.ParentHoursOfOperationConfig{HoursOfOperationId: p.Id})
		}
		create := func(hoursID *string, o types.HoursOfOperationOverride) *connect.CreateHoursOfOperationOverrideInput {
			return &connect.CreateHoursOfOperationOverrideInput{
				Config: o.Config, Description: o.Description, EffectiveFrom: o.EffectiveFrom,
				EffectiveTill: o.EffectiveTill, HoursOfOperationId: hoursID, InstanceId: id, Name: o.Name,
				OverrideType: o.OverrideType, RecurrenceConfig: o.RecurrenceConfig,
			}
		}
		if newName != "" {
			calls := []interface{}{&connect.CreateHoursOfOperationInput{
				Config: h.Config, Description: h.Description, InstanceId: id, Name: aws.String(newName),
				TimeZone: h.TimeZone, ParentHoursOfOperationConfigs: parents, Tags: testRestoredTags(),
			}}
			for _, o := range overrides {
				calls = append(calls, create(aws.String(testNewHoursID), o))
			}
			return calls
		}
		// The restore's own instance (a fresh fakeConnect) has the default overrides, none of them recurring, and no
		// parent hours: the recurring one is updated, and the parents associated
		calls := []interface{}{&connect.UpdateHoursOfOperationInput{
			HoursOfOperationId: h.HoursOfOperationId, InstanceId: id, Config: h.Config, Description: h.Description,
			Name: h.Name, TimeZone: h.TimeZone,
		}}
		for _, o := range overrides {
			if o.RecurrenceConfig != nil {
				calls = append(calls, &connect.UpdateHoursOfOperationOverrideInput{
					HoursOfOperationId: h.HoursOfOperationId, HoursOfOperationOverrideId: o.HoursOfOperationOverrideId,
					InstanceId: id, Config: o.Config, Description: o.Description, EffectiveFrom: o.EffectiveFrom,
					EffectiveTill: o.EffectiveTill, Name: o.Name, OverrideType: o.OverrideType,
					RecurrenceConfig: o.RecurrenceConfig,
				})
			}
		}
		return append(calls, &connect.AssociateHoursOfOperationsInput{
			HoursOfOperationId: h.HoursOfOperationId, InstanceId: id, ParentHoursOfOperationConfigs: parents,
		}, tagged(h.HoursOfOperationArn))
	},
	SecurityProfiles: func(t *testing.T, src *fakeConnect, newName string) []interface{} {
		sp, id := src.secProfile(), aws.String(testInstanceID)
		p := sp.profile
		if newName != "" {
			return []interface{}{&connect.CreateSecurityProfileInput{
				InstanceId: id, SecurityProfileName: aws.String(newName), Description: p.Description,
				Permissions: joinPages(sp.permissionPages), Applications: joinPages(sp.applicationPages),
				AllowedFlowModules: joinPages(sp.flowModulePages), AllowedAIAgents: joinPages(sp.aiAgentPages),
				AllowedAccessControlTags:             p.AllowedAccessControlTags,
				AllowedAccessControlHierarchyGroupId: p.AllowedAccessControlHierarchyGroupId,
				TagRestrictedResources:               p.TagRestrictedResources,
				HierarchyRestrictedResources:         p.HierarchyRestrictedResources,
				GranularAccessControlConfiguration:   p.GranularAccessControlConfiguration,
				Tags:                                 testRestoredTags(),
			}}
		}
		// The fresh instance's profile (the default) differs from the source's in every setting, so each is sent
		return []interface{}{&connect.UpdateSecurityProfileInput{
			InstanceId: id, SecurityProfileId: p.Id, Description: p.Description,
			Permissions: joinPages(sp.permissionPages), Applications: joinPages(sp.applicationPages),
			AllowedFlowModules: joinPages(sp.flowModulePages), AllowedAIAgents: joinPages(sp.aiAgentPages),
			AllowedAccessControlTags:             p.AllowedAccessControlTags,
			AllowedAccessControlHierarchyGroupId: p.AllowedAccessControlHierarchyGroupId,
			TagRestrictedResources:               p.TagRestrictedResources,
			HierarchyRestrictedResources:         p.HierarchyRestrictedResources,
			GranularAccessControlConfiguration:   p.GranularAccessControlConfiguration,
		}, tagged(p.Arn)}
	},
}

// roundTripSecurityProfile is the source's security profile: every setting restore sends set, each different from
// the default profile's
func roundTripSecurityProfile() *fakeSecurityProfile {
	return &fakeSecurityProfile{
		profile: &types.SecurityProfile{
			AllowedAccessControlHierarchyGroupId: aws.String(testGroupID),
			AllowedAccessControlTags:             map[string]string{"team": "round-trip"},
			Arn:                                  aws.String(testInstanceArn + "/security-profile/" + testSecProfileID),
			Description:                          aws.String("round-trip security profile description"),
			GranularAccessControlConfiguration: &types.GranularAccessControlConfiguration{
				DataTableAccessControlConfiguration: &types.DataTableAccessControlConfiguration{
					PrimaryAttributeAccessControlConfiguration: &types.PrimaryAttributeAccessControlConfigurationItem{
						PrimaryAttributeValues: []types.PrimaryAttributeValue{{AccessType: types.AccessTypeAllow,
							AttributeName: aws.String("example-attribute"), Values: []string{"example-value"}}},
					},
				},
			},
			HierarchyRestrictedResources: []string{"User"},
			Id:                           aws.String(testSecProfileID),
			SecurityProfileName:          aws.String("example-security-profile"),
			TagRestrictedResources:       []string{"User", "Queue"},
			Tags:                         testTags(),
			Type:                         types.SecurityProfileTypeCustomerManaged,
		},
		permissionPages: [][]string{{"BasicAgentAccess"}, {"ContactSearch.View"}},
		applicationPages: [][]types.Application{{{ApplicationPermissions: []string{"ACCESS"},
			Namespace: aws.String("example-round-trip-app"), Type: types.ApplicationTypeMcp}}},
		flowModulePages: [][]types.FlowModule{{{FlowModuleId: aws.String(testModuleID), Type: types.FlowModuleTypeMcp},
			{FlowModuleId: aws.String(testSecModuleID), Type: types.FlowModuleTypeMcp}}},
		aiAgentPages: [][]types.AIAgent{{{Arn: aws.String(testAIAgentArn + "-2"), Type: types.AIAgentTypeThirdParty}}},
	}
}

// wantPhoneNumber is the calls restoring the source's phone number makes: its description, its flow and its tags (the
// fake's number has its own, not testTags). A number can't be made, so it has no --create (noCreate).
func wantPhoneNumber(t *testing.T, src *fakeConnect, _ string) []interface{} {
	out, err := src.DescribePhoneNumber(context.Background(), &connect.DescribePhoneNumberInput{})
	if err != nil {
		t.Fatal(err)
	}
	n := out.ClaimedPhoneNumberSummary
	return []interface{}{
		&connect.UpdatePhoneNumberMetadataInput{PhoneNumberId: n.PhoneNumberId, PhoneNumberDescription: n.PhoneNumberDescription},
		&connect.AssociatePhoneNumberContactFlowInput{InstanceId: aws.String(testInstanceID), PhoneNumberId: n.PhoneNumberId,
			ContactFlowId: aws.String(testFlowID)},
		&connect.TagResourceInput{ResourceArn: n.PhoneNumberArn, Tags: restoredTags(n.Tags)},
	}
}

// wantRestoreByFile is wantRestore for a type whose fixture has several items: each function is given the restored
// file's name too, to pick the item
var wantRestoreByFile = map[ConnectElement]func(t *testing.T, src *fakeConnect, newName, file string) []interface{}{
	// The fresh instance's groups have another distribution, and the non-default one lacks an agent of the source's. Only
	// the default group takes sign-ins and callbacks.
	TrafficDistributionGroups: func(_ *testing.T, src *fakeConnect, _, file string) []interface{} {
		d := src.traffic.distribution
		if file == testDefaultTDGID+jsonExtn {
			return []interface{}{&connect.UpdateTrafficDistributionInput{Id: aws.String(testTDGArnPrefix + testDefaultTDGID),
				AgentConfig: d.AgentConfig, ChannelsConfig: d.ChannelsConfig, SignInConfig: d.SignInConfig,
				TelephonyConfig: d.TelephonyConfig}}
		}
		id := aws.String(testTDGArnPrefix + testTDGID)
		return []interface{}{
			&connect.AssociateTrafficDistributionGroupUserInput{InstanceId: aws.String(testInstanceID),
				TrafficDistributionGroupId: id, UserId: aws.String(src.traffic.users[1])},
			&connect.UpdateTrafficDistributionInput{Id: id, AgentConfig: d.AgentConfig, TelephonyConfig: d.TelephonyConfig},
		}
	},
	// The fresh instance's tables and notifications are the source's: in place, nothing is written. A table's values
	// aren't restored unless asked for.
	Notifications: func(*testing.T, *fakeConnect, string, string) []interface{} { return nil },
	DataTables: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		if newName == "" {
			return nil
		}
		in := aws.String(testInstanceID)
		for _, d := range testDataTables() {
			if safeFileName(aws.ToString(d.Name)) != file {
				continue
			}
			calls := []interface{}{&connect.CreateDataTableInput{InstanceId: in, Name: aws.String(newName),
				Description: d.Description, Status: d.Status, TimeZone: d.TimeZone, ValueLockLevel: d.ValueLockLevel, Tags: d.Tags}}
			if aws.ToString(d.Id) != testDataTableID {
				return calls // the empty table
			}
			for _, page := range testDataTableAttributes() {
				for _, a := range page {
					calls = append(calls, &connect.CreateDataTableAttributeInput{InstanceId: in, DataTableId: aws.String(testNewDataTableID),
						Name: a.Name, Description: a.Description, ValueType: a.ValueType, Primary: a.Primary, Validation: a.Validation})
				}
			}
			return calls
		}
		t.Fatalf("no data table in the source for %s", file)
		return nil
	},
	QuickConnects: func(t *testing.T, src *fakeConnect, newName, file string) []interface{} {
		var q types.QuickConnect
		for _, c := range src.quickConnectList() {
			if safeFileName(aws.ToString(c.Name)) == file {
				q = c
			}
		}
		if q.QuickConnectId == nil {
			t.Fatalf("no quick connect in the source for %s", file)
		}
		id := aws.String(testInstanceID)
		if newName != "" {
			return []interface{}{&connect.CreateQuickConnectInput{Description: q.Description, InstanceId: id,
				Name: aws.String(newName), QuickConnectConfig: q.QuickConnectConfig, Tags: testRestoredTags()}}
		}
		return []interface{}{
			&connect.UpdateQuickConnectNameInput{InstanceId: id, QuickConnectId: q.QuickConnectId, Name: q.Name,
				Description: q.Description},
			&connect.UpdateQuickConnectConfigInput{InstanceId: id, QuickConnectId: q.QuickConnectId,
				QuickConnectConfig: q.QuickConnectConfig},
			tagged(q.QuickConnectARN),
		}
	},
	// In place only: a new one takes an address, not a name (TestRestoreEmailAddressCreate). The fresh instance's has the
	// source's alias already, so that isn't changed, and an address with only itself has nothing to restore.
	EmailAddresses: func(_ *testing.T, _ *fakeConnect, _, file string) []interface{} {
		a := testEmailAddresses()[0]
		if file != aws.ToString(a.EmailAddress)+jsonExtn {
			return nil
		}
		return []interface{}{
			&connect.UpdateEmailAddressMetadataInput{InstanceId: aws.String(testInstanceID), EmailAddressId: a.EmailAddressId,
				Description: a.Description, DisplayName: a.DisplayName},
			&connect.TagResourceInput{ResourceArn: a.EmailAddressArn, Tags: a.Tags},
		}
	},
	// Only the custom status is restored; the instance's own Available and Offline are left alone
	AgentStatuses: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		for _, s := range testAgentStatuses() {
			if aws.ToString(s.Name)+jsonExtn != file || s.Type != types.AgentStatusTypeCustom {
				continue
			}
			id := aws.String(testInstanceID)
			if newName != "" {
				return []interface{}{&connect.CreateAgentStatusInput{InstanceId: id, Name: aws.String(newName),
					Description: s.Description, DisplayOrder: s.DisplayOrder, State: s.State, Tags: restoredTags(s.Tags)}}
			}
			return []interface{}{&connect.UpdateAgentStatusInput{AgentStatusId: s.AgentStatusId, InstanceId: id,
				Name: s.Name, Description: s.Description, DisplayOrder: s.DisplayOrder, State: s.State},
				&connect.TagResourceInput{ResourceArn: s.AgentStatusARN, Tags: restoredTags(s.Tags)}}
		}
		return nil
	},
	// The fresh instance holds each vocabulary with the same content: in place, only its tags are put back
	Vocabularies: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		for _, v := range testVocabularies() {
			if aws.ToString(v.Name)+jsonExtn != file {
				continue
			}
			if newName != "" {
				return []interface{}{&connect.CreateVocabularyInput{InstanceId: aws.String(testInstanceID),
					VocabularyName: aws.String(newName), LanguageCode: v.LanguageCode, Content: v.Content, Tags: v.Tags}}
			}
			if v.Tags == nil {
				return nil
			}
			return []interface{}{&connect.TagResourceInput{ResourceArn: v.Arn, Tags: v.Tags}}
		}
		t.Fatalf("no vocabulary in the source for %s", file)
		return nil
	},
	PredefinedAttributes: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		for _, a := range testPredefinedAttributes() {
			if aws.ToString(a.Name)+jsonExtn != file {
				continue
			}
			var config *types.InputPredefinedAttributeConfiguration
			if a.AttributeConfiguration != nil {
				config = &types.InputPredefinedAttributeConfiguration{
					EnableValueValidationOnAssociation: a.AttributeConfiguration.EnableValueValidationOnAssociation}
			}
			id := aws.String(testInstanceID)
			if newName != "" {
				return []interface{}{&connect.CreatePredefinedAttributeInput{InstanceId: id, Name: aws.String(newName),
					Values: a.Values, Purposes: a.Purposes, AttributeConfiguration: config}}
			}
			return []interface{}{&connect.UpdatePredefinedAttributeInput{InstanceId: id, Name: a.Name, Values: a.Values,
				Purposes: a.Purposes, AttributeConfiguration: config}}
		}
		t.Fatalf("no predefined attribute in the source for %s", file)
		return nil
	},
	// The flow each names is the same instance's, so its ID is kept; CreateTaskTemplate takes no tags, so a new
	// template is tagged once it's made
	TaskTemplates: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		for _, tt := range testTaskTemplates() {
			if aws.ToString(tt.Name)+jsonExtn != file {
				continue
			}
			id := aws.String(testInstanceID)
			var calls []interface{}
			arn := tt.Arn
			if newName != "" {
				calls = append(calls, &connect.CreateTaskTemplateInput{InstanceId: id, Name: aws.String(newName),
					Description: tt.Description, Fields: tt.Fields, Constraints: templateConstraints(tt.Constraints),
					Defaults: templateDefaults(tt.Defaults), Status: tt.Status, ContactFlowId: tt.ContactFlowId, SelfAssignFlowId: tt.SelfAssignFlowId,
					ContactHooks: tt.ContactHooks})
				arn = aws.String(testInstanceArn + "/task-template/" + testNewTaskTemplateID)
			} else {
				calls = append(calls, &connect.UpdateTaskTemplateInput{InstanceId: id, TaskTemplateId: tt.Id,
					Name: tt.Name, Description: tt.Description, Fields: tt.Fields,
					Constraints: templateConstraints(tt.Constraints), Defaults: templateDefaults(tt.Defaults), Status: tt.Status, ContactFlowId: tt.ContactFlowId,
					SelfAssignFlowId: tt.SelfAssignFlowId, ContactHooks: tt.ContactHooks})
			}
			if tags := restoredTags(tt.Tags); tags != nil {
				calls = append(calls, &connect.TagResourceInput{ResourceArn: arn, Tags: tags})
			}
			return calls
		}
		t.Fatalf("no task template in the source for %s", file)
		return nil
	},
	// An edited view's published content is published first, and its newest saved over it
	Views: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		for _, fv := range testFakeViews() {
			v, published := fv.file()
			if aws.ToString(v.Name)+jsonExtn != file {
				continue
			}
			in := aws.String(testInstanceID)
			type content struct {
				c      *types.ViewInputContent
				status types.ViewStatus
			}
			var contents []content
			if v.Status != types.ViewStatusPublished && published != nil {
				contents = append(contents, content{inputContent(published.Content), types.ViewStatusPublished})
			}
			contents = append(contents, content{inputContent(v.Content), v.Status})
			var calls []interface{}
			id := v.Id
			if newName != "" {
				calls = append(calls, &connect.CreateViewInput{InstanceId: in, Name: aws.String(newName),
					Description: v.Description, Content: contents[0].c, Status: contents[0].status,
					Tags: restoredTags(v.Tags)})
				contents, id = contents[1:], aws.String(testNewViewID)
			} else {
				calls = append(calls, &connect.UpdateViewMetadataInput{InstanceId: in, ViewId: id, Name: v.Name,
					Description: v.Description})
			}
			for _, c := range contents {
				calls = append(calls, &connect.UpdateViewContentInput{InstanceId: in, ViewId: id, Content: c.c,
					Status: c.status})
			}
			if tags := restoredTags(v.Tags); tags != nil && newName == "" {
				calls = append(calls, &connect.TagResourceInput{ResourceArn: v.Arn, Tags: tags})
			}
			return calls
		}
		t.Fatalf("no view in the source for %s", file)
		return nil
	},
	// The fresh instance's workspaces are the source's already, so in place nothing is written. A new one is hidden while
	// its images, pages and assignments are put in, never with the theme's link to the source's image.
	Workspaces: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		if newName == "" {
			return nil
		}
		in, id := aws.String(testInstanceID), aws.String(testNewWorkspaceID)
		for _, w := range testWorkspaces() {
			if aws.ToString(w.Name)+jsonExtn != file {
				continue
			}
			calls := []interface{}{&connect.CreateWorkspaceInput{InstanceId: in, Name: aws.String(newName),
				Description: w.Description, Title: w.Title, Tags: restoredTags(w.Tags)},
				&connect.UpdateWorkspaceVisibilityInput{InstanceId: in, WorkspaceId: id, Visibility: types.VisibilityNone}}
			if aws.ToString(w.Id) != testWorkspaceID {
				return calls
			}
			for _, i := range []struct {
				kind       types.MediaType
				form, data string
			}{{types.MediaTypeImageLogoLightHorizontal, "data:image/png;base64,", testLogo},
				{types.MediaTypeImageLogoLightFavicon, "data:image/x-icon;base64,", testFavicon}} {
				calls = append(calls, &connect.ImportWorkspaceMediaInput{InstanceId: in, WorkspaceId: id, MediaType: i.kind,
					MediaSource: aws.String(i.form + base64.StdEncoding.EncodeToString([]byte(i.data)))})
			}
			for _, p := range testWorkspacePages() {
				calls = append(calls, &connect.CreateWorkspacePageInput{InstanceId: in, WorkspaceId: id, Page: p.Page,
					ResourceArn: p.ResourceArn, InputData: p.InputData, Slug: p.Slug})
			}
			return append(calls, &connect.AssociateWorkspaceInput{InstanceId: in, WorkspaceId: id, ResourceArns: []string{
				testInstanceArn + "/agent/" + testUserID, testInstanceArn + "/routing-profile/" + testProfileID}},
				&connect.UpdateWorkspaceVisibilityInput{InstanceId: in, WorkspaceId: id, Visibility: w.Visibility})
		}
		t.Fatalf("no workspace in the source for %s", file)
		return nil
	},
	// An edited metric's published definition is written first, and its saved one after it
	Metrics: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		for _, fm := range testMetrics() {
			if aws.ToString(fm.saved.Id)+jsonExtn != file {
				continue
			}
			contents := []*types.MetricDefinition{fm.saved}
			if fm.published != nil {
				contents = []*types.MetricDefinition{fm.published}
				if !sameMetric(*fm.saved, *fm.published) {
					contents = append(contents, fm.saved)
				}
			}
			in := aws.String(testInstanceID)
			var calls []interface{}
			id := aws.ToString(fm.saved.Id)
			if newName != "" {
				d := contents[0]
				calls = append(calls, &connect.CreateMetricInput{InstanceId: in, Name: aws.String(newName), Description: d.Description,
					MetricCalculation: d.MetricCalculation, Unit: d.Unit, PositiveTrendIndicator: d.PositiveTrendIndicator,
					Status: d.Status, Tags: d.Tags})
				contents, id = contents[1:], testNewMetricID
			}
			for _, d := range contents {
				name, metricID := d.Name, aws.String(id)
				if newName != "" {
					name = aws.String(newName)
				}
				if d.Status == types.MetricStatusSaved {
					metricID = aws.String(id + ":$SAVED")
				}
				calls = append(calls, &connect.UpdateMetricContentInput{InstanceId: in, MetricId: metricID,
					MetricCalculation: d.MetricCalculation, Unit: d.Unit, PositiveTrendIndicator: d.PositiveTrendIndicator},
					&connect.UpdateMetricMetadataInput{InstanceId: in, MetricId: metricID, Name: name, Description: d.Description})
			}
			if newName == "" {
				calls = append(calls, &connect.TagResourceInput{ResourceArn: aws.String(testInstanceArn + "/metric/" + id),
					Tags: fm.saved.Tags})
			}
			return calls
		}
		t.Fatalf("no metric in the source for %s", file)
		return nil
	},
	// An edited test case's published content is written first, and its saved one after it
	TestCases: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		for _, fc := range testTestCases() {
			if aws.ToString(fc.saved.Id)+jsonExtn != file {
				continue
			}
			contents := []*types.TestCase{fc.saved}
			if fc.published != nil {
				contents = []*types.TestCase{fc.published}
				if !sameTestCase(*fc.saved, *fc.published) {
					contents = append(contents, fc.saved)
				}
			}
			in := aws.String(testInstanceID)
			var calls []interface{}
			id := fc.saved.Id
			if newName != "" {
				c := contents[0]
				calls = append(calls, &connect.CreateTestCaseInput{InstanceId: in, Name: aws.String(newName),
					Description: c.Description, Content: c.Content, EntryPoint: c.EntryPoint,
					InitializationData: c.InitializationData, Status: c.Status, Tags: c.Tags})
				contents, id = contents[1:], aws.String(testNewTestCaseID)
			}
			for _, c := range contents {
				name := c.Name
				if newName != "" {
					name = aws.String(newName)
				}
				calls = append(calls, &connect.UpdateTestCaseInput{InstanceId: in, TestCaseId: id, Name: name,
					Description: c.Description, Content: c.Content, EntryPoint: c.EntryPoint,
					InitializationData: c.InitializationData, Status: c.Status})
			}
			if newName == "" {
				calls = append(calls, &connect.TagResourceInput{ResourceArn: fc.saved.Arn, Tags: fc.saved.Tags})
			}
			return calls
		}
		t.Fatalf("no test case in the source for %s", file)
		return nil
	},
	ExtractionDefinitions: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		for _, d := range testExtractionDefinitions() {
			if aws.ToString(d.Name)+jsonExtn != file {
				continue
			}
			in := aws.String(testInstanceID)
			if newName != "" {
				return []interface{}{&connect.CreateExtractionDefinitionInput{InstanceId: in, Name: aws.String(newName),
					Display: d.Display, ExtractionConfiguration: d.ExtractionConfiguration}}
			}
			return []interface{}{&connect.UpdateExtractionDefinitionInput{InstanceId: in,
				ExtractionDefinitionId: d.ExtractionDefinitionId, Name: d.Name, Display: d.Display,
				ExtractionConfiguration: d.ExtractionConfiguration}}
		}
		t.Fatalf("no extraction definition in the source for %s", file)
		return nil
	},
	Rules: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		for _, r := range testRules() {
			if aws.ToString(r.Name)+jsonExtn != file {
				continue
			}
			id := aws.String(testInstanceID)
			if newName != "" {
				return []interface{}{&connect.CreateRuleInput{InstanceId: id, Name: aws.String(newName),
					TriggerEventSource: r.TriggerEventSource, Function: r.Function, Actions: r.Actions,
					PublishStatus: r.PublishStatus, PreEvaluationFilters: r.PreEvaluationFilters, Tags: restoredTags(r.Tags)}}
			}
			calls := []interface{}{&connect.UpdateRuleInput{InstanceId: id, RuleId: r.RuleId, Name: r.Name,
				Function: r.Function, Actions: r.Actions, PublishStatus: r.PublishStatus,
				PreEvaluationFilters: r.PreEvaluationFilters}}
			if r.Tags != nil {
				calls = append(calls, &connect.TagResourceInput{ResourceArn: r.RuleArn, Tags: restoredTags(r.Tags)})
			}
			return calls
		}
		t.Fatalf("no rule in the source for %s", file)
		return nil
	},
	// Both forms already are as backed up in the source, the active one under a newer draft (version 2), so in place
	// only the tags are put back: TestRestoreEvaluationFormVersions restores over changed ones
	EvaluationForms: func(t *testing.T, _ *fakeConnect, newName, file string) []interface{} {
		for _, f := range []types.EvaluationForm{testEvaluationForm(1), testDraftEvaluationForm()} {
			if aws.ToString(f.EvaluationFormId)+jsonExtn != file {
				continue
			}
			id := aws.String(testInstanceID)
			active := f.Status == types.EvaluationFormVersionStatusActive
			if newName != "" {
				calls := []interface{}{&connect.CreateEvaluationFormInput{InstanceId: id, Title: aws.String(newName),
					Description: f.Description, Items: f.Items, ScoringStrategy: f.ScoringStrategy, Tags: restoredTags(f.Tags),
					AsDraft: !active}}
				if active {
					calls = append(calls, &connect.ActivateEvaluationFormInput{InstanceId: id,
						EvaluationFormId: aws.String(testNewEvaluationFormID), EvaluationFormVersion: 1})
				}
				return calls
			}
			var calls []interface{}
			if f.Tags != nil {
				calls = append(calls, &connect.TagResourceInput{ResourceArn: f.EvaluationFormArn, Tags: restoredTags(f.Tags)})
			}
			return calls
		}
		t.Fatalf("no evaluation form in the source for %s", file)
		return nil
	},
}

// tagged is the TagResource call an in-place restore makes for the object at arn: the source's tags, less AWS's own
func tagged(arn *string) *connect.TagResourceInput {
	return &connect.TagResourceInput{ResourceArn: arn, Tags: testRestoredTags()}
}

// roundTripHours are the source's hours of operation, every field restore sends set, with a parent, and its overrides,
// the first made recurring
func roundTripHours() *fakeHours {
	overrides := testHoursOverridePages()
	overrides[0][0].RecurrenceConfig = &types.RecurrenceConfig{RecurrencePattern: &types.RecurrencePattern{
		Frequency: types.RecurrenceFrequencyYearly, Interval: aws.Int32(1), ByMonth: []int32{12}, ByMonthDay: []int32{25},
	}}
	return &fakeHours{
		hours: &types.HoursOfOperation{
			HoursOfOperationArn: aws.String(testInstanceArn + "/operating-hours/" + testHoursID),
			HoursOfOperationId:  aws.String(testHoursID),
			Name:                aws.String("example-hours"),
			Tags:                testTags(),
			Description:         aws.String("example hours description"),
			TimeZone:            aws.String("Europe/Lisbon"),
			Config: []types.HoursOfOperationConfig{{
				Day:       types.HoursOfOperationDaysMonday,
				StartTime: &types.HoursOfOperationTimeSlice{Hours: aws.Int32(9), Minutes: aws.Int32(0)},
				EndTime:   &types.HoursOfOperationTimeSlice{Hours: aws.Int32(17), Minutes: aws.Int32(30)},
			}},
			ParentHoursOfOperations: []types.HoursOfOperationsIdentifier{
				{Id: aws.String(testParentHoursID), Name: aws.String("example-parent-hours")},
			},
		},
		overrides: overrides,
	}
}

// roundTripSource is the fake instance with every field restore sends set, so a dropped one fails the round trip
func roundTripSource() *fakeConnect {
	flow := testFlow()
	flow.Description = aws.String("example flow description")
	flow.Status = types.ContactFlowStatusPublished
	flow.Tags = testTags()

	user := testUser()
	user.Arn = aws.String(testInstanceArn + "/agent/" + testUserID)
	user.Tags = testTags()
	user.HierarchyGroupId = aws.String(testGroupID)
	user.IdentityInfo.Email = aws.String("example.user@example.com")
	user.PhoneConfig = &types.UserPhoneConfig{
		PhoneType:                 types.PhoneTypeDeskPhone,
		AfterContactWorkTimeLimit: 30,
		AutoAccept:                true,
		DeskPhoneNumber:           aws.String("+15555550100"),
	}

	queue := testRestoreQueue()
	queue.QueueArn = aws.String(testInstanceArn + "/queue/" + testQueueID)
	queue.Tags = testTags()

	quickConnects := testQuickConnects()
	for i := range quickConnects {
		quickConnects[i].Tags = testTags()
	}

	return &fakeConnect{
		traffic: fakeTraffic{distribution: testDistribution(10, 20, false, false),
			users: []string{testUserID, "00000000-0000-0000-0000-0000000000d3"}},
		flow:              &flow,
		user:              &user,
		queue:             queue,
		quickConnects:     quickConnects,
		promptDescription: aws.String("example prompt description, as backed up"),
		promptTags:        testTags(),
		routingProfile: &types.RoutingProfile{
			AgentAvailabilityTimer:             types.AgentAvailabilityTimerTimeSinceLastInbound,
			AssociatedManualAssignmentQueueIds: []string{testQueueID},
			DefaultOutboundQueueId:             aws.String(testQueueID),
			Description:                        aws.String("example routing profile description"),
			MediaConcurrencies: []types.MediaConcurrency{
				{Channel: types.ChannelVoice, Concurrency: aws.Int32(1)},
				{Channel: types.ChannelChat, Concurrency: aws.Int32(2)},
			},
			Name:              aws.String("example-routing-profile"),
			RoutingProfileArn: aws.String(testInstanceArn + "/routing-profile/" + testProfileID),
			RoutingProfileId:  aws.String(testProfileID),
			Tags:              testTags(),
		},
		profileQueuePages: [][]types.RoutingProfileQueueConfigSummary{{
			{Channel: types.ChannelVoice, Delay: 5, Priority: aws.Int32(1), QueueId: aws.String(testQueueID),
				QueueName: aws.String("example-queue")},
			{Channel: types.ChannelChat, Delay: 0, Priority: aws.Int32(2), QueueId: aws.String(testQueueID),
				QueueName: aws.String("example-queue")},
		}},
		flowModule: &types.ContactFlowModule{
			Arn:                             aws.String(testInstanceArn + "/flow-module/" + testModuleID),
			Content:                         aws.String(testPlainContent),
			Description:                     aws.String("example flow module description"),
			ExternalInvocationConfiguration: &types.ExternalInvocationConfiguration{Enabled: true},
			Id:                              aws.String(testModuleID),
			Name:                            aws.String("example-module"),
			Settings:                        aws.String(`{"InputParameters":[]}`),
			State:                           types.ContactFlowModuleStateActive,
			Tags:                            testTags(),
		},
		hoursFake:        roundTripHours(),
		securityProfile:  roundTripSecurityProfile(),
		commonFake:       roundTripCommon(),
		integrationsFake: roundTripIntegrations(),
		// A second-level group, so --create has a parent to make it under
		hierarchyGroup: &types.HierarchyGroup{
			Arn: aws.String(testInstanceArn + "/agent-group/" + testGroupID), Tags: testTags(),
			Id: aws.String(testGroupID), LevelId: aws.String("2"), Name: aws.String("example-group"),
			HierarchyPath: &types.HierarchyPath{
				LevelOne: &types.HierarchyGroupSummary{Id: aws.String(testParentGroupID), Name: aws.String("example-parent")},
				LevelTwo: &types.HierarchyGroupSummary{Id: aws.String(testGroupID), Name: aws.String("example-group")},
			},
		},
	}
}

// restoreFiles names, for a type whose backup isn't one file per item in its own folder, the file it's restored from
var restoreFiles = map[ConnectElement]string{
	UserHierarchyStructure: filepath.Join("common", string(UserHierarchyStructure)+".json"),
	Lambdas:                filepath.Join("common", string(Lambdas)+".json"),
	LexBots:                filepath.Join("common", string(LexBots)+".json"),
	LexV2Bots:              filepath.Join("common", string(LexV2Bots)+".json"),
	Attributes:             filepath.Join("common", string(Attributes)+".json"),
}

func init() {
	for _, e := range []ConnectElement{StorageConfigs, ApprovedOrigins, SecurityKeys, IntegrationAssociations,
		AuthenticationProfiles, AttachedFilesConfigurations, DefaultVocabularies} {
		restoreFiles[e] = filepath.Join("common", string(e)+".json")
		noCreate[e] = true
	}
}

// noCreate are the types restore --create doesn't apply to, and those a round trip can't create under a new name: prompts
// (a new prompt's audio has to be in S3: TestRestorePromptCreate) and email addresses (TestRestoreEmailAddressCreate)
var noCreate = map[ConnectElement]bool{UserHierarchyStructure: true, Lambdas: true, LexBots: true, LexV2Bots: true,
	Attributes: true, Prompts: true, PhoneNumbers: true, FlowVersions: true, FlowModuleVersions: true,
	EmailAddresses: true, TrafficDistributionGroups: true, Notifications: true}

// maskedPassword stands in for the random temporary password a new user gets
const maskedPassword = "(generated)"

// mask replaces what a restore legitimately makes up, a new user's random password, so the calls compare
func mask(calls []interface{}) {
	for _, c := range calls {
		if in, ok := c.(*connect.CreateUserInput); ok && in.Password != nil {
			in.Password = aws.String(maskedPassword)
		}
	}
}

// TestWholeBackupRoundTrip backs the whole fake instance up to a folder, then restores every file of every type
// Restore handles into a fresh instance, in place and as a new copy, and checks the restore gave Connect what the
// source instance held
func TestWholeBackupRoundTrip(t *testing.T) {
	src := roundTripSource()
	base := t.TempDir()
	cb := ConnectBackup{
		Svc:             src,
		Lex:             &fakeLex{},
		TheWriter:       &FileWriter{BasePath: base},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}

	for _, element := range RestoreTypes {
		if element == LexV2Definitions {
			continue // backed up only when asked, and restored into Lex: lex_v2_definitions_restore_test.go
		}
		want, ok := wantRestore[element]
		if common, isCommon := wantRestoreCommon[element]; isCommon {
			want, ok = common, true
		}
		byFile, isByFile := wantRestoreByFile[element]
		ok = ok || isByFile
		if !ok {
			t.Errorf("%s: no expected calls for this type: add it to wantRestore", element)
			continue
		}
		var sources []string
		if file, ok := restoreFiles[element]; ok {
			sources = []string{filepath.Join(base, testInstanceID, file)}
		} else {
			dir := filepath.Join(base, testInstanceID, string(element))
			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("%s: %v", element, err)
			}
			for _, f := range files {
				// A prompt's audio is restored with its .json file
				if filepath.Ext(f.Name()) == jsonExtn {
					sources = append(sources, filepath.Join(dir, f.Name()))
				}
			}
		}
		if len(sources) == 0 {
			t.Fatalf("%s: no files backed up", element)
		}
		for _, source := range sources {
			for _, newName := range []string{"", "example-copy"} {
				if newName != "" && noCreate[element] {
					continue
				}
				t.Run(string(element)+"/"+filepath.Base(source)+"/"+map[bool]string{true: "in-place", false: "new"}[newName == ""], func(t *testing.T) {
					dst := &fakeConnect{}
					cr := ConnectRestore{
						ConnectInstanceId: aws.String(testInstanceID),
						Source:            source,
						Element:           element,
						NewName:           newName,
						ConnectSvc:        dst,
					}
					if err := cr.Restore(context.Background()); err != nil {
						t.Fatal(err)
					}
					mask(dst.calls)
					var wantCalls []interface{}
					if isByFile {
						wantCalls = byFile(t, src, newName, filepath.Base(source))
					} else {
						wantCalls = want(t, src, newName)
					}
					if !reflect.DeepEqual(dst.calls, wantCalls) {
						t.Errorf("restore calls differ from the source instance\ngot:  %s\nwant: %s",
							describeCalls(dst.calls), describeCalls(wantCalls))
					}
				})
			}
		}
	}
}

// describeCalls prints calls with their pointers followed, for a failure message
func describeCalls(calls []interface{}) string {
	s := ""
	for _, c := range calls {
		s += "\n  " + reflect.TypeOf(c).Elem().Name() + " " + dump(reflect.ValueOf(c))
	}
	return s
}

func dump(v reflect.Value) string {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return "nil"
		}
		return dump(v.Elem())
	case reflect.Struct:
		s := "{"
		for i := 0; i < v.NumField(); i++ {
			if !v.Type().Field(i).IsExported() {
				continue
			}
			if f := v.Field(i); !f.IsZero() {
				s += v.Type().Field(i).Name + ":" + dump(f) + " "
			}
		}
		return s + "}"
	case reflect.Slice:
		s := "["
		for i := 0; i < v.Len(); i++ {
			s += dump(v.Index(i)) + " "
		}
		return s + "]"
	default:
		return fmt.Sprint(v.Interface())
	}
}
