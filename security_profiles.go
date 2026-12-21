package connect_backup

import (
	"context"
	"errors"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// securityProfileBackup is one security profile's backup file: the profile as DescribeSecurityProfile returns it,
// and what it allows, every page of each list. Each list is always written, "[]" when it's empty, so a restore can
// tell a profile that allows nothing from a file that left the list out.
type securityProfileBackup struct {
	SecurityProfile    *types.SecurityProfile
	Permissions        []string
	Applications       []types.Application
	AllowedFlowModules []types.FlowModule
	AllowedAIAgents    []types.AIAgent
}

// backupSecurityProfiles writes each security profile, with its permissions, applications, flow modules and AI
// agents, to one file named for the profile. A profile whose describe or any list fails isn't written: half a
// profile would restore as one that allows less.
func (cb ConnectBackup) backupSecurityProfiles(ctx context.Context) error {
	log.Println("Backing up Security Profiles")
	var errs []error
	err := eachPage(ctx, connect.NewListSecurityProfilesPaginator(cb.Svc, &connect.ListSecurityProfilesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListSecurityProfilesOutput) {
		for _, v := range output.SecurityProfileSummaryList {
			name := aws.ToString(v.Name)
			profile, err := cb.securityProfile(ctx, v.Id)
			if err != nil {
				errs = append(errs, cb.describeFailed(SecurityProfiles, err, "security profile %q", name))
				continue
			}
			errs = append(errs, cb.done(SecurityProfiles,
				wrapf(cb.TheWriter.write(*profile), "write security profile %q", name)))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(SecurityProfiles, wrapf(err, "list security profiles")))
	}
	return errors.Join(errs...)
}

// securityProfile describes the profile id and lists what it allows
func (cb ConnectBackup) securityProfile(ctx context.Context, id *string) (*securityProfileBackup, error) {
	in := cb.ConnectInstance.Id
	described, err := cb.Svc.DescribeSecurityProfile(ctx, &connect.DescribeSecurityProfileInput{
		InstanceId: in, SecurityProfileId: id,
	})
	if err != nil {
		return nil, wrapf(err, "describe")
	}
	b := &securityProfileBackup{
		SecurityProfile:    described.SecurityProfile,
		Permissions:        []string{},
		Applications:       []types.Application{},
		AllowedFlowModules: []types.FlowModule{},
		AllowedAIAgents:    []types.AIAgent{},
	}
	if b.SecurityProfile == nil || b.SecurityProfile.SecurityProfileName == nil {
		return nil, errors.New("describe: no security profile name in the answer")
	}

	err = eachPage(ctx, connect.NewListSecurityProfilePermissionsPaginator(cb.Svc,
		&connect.ListSecurityProfilePermissionsInput{InstanceId: in, SecurityProfileId: id},
	), func(o *connect.ListSecurityProfilePermissionsOutput) {
		b.Permissions = append(b.Permissions, o.Permissions...)
	})
	if err != nil {
		return nil, wrapf(err, "list permissions")
	}
	err = eachPage(ctx, connect.NewListSecurityProfileApplicationsPaginator(cb.Svc,
		&connect.ListSecurityProfileApplicationsInput{InstanceId: in, SecurityProfileId: id},
	), func(o *connect.ListSecurityProfileApplicationsOutput) {
		b.Applications = append(b.Applications, o.Applications...)
	})
	if err != nil {
		return nil, wrapf(err, "list applications")
	}
	err = eachPage(ctx, connect.NewListSecurityProfileFlowModulesPaginator(cb.Svc,
		&connect.ListSecurityProfileFlowModulesInput{InstanceId: in, SecurityProfileId: id},
	), func(o *connect.ListSecurityProfileFlowModulesOutput) {
		b.AllowedFlowModules = append(b.AllowedFlowModules, o.AllowedFlowModules...)
	})
	if err != nil {
		return nil, wrapf(err, "list flow modules")
	}
	err = eachPage(ctx, connect.NewListSecurityProfileAIAgentsPaginator(cb.Svc,
		&connect.ListSecurityProfileAIAgentsInput{InstanceId: in, SecurityProfileId: id},
	), func(o *connect.ListSecurityProfileAIAgentsOutput) {
		b.AllowedAIAgents = append(b.AllowedAIAgents, o.AllowedAIAgents...)
	})
	if err != nil {
		return nil, wrapf(err, "list AI agents")
	}
	return b, nil
}
