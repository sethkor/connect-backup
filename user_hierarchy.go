package connect_backup

import (
	"context"
	"errors"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
)

func (cb ConnectBackup) backupUserHierarchyGroups(ctx context.Context) error {
	log.Println("Backing up user Hierarchy Groups")
	var errs []error
	err := eachPage(ctx, connect.NewListUserHierarchyGroupsPaginator(cb.Svc, &connect.ListUserHierarchyGroupsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListUserHierarchyGroupsOutput) {

		for _, v := range output.UserHierarchyGroupSummaryList {
			name := aws.ToString(v.Name)

			result, err := cb.Svc.DescribeUserHierarchyGroup(ctx, &connect.DescribeUserHierarchyGroupInput{
				InstanceId:       cb.ConnectInstance.Id,
				HierarchyGroupId: v.Id,
			})

			if err != nil {
				errs = append(errs, cb.describeFailed(UserHierarchyGroups, err, "describe user hierarchy group %q", name))
				continue
			}
			errs = append(errs, cb.done(UserHierarchyGroups,
				wrapf(cb.TheWriter.write(*result.HierarchyGroup), "write user hierarchy group %q", name)))

		}
	})
	if err != nil {
		errs = append(errs, cb.done(UserHierarchyGroups, wrapf(err, "list user hierarchy groups")))
	}
	return errors.Join(errs...)
}

func (cb ConnectBackup) backupUserHierarchyStructure(ctx context.Context) error {
	log.Println("Backing up Hierarchy Structures")

	result, err := cb.Svc.DescribeUserHierarchyStructure(ctx, &connect.DescribeUserHierarchyStructureInput{
		InstanceId: cb.ConnectInstance.Id,
	})

	if err != nil {
		return cb.done(UserHierarchyStructure, wrapf(err, "describe user hierarchy structure"))
	}
	return cb.done(UserHierarchyStructure,
		wrapf(cb.TheWriter.write(*result.HierarchyStructure), "write user hierarchy structure"))

}
