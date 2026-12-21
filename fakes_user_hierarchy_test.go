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
	return &connect.DescribeUserHierarchyGroupOutput{HierarchyGroup: &types.HierarchyGroup{
		Id:      aws.String(testGroupID),
		LevelId: aws.String("1"),
		Name:    aws.String("example-group"),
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
