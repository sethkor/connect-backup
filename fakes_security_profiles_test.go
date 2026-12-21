package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const (
	// testSecModuleID is a second flow module a security profile can allow
	testSecModuleID = "00000000-0000-0000-0000-000000000015"
	// testNewSecProfileID is the ID CreateSecurityProfile gives the profile it makes
	testNewSecProfileID = "00000000-0000-0000-0000-000000000016"
	// testAIAgentArn is an AI agent a security profile allows: it's outside the instance, so restore never maps it
	testAIAgentArn = "arn:aws:wisdom:us-east-1:000000000000:ai-agent/example-assistant/example-agent"
)

// fakeSecurityProfile is the fake instance's one security profile and what it allows, each list in pages
type fakeSecurityProfile struct {
	profile          *types.SecurityProfile
	permissionPages  [][]string
	applicationPages [][]types.Application
	flowModulePages  [][]types.FlowModule
	aiAgentPages     [][]types.AIAgent
}

// testSecurityProfile is the default security profile: the permissions and applications come in two pages, so the
// backup must follow NextToken to get them all, and it allows a flow module and an AI agent
func testSecurityProfile() *fakeSecurityProfile {
	return &fakeSecurityProfile{
		profile: &types.SecurityProfile{
			AllowedAccessControlTags: map[string]string{"team": "example"},
			Arn:                      aws.String(testInstanceArn + "/security-profile/" + testSecProfileID),
			Description:              aws.String("example security profile description"),
			Id:                       aws.String(testSecProfileID),
			SecurityProfileName:      aws.String("example-security-profile"),
			TagRestrictedResources:   []string{"User"},
			Type:                     types.SecurityProfileTypeCustomerManaged,
		},
		permissionPages: [][]string{{"BasicAgentAccess", "OutboundCallAccess"}, {"AccessMetrics"}},
		applicationPages: [][]types.Application{
			{{ApplicationPermissions: []string{"ACCESS"}, Namespace: aws.String("example-app"),
				Type: types.ApplicationTypeThirdPartyApplication}},
			{{ApplicationPermissions: []string{"ACCESS"}, Namespace: aws.String("example-second-app"),
				Type: types.ApplicationTypeThirdPartyApplication}},
		},
		flowModulePages: [][]types.FlowModule{{{FlowModuleId: aws.String(testModuleID), Type: types.FlowModuleTypeMcp}}},
		aiAgentPages:    [][]types.AIAgent{{{Arn: aws.String(testAIAgentArn), Type: types.AIAgentTypeThirdParty}}},
	}
}

// emptySecurityProfile is a security profile that allows nothing: every list is one empty page
func emptySecurityProfile() *fakeSecurityProfile {
	return &fakeSecurityProfile{
		profile: &types.SecurityProfile{
			Arn:                 aws.String(testInstanceArn + "/security-profile/" + testSecProfileID),
			Id:                  aws.String(testSecProfileID),
			SecurityProfileName: aws.String("example-security-profile"),
			Type:                types.SecurityProfileTypeCustomerManaged,
		},
		permissionPages:  [][]string{{}},
		applicationPages: [][]types.Application{{}},
		flowModulePages:  [][]types.FlowModule{{}},
		aiAgentPages:     [][]types.AIAgent{{}},
	}
}

// joinPages joins pages into one list, empty rather than nil
func joinPages[T any](pages [][]T) []T {
	out := []T{}
	for _, p := range pages {
		out = append(out, p...)
	}
	return out
}

// secProfile is the fake's security profile: securityProfile, or the default
func (f *fakeConnect) secProfile() *fakeSecurityProfile {
	if f.securityProfile != nil {
		return f.securityProfile
	}
	return testSecurityProfile()
}

func (f *fakeConnect) ListSecurityProfiles(_ context.Context, _ *connect.ListSecurityProfilesInput, _ ...func(*connect.Options)) (*connect.ListSecurityProfilesOutput, error) {
	if err := f.errs["ListSecurityProfiles"]; err != nil {
		return nil, err
	}
	p := f.secProfile().profile
	return &connect.ListSecurityProfilesOutput{SecurityProfileSummaryList: []types.SecurityProfileSummary{{
		Id: p.Id, Name: p.SecurityProfileName,
	}}}, nil
}

func (f *fakeConnect) DescribeSecurityProfile(_ context.Context, _ *connect.DescribeSecurityProfileInput, _ ...func(*connect.Options)) (*connect.DescribeSecurityProfileOutput, error) {
	if err := f.errs["DescribeSecurityProfile"]; err != nil {
		return nil, err
	}
	if f.noSecurityProfile {
		return &connect.DescribeSecurityProfileOutput{}, nil
	}
	p := *f.secProfile().profile
	return &connect.DescribeSecurityProfileOutput{SecurityProfile: &p}, nil
}

func (f *fakeConnect) ListSecurityProfilePermissions(_ context.Context, in *connect.ListSecurityProfilePermissionsInput, _ ...func(*connect.Options)) (*connect.ListSecurityProfilePermissionsOutput, error) {
	if err := f.errs["ListSecurityProfilePermissions"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(f.secProfile().permissionPages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListSecurityProfilePermissionsOutput{Permissions: page, NextToken: next}, nil
}

func (f *fakeConnect) ListSecurityProfileApplications(_ context.Context, in *connect.ListSecurityProfileApplicationsInput, _ ...func(*connect.Options)) (*connect.ListSecurityProfileApplicationsOutput, error) {
	if err := f.errs["ListSecurityProfileApplications"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(f.secProfile().applicationPages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListSecurityProfileApplicationsOutput{Applications: page, NextToken: next}, nil
}

func (f *fakeConnect) ListSecurityProfileFlowModules(_ context.Context, in *connect.ListSecurityProfileFlowModulesInput, _ ...func(*connect.Options)) (*connect.ListSecurityProfileFlowModulesOutput, error) {
	if err := f.errs["ListSecurityProfileFlowModules"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(f.secProfile().flowModulePages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListSecurityProfileFlowModulesOutput{AllowedFlowModules: page, NextToken: next}, nil
}

func (f *fakeConnect) ListSecurityProfileAIAgents(_ context.Context, in *connect.ListSecurityProfileAIAgentsInput, _ ...func(*connect.Options)) (*connect.ListSecurityProfileAIAgentsOutput, error) {
	if err := f.errs["ListSecurityProfileAIAgents"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(f.secProfile().aiAgentPages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListSecurityProfileAIAgentsOutput{AllowedAIAgents: page, NextToken: next}, nil
}

func (f *fakeConnect) CreateSecurityProfile(_ context.Context, in *connect.CreateSecurityProfileInput, _ ...func(*connect.Options)) (*connect.CreateSecurityProfileOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateSecurityProfile"]; err != nil {
		return nil, err
	}
	return &connect.CreateSecurityProfileOutput{SecurityProfileId: aws.String(testNewSecProfileID)}, nil
}

func (f *fakeConnect) UpdateSecurityProfile(_ context.Context, in *connect.UpdateSecurityProfileInput, _ ...func(*connect.Options)) (*connect.UpdateSecurityProfileOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["UpdateSecurityProfile"]; err != nil {
		return nil, err
	}
	return &connect.UpdateSecurityProfileOutput{}, nil
}
