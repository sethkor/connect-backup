package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (f *fakeConnect) ListUsers(_ context.Context, _ *connect.ListUsersInput, _ ...func(*connect.Options)) (*connect.ListUsersOutput, error) {
	if err := f.errs["ListUsers"]; err != nil {
		return nil, err
	}
	return &connect.ListUsersOutput{UserSummaryList: []types.UserSummary{{
		Id:       aws.String(testUserID),
		Username: aws.String("example.user"),
	}}}, nil
}

func (f *fakeConnect) DescribeUser(_ context.Context, _ *connect.DescribeUserInput, _ ...func(*connect.Options)) (*connect.DescribeUserOutput, error) {
	if err := f.errs["DescribeUser"]; err != nil {
		return nil, err
	}
	if f.user != nil {
		return &connect.DescribeUserOutput{User: f.user}, nil
	}
	user := testUser()
	return &connect.DescribeUserOutput{User: &user}, nil
}

func (f *fakeConnect) UpdateUserIdentityInfo(_ context.Context, in *connect.UpdateUserIdentityInfoInput, _ ...func(*connect.Options)) (*connect.UpdateUserIdentityInfoOutput, error) {
	if err := f.errs["UpdateUserIdentityInfo"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateUserIdentityInfoOutput{}, nil
}

func (f *fakeConnect) UpdateUserSecurityProfiles(_ context.Context, in *connect.UpdateUserSecurityProfilesInput, _ ...func(*connect.Options)) (*connect.UpdateUserSecurityProfilesOutput, error) {
	if err := f.errs["UpdateUserSecurityProfiles"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateUserSecurityProfilesOutput{}, nil
}

func (f *fakeConnect) UpdateUserConfig(_ context.Context, in *connect.UpdateUserConfigInput, _ ...func(*connect.Options)) (*connect.UpdateUserConfigOutput, error) {
	if err := f.errs["UpdateUserConfig"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateUserConfigOutput{}, nil
}

func (f *fakeConnect) UpdateUserPhoneConfig(_ context.Context, in *connect.UpdateUserPhoneConfigInput, _ ...func(*connect.Options)) (*connect.UpdateUserPhoneConfigOutput, error) {
	if err := f.errs["UpdateUserPhoneConfig"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateUserPhoneConfigOutput{}, nil
}

func (f *fakeConnect) UpdateUserRoutingProfile(_ context.Context, in *connect.UpdateUserRoutingProfileInput, _ ...func(*connect.Options)) (*connect.UpdateUserRoutingProfileOutput, error) {
	if err := f.errs["UpdateUserRoutingProfile"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateUserRoutingProfileOutput{}, nil
}

func (f *fakeConnect) CreateUser(_ context.Context, in *connect.CreateUserInput, _ ...func(*connect.Options)) (*connect.CreateUserOutput, error) {
	if err := f.errs["CreateUser"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.CreateUserOutput{UserId: aws.String(testNewUserID)}, nil
}

func (f *fakeConnect) UpdateUserHierarchy(_ context.Context, in *connect.UpdateUserHierarchyInput, _ ...func(*connect.Options)) (*connect.UpdateUserHierarchyOutput, error) {
	if err := f.errs["UpdateUserHierarchy"]; err != nil {
		return nil, err
	}
	f.calls = append(f.calls, in)
	return &connect.UpdateUserHierarchyOutput{}, nil
}

// testNewUserID is the ID CreateUser gives the user it makes
const testNewUserID = "00000000-0000-0000-0000-000000000060"

// testUserProficiencyPages are the fake user's proficiencies as ListUserProficiencies lists them, in two pages, so the
// backup must follow NextToken to get them all
func testUserProficiencyPages() [][]types.UserProficiency {
	return [][]types.UserProficiency{
		{{AttributeName: aws.String("example-language"), AttributeValue: aws.String("English"), Level: aws.Float32(4)}},
		{{AttributeName: aws.String("example-skill"), AttributeValue: aws.String("billing"), Level: aws.Float32(3.3)}},
	}
}

func (f *fakeConnect) ListUserProficiencies(_ context.Context, in *connect.ListUserProficienciesInput, _ ...func(*connect.Options)) (*connect.ListUserProficienciesOutput, error) {
	if err := f.errs["ListUserProficiencies"]; err != nil {
		return nil, err
	}
	pages := f.userProficiencyPages
	if pages == nil {
		pages = testUserProficiencyPages()
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListUserProficienciesOutput{UserProficiencyList: page, NextToken: next}, nil
}

func (f *fakeConnect) AssociateUserProficiencies(_ context.Context, in *connect.AssociateUserProficienciesInput, _ ...func(*connect.Options)) (*connect.AssociateUserProficienciesOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateUserProficienciesOutput{}, f.errs["AssociateUserProficiencies"]
}

func (f *fakeConnect) UpdateUserProficiencies(_ context.Context, in *connect.UpdateUserProficienciesInput, _ ...func(*connect.Options)) (*connect.UpdateUserProficienciesOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateUserProficienciesOutput{}, f.errs["UpdateUserProficiencies"]
}
