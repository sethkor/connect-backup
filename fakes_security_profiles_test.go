package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// testSecProfilePermissionPages are the security profile's permissions, in two pages, so the backup must follow
// NextToken to get them all
var testSecProfilePermissionPages = [][]string{{"BasicAgentAccess", "OutboundCallAccess"}, {"AccessMetrics"}}

func (f *fakeConnect) ListSecurityProfiles(_ context.Context, _ *connect.ListSecurityProfilesInput, _ ...func(*connect.Options)) (*connect.ListSecurityProfilesOutput, error) {
	if err := f.errs["ListSecurityProfiles"]; err != nil {
		return nil, err
	}
	return &connect.ListSecurityProfilesOutput{SecurityProfileSummaryList: []types.SecurityProfileSummary{{
		Id:   aws.String(testSecProfileID),
		Name: aws.String("example-security-profile"),
	}}}, nil
}

func (f *fakeConnect) DescribeSecurityProfile(_ context.Context, _ *connect.DescribeSecurityProfileInput, _ ...func(*connect.Options)) (*connect.DescribeSecurityProfileOutput, error) {
	if err := f.errs["DescribeSecurityProfile"]; err != nil {
		return nil, err
	}
	if f.noSecurityProfile {
		return &connect.DescribeSecurityProfileOutput{}, nil
	}
	return &connect.DescribeSecurityProfileOutput{SecurityProfile: &types.SecurityProfile{
		AllowedAccessControlTags: map[string]string{"team": "example"},
		Arn:                      aws.String(testInstanceArn + "/security-profile/" + testSecProfileID),
		Description:              aws.String("example security profile description"),
		Id:                       aws.String(testSecProfileID),
		SecurityProfileName:      aws.String("example-security-profile"),
		TagRestrictedResources:   []string{"User"},
		Type:                     types.SecurityProfileTypeCustomerManaged,
	}}, nil
}

func (f *fakeConnect) ListSecurityProfilePermissions(_ context.Context, in *connect.ListSecurityProfilePermissionsInput, _ ...func(*connect.Options)) (*connect.ListSecurityProfilePermissionsOutput, error) {
	if err := f.errs["ListSecurityProfilePermissions"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(testSecProfilePermissionPages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListSecurityProfilePermissionsOutput{Permissions: page, NextToken: next}, nil
}

func (f *fakeConnect) ListSecurityProfileApplications(_ context.Context, _ *connect.ListSecurityProfileApplicationsInput, _ ...func(*connect.Options)) (*connect.ListSecurityProfileApplicationsOutput, error) {
	if err := f.errs["ListSecurityProfileApplications"]; err != nil {
		return nil, err
	}
	return &connect.ListSecurityProfileApplicationsOutput{Applications: []types.Application{{
		ApplicationPermissions: []string{"ACCESS"},
		Namespace:              aws.String("example-app"),
		Type:                   types.ApplicationTypeThirdPartyApplication,
	}}}, nil
}

func (f *fakeConnect) ListSecurityProfileFlowModules(_ context.Context, _ *connect.ListSecurityProfileFlowModulesInput, _ ...func(*connect.Options)) (*connect.ListSecurityProfileFlowModulesOutput, error) {
	if err := f.errs["ListSecurityProfileFlowModules"]; err != nil {
		return nil, err
	}
	return &connect.ListSecurityProfileFlowModulesOutput{AllowedFlowModules: []types.FlowModule{{
		FlowModuleId: aws.String(testModuleID),
		Type:         types.FlowModuleTypeMcp,
	}}}, nil
}

// ListSecurityProfileAIAgents answers with no agents: the backup still writes the list, empty
func (f *fakeConnect) ListSecurityProfileAIAgents(_ context.Context, _ *connect.ListSecurityProfileAIAgentsInput, _ ...func(*connect.Options)) (*connect.ListSecurityProfileAIAgentsOutput, error) {
	if err := f.errs["ListSecurityProfileAIAgents"]; err != nil {
		return nil, err
	}
	return &connect.ListSecurityProfileAIAgentsOutput{}, nil
}
