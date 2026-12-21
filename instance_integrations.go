package connect_backup

// The instance's integration config (https://github.com/sethkor/connect-backup/issues/125): where its recordings,
// transcripts and reports are stored, the origins approved to embed the CCP, its security keys, its integration
// associations with their use cases, its authentication profiles and its attached files configurations. Each is one
// file in common/.

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/smithy-go"
)

// storageConfigsBackup is the storage configs of one resource type (call recordings, chat transcripts and the rest):
// ListInstanceStorageConfigs answers per type, and its configs don't name it
type storageConfigsBackup struct {
	ResourceType   types.InstanceStorageResourceType
	StorageConfigs []types.InstanceStorageConfig
}

// approvedOrigins is the instance's approved origins, a type of its own so the writer can tell its file from
// lambdas.json's
type approvedOrigins []string

// integrationAssociationBackup is one integration association with its use cases
type integrationAssociationBackup struct {
	IntegrationAssociation *types.IntegrationAssociationSummary
	UseCases               []types.UseCase
}

// backupInstanceIntegrations backs up each of the instance's integration config files, whatever fails, and returns
// every failure
func (cb ConnectBackup) backupInstanceIntegrations(ctx context.Context) error {
	return errors.Join(
		cb.backupStorageConfigs(ctx),
		cb.backupApprovedOrigins(ctx),
		cb.backupSecurityKeys(ctx),
		cb.backupIntegrationAssociations(ctx),
		cb.backupAuthenticationProfiles(ctx),
		cb.backupAttachedFilesConfigurations(ctx),
	)
}

// notAvailable reports whether err is Connect refusing the request itself (InvalidRequest or InvalidParameter), as it
// may for a storage resource type the instance or Region doesn't offer, rather than failing it
func notAvailable(err error) bool {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.ErrorCode() {
	case (&types.InvalidRequestException{}).ErrorCode(), (&types.InvalidParameterException{}).ErrorCode():
		return true
	}
	return false
}

// backupStorageConfigs writes common/instance-storage-configs.json: the storage configs of each resource type that
// has any. A resource type Connect refuses to list (one the instance or Region doesn't offer) is logged and left out.
// When a list fails otherwise, nothing is written, so the last backup's file isn't replaced by one missing that
// resource type's configs, and the file is counted as failed.
func (cb ConnectBackup) backupStorageConfigs(ctx context.Context) error {
	log.Println("Backing up Instance Storage Configs")

	var all []storageConfigsBackup
	var errs []error
	for _, rt := range types.InstanceStorageResourceType("").Values() {
		var configs []types.InstanceStorageConfig
		err := eachPage(ctx, connect.NewListInstanceStorageConfigsPaginator(cb.Svc, &connect.ListInstanceStorageConfigsInput{
			InstanceId:   cb.ConnectInstance.Id,
			ResourceType: rt,
		}), func(o *connect.ListInstanceStorageConfigsOutput) {
			configs = append(configs, o.StorageConfigs...)
		})
		switch {
		case err != nil && notAvailable(err):
			log.Printf("Skipped storage configs for %s: %v", rt, err)
		case err != nil:
			errs = append(errs, fmt.Errorf("list storage configs for %s: %w", rt, err))
		case len(configs) > 0:
			all = append(all, storageConfigsBackup{ResourceType: rt, StorageConfigs: configs})
		}
	}
	if len(errs) > 0 {
		return cb.done(StorageConfigs, errors.Join(errs...))
	}
	if all == nil {
		all = []storageConfigsBackup{}
	}
	return cb.done(StorageConfigs, wrapf(cb.TheWriter.write(all), "write instance storage configs"))
}

// backupApprovedOrigins writes common/approved-origins.json
func (cb ConnectBackup) backupApprovedOrigins(ctx context.Context) error {
	log.Println("Backing up Approved Origins")

	all := approvedOrigins{}
	err := eachPage(ctx, connect.NewListApprovedOriginsPaginator(cb.Svc, &connect.ListApprovedOriginsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(o *connect.ListApprovedOriginsOutput) {
		all = append(all, o.Origins...)
	})
	if err != nil {
		return cb.done(ApprovedOrigins, wrapf(err, "list approved origins"))
	}
	return cb.done(ApprovedOrigins, wrapf(cb.TheWriter.write(all), "write approved origins"))
}

// backupSecurityKeys writes common/security-keys.json: each key's PEM, association ID and creation time
func (cb ConnectBackup) backupSecurityKeys(ctx context.Context) error {
	log.Println("Backing up Security Keys")

	all := []types.SecurityKey{}
	err := eachPage(ctx, connect.NewListSecurityKeysPaginator(cb.Svc, &connect.ListSecurityKeysInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(o *connect.ListSecurityKeysOutput) {
		all = append(all, o.SecurityKeys...)
	})
	if err != nil {
		return cb.done(SecurityKeys, wrapf(err, "list security keys"))
	}
	return cb.done(SecurityKeys, wrapf(cb.TheWriter.write(all), "write security keys"))
}

// backupIntegrationAssociations writes common/integration-associations.json: each association with its use cases.
// One whose use cases can't be listed is written without them (UseCases left out, so a restore leaves its use cases
// as they are), and the file counted as failed; when Connect refuses the request itself (notAvailable), as it may for
// an integration type without use cases, that's logged and not a failure.
func (cb ConnectBackup) backupIntegrationAssociations(ctx context.Context) error {
	log.Println("Backing up Integration Associations")

	var summaries []types.IntegrationAssociationSummary
	err := eachPage(ctx, connect.NewListIntegrationAssociationsPaginator(cb.Svc, &connect.ListIntegrationAssociationsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(o *connect.ListIntegrationAssociationsOutput) {
		summaries = append(summaries, o.IntegrationAssociationSummaryList...)
	})
	if err != nil {
		return cb.done(IntegrationAssociations, wrapf(err, "list integration associations"))
	}
	all := []integrationAssociationBackup{}
	var errs []error
	for i := range summaries {
		a := integrationAssociationBackup{IntegrationAssociation: &summaries[i]}
		useCases := []types.UseCase{}
		err := eachPage(ctx, connect.NewListUseCasesPaginator(cb.Svc, &connect.ListUseCasesInput{
			InstanceId:               cb.ConnectInstance.Id,
			IntegrationAssociationId: summaries[i].IntegrationAssociationId,
		}), func(o *connect.ListUseCasesOutput) {
			useCases = append(useCases, o.UseCaseSummaryList...)
		})
		switch {
		case err != nil && notAvailable(err):
			// Connect refusing the request (use cases apply to some integration types only): written without
			// them, which a restore reads as "leave its use cases alone"
			log.Printf("Skipped the use cases of integration association %s: %v",
				aws.ToString(summaries[i].IntegrationAssociationId), err)
		case err != nil:
			errs = append(errs, fmt.Errorf("list use cases of integration association %s: %w",
				aws.ToString(summaries[i].IntegrationAssociationId), err))
		default:
			a.UseCases = useCases
		}
		all = append(all, a)
	}
	errs = append(errs, wrapf(cb.TheWriter.write(all), "write integration associations"))
	return cb.done(IntegrationAssociations, errors.Join(errs...))
}

// backupAuthenticationProfiles writes common/authentication-profiles.json: each profile as
// DescribeAuthenticationProfile gives it. When a describe fails, nothing is written (the last backup's file isn't
// replaced by one missing that profile), and the file is counted as failed; a profile deleted since it was listed is
// left out and logged. An account Connect refuses the list to (authentication profiles are a feature Connect turns on
// per account) writes nothing and is counted as skipped.
func (cb ConnectBackup) backupAuthenticationProfiles(ctx context.Context) error {
	log.Println("Backing up Authentication Profiles")

	var summaries []types.AuthenticationProfileSummary
	err := eachPage(ctx, connect.NewListAuthenticationProfilesPaginator(cb.Svc, &connect.ListAuthenticationProfilesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(o *connect.ListAuthenticationProfilesOutput) {
		summaries = append(summaries, o.AuthenticationProfileSummaryList...)
	})
	if err != nil && notAvailable(err) {
		cb.tally.skip(AuthenticationProfiles)
		log.Printf("Skipped authentication profiles: %v", err)
		return nil
	}
	if err != nil {
		return cb.done(AuthenticationProfiles, wrapf(err, "list authentication profiles"))
	}
	all := []types.AuthenticationProfile{}
	var errs []error
	for _, s := range summaries {
		out, err := cb.Svc.DescribeAuthenticationProfile(ctx, &connect.DescribeAuthenticationProfileInput{
			InstanceId:              cb.ConnectInstance.Id,
			AuthenticationProfileId: s.Id,
		})
		if err == nil && out.AuthenticationProfile == nil {
			err = errors.New("the describe gave no profile")
		}
		if err != nil {
			if expected(err) {
				cb.tally.skip(AuthenticationProfiles)
				log.Printf("Skipped authentication profile %s: %v", aws.ToString(s.Name), err)
				continue
			}
			errs = append(errs, fmt.Errorf("describe authentication profile %s: %w", aws.ToString(s.Name), err))
			continue
		}
		all = append(all, *out.AuthenticationProfile)
	}
	if len(errs) > 0 {
		return cb.done(AuthenticationProfiles, errors.Join(errs...))
	}
	return cb.done(AuthenticationProfiles, wrapf(cb.TheWriter.write(all), "write authentication profiles"))
}

// backupAttachedFilesConfigurations writes common/attached-files-configurations.json: each attachment scope's
// allowed extensions and size limit (Connect lists the defaults for a scope with no configuration of its own)
func (cb ConnectBackup) backupAttachedFilesConfigurations(ctx context.Context) error {
	log.Println("Backing up Attached Files Configurations")

	all := []types.AttachedFilesConfigurationSummary{}
	err := eachPage(ctx, connect.NewListAttachedFilesConfigurationsPaginator(cb.Svc,
		&connect.ListAttachedFilesConfigurationsInput{InstanceId: cb.ConnectInstance.Id},
	), func(o *connect.ListAttachedFilesConfigurationsOutput) {
		all = append(all, o.AttachedFilesConfigurations...)
	})
	if err != nil {
		return cb.done(AttachedFilesConfigurations, wrapf(err, "list attached files configurations"))
	}
	return cb.done(AttachedFilesConfigurations, wrapf(cb.TheWriter.write(all), "write attached files configurations"))
}
