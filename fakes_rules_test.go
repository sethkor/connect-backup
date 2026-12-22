package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const (
	testRuleID      = "00000000-0000-0000-0000-000000000120"
	testDraftRuleID = "00000000-0000-0000-0000-000000000122"
	// testRuleFunction is a rule's conditions, as Connect holds them: a string, which the backup keeps as it is
	testRuleFunction = `{"Version":"1.0","RuleFunction":{}}`
)

// testRules are the fake instance's rules, as DescribeRule answers for them: a published one whose actions name a
// flow and a user, and a draft with no actions
func testRules() []types.Rule {
	return []types.Rule{
		{
			Name:          aws.String("example-rule"),
			RuleId:        aws.String(testRuleID),
			RuleArn:       aws.String(testInstanceArn + "/rule/" + testRuleID),
			Function:      aws.String(testRuleFunction),
			PublishStatus: types.RulePublishStatusPublished,
			TriggerEventSource: &types.RuleTriggerEventSource{
				EventSourceName: types.EventSourceNameOnPostChatAnalysisAvailable,
			},
			Actions: []types.RuleAction{
				{
					ActionType: types.ActionTypeCreateTask,
					TaskAction: &types.TaskActionDefinition{
						Name:          aws.String("example task"),
						ContactFlowId: aws.String(testFlowID),
						References: map[string]types.Reference{
							"example": {Type: types.ReferenceTypeUrl, Value: aws.String("https://example.com")},
						},
					},
				},
				{
					ActionType: types.ActionTypeSendNotification,
					SendNotificationAction: &types.SendNotificationActionDefinition{
						Content:        aws.String("example content"),
						ContentType:    types.NotificationContentTypePlainText,
						DeliveryMethod: types.NotificationDeliveryTypeEmail,
						Recipient:      &types.NotificationRecipientType{UserIds: []string{testUserID}},
						Subject:        aws.String("example subject"),
					},
				},
			},
			Tags: map[string]string{"example-key": "example-value"},
		},
		{
			Name:          aws.String("example-draft-rule"),
			RuleId:        aws.String(testDraftRuleID),
			RuleArn:       aws.String(testInstanceArn + "/rule/" + testDraftRuleID),
			Function:      aws.String(testRuleFunction),
			PublishStatus: types.RulePublishStatusDraft,
			TriggerEventSource: &types.RuleTriggerEventSource{
				EventSourceName: types.EventSourceNameOnPostCallAnalysisAvailable,
			},
		},
	}
}

// testRulePages are the rules as ListRules lists them, one to a page, so the backup must follow NextToken to get
// them all
func testRulePages() [][]types.RuleSummary {
	var pages [][]types.RuleSummary
	for _, r := range testRules() {
		pages = append(pages, []types.RuleSummary{{
			Name: r.Name, RuleId: r.RuleId, RuleArn: r.RuleArn, PublishStatus: r.PublishStatus,
			EventSourceName: r.TriggerEventSource.EventSourceName,
		}})
	}
	return pages
}

func (f *fakeConnect) ListRules(_ context.Context, in *connect.ListRulesInput, _ ...func(*connect.Options)) (*connect.ListRulesOutput, error) {
	if err := f.errs["ListRules"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(testRulePages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListRulesOutput{RuleSummaryList: page, NextToken: next}, nil
}

// DescribeRule describes the listed rule of the ID asked for
func (f *fakeConnect) DescribeRule(_ context.Context, in *connect.DescribeRuleInput, _ ...func(*connect.Options)) (*connect.DescribeRuleOutput, error) {
	if err := f.errs["DescribeRule"]; err != nil {
		return nil, err
	}
	if f.noRule {
		return &connect.DescribeRuleOutput{}, nil
	}
	for _, r := range testRules() {
		if aws.ToString(r.RuleId) == aws.ToString(in.RuleId) {
			return &connect.DescribeRuleOutput{Rule: &r}, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such rule")}
}

// testNewRuleID is the ID CreateRule gives the rule it makes
const testNewRuleID = "00000000-0000-0000-0000-000000000124"

func (f *fakeConnect) CreateRule(_ context.Context, in *connect.CreateRuleInput, _ ...func(*connect.Options)) (*connect.CreateRuleOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateRule"]; err != nil {
		return nil, err
	}
	return &connect.CreateRuleOutput{RuleId: aws.String(testNewRuleID)}, nil
}

func (f *fakeConnect) UpdateRule(_ context.Context, in *connect.UpdateRuleInput, _ ...func(*connect.Options)) (*connect.UpdateRuleOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateRuleOutput{}, f.errs["UpdateRule"]
}
