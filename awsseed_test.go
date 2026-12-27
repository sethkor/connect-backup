//go:build awsintegration

package connect_backup

// The seeder for the integration tests (awsintegration_test.go): it fills a Connect instance with at least one of each
// object type connect-backup backs up, all named with seedPrefix. It converges rather than creates: an object that's
// already there is found by name and kept, and the fields the tests change are set back, so it runs on every test run
// against long-lived instances and also puts back anything a run that died left changed.
//
// The test function, seedFunction, is made outside this repo (its role can't be made by the tests' role), in the
// instance's account and Region; the seeder associates it with the instance, and Connect adds the function's resource
// policy for connect.amazonaws.com with the caller's lambda:AddPermission (the tests' role may add that permission
// only for that principal). The test Lex V2 bot is
// made and associated with the source instance outside this repo too: the tests' role has no Lex permissions and can't
// associate bots.
//
// The source instance also gets a prompt with known audio (seedPromptIn); any copy the prompt restore test left is
// deleted. Not seeded: the instance's attributes (the test instances' Terraform owns them), but for seedAttribute, which
// the seeder sets back to the instances' own value in case a run that died left it changed.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// seedPrefix starts the name of everything the seeder makes, so the tests can tell it from Connect's own defaults
const seedPrefix = "cbit "

// The seeded objects' names. seedOddQueue has a "/", a ".." and non-ASCII letters, for file naming (issues 51 and 85).
const (
	seedHours          = seedPrefix + "hours"
	seedChildHours     = seedPrefix + "child hours" // a child of seedHours
	seedOverride       = seedPrefix + "override"    // on seedHours
	seedQueue          = seedPrefix + "queue"
	seedOddQueue       = seedPrefix + "queue/../é ü"
	seedRoutingProfile = seedPrefix + "routing profile"
	seedQuickConnect   = seedPrefix + "quick connect"      // a queue quick connect, to seedQueue
	seedUserQC         = seedPrefix + "user quick connect" // to seedUser
	seedPlainFlow      = seedPrefix + "plain flow"
	seedQueueFlow      = seedPrefix + "queue flow"
	seedModule         = seedPrefix + "module"
	seedSecProfile     = seedPrefix + "security profile"
	seedAgentStatus    = seedPrefix + "agent status"
	seedPredefined     = "cbit-language"                       // a predefined attribute, which users' proficiencies name
	seedTransferFlow   = seedPrefix + "transfer flow"          // a queue transfer flow
	seedTransferQC     = seedPrefix + "transfer quick connect" // a queue quick connect, to seedQueue with seedTransferFlow
	seedUserCopy       = "cbit-agent-copy"                     // made by a check, which deletes it
	seedUser           = "cbit-agent"                          // usernames take no spaces
	seedUserFirstName  = "Integration"
	seedDescription    = "Seeded by connect-backup's integration tests"
	seedFunction       = "sethkor-connect-test-function" // made outside this repo
)

// seedAttribute is the instance attribute the attributes restore test changes, and seedAttributeValue the value the
// test instances are made with (outside this repo), which the seeder sets back. Using the best available voice is
// harmless to change, and the tests' role may change it (not the calling attributes).
const (
	seedAttribute      = types.InstanceAttributeTypeAutoResolveBestVoices
	seedAttributeValue = "false"
)

// seedSecPermissions are the seeded security profile's permissions
var seedSecPermissions = []string{"BasicAgentAccess", "OutboundCallAccess"}

// seedLevels are the user hierarchy's level names, top first; seedGroups the group made at each level, each the
// parent of the next
var (
	seedLevels = []string{seedPrefix + "level 1", seedPrefix + "level 2", seedPrefix + "level 3"}
	seedGroups = []string{seedPrefix + "group 1", seedPrefix + "group 1.1", seedPrefix + "group 1.1.1"}
)

// seedChangedSuffix is added to a hierarchy level's and a group's name by the hierarchy restore test, which restores
// them; the seeder takes it off again if an earlier run stopped before that
const seedChangedSuffix = " changed"

// seeded holds the IDs and ARNs of what the seeder made or found
type seeded struct {
	hoursID          string
	queueIDs         map[string]string // by name
	queueARNs        map[string]string
	routingProfileID string
	groupIDs         []string // seedGroups' IDs, in order
	userID           string
	flowIDs          map[string]string
	quickConnectIDs  map[string]string // by name
	functionARN      string            // seedFunction's
	agentStatusID    string            // seedAgentStatus's
	ruleID           string            // seedRule's
	evaluationFormID string            // seedEvaluationForm's
	// ruleSkipped and formSkipped say why the rule or evaluation form couldn't be seeded (seedRuleIn): "" when it was
	ruleSkipped, formSkipped string
	// ruleDenied says the role was denied a rule call the seeder makes: ListRules, or UpdateRule or CreateRule (a role
	// may list rules but not write them)
	ruleDenied bool
	viewIDs    map[string]string // by name
	// unseeded holds the optional steps (deniableSeed) the role was denied, by the step's name, with the error
	unseeded map[string]error
	// vocabularyID is seedVocabulary's and vocabularyState its state, "" when it couldn't be found or made:
	// vocabularySkipped then says why. defaultVocabularySkipped says why it isn't its language's default.
	vocabularyID                                string
	vocabularyState                             types.VocabularyState
	vocabularySkipped, defaultVocabularySkipped string
	promptSkipped                               string // why seedPrompt couldn't be made or set back: "" when it was
}

// plainFlowContent is a flow that refers to nothing in its instance, so it can be restored into another one
const plainFlowContent = `{"Version":"2019-10-30","StartAction":"disconnect","Actions":[` +
	`{"Identifier":"disconnect","Type":"DisconnectParticipant","Parameters":{},"Transitions":{}}]}`

// queueFlowContent is a flow that sets a queue, by ARN, and transfers to it
func queueFlowContent(queueARN string) string {
	return `{"Version":"2019-10-30","StartAction":"set-queue","Actions":[` +
		`{"Identifier":"set-queue","Type":"UpdateContactTargetQueue","Parameters":{"QueueId":"` + queueARN + `"},` +
		`"Transitions":{"NextAction":"transfer","Errors":[{"NextAction":"disconnect","ErrorType":"NoMatchingError"}]}},` +
		`{"Identifier":"transfer","Type":"TransferContactToQueue","Parameters":{},` +
		`"Transitions":{"NextAction":"disconnect","Errors":[{"NextAction":"disconnect","ErrorType":"QueueAtCapacity"},` +
		`{"NextAction":"disconnect","ErrorType":"NoMatchingError"}]}},` +
		`{"Identifier":"disconnect","Type":"DisconnectParticipant","Parameters":{},"Transitions":{}}]}`
}

// moduleContent is a flow module that ends at once
const moduleContent = `{"Version":"2019-10-30","StartAction":"end","Actions":[` +
	`{"Identifier":"end","Type":"EndFlowModuleExecution","Parameters":{},"Transitions":{}}],` +
	`"Settings":{"InputParameters":[],"OutputParameters":[],"Transitions":[` +
	`{"DisplayName":"Success","ReferenceName":"Success","Description":""},` +
	`{"DisplayName":"Error","ReferenceName":"Error","Description":""}]}}`

// seedInstance converges instance id to the seeded state
func seedInstance(ctx context.Context, svc *connect.Client, id string) (*seeded, error) {
	s := &seeded{queueIDs: map[string]string{}, queueARNs: map[string]string{}, flowIDs: map[string]string{},
		quickConnectIDs: map[string]string{}, viewIDs: map[string]string{}, unseeded: map[string]error{}}
	in := aws.String(id)
	steps := []struct {
		what string
		fn   func() error
	}{
		{"hours of operation", func() error { return s.seedHours(ctx, svc, in) }},
		{"queues", func() error { return s.seedQueues(ctx, svc, in) }},
		{"routing profile", func() error { return s.seedRoutingProfile(ctx, svc, in) }},
		{"user hierarchy", func() error { return s.seedHierarchy(ctx, svc, in) }},
		{"predefined attribute", func() error { return seedPredefinedAttributeIn(ctx, svc, in) }},
		{"user", func() error { return s.seedUser(ctx, svc, in) }},
		{"user proficiency", func() error { return s.seedUserProficiency(ctx, svc, in) }},
		{"routing profile proficiency settings", func() error { return s.seedProfileManualQueue(ctx, svc, in) }},
		{"flows", func() error { return s.seedFlows(ctx, svc, in) }},
		{"quick connects", func() error { return s.seedQuickConnects(ctx, svc, in) }},
		{"flow module", func() error { return seedModuleIn(ctx, svc, in) }},
		{seedStepTaskTemplate, func() error {
			return s.deniableSeed(seedStepTaskTemplate, s.seedTaskTemplate(ctx, svc, in))
		}},
		{seedStepViews, func() error { return s.deniableSeed(seedStepViews, s.seedViews(ctx, svc, in)) }},
		{seedStepFlowVersions, func() error {
			return s.deniableSeed(seedStepFlowVersions, s.seedFlowVersions(ctx, svc, in))
		}},
		{seedStepModuleVersions, func() error {
			return s.deniableSeed(seedStepModuleVersions, seedFlowModuleVersions(ctx, svc, in))
		}},
		{"security profile", func() error { return seedSecurityProfile(ctx, svc, in) }},
		{"agent status", func() error { return s.seedAgentStatusIn(ctx, svc, in) }},
		{"rule", func() error { return s.seedRuleIn(ctx, svc, in) }},
		{"evaluation form", func() error { return s.seedEvaluationFormIn(ctx, svc, in) }},
		{"Lambda function", func() error { return s.seedLambdaFunction(ctx, svc, in) }},
		{"instance attribute", func() error { return seedAttributeIn(ctx, svc, in) }},
		{"leftover prompt copies", func() error { return deletePromptCopies(ctx, svc, in) }},
	}
	for _, step := range steps {
		if err := step.fn(); err != nil {
			return nil, fmt.Errorf("seed %s: %w", step.what, err)
		}
	}
	return s, nil
}

// seedPromptCopy starts the name of the prompt the prompt restore test makes, and deletes when it ends
const seedPromptCopy = seedPrefix + "prompt copy "

// deletePromptCopies deletes the prompts the prompt restore test made in a run that died before deleting them
func deletePromptCopies(ctx context.Context, svc *connect.Client, in *string) error {
	return deletePrompts(ctx, svc, in, func(name string) bool { return strings.HasPrefix(name, seedPromptCopy) })
}

// deletePrompts deletes the instance's prompts whose name match takes
func deletePrompts(ctx context.Context, svc *connect.Client, in *string, match func(name string) bool) error {
	var found []types.PromptSummary
	err := eachPage(ctx, connect.NewListPromptsPaginator(svc, &connect.ListPromptsInput{InstanceId: in}),
		func(o *connect.ListPromptsOutput) {
			for _, p := range o.PromptSummaryList {
				if match(aws.ToString(p.Name)) {
					found = append(found, p)
				}
			}
		})
	if err != nil {
		return err
	}
	for _, p := range found {
		if _, err := svc.DeletePrompt(ctx, &connect.DeletePromptInput{InstanceId: in, PromptId: p.Id}); err != nil {
			return fmt.Errorf("%q: %w", aws.ToString(p.Name), err)
		}
	}
	return nil
}

// seedHours finds or makes seedHours, with seedOverride, and seedChildHours, a child of seedHours
func (s *seeded) seedHours(ctx context.Context, svc *connect.Client, in *string) error {
	var err error
	if s.hoursID, err = findOrCreateHours(ctx, svc, in, seedHours); err != nil {
		return err
	}
	if err := seedOverrideOn(ctx, svc, in, s.hoursID); err != nil {
		return fmt.Errorf("override: %w", err)
	}
	if err := deleteOverrideNamed(ctx, svc, in, s.hoursID, seedExtraOverride); err != nil {
		return fmt.Errorf("leftover override: %w", err)
	}
	child, err := findOrCreateHours(ctx, svc, in, seedChildHours)
	if err != nil {
		return fmt.Errorf("child hours: %w", err)
	}
	described, err := svc.DescribeHoursOfOperation(ctx, &connect.DescribeHoursOfOperationInput{
		InstanceId: in, HoursOfOperationId: aws.String(child),
	})
	if err != nil {
		return fmt.Errorf("child hours: %w", err)
	}
	if described.HoursOfOperation == nil {
		return errors.New("child hours: describe: no hours of operation in the answer")
	}
	for _, p := range described.HoursOfOperation.ParentHoursOfOperations {
		if aws.ToString(p.Id) == s.hoursID {
			return nil
		}
	}
	_, err = svc.AssociateHoursOfOperations(ctx, &connect.AssociateHoursOfOperationsInput{
		InstanceId: in, HoursOfOperationId: aws.String(child),
		ParentHoursOfOperationConfigs: []types.ParentHoursOfOperationConfig{{HoursOfOperationId: aws.String(s.hoursID)}},
	})
	if err != nil {
		return fmt.Errorf("child hours: associate: %w", err)
	}
	return nil
}

// findOrCreateHours gives the ID of the hours of operation called name, making them, open 9 to 5 on weekdays, if
// they aren't there
func findOrCreateHours(ctx context.Context, svc *connect.Client, in *string, name string) (string, error) {
	var found string
	err := eachPage(ctx, connect.NewListHoursOfOperationsPaginator(svc, &connect.ListHoursOfOperationsInput{InstanceId: in}),
		func(o *connect.ListHoursOfOperationsOutput) {
			for _, h := range o.HoursOfOperationSummaryList {
				if aws.ToString(h.Name) == name {
					found = aws.ToString(h.Id)
				}
			}
		})
	if err != nil || found != "" {
		return found, err
	}
	var config []types.HoursOfOperationConfig
	for _, day := range []types.HoursOfOperationDays{types.HoursOfOperationDaysMonday, types.HoursOfOperationDaysTuesday,
		types.HoursOfOperationDaysWednesday, types.HoursOfOperationDaysThursday, types.HoursOfOperationDaysFriday} {
		config = append(config, types.HoursOfOperationConfig{
			Day:       day,
			StartTime: &types.HoursOfOperationTimeSlice{Hours: aws.Int32(9), Minutes: aws.Int32(0)},
			EndTime:   &types.HoursOfOperationTimeSlice{Hours: aws.Int32(17), Minutes: aws.Int32(0)},
		})
	}
	out, err := svc.CreateHoursOfOperation(ctx, &connect.CreateHoursOfOperationInput{
		InstanceId: in, Name: aws.String(name), Description: aws.String(seedDescription),
		TimeZone: aws.String("UTC"), Config: config,
	})
	if err != nil {
		return "", err
	}
	return aws.ToString(out.HoursOfOperationId), nil
}

// seedOverrideOn finds or makes seedOverride on the hours of operation hours: open only 10 to 12 on one day a year
// from the day it's made, so it never changes when the test instance is open
func seedOverrideOn(ctx context.Context, svc *connect.Client, in *string, hours string) error {
	found := false
	err := eachPage(ctx, connect.NewListHoursOfOperationOverridesPaginator(svc, &connect.ListHoursOfOperationOverridesInput{
		InstanceId: in, HoursOfOperationId: aws.String(hours),
	}), func(o *connect.ListHoursOfOperationOverridesOutput) {
		for _, v := range o.HoursOfOperationOverrideList {
			found = found || aws.ToString(v.Name) == seedOverride
		}
	})
	if err != nil || found {
		return err
	}
	day := time.Now().UTC().AddDate(1, 0, 0)
	date := aws.String(day.Format(time.DateOnly))
	_, err = svc.CreateHoursOfOperationOverride(ctx, &connect.CreateHoursOfOperationOverrideInput{
		InstanceId: in, HoursOfOperationId: aws.String(hours),
		Name: aws.String(seedOverride), Description: aws.String(seedDescription),
		EffectiveFrom: date, EffectiveTill: date,
		Config: []types.HoursOfOperationOverrideConfig{{
			Day:       types.OverrideDays(strings.ToUpper(day.Weekday().String())),
			StartTime: &types.OverrideTimeSlice{Hours: aws.Int32(10), Minutes: aws.Int32(0)},
			EndTime:   &types.OverrideTimeSlice{Hours: aws.Int32(12), Minutes: aws.Int32(0)},
		}},
	})
	return err
}

// deleteOverrideNamed deletes any override called name on the hours of operation hours: the hours restore test adds
// seedExtraOverride for its restore to delete, and one a failed run left would otherwise be in every later backup
func deleteOverrideNamed(ctx context.Context, svc *connect.Client, in *string, hours, name string) error {
	var ids []*string
	err := eachPage(ctx, connect.NewListHoursOfOperationOverridesPaginator(svc, &connect.ListHoursOfOperationOverridesInput{
		InstanceId: in, HoursOfOperationId: aws.String(hours),
	}), func(o *connect.ListHoursOfOperationOverridesOutput) {
		for _, v := range o.HoursOfOperationOverrideList {
			if aws.ToString(v.Name) == name {
				ids = append(ids, v.HoursOfOperationOverrideId)
			}
		}
	})
	for _, id := range ids {
		if err != nil {
			break
		}
		_, err = svc.DeleteHoursOfOperationOverride(ctx, &connect.DeleteHoursOfOperationOverrideInput{
			InstanceId: in, HoursOfOperationId: aws.String(hours), HoursOfOperationOverrideId: id,
		})
	}
	return err
}

func (s *seeded) seedQueues(ctx context.Context, svc *connect.Client, in *string) error {
	err := eachPage(ctx, connect.NewListQueuesPaginator(svc, &connect.ListQueuesInput{
		InstanceId: in, QueueTypes: []types.QueueType{types.QueueTypeStandard},
	}), func(o *connect.ListQueuesOutput) {
		for _, q := range o.QueueSummaryList {
			if n := aws.ToString(q.Name); n == seedQueue || n == seedOddQueue {
				s.queueIDs[n], s.queueARNs[n] = aws.ToString(q.Id), aws.ToString(q.Arn)
			}
		}
	})
	if err != nil {
		return err
	}
	for _, name := range []string{seedQueue, seedOddQueue} {
		if id := s.queueIDs[name]; id != "" {
			if name == seedOddQueue {
				if err := s.resetQueue(ctx, svc, in, name, id); err != nil {
					return fmt.Errorf("%q: %w", name, err)
				}
			}
			continue
		}
		out, err := svc.CreateQueue(ctx, &connect.CreateQueueInput{
			InstanceId: in, Name: aws.String(name), Description: aws.String(seedDescription),
			HoursOfOperationId: aws.String(s.hoursID),
		})
		if err != nil {
			return fmt.Errorf("%q: %w", name, err)
		}
		s.queueIDs[name], s.queueARNs[name] = aws.ToString(out.QueueId), aws.ToString(out.QueueArn)
	}
	return nil
}

// resetQueue sets a queue's settings back to those seedQueues makes one with, in case the queue restore test, or a run
// that died in it, left them changed (https://github.com/sethkor/connect-backup/issues/159)
func (s *seeded) resetQueue(ctx context.Context, svc *connect.Client, in *string, name, id string) error {
	q := aws.String(id)
	if _, err := svc.UpdateQueueName(ctx, &connect.UpdateQueueNameInput{InstanceId: in, QueueId: q,
		Name: aws.String(name), Description: aws.String(seedDescription)}); err != nil {
		return err
	}
	if _, err := svc.UpdateQueueHoursOfOperation(ctx, &connect.UpdateQueueHoursOfOperationInput{InstanceId: in,
		QueueId: q, HoursOfOperationId: aws.String(s.hoursID)}); err != nil {
		return err
	}
	if _, err := svc.UpdateQueueOutboundCallerConfig(ctx, &connect.UpdateQueueOutboundCallerConfigInput{InstanceId: in,
		QueueId: q, OutboundCallerConfig: &types.OutboundCallerConfig{}}); err != nil {
		return err
	}
	// No MaxContacts is no limit
	if _, err := svc.UpdateQueueMaxContacts(ctx, &connect.UpdateQueueMaxContactsInput{InstanceId: in, QueueId: q}); err != nil {
		return err
	}
	_, err := svc.UpdateQueueStatus(ctx, &connect.UpdateQueueStatusInput{InstanceId: in, QueueId: q,
		Status: types.QueueStatusEnabled})
	return err
}

// seedQueueConfigs are the routing profile's queues: both seeded queues, for voice
func (s *seeded) seedQueueConfigs() []types.RoutingProfileQueueConfig {
	var configs []types.RoutingProfileQueueConfig
	for i, name := range []string{seedQueue, seedOddQueue} {
		configs = append(configs, types.RoutingProfileQueueConfig{
			Priority: aws.Int32(int32(i + 1)),
			Delay:    aws.Int32(0),
			QueueReference: &types.RoutingProfileQueueReference{
				QueueId: aws.String(s.queueIDs[name]), Channel: types.ChannelVoice,
			},
		})
	}
	return configs
}

// seedRoutingProfile makes the routing profile, or sets back its description and queues, which the tests change
func (s *seeded) seedRoutingProfile(ctx context.Context, svc *connect.Client, in *string) error {
	err := eachPage(ctx, connect.NewListRoutingProfilesPaginator(svc, &connect.ListRoutingProfilesInput{InstanceId: in}),
		func(o *connect.ListRoutingProfilesOutput) {
			for _, p := range o.RoutingProfileSummaryList {
				if aws.ToString(p.Name) == seedRoutingProfile {
					s.routingProfileID = aws.ToString(p.Id)
				}
			}
		})
	if err != nil {
		return err
	}
	if s.routingProfileID == "" {
		out, err := svc.CreateRoutingProfile(ctx, &connect.CreateRoutingProfileInput{
			InstanceId: in, Name: aws.String(seedRoutingProfile), Description: aws.String(seedDescription),
			DefaultOutboundQueueId: aws.String(s.queueIDs[seedQueue]),
			MediaConcurrencies: []types.MediaConcurrency{
				{Channel: types.ChannelVoice, Concurrency: aws.Int32(1)},
				{Channel: types.ChannelChat, Concurrency: aws.Int32(2)},
			},
			QueueConfigs: s.seedQueueConfigs(),
		})
		if err != nil {
			return err
		}
		s.routingProfileID = aws.ToString(out.RoutingProfileId)
		return nil
	}
	if _, err := svc.UpdateRoutingProfileName(ctx, &connect.UpdateRoutingProfileNameInput{
		InstanceId: in, RoutingProfileId: aws.String(s.routingProfileID),
		Name: aws.String(seedRoutingProfile), Description: aws.String(seedDescription),
	}); err != nil {
		return err
	}
	// Associate takes only queues the profile doesn't have yet (Connect accepts a request naming one it has too, and
	// associates the rest: https://github.com/sethkor/connect-backup/issues/137); the update then sets every queue's
	// priority and delay
	associated := map[string]bool{}
	err = eachPage(ctx, connect.NewListRoutingProfileQueuesPaginator(svc, &connect.ListRoutingProfileQueuesInput{
		InstanceId: in, RoutingProfileId: aws.String(s.routingProfileID),
	}), func(o *connect.ListRoutingProfileQueuesOutput) {
		for _, q := range o.RoutingProfileQueueConfigSummaryList {
			associated[aws.ToString(q.QueueId)+"/"+string(q.Channel)] = true
		}
	})
	if err != nil {
		return err
	}
	var missing []types.RoutingProfileQueueConfig
	for _, c := range s.seedQueueConfigs() {
		if !associated[aws.ToString(c.QueueReference.QueueId)+"/"+string(c.QueueReference.Channel)] {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		if _, err := svc.AssociateRoutingProfileQueues(ctx, &connect.AssociateRoutingProfileQueuesInput{
			InstanceId: in, RoutingProfileId: aws.String(s.routingProfileID), QueueConfigs: missing,
		}); err != nil {
			return err
		}
	}
	_, err = svc.UpdateRoutingProfileQueues(ctx, &connect.UpdateRoutingProfileQueuesInput{
		InstanceId: in, RoutingProfileId: aws.String(s.routingProfileID), QueueConfigs: s.seedQueueConfigs(),
	})
	return err
}

// findFlow is the ID of the flow named name, or ""
func findFlow(ctx context.Context, svc *connect.Client, in *string, name string) (id string, arn string, err error) {
	err = eachPage(ctx, connect.NewListContactFlowsPaginator(svc, &connect.ListContactFlowsInput{InstanceId: in}),
		func(o *connect.ListContactFlowsOutput) {
			for _, f := range o.ContactFlowSummaryList {
				if aws.ToString(f.Name) == name {
					id, arn = aws.ToString(f.Id), aws.ToString(f.Arn)
				}
			}
		})
	return id, arn, err
}

// seedQuickConnects makes the queue and user quick connects, each with Connect's default transfer flow for its type
// (every instance has them), and one with seedTransferFlow, and gives seedOddQueue all three (not seedQueue, the queue quick connect's destination). A
// quick connect already there is left as it is: the test that changes one puts it back. A phone number quick connect
// isn't seeded: it would put a phone number in the public repo.
func (s *seeded) seedQuickConnects(ctx context.Context, svc *connect.Client, in *string) error {
	err := eachPage(ctx, connect.NewListQuickConnectsPaginator(svc, &connect.ListQuickConnectsInput{InstanceId: in}),
		func(o *connect.ListQuickConnectsOutput) {
			for _, q := range o.QuickConnectSummaryList {
				if n := aws.ToString(q.Name); n == seedQuickConnect || n == seedUserQC || n == seedTransferQC {
					s.quickConnectIDs[n] = aws.ToString(q.Id)
				}
			}
		})
	if err != nil {
		return err
	}
	for _, qc := range []struct {
		name, flow string
		config     func(flow string) *types.QuickConnectConfig
	}{
		{seedQuickConnect, "Default queue transfer", func(flow string) *types.QuickConnectConfig {
			return &types.QuickConnectConfig{
				QuickConnectType: types.QuickConnectTypeQueue,
				QueueConfig: &types.QueueQuickConnectConfig{
					QueueId: aws.String(s.queueIDs[seedQueue]), ContactFlowId: aws.String(flow),
				},
			}
		}},
		{seedUserQC, "Default agent transfer", func(flow string) *types.QuickConnectConfig {
			return &types.QuickConnectConfig{
				QuickConnectType: types.QuickConnectTypeUser,
				UserConfig:       &types.UserQuickConnectConfig{UserId: aws.String(s.userID), ContactFlowId: aws.String(flow)},
			}
		}},
		{seedTransferQC, seedTransferFlow, func(flow string) *types.QuickConnectConfig {
			return &types.QuickConnectConfig{
				QuickConnectType: types.QuickConnectTypeQueue,
				QueueConfig: &types.QueueQuickConnectConfig{
					QueueId: aws.String(s.queueIDs[seedQueue]), ContactFlowId: aws.String(flow),
				},
			}
		}},
	} {
		if s.quickConnectIDs[qc.name] != "" {
			continue
		}
		flow, _, err := findFlow(ctx, svc, in, qc.flow)
		if err != nil {
			return err
		}
		if flow == "" {
			return fmt.Errorf("no %q flow", qc.flow)
		}
		out, err := svc.CreateQuickConnect(ctx, &connect.CreateQuickConnectInput{
			InstanceId: in, Name: aws.String(qc.name), Description: aws.String(seedDescription),
			QuickConnectConfig: qc.config(flow),
		})
		if err != nil {
			return err
		}
		s.quickConnectIDs[qc.name] = aws.ToString(out.QuickConnectId)
	}

	// The queue gets the quick connects it doesn't have yet
	has := map[string]bool{}
	err = eachPage(ctx, connect.NewListQueueQuickConnectsPaginator(svc, &connect.ListQueueQuickConnectsInput{
		InstanceId: in, QueueId: aws.String(s.queueIDs[seedOddQueue]),
	}), func(o *connect.ListQueueQuickConnectsOutput) {
		for _, q := range o.QuickConnectSummaryList {
			has[aws.ToString(q.Id)] = true
		}
	})
	if err != nil {
		return err
	}
	var missing []string
	for _, n := range []string{seedQuickConnect, seedUserQC, seedTransferQC} {
		if id := s.quickConnectIDs[n]; !has[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	_, err = svc.AssociateQueueQuickConnects(ctx, &connect.AssociateQueueQuickConnectsInput{
		InstanceId: in, QueueId: aws.String(s.queueIDs[seedOddQueue]), QuickConnectIds: missing,
	})
	return err
}

// seedHierarchy sets the hierarchy's first three levels' names and makes a group at each, or names back a group an
// earlier run left renamed (seedChangedSuffix)
func (s *seeded) seedHierarchy(ctx context.Context, svc *connect.Client, in *string) error {
	structure, err := svc.DescribeUserHierarchyStructure(ctx, &connect.DescribeUserHierarchyStructureInput{InstanceId: in})
	if err != nil {
		return err
	}
	levelName := func(l *types.HierarchyLevel) string {
		if l == nil {
			return ""
		}
		return aws.ToString(l.Name)
	}
	if h := structure.HierarchyStructure; h == nil || levelName(h.LevelOne) != seedLevels[0] ||
		levelName(h.LevelTwo) != seedLevels[1] || levelName(h.LevelThree) != seedLevels[2] {
		if _, err := svc.UpdateUserHierarchyStructure(ctx, &connect.UpdateUserHierarchyStructureInput{
			InstanceId: in,
			HierarchyStructure: &types.HierarchyStructureUpdate{
				LevelOne:   &types.HierarchyLevelUpdate{Name: aws.String(seedLevels[0])},
				LevelTwo:   &types.HierarchyLevelUpdate{Name: aws.String(seedLevels[1])},
				LevelThree: &types.HierarchyLevelUpdate{Name: aws.String(seedLevels[2])},
			},
		}); err != nil {
			return err
		}
	}

	existing := map[string]string{}
	err = eachPage(ctx, connect.NewListUserHierarchyGroupsPaginator(svc, &connect.ListUserHierarchyGroupsInput{InstanceId: in}),
		func(o *connect.ListUserHierarchyGroupsOutput) {
			for _, g := range o.UserHierarchyGroupSummaryList {
				existing[aws.ToString(g.Name)] = aws.ToString(g.Id)
			}
		})
	if err != nil {
		return err
	}
	var parent *string
	for _, name := range seedGroups {
		id := existing[name]
		if changed := existing[name+seedChangedSuffix]; id == "" && changed != "" {
			if _, err := svc.UpdateUserHierarchyGroupName(ctx, &connect.UpdateUserHierarchyGroupNameInput{
				InstanceId: in, HierarchyGroupId: aws.String(changed), Name: aws.String(name),
			}); err != nil {
				return fmt.Errorf("group %q: %w", name, err)
			}
			id = changed
		}
		if id == "" {
			out, err := svc.CreateUserHierarchyGroup(ctx, &connect.CreateUserHierarchyGroupInput{
				InstanceId: in, Name: aws.String(name), ParentGroupId: parent,
			})
			if err != nil {
				return fmt.Errorf("group %q: %w", name, err)
			}
			id = aws.ToString(out.HierarchyGroupId)
		}
		s.groupIDs = append(s.groupIDs, id)
		parent = aws.String(id)
	}
	return nil
}

// seedUser makes the agent, or sets back what the tests change: its first name, its settings for each channel (chat's
// after contact work time not voice's) and its hierarchy group. It deletes a copy a stopped run left. The
// instances use SAML with no identity provider, so the user has no password and can't sign in.
func (s *seeded) seedUser(ctx context.Context, svc *connect.Client, in *string) error {
	var agentProfile string
	err := eachPage(ctx, connect.NewListSecurityProfilesPaginator(svc, &connect.ListSecurityProfilesInput{InstanceId: in}),
		func(o *connect.ListSecurityProfilesOutput) {
			for _, p := range o.SecurityProfileSummaryList {
				if aws.ToString(p.Name) == "Agent" {
					agentProfile = aws.ToString(p.Id)
				}
			}
		})
	if err != nil {
		return err
	}
	if agentProfile == "" {
		return errors.New(`no "Agent" security profile`)
	}
	var left *string
	err = eachPage(ctx, connect.NewListUsersPaginator(svc, &connect.ListUsersInput{InstanceId: in}),
		func(o *connect.ListUsersOutput) {
			for _, u := range o.UserSummaryList {
				switch aws.ToString(u.Username) {
				case seedUser:
					s.userID = aws.ToString(u.Id)
				case seedUserCopy:
					left = u.Id
				}
			}
		})
	if err != nil {
		return err
	}
	if left != nil {
		if _, err := svc.DeleteUser(ctx, &connect.DeleteUserInput{InstanceId: in, UserId: left}); err != nil {
			return err
		}
	}
	group := aws.String(s.groupIDs[len(s.groupIDs)-1])
	identity := &types.UserIdentityInfo{FirstName: aws.String(seedUserFirstName), LastName: aws.String("Agent")}
	if s.userID == "" {
		out, err := svc.CreateUser(ctx, &connect.CreateUserInput{
			InstanceId: in, Username: aws.String(seedUser), IdentityInfo: identity,
			PhoneConfig:        &types.UserPhoneConfig{PhoneType: types.PhoneTypeSoftPhone},
			RoutingProfileId:   aws.String(s.routingProfileID),
			SecurityProfileIds: []string{agentProfile},
			HierarchyGroupId:   group,
		})
		if err != nil {
			return err
		}
		s.userID = aws.ToString(out.UserId)
	}
	user := aws.String(s.userID)
	if _, err := svc.UpdateUserIdentityInfo(ctx, &connect.UpdateUserIdentityInfoInput{
		InstanceId: in, UserId: user, IdentityInfo: identity,
	}); err != nil {
		return err
	}
	acw := func(channel types.Channel, seconds int32) types.AfterContactWorkConfigPerChannel {
		return types.AfterContactWorkConfigPerChannel{Channel: channel,
			AfterContactWorkConfig: &types.AfterContactWorkConfig{AfterContactWorkTimeLimit: seconds}}
	}
	voice := acw(types.ChannelVoice, 30)
	voice.AgentFirstCallbackAfterContactWorkConfig = &types.AfterContactWorkConfig{AfterContactWorkTimeLimit: 40}
	if _, err := svc.UpdateUserConfig(ctx, &connect.UpdateUserConfigInput{
		InstanceId: in, UserId: user,
		AfterContactWorkConfigs: []types.AfterContactWorkConfigPerChannel{voice, acw(types.ChannelChat, 60), acw(types.ChannelTask, 0)},
		AutoAcceptConfigs:       []types.AutoAcceptConfig{{Channel: types.ChannelTask, AutoAccept: false}},
		PersistentConnectionConfigs: []types.PersistentConnectionConfig{{Channel: types.ChannelVoice,
			PersistentConnection: aws.Bool(true)}},
		VoiceEnhancementConfigs: []types.VoiceEnhancementConfig{{Channel: types.ChannelVoice,
			VoiceEnhancementMode: types.VoiceEnhancementModeNone}},
	}, sendZeroTimes); err != nil {
		return err
	}
	_, err = svc.UpdateUserHierarchy(ctx, &connect.UpdateUserHierarchyInput{InstanceId: in, UserId: user, HierarchyGroupId: group})
	return err
}

// seedFlows makes the three flows, or sets their content back to the seeded content
func (s *seeded) seedFlows(ctx context.Context, svc *connect.Client, in *string) error {
	for _, f := range []struct {
		name, content string
		kind          types.ContactFlowType
	}{
		{seedPlainFlow, plainFlowContent, types.ContactFlowTypeContactFlow},
		{seedQueueFlow, queueFlowContent(s.queueARNs[seedQueue]), types.ContactFlowTypeContactFlow},
		{seedTransferFlow, plainFlowContent, types.ContactFlowTypeQueueTransfer},
	} {
		id, _, err := findFlow(ctx, svc, in, f.name)
		if err != nil {
			return err
		}
		if id != "" {
			if _, err := svc.UpdateContactFlowContent(ctx, &connect.UpdateContactFlowContentInput{
				InstanceId: in, ContactFlowId: aws.String(id), Content: aws.String(f.content),
			}); err != nil {
				return fmt.Errorf("%q: %w", f.name, err)
			}
			s.flowIDs[f.name] = id
			continue
		}
		out, err := svc.CreateContactFlow(ctx, &connect.CreateContactFlowInput{
			InstanceId: in, Name: aws.String(f.name), Description: aws.String(seedDescription),
			Type: f.kind, Content: aws.String(f.content),
			Status: types.ContactFlowStatusPublished,
		})
		if err != nil {
			return fmt.Errorf("%q: %w", f.name, err)
		}
		s.flowIDs[f.name] = aws.ToString(out.ContactFlowId)
	}
	return nil
}

// seedModuleIn makes the flow module, or sets back its description, state and content (a run stopped between changing
// it and restoring it would otherwise leave the next backup holding the change)
func seedModuleIn(ctx context.Context, svc *connect.Client, in *string) error {
	var id *string
	err := eachPage(ctx, connect.NewListContactFlowModulesPaginator(svc, &connect.ListContactFlowModulesInput{InstanceId: in}),
		func(o *connect.ListContactFlowModulesOutput) {
			for _, m := range o.ContactFlowModulesSummaryList {
				if aws.ToString(m.Name) == seedModule {
					id = m.Id
				}
			}
		})
	if err != nil {
		return err
	}
	if id != nil {
		if _, err := svc.UpdateContactFlowModuleMetadata(ctx, &connect.UpdateContactFlowModuleMetadataInput{
			InstanceId: in, ContactFlowModuleId: id, Description: aws.String(seedDescription),
			State: types.ContactFlowModuleStateActive,
		}); err != nil {
			return err
		}
		_, err = svc.UpdateContactFlowModuleContent(ctx, &connect.UpdateContactFlowModuleContentInput{
			InstanceId: in, ContactFlowModuleId: id, Content: aws.String(moduleContent),
		})
		return err
	}
	_, err = svc.CreateContactFlowModule(ctx, &connect.CreateContactFlowModuleInput{
		InstanceId: in, Name: aws.String(seedModule), Description: aws.String(seedDescription),
		Content: aws.String(moduleContent),
	})
	return err
}

// seedSecurityProfile makes the security profile, or sets back its description and permissions
func seedSecurityProfile(ctx context.Context, svc *connect.Client, in *string) error {
	var id string
	err := eachPage(ctx, connect.NewListSecurityProfilesPaginator(svc, &connect.ListSecurityProfilesInput{InstanceId: in}),
		func(o *connect.ListSecurityProfilesOutput) {
			for _, p := range o.SecurityProfileSummaryList {
				if aws.ToString(p.Name) == seedSecProfile {
					id = aws.ToString(p.Id)
				}
			}
		})
	if err != nil {
		return err
	}
	if id != "" {
		_, err = svc.UpdateSecurityProfile(ctx, &connect.UpdateSecurityProfileInput{
			InstanceId: in, SecurityProfileId: aws.String(id), Description: aws.String(seedDescription),
			Permissions: seedSecPermissions,
		})
		return err
	}
	_, err = svc.CreateSecurityProfile(ctx, &connect.CreateSecurityProfileInput{
		InstanceId: in, SecurityProfileName: aws.String(seedSecProfile), Description: aws.String(seedDescription),
		Permissions: seedSecPermissions,
	})
	return err
}

// testFunctionARN is seedFunction's ARN: the function is in the instance's account and Region, so its ARN comes from
// the instance's, and no account ID is written in the repo
func testFunctionARN(instanceARN string) (string, error) {
	a, err := arn.Parse(instanceARN)
	if err != nil {
		return "", fmt.Errorf("instance ARN: %w", err)
	}
	return arn.ARN{Partition: a.Partition, Service: "lambda", Region: a.Region, AccountID: a.AccountID,
		Resource: "function:" + seedFunction}.String(), nil
}

// seedLambdaFunction associates seedFunction with the instance, unless Connect already lists it: a listed association
// is left alone, even if its resource-policy statement was removed by hand. Connect adds that statement with the
// caller's lambda:AddPermission, so the function must exist first.
func (s *seeded) seedLambdaFunction(ctx context.Context, svc *connect.Client, in *string) error {
	inst, err := svc.DescribeInstance(ctx, &connect.DescribeInstanceInput{InstanceId: in})
	if err != nil {
		return err
	}
	if inst.Instance == nil {
		return errors.New("DescribeInstance returned no instance")
	}
	if s.functionARN, err = testFunctionARN(aws.ToString(inst.Instance.Arn)); err != nil {
		return err
	}
	var found bool
	err = eachPage(ctx, connect.NewListLambdaFunctionsPaginator(svc, &connect.ListLambdaFunctionsInput{InstanceId: in}),
		func(o *connect.ListLambdaFunctionsOutput) {
			found = found || slices.Contains(o.LambdaFunctions, s.functionARN)
		})
	if err != nil || found {
		return err
	}
	_, err = svc.AssociateLambdaFunction(ctx, &connect.AssociateLambdaFunctionInput{
		InstanceId: in, FunctionArn: aws.String(s.functionARN),
	})
	return err
}

// seedAttributeIn sets seedAttribute back to seedAttributeValue, unless it already is
func seedAttributeIn(ctx context.Context, svc *connect.Client, in *string) error {
	out, err := svc.DescribeInstanceAttribute(ctx, &connect.DescribeInstanceAttributeInput{
		InstanceId: in, AttributeType: seedAttribute,
	})
	if err != nil {
		return err
	}
	if out.Attribute != nil && aws.ToString(out.Attribute.Value) == seedAttributeValue {
		return nil
	}
	_, err = svc.UpdateInstanceAttribute(ctx, &connect.UpdateInstanceAttributeInput{
		InstanceId: in, AttributeType: seedAttribute, Value: aws.String(seedAttributeValue),
	})
	return err
}

// seedAgentStatusIn makes the custom agent status, or sets back its description and enables it (no test changes its
// display order, which it doesn't know to set back). Connect can't delete an agent status, only disable it, so it's
// found by name and made only once
func (s *seeded) seedAgentStatusIn(ctx context.Context, svc *connect.Client, in *string) error {
	var id string
	err := eachPage(ctx, connect.NewListAgentStatusesPaginator(svc, &connect.ListAgentStatusesInput{
		InstanceId: in, AgentStatusTypes: []types.AgentStatusType{types.AgentStatusTypeCustom},
	}), func(o *connect.ListAgentStatusesOutput) {
		for _, a := range o.AgentStatusSummaryList {
			if aws.ToString(a.Name) == seedAgentStatus {
				id = aws.ToString(a.Id)
			}
		}
	})
	if err != nil {
		return err
	}
	if id != "" {
		s.agentStatusID = id
		_, err = svc.UpdateAgentStatus(ctx, &connect.UpdateAgentStatusInput{
			InstanceId: in, AgentStatusId: aws.String(id), Description: aws.String(seedDescription),
			State: types.AgentStatusStateEnabled,
		})
		return err
	}
	made, err := svc.CreateAgentStatus(ctx, &connect.CreateAgentStatusInput{
		InstanceId: in, Name: aws.String(seedAgentStatus), Description: aws.String(seedDescription),
		State: types.AgentStatusStateEnabled,
	})
	if err != nil {
		return err
	}
	s.agentStatusID = aws.ToString(made.AgentStatusId)
	return nil
}

// Proficiency routing (https://github.com/sethkor/connect-backup/issues/118): the seeded predefined attribute's values,
// the seeded user's proficiency in it, the routing profile's agent availability timer and its manual assignment queue
// (seedQueue, for chat)
var seedPredefinedValues = []string{"English", "French"}

const (
	seedProficiencyValue  = "English"
	seedProficiencyLevel  = float32(3)
	seedAvailabilityTimer = types.AgentAvailabilityTimerTimeSinceLastInbound
	seedManualChannel     = types.ChannelChat
)

// seedPredefinedAttributeIn makes the predefined attribute, or sets back its values
func seedPredefinedAttributeIn(ctx context.Context, svc *connect.Client, in *string) error {
	found := false
	err := eachPage(ctx, connect.NewListPredefinedAttributesPaginator(svc, &connect.ListPredefinedAttributesInput{
		InstanceId: in,
	}), func(o *connect.ListPredefinedAttributesOutput) {
		for _, a := range o.PredefinedAttributeSummaryList {
			if aws.ToString(a.Name) == seedPredefined {
				found = true
			}
		}
	})
	if err != nil {
		return err
	}
	values := &types.PredefinedAttributeValuesMemberStringList{Value: seedPredefinedValues}
	if found {
		_, err = svc.UpdatePredefinedAttribute(ctx, &connect.UpdatePredefinedAttributeInput{
			InstanceId: in, Name: aws.String(seedPredefined), Values: values,
		})
		return err
	}
	_, err = svc.CreatePredefinedAttribute(ctx, &connect.CreatePredefinedAttributeInput{
		InstanceId: in, Name: aws.String(seedPredefined), Values: values,
	})
	return err
}

// seedUserProficiency gives the seeded user its proficiency in the seeded attribute, or sets back its level
func (s *seeded) seedUserProficiency(ctx context.Context, svc *connect.Client, in *string) error {
	has := false
	err := eachPage(ctx, connect.NewListUserProficienciesPaginator(svc, &connect.ListUserProficienciesInput{
		InstanceId: in, UserId: aws.String(s.userID),
	}), func(o *connect.ListUserProficienciesOutput) {
		for _, p := range o.UserProficiencyList {
			if aws.ToString(p.AttributeName) == seedPredefined && aws.ToString(p.AttributeValue) == seedProficiencyValue {
				has = true
			}
		}
	})
	if err != nil {
		return err
	}
	proficiency := []types.UserProficiency{{AttributeName: aws.String(seedPredefined),
		AttributeValue: aws.String(seedProficiencyValue), Level: aws.Float32(seedProficiencyLevel)}}
	if has {
		_, err = svc.UpdateUserProficiencies(ctx, &connect.UpdateUserProficienciesInput{
			InstanceId: in, UserId: aws.String(s.userID), UserProficiencies: proficiency,
		})
		return err
	}
	_, err = svc.AssociateUserProficiencies(ctx, &connect.AssociateUserProficienciesInput{
		InstanceId: in, UserId: aws.String(s.userID), UserProficiencies: proficiency,
	})
	return err
}

// seedProfileManualQueue sets the routing profile's agent availability timer back and gives it its manual assignment
// queue if it hasn't one
func (s *seeded) seedProfileManualQueue(ctx context.Context, svc *connect.Client, in *string) error {
	rp := aws.String(s.routingProfileID)
	if _, err := svc.UpdateRoutingProfileAgentAvailabilityTimer(ctx, &connect.UpdateRoutingProfileAgentAvailabilityTimerInput{
		InstanceId: in, RoutingProfileId: rp, AgentAvailabilityTimer: seedAvailabilityTimer,
	}); err != nil {
		return fmt.Errorf("agent availability timer: %w", err)
	}
	has := false
	err := eachPage(ctx, connect.NewListRoutingProfileManualAssignmentQueuesPaginator(svc,
		&connect.ListRoutingProfileManualAssignmentQueuesInput{InstanceId: in, RoutingProfileId: rp},
	), func(o *connect.ListRoutingProfileManualAssignmentQueuesOutput) {
		for _, q := range o.RoutingProfileManualAssignmentQueueConfigSummaryList {
			if aws.ToString(q.QueueId) == s.queueIDs[seedQueue] && q.Channel == seedManualChannel {
				has = true
			}
		}
	})
	if err != nil || has {
		return err
	}
	_, err = svc.AssociateRoutingProfileQueues(ctx, &connect.AssociateRoutingProfileQueuesInput{
		InstanceId: in, RoutingProfileId: rp,
		ManualAssignmentQueueConfigs: []types.RoutingProfileManualAssignmentQueueConfig{{
			QueueReference: &types.RoutingProfileQueueReference{
				QueueId: aws.String(s.queueIDs[seedQueue]), Channel: seedManualChannel,
			},
		}},
	})
	if err != nil {
		return fmt.Errorf("manual assignment queue: %w", err)
	}
	return nil
}

// Rules and evaluation forms (https://github.com/sethkor/connect-backup/issues/120). The seeded rule is the API
// reference's example rule function: a real-time call analysis rule matching "refund" said by the customer in
// seedQueue, which assigns its contact category. Contact Lens may be off in the test account, and the role may be
// denied the calls, so neither is required: the seeder records why it couldn't seed one (ruleSkipped,
// formSkipped) and the tests skip its checks, saying so.
const (
	seedRule           = "cbit-rule" // rule names take letters, digits, ".", "_" and "-" only
	seedEvaluationForm = seedPrefix + "evaluation form"
	seedRuleEvent      = types.EventSourceNameOnRealTimeCallAnalysisAvailable
)

// seedRuleFunction is the seeded rule's conditions, naming queueID
func seedRuleFunction(queueID string) string {
	return `{"Version":"2022-11-25","RuleFunction":{"Operator":"AND","Operands":[` +
		`{"Operator":"CONTAINS_ANY","Operands":["refund"],` +
		`"ComparisonValue":"$.ContactLens.RealTimeCall.ExactMatch.Transcript",` +
		`"FilterClause":{"LogicOperator":"AND","Filters":[{"Type":"ParticipantRole","Data":"CUSTOMER"}]},` +
		`"Negate":false},` +
		`{"Operator":"CONTAINS_ANY","Operands":["` + queueID + `"],` +
		`"ComparisonValue":"$.ContactLens.RealTimeCall.Queue.QueueId","Negate":false}]}}`
}

// optionalSeed reports whether err, from seeding a rule, an evaluation form or a vocabulary, means the role or the
// account can't have one rather than a failure: its reason, or "" for nil or any other error. Access denied always is. A request
// Connect refuses (a feature that's off, a quota) is too, unless CB_AWS_TEST_RULES is 1, which says the test account
// has rules, evaluation forms and vocabularies (all Contact Lens): then a refused request is a failure, so a mistake in
// the seeder's own request (its rule function, a form item) can't pass by skipping the checks.
func optionalSeed(err error) string {
	var denied *types.AccessDeniedException
	if errors.As(err, &denied) {
		// Not the error itself: its message holds the role's ARN, which stays out of the public log
		return "the test role is denied the call (AccessDeniedException)"
	}
	if os.Getenv("CB_AWS_TEST_RULES") == "1" {
		return ""
	}
	var invalid *types.InvalidRequestException
	var param *types.InvalidParameterException
	var quota *types.ServiceQuotaExceededException
	if errors.As(err, &invalid) || errors.As(err, &param) || errors.As(err, &quota) {
		return err.Error() + " (set CB_AWS_TEST_RULES=1 to make this a failure)"
	}
	return ""
}

// seedRuleIn makes the seeded rule, or sets it back, naming seedQueue's ID. A rule the role or account can't have is
// recorded in ruleSkipped and isn't an error.
func (s *seeded) seedRuleIn(ctx context.Context, svc *connect.Client, in *string) error {
	err := s.seedRule(ctx, svc, in)
	var denied *types.AccessDeniedException
	s.ruleDenied = errors.As(err, &denied)
	if reason := optionalSeed(err); reason != "" {
		s.ruleSkipped = reason
		return nil
	}
	return err
}

func (s *seeded) seedRule(ctx context.Context, svc *connect.Client, in *string) error {
	var id string
	err := eachPage(ctx, connect.NewListRulesPaginator(svc, &connect.ListRulesInput{InstanceId: in}),
		func(o *connect.ListRulesOutput) {
			for _, r := range o.RuleSummaryList {
				if aws.ToString(r.Name) == seedRule {
					id = aws.ToString(r.RuleId)
				}
			}
		})
	if err != nil {
		return err
	}
	function := aws.String(seedRuleFunction(s.queueIDs[seedQueue]))
	actions := []types.RuleAction{{
		ActionType:                  types.ActionTypeAssignContactCategory,
		AssignContactCategoryAction: &types.AssignContactCategoryActionDefinition{},
	}}
	if id != "" {
		s.ruleID = id
		_, err = svc.UpdateRule(ctx, &connect.UpdateRuleInput{
			InstanceId: in, RuleId: aws.String(id), Name: aws.String(seedRule), Function: function, Actions: actions,
			PublishStatus: types.RulePublishStatusPublished,
		})
		return err
	}
	made, err := svc.CreateRule(ctx, &connect.CreateRuleInput{
		InstanceId: in, Name: aws.String(seedRule), Function: function, Actions: actions,
		PublishStatus:      types.RulePublishStatusPublished,
		TriggerEventSource: &types.RuleTriggerEventSource{EventSourceName: seedRuleEvent},
	})
	if err != nil {
		return err
	}
	s.ruleID = aws.ToString(made.RuleId)
	return nil
}

// seedFormItems are the seeded evaluation form's items: a section with a yes-or-no question
func seedFormItems() []types.EvaluationFormItem {
	return []types.EvaluationFormItem{
		&types.EvaluationFormItemMemberSection{Value: types.EvaluationFormSection{
			RefId: aws.String("section1"), Title: aws.String(seedPrefix + "section"),
			Items: []types.EvaluationFormItem{
				&types.EvaluationFormItemMemberQuestion{Value: types.EvaluationFormQuestion{
					RefId: aws.String("question1"), Title: aws.String(seedPrefix + "question"),
					QuestionType: types.EvaluationFormQuestionTypeSingleselect,
					QuestionTypeProperties: &types.EvaluationFormQuestionTypePropertiesMemberSingleSelect{
						Value: types.EvaluationFormSingleSelectQuestionProperties{
							Options: []types.EvaluationFormSingleSelectQuestionOption{
								{RefId: aws.String("yes"), Text: aws.String("Yes")},
								{RefId: aws.String("no"), Text: aws.String("No")},
							},
						},
					},
				}},
			},
		}},
	}
}

// seedFormCopy starts the titles of the scored drafts the tests make with --create, and delete
const seedFormCopy = seedEvaluationForm + " copy "

// seedScoredItems are a scored form's items: two yes-or-no questions, their No scored 0, with weights of 100 and 0 as
// mode has them: on the questions, in one section, or on a section for each. The two weights are beside each other,
// which is when a restore sends the 0 (addItemWeights).
func seedScoredItems(mode types.EvaluationFormScoringMode) []types.EvaluationFormItem {
	var questions [2]types.EvaluationFormQuestion
	for i := range questions {
		n := strconv.Itoa(i + 1)
		questions[i] = types.EvaluationFormQuestion{
			RefId: aws.String("question" + n), Title: aws.String(seedPrefix + "question " + n),
			QuestionType: types.EvaluationFormQuestionTypeSingleselect,
			QuestionTypeProperties: &types.EvaluationFormQuestionTypePropertiesMemberSingleSelect{
				Value: types.EvaluationFormSingleSelectQuestionProperties{
					Options: []types.EvaluationFormSingleSelectQuestionOption{
						{RefId: aws.String("yes" + n), Text: aws.String("Yes"), Score: 10},
						{RefId: aws.String("no" + n), Text: aws.String("No")},
					},
				},
			},
		}
	}
	section := func(n string, weight float64, qs ...types.EvaluationFormQuestion) types.EvaluationFormItem {
		v := types.EvaluationFormSection{RefId: aws.String("section" + n), Title: aws.String(seedPrefix + "section " + n),
			Weight: weight}
		for _, q := range qs {
			v.Items = append(v.Items, &types.EvaluationFormItemMemberQuestion{Value: q})
		}
		return &types.EvaluationFormItemMemberSection{Value: v}
	}
	if mode == types.EvaluationFormScoringModeSectionOnly {
		return []types.EvaluationFormItem{section("1", 100, questions[0]), section("2", 0, questions[1])}
	}
	questions[0].Weight = 100
	return []types.EvaluationFormItem{section("1", 0, questions[:]...)}
}

// maxFormVersions is when the seeded form is made again: every run adds versions to it, on both instances, and Connect
// allows a form 50 (its feature specifications), then refuses with "Versions limit exceeded". It leaves room for the
// versions one run adds, and to spare: with all 50, deleting the form was retried for 14 minutes (run 51001520864), and
// with 48 it worked at once.
const maxFormVersions = 40

// Making the seeded form again waits for Connect to free the deleted one's title: seedFormTries tries, seedFormWait apart
const (
	seedFormTries = 6
	seedFormWait  = 5 * time.Second
)

// seedEvaluationFormIn makes the seeded evaluation form, or sets it back. A form the role or account can't have is
// recorded in formSkipped and isn't an error.
func (s *seeded) seedEvaluationFormIn(ctx context.Context, svc *connect.Client, in *string) error {
	err := s.seedEvaluationForm(ctx, svc, in)
	if reason := optionalSeed(err); reason != "" {
		s.formSkipped = reason
		return nil
	}
	return err
}

func (s *seeded) seedEvaluationForm(ctx context.Context, svc *connect.Client, in *string) error {
	var found *types.EvaluationFormSummary
	var copies []*string
	err := eachPage(ctx, connect.NewListEvaluationFormsPaginator(svc, &connect.ListEvaluationFormsInput{InstanceId: in}),
		func(o *connect.ListEvaluationFormsOutput) {
			for _, f := range o.EvaluationFormSummaryList {
				if aws.ToString(f.Title) == seedEvaluationForm {
					found = &f
				}
				if strings.HasPrefix(aws.ToString(f.Title), seedFormCopy) {
					copies = append(copies, f.EvaluationFormId)
				}
			}
		})
	if err != nil {
		return err
	}
	for _, id := range copies {
		if _, err := svc.DeleteEvaluationForm(ctx, &connect.DeleteEvaluationFormInput{
			InstanceId: in, EvaluationFormId: id,
		}, func(o *connect.Options) { o.RetryMaxAttempts = 5 }); err != nil {
			return fmt.Errorf("delete a copy a failed run left: %w", err)
		}
	}
	if found != nil && found.LatestVersion >= maxFormVersions {
		// With no version named, the whole form goes, every version of it. A few tries only (LoadAWSConfig's 31, backing
		// off to 5 minutes, outlast the tests), so a refusal is reported
		if _, err := svc.DeleteEvaluationForm(ctx, &connect.DeleteEvaluationFormInput{
			InstanceId: in, EvaluationFormId: found.EvaluationFormId,
		}, func(o *connect.Options) { o.RetryMaxAttempts = 5 }); err != nil {
			return fmt.Errorf("delete the form at version %d: %w", found.LatestVersion, err)
		}
		found = nil
	}
	version := int32(1)
	if found != nil {
		s.evaluationFormID = aws.ToString(found.EvaluationFormId)
		if found.ActiveVersion != nil {
			active, err := svc.DescribeEvaluationForm(ctx, &connect.DescribeEvaluationFormInput{
				InstanceId: in, EvaluationFormId: found.EvaluationFormId, EvaluationFormVersion: found.ActiveVersion,
			})
			if err != nil {
				return fmt.Errorf("describe the active version: %w", err)
			}
			if f := active.EvaluationForm; f != nil && aws.ToString(f.Description) == seedDescription &&
				seededFormItems(f.Items) {
				return nil
			}
		}
		// No version is active, or a run that stopped before its restore left the active one changed
		latest, err := svc.DescribeEvaluationForm(ctx, &connect.DescribeEvaluationFormInput{
			InstanceId: in, EvaluationFormId: found.EvaluationFormId,
		})
		if err != nil {
			return fmt.Errorf("describe the latest version: %w", err)
		}
		if latest.EvaluationForm == nil {
			return errors.New("describe the latest version: Connect returned no form")
		}
		updated, err := svc.UpdateEvaluationForm(ctx, &connect.UpdateEvaluationFormInput{
			InstanceId: in, EvaluationFormId: found.EvaluationFormId,
			EvaluationFormVersion: latest.EvaluationForm.EvaluationFormVersion,
			CreateNewVersion:      aws.Bool(latest.EvaluationForm.Locked),
			Title:                 aws.String(seedEvaluationForm), Description: aws.String(seedDescription), Items: seedFormItems(),
		})
		if err != nil {
			return fmt.Errorf("set it back: %w", err)
		}
		version = updated.EvaluationFormVersion
	} else {
		var made *connect.CreateEvaluationFormOutput
		for try := 1; ; try++ {
			made, err = svc.CreateEvaluationForm(ctx, &connect.CreateEvaluationFormInput{
				InstanceId: in, Title: aws.String(seedEvaluationForm), Description: aws.String(seedDescription),
				Items: seedFormItems(),
			})
			var conflict *types.ResourceConflictException
			if !errors.As(err, &conflict) || try == seedFormTries {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(seedFormWait):
			}
		}
		if err != nil {
			return err
		}
		s.evaluationFormID = aws.ToString(made.EvaluationFormId)
	}
	_, err = svc.ActivateEvaluationForm(ctx, &connect.ActivateEvaluationFormInput{
		InstanceId: in, EvaluationFormId: aws.String(s.evaluationFormID), EvaluationFormVersion: version,
	})
	if err != nil {
		return fmt.Errorf("activate: %w", err)
	}
	return nil
}

// Task templates and views (https://github.com/sethkor/connect-backup/issues/119): an active task template naming the
// plain flow, with a text field, and an inactive one; and three views: one published (with a version), one only saved,
// and one published and then edited and saved. Their steps are optional: the role may be denied them.
const (
	seedTaskTemplate         = seedPrefix + "task template"
	seedInactiveTaskTemplate = seedPrefix + "inactive task template"
	seedTaskField            = seedPrefix + "note"
	seedView                 = seedPrefix + "view"
	seedSavedView            = seedPrefix + "saved view"
	seedEditedView           = seedPrefix + "edited view"
	seedStepTaskTemplate     = "task templates"
	seedStepViews            = "views"
)

// seedViewTemplate is a view with one button, whose action is the view's one action, under title
func seedViewTemplate(title string) *types.ViewInputContent {
	return &types.ViewInputContent{
		Template: aws.String(`{"Head":{"Title":"` + title + `","Configuration":{"Layout":{"Columns":["12"]}}},` +
			`"Body":[{"_id":"button","Type":"Button","Props":{"Action":"Skip"},"Content":["Skip"]}]}`),
		Actions: []string{"Skip"},
	}
}

// seedViewContent is every seeded view's content, and seedEditedContent the edited view's saved, unpublished content
var (
	seedViewContent   = seedViewTemplate("cbit view")
	seedEditedContent = seedViewTemplate("cbit view edited")
)

// withProperties adds the properties a PropertyValidationException names to err, whose message leaves them out
func withProperties(err error) error {
	var invalid *types.PropertyValidationException
	if !errors.As(err, &invalid) {
		return err
	}
	var props []string
	for _, p := range invalid.PropertyList {
		props = append(props, fmt.Sprintf("%s (%s): %s", aws.ToString(p.PropertyPath), p.Reason, aws.ToString(p.Message)))
	}
	return fmt.Errorf("%w: %s", err, strings.Join(props, "; "))
}

// deniableSeed records an optional step the role is denied (AccessDeniedException) in unseeded, so the tests skip its
// checks, and returns any other error. A request Connect refuses as invalid is a failure, unlike a rule's or an
// evaluation form's (optionalSeed), which an account without Contact Lens can't have: here it most likely means the
// seeder's own request is wrong, which a skip would hide.
func (s *seeded) deniableSeed(what string, err error) error {
	var denied *types.AccessDeniedException
	if errors.As(err, &denied) {
		// Not the error itself: its message holds the role's ARN, which stays out of the public log
		s.unseeded[what] = errors.New("the test role is denied the call (AccessDeniedException)")
		return nil
	}
	return err
}

// Connect refuses a task template without constraints and defaults, with any of their lists missing, or with no
// required field: the Name field is required, as the console makes it
var (
	noConstraints = &types.TaskTemplateConstraints{InvisibleFields: []types.InvisibleFieldInfo{},
		ReadOnlyFields: []types.ReadOnlyFieldInfo{},
		RequiredFields: []types.RequiredFieldInfo{{Id: &types.TaskTemplateFieldIdentifier{Name: aws.String("Name")}}}}
	noDefaults = &types.TaskTemplateDefaults{DefaultFieldValues: []types.TaskTemplateDefaultFieldValue{}}
)

// seedTaskTemplate makes the two task templates, or sets back their description, flow, fields and status
func (s *seeded) seedTaskTemplate(ctx context.Context, svc *connect.Client, in *string) error {
	ids := map[string]*string{}
	err := eachPage(ctx, connect.NewListTaskTemplatesPaginator(svc, &connect.ListTaskTemplatesInput{InstanceId: in}),
		func(o *connect.ListTaskTemplatesOutput) {
			for _, t := range o.TaskTemplates {
				ids[aws.ToString(t.Name)] = t.Id
			}
		})
	if err != nil {
		return err
	}
	name := &types.TaskTemplateFieldIdentifier{Name: aws.String("Name")}
	for template, active := range map[string]bool{seedTaskTemplate: true, seedInactiveTaskTemplate: false} {
		fields := []types.TaskTemplateField{{Id: name, Type: types.TaskTemplateFieldTypeName}}
		// Connect needs a flow (or a quick connect field) on every template, inactive too
		flow, status := aws.String(s.flowIDs[seedPlainFlow]), types.TaskTemplateStatusInactive
		if active {
			fields = append(fields, types.TaskTemplateField{Id: &types.TaskTemplateFieldIdentifier{
				Name: aws.String(seedTaskField)}, Type: types.TaskTemplateFieldTypeText, Description: aws.String(seedDescription)})
			status = types.TaskTemplateStatusActive
		}
		if id := ids[template]; id != nil {
			if _, err := svc.UpdateTaskTemplate(ctx, &connect.UpdateTaskTemplateInput{
				InstanceId: in, TaskTemplateId: id, Name: aws.String(template), Description: aws.String(seedDescription),
				ContactFlowId: flow, Fields: fields, Status: status,
				Constraints: noConstraints, Defaults: noDefaults,
			}); err != nil {
				return fmt.Errorf("%q: %w", template, withProperties(err))
			}
			continue
		}
		if _, err := svc.CreateTaskTemplate(ctx, &connect.CreateTaskTemplateInput{
			InstanceId: in, Name: aws.String(template), Description: aws.String(seedDescription),
			ContactFlowId: flow, Fields: fields, Status: status,
			Constraints: noConstraints, Defaults: noDefaults,
		}); err != nil {
			return fmt.Errorf("%q: %w", template, withProperties(err))
		}
	}
	return nil
}

// seedViews makes the three views, or sets back their content and status, and gives the published one a version if
// it has none
func (s *seeded) seedViews(ctx context.Context, svc *connect.Client, in *string) error {
	ids := map[string]string{}
	err := eachPage(ctx, connect.NewListViewsPaginator(svc, &connect.ListViewsInput{
		InstanceId: in, Type: types.ViewTypeCustomerManaged,
	}), func(o *connect.ListViewsOutput) {
		for _, v := range o.ViewsSummaryList {
			ids[aws.ToString(v.Name)] = aws.ToString(v.Id)
		}
	})
	if err != nil {
		return err
	}
	for _, v := range []struct {
		name   string
		status types.ViewStatus
		edited bool // saved again, unpublished, with seedEditedContent
	}{
		{seedView, types.ViewStatusPublished, false},
		{seedSavedView, types.ViewStatusSaved, false},
		{seedEditedView, types.ViewStatusPublished, true},
	} {
		id := ids[v.name]
		if id != "" {
			if _, err := svc.UpdateViewContent(ctx, &connect.UpdateViewContentInput{
				InstanceId: in, ViewId: aws.String(id), Content: seedViewContent, Status: v.status,
			}); err != nil {
				return fmt.Errorf("%q: %w", v.name, withProperties(err))
			}
		} else {
			out, err := svc.CreateView(ctx, &connect.CreateViewInput{
				InstanceId: in, Name: aws.String(v.name), Description: aws.String(seedDescription),
				Content: seedViewContent, Status: v.status,
			})
			if err != nil {
				return fmt.Errorf("%q: %w", v.name, withProperties(err))
			}
			if out.View == nil {
				return fmt.Errorf("%q: Connect returned no view", v.name)
			}
			id = aws.ToString(out.View.Id)
		}
		s.viewIDs[v.name] = id
		if v.edited {
			if _, err := svc.UpdateViewContent(ctx, &connect.UpdateViewContentInput{
				InstanceId: in, ViewId: aws.String(id), Content: seedEditedContent, Status: types.ViewStatusSaved,
			}); err != nil {
				return fmt.Errorf("%q: %w", v.name, withProperties(err))
			}
		}
	}
	versions := 0
	err = eachPage(ctx, connect.NewListViewVersionsPaginator(svc, &connect.ListViewVersionsInput{
		InstanceId: in, ViewId: aws.String(s.viewIDs[seedView]),
	}), func(o *connect.ListViewVersionsOutput) { versions += len(o.ViewVersionSummaryList) })
	if err != nil || versions > 0 {
		return err
	}
	_, err = svc.CreateViewVersion(ctx, &connect.CreateViewVersionInput{
		InstanceId: in, ViewId: aws.String(s.viewIDs[seedView]), VersionDescription: aws.String(seedDescription),
	})
	return err
}

// Custom vocabularies (https://github.com/sethkor/connect-backup/issues/121): one vocabulary, its language's default.
// Connect takes minutes to make one and has no call to change one, so it's made once and kept, and the run that makes
// it doesn't wait: its checks start with the next run. Contact Lens may be off in the test account, and the role may be
// denied the calls, so it isn't required.
const (
	seedVocabulary         = "cbit-vocabulary" // vocabulary names take letters, digits, ".", "_" and "-" only
	seedVocabularyLanguage = types.VocabularyLanguageCodeEnAu
	seedVocabularyContent  = "Phrase\tIPA\tSoundsLike\tDisplayAs\nExample-Corp\t\t\tExample Corp\n"
)

// findVocabulary is instance in's vocabulary named name, nil when there's none
func findVocabulary(ctx context.Context, svc *connect.Client, in *string, name string) (*types.VocabularySummary, error) {
	var found *types.VocabularySummary
	err := eachPage(ctx, connect.NewSearchVocabulariesPaginator(svc, &connect.SearchVocabulariesInput{
		InstanceId: in, NameStartsWith: aws.String(name),
	}), func(o *connect.SearchVocabulariesOutput) {
		for _, v := range o.VocabularySummaryList {
			if aws.ToString(v.Name) == name {
				found = &v
			}
		}
	})
	return found, err
}

// defaultVocabulary is the ID of instance in's default vocabulary for seedVocabularyLanguage, "" when none is set
func defaultVocabulary(ctx context.Context, svc *connect.Client, in *string) (string, error) {
	id := ""
	err := eachPage(ctx, connect.NewListDefaultVocabulariesPaginator(svc, &connect.ListDefaultVocabulariesInput{
		InstanceId: in, LanguageCode: seedVocabularyLanguage,
	}), func(o *connect.ListDefaultVocabulariesOutput) {
		for _, v := range o.DefaultVocabularyList {
			if v.LanguageCode == seedVocabularyLanguage {
				id = aws.ToString(v.VocabularyId)
			}
		}
	})
	return id, err
}

// waitDefaultVocabulary waits until Connect lists want ("" for none) as instance in's default vocabulary for
// seedVocabularyLanguage: the list may lag behind a change
func waitDefaultVocabulary(ctx context.Context, svc *connect.Client, in *string, want string) error {
	for try := 1; ; try++ {
		id, err := defaultVocabulary(ctx, svc, in)
		if err != nil || id == want {
			return err
		}
		if try == 10 {
			return fmt.Errorf("after %d looks Connect lists %q as %s's default vocabulary, want %q", try, id,
				seedVocabularyLanguage, want)
		}
		time.Sleep(2 * time.Second)
	}
}

// seedVocabularyIn finds the seeded vocabulary, or starts making it, and once it's ACTIVE makes it its language's
// default. What the role or account can't have is recorded (vocabularySkipped, defaultVocabularySkipped) and isn't an
// error. An error fails the vocabulary's checks alone, not the run.
func (s *seeded) seedVocabularyIn(ctx context.Context, svc *connect.Client, in *string) error {
	err := s.findOrMakeVocabulary(ctx, svc, in)
	if s.vocabularySkipped = optionalSeed(err); s.vocabularySkipped != "" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("seed vocabulary: %w", err)
	}
	if s.vocabularyState != types.VocabularyStateActive {
		return nil // still being made: the tests skip its checks
	}
	id, err := defaultVocabulary(ctx, svc, in)
	if err == nil && id != s.vocabularyID {
		_, err = svc.AssociateDefaultVocabulary(ctx, &connect.AssociateDefaultVocabularyInput{
			InstanceId: in, LanguageCode: seedVocabularyLanguage, VocabularyId: aws.String(s.vocabularyID),
		})
		if err == nil {
			err = waitDefaultVocabulary(ctx, svc, in, s.vocabularyID)
		}
	}
	if s.defaultVocabularySkipped = optionalSeed(err); s.defaultVocabularySkipped != "" {
		return nil
	}
	return wrapf(err, "seed default vocabulary")
}

func (s *seeded) findOrMakeVocabulary(ctx context.Context, svc *connect.Client, in *string) error {
	found, err := findVocabulary(ctx, svc, in, seedVocabulary)
	if err != nil {
		return err
	}
	if found != nil {
		s.vocabularyID, s.vocabularyState = aws.ToString(found.Id), found.State
		if found.State == types.VocabularyStateCreationFailed {
			// As a refused request is: skipped, but a failure with CB_AWS_TEST_RULES=1
			return &types.InvalidRequestException{Message: aws.String(fmt.Sprintf("Connect couldn't make %q (%s): "+
				"delete it, so the next run makes it again", seedVocabulary, aws.ToString(found.FailureReason)))}
		}
		return nil
	}
	made, err := svc.CreateVocabulary(ctx, &connect.CreateVocabularyInput{
		InstanceId: in, VocabularyName: aws.String(seedVocabulary), LanguageCode: seedVocabularyLanguage,
		Content: aws.String(seedVocabularyContent),
	})
	if err != nil {
		return err
	}
	s.vocabularyID, s.vocabularyState = aws.ToString(made.VocabularyId), made.State
	return nil
}

// Flow and flow module versions and aliases (https://github.com/sethkor/connect-backup/issues/123): a flow published,
// made version 1, then published again with other content, and a version of the seeded module, each with an alias at
// version 1. Their steps are optional: the role may be denied them.
const (
	seedVersionedFlow      = seedPrefix + "versioned flow"
	seedFlowAlias          = "cbit-live"
	seedStepFlowVersions   = "flow versions"
	seedStepModuleVersions = "flow module versions"
)

// latestFlowContent is the versioned flow's current content, plainFlowContent its first version's
var latestFlowContent = strings.ReplaceAll(plainFlowContent, `"disconnect"`, `"latest"`)

// seedFlowVersions makes the versioned flow, its version and its alias, whichever is missing, and publishes its
// current content
func (s *seeded) seedFlowVersions(ctx context.Context, svc *connect.Client, in *string) error {
	id, _, err := findFlow(ctx, svc, in, seedVersionedFlow)
	if err != nil {
		return err
	}
	if id == "" {
		out, err := svc.CreateContactFlow(ctx, &connect.CreateContactFlowInput{
			InstanceId: in, Name: aws.String(seedVersionedFlow), Description: aws.String(seedDescription),
			Type: types.ContactFlowTypeContactFlow, Content: aws.String(latestFlowContent),
			Status: types.ContactFlowStatusPublished,
		})
		if err != nil {
			return fmt.Errorf("make the flow: %w", err)
		}
		id = aws.ToString(out.ContactFlowId)
	}
	s.flowIDs[seedVersionedFlow] = id
	flow := aws.String(id)
	publish := func(content string) error {
		_, err := svc.UpdateContactFlowContent(ctx, &connect.UpdateContactFlowContentInput{
			InstanceId: in, ContactFlowId: flow, Content: aws.String(content),
		})
		return err
	}
	versions := 0
	if err := eachPage(ctx, connect.NewListContactFlowVersionsPaginator(versionLister{svc}, &connect.ListContactFlowVersionsInput{
		InstanceId: in, ContactFlowId: flow,
	}), func(o *connect.ListContactFlowVersionsOutput) { versions += len(o.ContactFlowVersionSummaryList) }); err != nil {
		return fmt.Errorf("list versions: %w", err)
	}
	if versions == 0 {
		if err := publish(plainFlowContent); err != nil {
			return fmt.Errorf("publish the first version's content: %w", err)
		}
		if _, err := svc.CreateContactFlowVersion(ctx, &connect.CreateContactFlowVersionInput{
			InstanceId: in, ContactFlowId: flow, Description: aws.String(seedDescription),
		}); err != nil {
			return errors.Join(fmt.Errorf("make version 1: %w", err), publish(latestFlowContent))
		}
	}
	if err := publish(latestFlowContent); err != nil {
		return fmt.Errorf("publish the current content: %w", err)
	}
	found := false
	if err := eachPage(ctx, connect.NewListContactFlowAliasesPaginator(svc, &connect.ListContactFlowAliasesInput{
		InstanceId: in, ContactFlowId: flow,
	}), func(o *connect.ListContactFlowAliasesOutput) {
		for _, a := range o.ContactFlowAliasSummaryList {
			found = found || aws.ToString(a.AliasName) == seedFlowAlias
		}
	}); err != nil {
		return fmt.Errorf("list aliases: %w", err)
	}
	if found {
		return nil
	}
	_, err = svc.CreateContactFlowAlias(ctx, &connect.CreateContactFlowAliasInput{
		InstanceId: in, ContactFlowId: flow, AliasName: aws.String(seedFlowAlias), ContactFlowVersion: aws.Int64(1),
		Description: aws.String(seedDescription),
	})
	if err != nil {
		return fmt.Errorf("make the alias: %w", err)
	}
	return nil
}

// seedFlowModuleVersions makes a version of the seeded module and an alias at it, whichever is missing
func seedFlowModuleVersions(ctx context.Context, svc *connect.Client, in *string) error {
	var id *string
	if err := eachPage(ctx, connect.NewListContactFlowModulesPaginator(svc, &connect.ListContactFlowModulesInput{InstanceId: in}),
		func(o *connect.ListContactFlowModulesOutput) {
			for _, m := range o.ContactFlowModulesSummaryList {
				if aws.ToString(m.Name) == seedModule {
					id = m.Id
				}
			}
		}); err != nil {
		return err
	}
	if id == nil {
		return fmt.Errorf("no flow module %s in the instance's list", seedModule)
	}
	versions, found := 0, false
	if err := eachPage(ctx, connect.NewListContactFlowModuleVersionsPaginator(versionLister{svc}, &connect.ListContactFlowModuleVersionsInput{
		InstanceId: in, ContactFlowModuleId: id,
	}), func(o *connect.ListContactFlowModuleVersionsOutput) {
		versions += len(o.ContactFlowModuleVersionSummaryList)
	}); err != nil {
		return fmt.Errorf("list versions: %w", err)
	}
	if versions == 0 {
		if _, err := svc.CreateContactFlowModuleVersion(ctx, &connect.CreateContactFlowModuleVersionInput{
			InstanceId: in, ContactFlowModuleId: id, Description: aws.String(seedDescription),
		}); err != nil {
			return fmt.Errorf("make version 1: %w", err)
		}
	}
	if err := eachPage(ctx, connect.NewListContactFlowModuleAliasesPaginator(svc, &connect.ListContactFlowModuleAliasesInput{
		InstanceId: in, ContactFlowModuleId: id,
	}), func(o *connect.ListContactFlowModuleAliasesOutput) {
		for _, a := range o.ContactFlowModuleAliasSummaryList {
			found = found || aws.ToString(a.AliasName) == seedFlowAlias
		}
	}); err != nil {
		return fmt.Errorf("list aliases: %w", err)
	}
	if found {
		return nil
	}
	if _, err := svc.CreateContactFlowModuleAlias(ctx, &connect.CreateContactFlowModuleAliasInput{
		InstanceId: in, ContactFlowModuleId: id, AliasName: aws.String(seedFlowAlias), ContactFlowModuleVersion: aws.Int64(1),
		Description: aws.String(seedDescription),
	}); err != nil {
		return fmt.Errorf("make the alias: %w", err)
	}
	return nil
}

// The seeded prompt (https://github.com/sethkor/connect-backup/issues/140), its audio known: seedPromptAudio
const (
	seedPrompt            = seedPrefix + "prompt"
	seedPromptDescription = seedDescription + ": half a second of a tone"
)

// seedPromptAudio is a WAV file of half a second of a 400 Hz square wave: 8 kHz, mono, 8-bit mu-law (G.711), what
// Connect plays, so it has nothing to convert
func seedPromptAudio() []byte {
	const rate, samples = 8000, 4000
	var b bytes.Buffer
	field := func(id string, v any) {
		b.WriteString(id)
		_ = binary.Write(&b, binary.LittleEndian, v) // a Buffer's writes don't fail
	}
	// After "RIFF" and its size: "WAVE" (4), fmt (8 + 18), fact (8 + 4), then data (8 and the samples)
	field("RIFF", uint32(4+26+12+8+samples))
	b.WriteString("WAVE")
	field("fmt ", struct {
		Size                             uint32
		Format, Channels                 uint16
		Rate, BytesPerSecond             uint32
		BlockAlign, BitsPerSample, Extra uint16
	}{18, 7, 1, rate, rate, 1, 8, 0})
	field("fact", [2]uint32{4, samples})
	field("data", uint32(samples))
	for i := range samples {
		if i/10%2 == 0 {
			b.WriteByte(0xA0) // the same level, above and below zero
		} else {
			b.WriteByte(0x20)
		}
	}
	return b.Bytes()
}

// accountID is an account ID in a message: a bucket's name or an ARN holds one
var accountID = regexp.MustCompile(`[0-9]{12}`)

// seedPromptIn makes the seeded prompt in instance in, or sets back its description and audio, from the audio it
// uploads to key in bucket. Connect should read that with the role's own S3 access. A refused upload, read or call is recorded
// in promptSkipped by its error code alone, as its message can name the role or the bucket, which hold the account ID,
// and isn't an error. Connect's answer to an object it can't read isn't documented: a request it calls invalid is an
// error, since it can as well be the audio or the request that's wrong.
func (s *seeded) seedPromptIn(ctx context.Context, svc *connect.Client, objects *s3.Client, in *string, bucket, key string) error {
	err := seedPromptFrom(ctx, svc, objects, in, bucket, key)
	if err == nil {
		return nil
	}
	var api smithy.APIError
	if errors.As(err, &api) {
		switch code := api.ErrorCode(); code {
		case "AccessDenied", (&types.AccessDeniedException{}).ErrorCode():
			s.promptSkipped = code + ": the role may not upload the audio or make prompts"
			return nil
		}
	}
	return errors.New("seed prompt: " + accountID.ReplaceAllString(err.Error(), "ACCOUNT_ID"))
}

func seedPromptFrom(ctx context.Context, svc *connect.Client, objects *s3.Client, in *string, bucket, key string) error {
	var id *string
	err := eachPage(ctx, connect.NewListPromptsPaginator(svc, &connect.ListPromptsInput{InstanceId: in}),
		func(o *connect.ListPromptsOutput) {
			for _, p := range o.PromptSummaryList {
				if aws.ToString(p.Name) == seedPrompt {
					id = p.Id
				}
			}
		})
	if err != nil {
		return err
	}
	audio := seedPromptAudio()
	if id != nil {
		have, err := svc.DescribePrompt(ctx, &connect.DescribePromptInput{InstanceId: in, PromptId: id})
		if err != nil {
			return err
		}
		file, err := svc.GetPromptFile(ctx, &connect.GetPromptFileInput{InstanceId: in, PromptId: id})
		if err != nil {
			return err
		}
		// Audio that can't be downloaded is put back, as audio that differs is
		got, err := downloadPromptAudio(ctx, aws.ToString(file.PromptPresignedUrl))
		if err == nil && bytes.Equal(got.data, audio) && have.Prompt != nil &&
			aws.ToString(have.Prompt.Description) == seedPromptDescription {
			return nil
		}
	}
	if _, err := objects.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key),
		Body: bytes.NewReader(audio), ContentType: aws.String("audio/wav")}); err != nil {
		return err
	}
	uri := aws.String("s3://" + bucket + "/" + key)
	if id == nil {
		_, err = svc.CreatePrompt(ctx, &connect.CreatePromptInput{InstanceId: in, Name: aws.String(seedPrompt),
			Description: aws.String(seedPromptDescription), S3Uri: uri})
		return err
	}
	_, err = svc.UpdatePrompt(ctx, &connect.UpdatePromptInput{InstanceId: in, PromptId: id,
		Description: aws.String(seedPromptDescription), S3Uri: uri})
	return err
}
