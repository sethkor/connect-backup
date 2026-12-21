package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (f *fakeConnect) ListUserHierarchyGroups(_ context.Context, _ *connect.ListUserHierarchyGroupsInput, _ ...func(*connect.Options)) (*connect.ListUserHierarchyGroupsOutput, error) {
	if err := f.errs["ListUserHierarchyGroups"]; err != nil {
		return nil, err
	}
	return &connect.ListUserHierarchyGroupsOutput{UserHierarchyGroupSummaryList: []types.HierarchyGroupSummary{{
		Id: aws.String(testGroupID),
	}}}, nil
}

func (f *fakeConnect) DescribeUserHierarchyGroup(_ context.Context, _ *connect.DescribeUserHierarchyGroupInput, _ ...func(*connect.Options)) (*connect.DescribeUserHierarchyGroupOutput, error) {
	if err := f.errs["DescribeUserHierarchyGroup"]; err != nil {
		return nil, err
	}
	if f.hierarchyGroup != nil {
		return &connect.DescribeUserHierarchyGroupOutput{HierarchyGroup: f.hierarchyGroup}, nil
	}
	// A top-level group: its path, as Connect gives it, holds only itself
	return &connect.DescribeUserHierarchyGroupOutput{HierarchyGroup: &types.HierarchyGroup{
		Id:      aws.String(testGroupID),
		LevelId: aws.String("1"),
		Name:    aws.String("example-group"),
		HierarchyPath: &types.HierarchyPath{LevelOne: &types.HierarchyGroupSummary{
			Id: aws.String(testGroupID), Name: aws.String("example-group"),
		}},
	}}, nil
}

func (f *fakeConnect) DescribeUserHierarchyStructure(_ context.Context, _ *connect.DescribeUserHierarchyStructureInput, _ ...func(*connect.Options)) (*connect.DescribeUserHierarchyStructureOutput, error) {
	if err := f.errs["DescribeUserHierarchyStructure"]; err != nil {
		return nil, err
	}
	return &connect.DescribeUserHierarchyStructureOutput{HierarchyStructure: &types.HierarchyStructure{
		LevelOne: &types.HierarchyLevel{
			Id:   aws.String(testLevelID),
			Name: aws.String("example-level"),
		},
	}}, nil
}

// testParentGroupID is the round trip's hierarchy group's parent, and testNewGroupID the group
// CreateUserHierarchyGroup makes
const (
	testParentGroupID = "00000000-0000-0000-0000-000000000040"
	testNewGroupID    = "00000000-0000-0000-0000-000000000041"
)

// The user hierarchy restore calls record their inputs in calls and fail with errs's error for their name

func (f *fakeConnect) UpdateUserHierarchyStructure(_ context.Context, in *connect.UpdateUserHierarchyStructureInput, _ ...func(*connect.Options)) (*connect.UpdateUserHierarchyStructureOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateUserHierarchyStructureOutput{}, f.errs["UpdateUserHierarchyStructure"]
}

func (f *fakeConnect) UpdateUserHierarchyGroupName(_ context.Context, in *connect.UpdateUserHierarchyGroupNameInput, _ ...func(*connect.Options)) (*connect.UpdateUserHierarchyGroupNameOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.UpdateUserHierarchyGroupNameOutput{}, f.errs["UpdateUserHierarchyGroupName"]
}

func (f *fakeConnect) CreateUserHierarchyGroup(_ context.Context, in *connect.CreateUserHierarchyGroupInput, _ ...func(*connect.Options)) (*connect.CreateUserHierarchyGroupOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateUserHierarchyGroup"]; err != nil {
		return nil, err
	}
	return &connect.CreateUserHierarchyGroupOutput{HierarchyGroupId: aws.String(testNewGroupID)}, nil
}
