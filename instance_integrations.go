package connect_backup

// The instance's integration config (https://github.com/sethkor/connect-backup/issues/125): where its recordings,
// transcripts and reports are stored, the origins approved to embed the CCP, its security keys, its integration
// associations with their use cases, its authentication profiles and its attached files configurations. Each is one
// file in common/.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/firehose"
	"github.com/aws/aws-sdk-go-v2/service/kinesis"
	"github.com/aws/aws-sdk-go-v2/service/s3"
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
	cb.start(StorageConfigs, "Instance Storage Configs")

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
			cb.skipf(StorageConfigs, "storage configs for %s: %v", rt, err)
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
	cb.start(ApprovedOrigins, "Approved Origins")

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
	cb.start(SecurityKeys, "Security Keys")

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
// When one's use cases can't be listed, the file is counted as failed, and written without them (UseCases left out, so a
// restore leaves its use cases as they are) only where there's no file yet (writeItem). When Connect refuses the request
// itself (notAvailable), as it may for an integration type without use cases, that's logged and not a failure.
func (cb ConnectBackup) backupIntegrationAssociations(ctx context.Context) error {
	cb.start(IntegrationAssociations, "Integration Associations")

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
			cb.warnf("Skipped the use cases of integration association %s: %v",
				aws.ToString(summaries[i].IntegrationAssociationId), err)
		case err != nil:
			errs = append(errs, fmt.Errorf("list use cases of integration association %s: %w",
				aws.ToString(summaries[i].IntegrationAssociationId), err))
		default:
			a.UseCases = useCases
		}
		all = append(all, a)
	}
	errs = append(errs, wrapf(cb.writeItem(all, len(errs) == 0), "write integration associations"))
	return cb.done(IntegrationAssociations, errors.Join(errs...))
}

// backupAuthenticationProfiles writes common/authentication-profiles.json: each profile as
// DescribeAuthenticationProfile gives it. When a describe fails, nothing is written (the last backup's file isn't
// replaced by one missing that profile), and the file is counted as failed; a profile deleted since it was listed is
// left out and logged. An account Connect refuses the list to (authentication profiles are a feature Connect turns on
// per account) writes nothing and is counted as skipped.
func (cb ConnectBackup) backupAuthenticationProfiles(ctx context.Context) error {
	cb.start(AuthenticationProfiles, "Authentication Profiles")

	var summaries []types.AuthenticationProfileSummary
	err := eachPage(ctx, connect.NewListAuthenticationProfilesPaginator(cb.Svc, &connect.ListAuthenticationProfilesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(o *connect.ListAuthenticationProfilesOutput) {
		summaries = append(summaries, o.AuthenticationProfileSummaryList...)
	})
	if err != nil && notAvailable(err) {
		cb.skipf(AuthenticationProfiles, "authentication profiles: %v", err)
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
				cb.skipf(AuthenticationProfiles, "authentication profile %s: %v", aws.ToString(s.Name), err)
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
	cb.start(AttachedFilesConfigurations, "Attached Files Configurations")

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

// Restore. The integration config isn't matched by ID (but for authentication profiles, matched by name in another
// instance), so unlike the Lambda functions, Lex bots and attributes it restores into any instance: another
// instance's file names the same origins, keys, integrations, storage and attachment settings. readCommonFile refuses
// --create, a file not named as the backup names it, and one that isn't a list, before any call.

// restoreApprovedOrigins gives the instance common/approved-origins.json's origins
func (cr *ConnectRestore) restoreApprovedOrigins(ctx context.Context) error {
	var backedUp []string
	if err := readCommonFile(ctx, cr, &backedUp, false); err != nil {
		return err
	}
	for i, o := range backedUp {
		if o == "" {
			return fmt.Errorf("approved-origins source %s: origin %d is empty", cr.Source, i)
		}
	}
	svc := cr.connectAPI()
	list := func() ([]string, error) {
		var all []string
		err := eachPage(ctx, connect.NewListApprovedOriginsPaginator(svc, &connect.ListApprovedOriginsInput{
			InstanceId: cr.ConnectInstanceId,
		}), func(o *connect.ListApprovedOriginsOutput) {
			all = append(all, o.Origins...)
		})
		return all, err
	}
	current, err := list()
	if err != nil {
		return fmt.Errorf("could not list approved origins: %w", err)
	}
	return restoreAssociations(cr, "approved origin", backedUp, current, list, func(o string) string { return o },
		func(o string) error {
			_, err := svc.AssociateApprovedOrigin(ctx, &connect.AssociateApprovedOriginInput{
				InstanceId: cr.ConnectInstanceId, Origin: aws.String(o),
			})
			return err
		},
		func(o string) error {
			_, err := svc.DisassociateApprovedOrigin(ctx, &connect.DisassociateApprovedOriginInput{
				InstanceId: cr.ConnectInstanceId, Origin: aws.String(o),
			})
			return err
		})
}

// restoreSecurityKeys gives the instance common/security-keys.json's keys, matched by their PEM (an association ID
// is the instance's own). Connect holds at most two keys: the backed-up ones are associated before any extra is
// disassociated, so an instance at the limit refuses them, and a second run with --remove-extras associates them.
func (cr *ConnectRestore) restoreSecurityKeys(ctx context.Context) error {
	var backedUp []types.SecurityKey
	if err := readCommonFile(ctx, cr, &backedUp, false); err != nil {
		return err
	}
	for i, k := range backedUp {
		if strings.TrimSpace(aws.ToString(k.Key)) == "" {
			return fmt.Errorf("security-keys source %s: key %d has no Key", cr.Source, i)
		}
	}
	svc := cr.connectAPI()
	list := func() ([]types.SecurityKey, error) {
		var all []types.SecurityKey
		err := eachPage(ctx, connect.NewListSecurityKeysPaginator(svc, &connect.ListSecurityKeysInput{
			InstanceId: cr.ConnectInstanceId,
		}), func(o *connect.ListSecurityKeysOutput) {
			all = append(all, o.SecurityKeys...)
		})
		return all, err
	}
	current, err := list()
	if err != nil {
		return fmt.Errorf("could not list security keys: %w", err)
	}
	// Matched by the PEM, named in the log by a short SHA-256 of it
	return restoreAssociations(cr, "security key", backedUp, current, list, securityKeyName,
		func(k types.SecurityKey) error {
			_, err := svc.AssociateSecurityKey(ctx, &connect.AssociateSecurityKeyInput{
				InstanceId: cr.ConnectInstanceId, Key: k.Key,
			})
			return err
		},
		func(k types.SecurityKey) error {
			_, err := svc.DisassociateSecurityKey(ctx, &connect.DisassociateSecurityKeyInput{
				InstanceId: cr.ConnectInstanceId, AssociationId: k.AssociationId,
			})
			return err
		})
}

// securityKeyName matches a security key by its PEM, and names it by the first 16 hex digits of the PEM's SHA-256
func securityKeyName(k types.SecurityKey) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(aws.ToString(k.Key))))
	return "sha256:" + hex.EncodeToString(sum[:])[:16]
}

// integrationKey matches an integration association: its type and the resource it integrates
func integrationKey(a *types.IntegrationAssociationSummary) string {
	return string(a.IntegrationType) + " " + aws.ToString(a.IntegrationArn)
}

// restoreIntegrationAssociations gives the instance common/integration-associations.json's associations, matched by
// type and integration ARN, and each its backed-up use cases, matched by type. A missing association is created, a
// missing use case too. Extras (an association or use case the backup doesn't hold) are kept, unless RemoveExtras:
// then an extra association's use cases are deleted, then the association. An association whose UseCases the backup
// left out (they couldn't be listed) keeps its use cases as they are. One that fails is logged and the rest still go
// ahead; every failure is returned.
func (cr *ConnectRestore) restoreIntegrationAssociations(ctx context.Context) error {
	var backedUp []integrationAssociationBackup
	if err := readCommonFile(ctx, cr, &backedUp, false); err != nil {
		return err
	}
	for i, b := range backedUp {
		if b.IntegrationAssociation == nil || b.IntegrationAssociation.IntegrationType == "" ||
			aws.ToString(b.IntegrationAssociation.IntegrationArn) == "" {
			return fmt.Errorf("integration-associations source %s: association %d has no IntegrationType or "+
				"IntegrationArn", cr.Source, i)
		}
	}
	svc := cr.connectAPI()
	var current []types.IntegrationAssociationSummary
	err := eachPage(ctx, connect.NewListIntegrationAssociationsPaginator(svc, &connect.ListIntegrationAssociationsInput{
		InstanceId: cr.ConnectInstanceId,
	}), func(o *connect.ListIntegrationAssociationsOutput) {
		current = append(current, o.IntegrationAssociationSummaryList...)
	})
	if err != nil {
		return fmt.Errorf("could not list integration associations: %w", err)
	}
	have := map[string]*types.IntegrationAssociationSummary{}
	for i := range current {
		have[integrationKey(&current[i])] = &current[i]
	}
	want := map[string]bool{}
	var errs []error
	for _, b := range backedUp {
		k := integrationKey(b.IntegrationAssociation)
		want[k] = true
		id, made := (*string)(nil), false
		if c := have[k]; c != nil {
			id = c.IntegrationAssociationId
		} else {
			cr.progressf("Creating integration association %s", k)
			out, err := svc.CreateIntegrationAssociation(ctx, &connect.CreateIntegrationAssociationInput{
				InstanceId:            cr.ConnectInstanceId,
				IntegrationArn:        b.IntegrationAssociation.IntegrationArn,
				IntegrationType:       b.IntegrationAssociation.IntegrationType,
				SourceApplicationName: b.IntegrationAssociation.SourceApplicationName,
				SourceApplicationUrl:  b.IntegrationAssociation.SourceApplicationUrl,
				SourceType:            b.IntegrationAssociation.SourceType,
			})
			if err != nil {
				log.Printf("Warning: could not create integration association %s: %v", k, err)
				errs = append(errs, fmt.Errorf("could not create integration association %s: %w", k, err))
				continue
			}
			id, made = out.IntegrationAssociationId, true
		}
		if b.UseCases != nil {
			errs = append(errs, cr.restoreUseCases(ctx, svc, k, id, made, b.UseCases))
		}
	}
	for _, c := range current {
		k := integrationKey(&c)
		if want[k] {
			continue
		}
		if !cr.RemoveExtras {
			log.Printf("Kept integration association %s: the backup doesn't hold it (--remove-extras would delete it)", k)
			continue
		}
		errs = append(errs, cr.deleteIntegrationAssociation(ctx, svc, k, c.IntegrationAssociationId))
	}
	return errors.Join(errs...)
}

// listUseCases lists an integration association's use cases
func (cr *ConnectRestore) listUseCases(ctx context.Context, svc ConnectAPI, id *string) ([]types.UseCase, error) {
	var list []types.UseCase
	err := eachPage(ctx, connect.NewListUseCasesPaginator(svc, &connect.ListUseCasesInput{
		InstanceId: cr.ConnectInstanceId, IntegrationAssociationId: id,
	}), func(o *connect.ListUseCasesOutput) {
		list = append(list, o.UseCaseSummaryList...)
	})
	return list, err
}

// restoreUseCases gives integration association id (what, by integrationKey) the backed-up use cases, matched by
// type; made says this restore just created it, so it has none to list
func (cr *ConnectRestore) restoreUseCases(ctx context.Context, svc ConnectAPI, what string, id *string, made bool,
	backedUp []types.UseCase) error {
	var current []types.UseCase
	if !made {
		var err error
		if current, err = cr.listUseCases(ctx, svc, id); err != nil {
			return fmt.Errorf("could not list the use cases of integration association %s: %w", what, err)
		}
	}
	return restoreAssociations(cr, "use case of integration association "+what, backedUp, current,
		func() ([]types.UseCase, error) { return cr.listUseCases(ctx, svc, id) },
		func(u types.UseCase) string { return string(u.UseCaseType) },
		func(u types.UseCase) error {
			_, err := svc.CreateUseCase(ctx, &connect.CreateUseCaseInput{
				InstanceId: cr.ConnectInstanceId, IntegrationAssociationId: id, UseCaseType: u.UseCaseType,
			})
			return err
		},
		func(u types.UseCase) error {
			_, err := svc.DeleteUseCase(ctx, &connect.DeleteUseCaseInput{
				InstanceId: cr.ConnectInstanceId, IntegrationAssociationId: id, UseCaseId: u.UseCaseId,
			})
			return err
		})
}

// deleteIntegrationAssociation deletes an extra integration association, its use cases first (Connect refuses to
// delete one that has any)
func (cr *ConnectRestore) deleteIntegrationAssociation(ctx context.Context, svc ConnectAPI, what string, id *string) error {
	useCases, err := cr.listUseCases(ctx, svc, id)
	if err != nil {
		return fmt.Errorf("could not list the use cases of integration association %s: %w", what, err)
	}
	for _, u := range useCases {
		if _, err := svc.DeleteUseCase(ctx, &connect.DeleteUseCaseInput{
			InstanceId: cr.ConnectInstanceId, IntegrationAssociationId: id, UseCaseId: u.UseCaseId,
		}); err != nil && !errAlreadyDone(err, true) {
			log.Printf("Warning: could not delete a use case of integration association %s: %v", what, err)
			return fmt.Errorf("could not delete use case %s of integration association %s: %w", u.UseCaseType, what, err)
		}
	}
	cr.progressf("Deleting integration association %s: the backup doesn't hold it", what)
	if _, err := svc.DeleteIntegrationAssociation(ctx, &connect.DeleteIntegrationAssociationInput{
		InstanceId: cr.ConnectInstanceId, IntegrationAssociationId: id,
	}); err != nil && !errAlreadyDone(err, true) {
		log.Printf("Warning: could not delete integration association %s: %v", what, err)
		return fmt.Errorf("could not delete integration association %s: %w", what, err)
	}
	return nil
}

// restoreAuthenticationProfiles gives each of the instance's authentication profiles common/
// authentication-profiles.json's settings. Connect has no call to make or delete one, so each backed-up profile must
// already be there: the one with its ID, or (in another instance) the one of its name. One with neither refuses the
// restore before any change, naming every one. Only a profile whose settings differ is updated.
func (cr *ConnectRestore) restoreAuthenticationProfiles(ctx context.Context) error {
	var backedUp []types.AuthenticationProfile
	if err := readCommonFile(ctx, cr, &backedUp, false); err != nil {
		return err
	}
	for i, p := range backedUp {
		if aws.ToString(p.Id) == "" || aws.ToString(p.Name) == "" {
			return fmt.Errorf("authentication-profiles source %s: profile %d has no Id or Name", cr.Source, i)
		}
	}
	svc := cr.connectAPI()
	var current []types.AuthenticationProfileSummary
	err := eachPage(ctx, connect.NewListAuthenticationProfilesPaginator(svc, &connect.ListAuthenticationProfilesInput{
		InstanceId: cr.ConnectInstanceId,
	}), func(o *connect.ListAuthenticationProfilesOutput) {
		current = append(current, o.AuthenticationProfileSummaryList...)
	})
	if err != nil {
		return fmt.Errorf("could not list authentication profiles: %w", err)
	}
	targets := make([]*string, len(backedUp))
	var missing []string
	for i, p := range backedUp {
		var byName []*string
		for _, c := range current {
			if aws.ToString(c.Id) == aws.ToString(p.Id) {
				targets[i] = c.Id
				break
			}
			if aws.ToString(c.Name) == aws.ToString(p.Name) {
				byName = append(byName, c.Id)
			}
		}
		if targets[i] == nil && len(byName) == 1 {
			targets[i] = byName[0]
		}
		if targets[i] == nil {
			missing = append(missing, fmt.Sprintf("%q", aws.ToString(p.Name)))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: instance %s has no single authentication profile with the ID or name of %s (Connect "+
			"can't make one)", ErrUnmapped, aws.ToString(cr.ConnectInstanceId), strings.Join(missing, ", "))
	}
	var errs []error
	for i, p := range backedUp {
		out, err := svc.DescribeAuthenticationProfile(ctx, &connect.DescribeAuthenticationProfileInput{
			InstanceId: cr.ConnectInstanceId, AuthenticationProfileId: targets[i],
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("could not describe authentication profile %s: %w", aws.ToString(p.Name), err))
			continue
		}
		// Only what the backup holds is compared, and not the deprecated PeriodicSessionDuration, which
		// SessionInactivityDuration replaces. IP ranges are merged with the instance's, as associations are, unless
		// --remove-extras (ipRanges, allowedRanges)
		want := p
		now := out.AuthenticationProfile
		if now == nil {
			errs = append(errs, fmt.Errorf("could not describe authentication profile %s: Connect returned none",
				aws.ToString(p.Name)))
			continue
		}
		want.AllowedIps = allowedRanges(now.AllowedIps, now.BlockedIps, p.AllowedIps, cr.RemoveExtras)
		want.BlockedIps = ipRanges(now.BlockedIps, p.BlockedIps, cr.RemoveExtras)
		if sameAuthenticationProfile(*now, want) {
			continue
		}
		want = withUnset(want, *now)
		update := &connect.UpdateAuthenticationProfileInput{
			InstanceId:                       cr.ConnectInstanceId,
			AuthenticationProfileId:          targets[i],
			AllowedIps:                       want.AllowedIps,
			BlockedIps:                       want.BlockedIps,
			Description:                      want.Description,
			Name:                             want.Name,
			SessionInactivityDuration:        want.SessionInactivityDuration,
			SessionInactivityHandlingEnabled: want.SessionInactivityHandlingEnabled,
		}
		cr.progressf("Updating authentication profile %s", aws.ToString(p.Name))
		if _, err := svc.UpdateAuthenticationProfile(ctx, update); err != nil {
			log.Printf("Warning: could not update authentication profile %s: %v", aws.ToString(p.Name), err)
			errs = append(errs, fmt.Errorf("could not update authentication profile %s: %w", aws.ToString(p.Name), err))
		}
	}
	return errors.Join(errs...)
}

// withUnset is want with each setting it leaves unset as now has it. The admin guide says UpdateAuthenticationProfile
// changes only the settings it's given, but no account at hand has the feature to check that on, and a list of blocked
// ranges cleared by leaving it out would open the instance: so an update names every setting the instance has.
func withUnset(want, now types.AuthenticationProfile) types.AuthenticationProfile {
	if want.AllowedIps == nil && len(now.AllowedIps) > 0 {
		want.AllowedIps = now.AllowedIps
	}
	if want.BlockedIps == nil && len(now.BlockedIps) > 0 {
		want.BlockedIps = now.BlockedIps
	}
	// Connect's API reference allows no empty description, and no duration under 15 minutes
	if want.Description == nil && aws.ToString(now.Description) != "" {
		want.Description = now.Description
	}
	if want.SessionInactivityDuration == nil && aws.ToInt32(now.SessionInactivityDuration) > 0 {
		want.SessionInactivityDuration = now.SessionInactivityDuration
	}
	if want.SessionInactivityHandlingEnabled == nil {
		want.SessionInactivityHandlingEnabled = now.SessionInactivityHandlingEnabled
	}
	return want
}

// ipRanges is the IP range list to restore for a profile: nil (the instance's stays) where the backup holds
// none, an empty list included (it can't tell an empty list from one it never had). Otherwise the instance's ranges
// with the backed-up ones it lacks added, so a range added since the backup (a block, say) isn't dropped; with
// --remove-extras, the backed-up list as it is, which UpdateAuthenticationProfile puts in place of the instance's.
func ipRanges(now, backedUp []string, removeExtras bool) []string {
	if len(backedUp) == 0 {
		return nil
	}
	if removeExtras {
		return backedUp
	}
	merged := slices.Clone(now)
	for _, r := range backedUp {
		if !slices.Contains(merged, r) {
			merged = append(merged, r)
		}
	}
	return merged
}

// allowedRanges is the allowed IP range list to restore for a profile, as ipRanges, but for two cases that would narrow
// or reopen access. An instance that allows every address (no allowed ranges) keeps doing so, unless --remove-extras:
// merging the backed-up ranges in would lock out every other address. And a backed-up range the instance now blocks,
// by itself or within a wider one, isn't added back to its allowed list. One that's only partly blocked is: blocked
// ranges take precedence, so what's blocked in it stays so.
func allowedRanges(now, blockedNow, backedUp []string, removeExtras bool) []string {
	if len(backedUp) == 0 {
		return nil
	}
	if removeExtras {
		return backedUp
	}
	if len(now) == 0 {
		return nil
	}
	return ipRanges(now, slices.DeleteFunc(slices.Clone(backedUp), func(r string) bool {
		return slices.ContainsFunc(blockedNow, func(b string) bool { return rangeWithin(r, b) })
	}), false)
}

// rangeWithin reports whether every address of the IP range r (CIDR notation, or one address) is in the range b. Two that
// can't be read as ranges are compared as text.
func rangeWithin(r, b string) bool {
	inner, ok := parseRange(r)
	outer, ok2 := parseRange(b)
	if !ok || !ok2 {
		return r == b
	}
	return outer.Bits() <= inner.Bits() && outer.Contains(inner.Addr())
}

func parseRange(s string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p, true
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(a, a.BitLen()), true
}

// sameAuthenticationProfile reports whether a profile already has the settings an update would send: each one the
// backup holds (one it leaves unset isn't sent, so it can't differ)
func sameAuthenticationProfile(now, backedUp types.AuthenticationProfile) bool {
	same := aws.ToString(now.Name) == aws.ToString(backedUp.Name)
	if backedUp.Description != nil {
		same = same && aws.ToString(now.Description) == aws.ToString(backedUp.Description)
	}
	if backedUp.AllowedIps != nil {
		same = same && sameRanges(now.AllowedIps, backedUp.AllowedIps)
	}
	if backedUp.BlockedIps != nil {
		same = same && sameRanges(now.BlockedIps, backedUp.BlockedIps)
	}
	if backedUp.SessionInactivityDuration != nil {
		same = same && aws.ToInt32(now.SessionInactivityDuration) == aws.ToInt32(backedUp.SessionInactivityDuration)
	}
	if backedUp.SessionInactivityHandlingEnabled != nil {
		same = same && aws.ToBool(now.SessionInactivityHandlingEnabled) == aws.ToBool(backedUp.SessionInactivityHandlingEnabled)
	}
	return same
}

// restoreAttachedFilesConfigurations gives each attachment scope in common/attached-files-configurations.json its
// backed-up allowed extensions and size limit, where they differ from the instance's
func (cr *ConnectRestore) restoreAttachedFilesConfigurations(ctx context.Context) error {
	var backedUp []types.AttachedFilesConfigurationSummary
	if err := readCommonFile(ctx, cr, &backedUp, false); err != nil {
		return err
	}
	for i, c := range backedUp {
		if c.AttachmentScope == "" {
			return fmt.Errorf("attached-files-configurations source %s: configuration %d has no AttachmentScope",
				cr.Source, i)
		}
	}
	svc := cr.connectAPI()
	current := map[types.AttachmentScope]types.AttachedFilesConfigurationSummary{}
	err := eachPage(ctx, connect.NewListAttachedFilesConfigurationsPaginator(svc,
		&connect.ListAttachedFilesConfigurationsInput{InstanceId: cr.ConnectInstanceId},
	), func(o *connect.ListAttachedFilesConfigurationsOutput) {
		for _, c := range o.AttachedFilesConfigurations {
			current[c.AttachmentScope] = c
		}
	})
	if err != nil {
		return fmt.Errorf("could not list attached files configurations: %w", err)
	}
	var errs []error
	for _, c := range backedUp {
		if now, ok := current[c.AttachmentScope]; ok && sameAttachedFiles(now, c) {
			continue
		}
		cr.progressf("Updating the attached files configuration of %s", c.AttachmentScope)
		if _, err := svc.UpdateAttachedFilesConfiguration(ctx, &connect.UpdateAttachedFilesConfigurationInput{
			InstanceId:              cr.ConnectInstanceId,
			AttachmentScope:         c.AttachmentScope,
			ExtensionConfiguration:  c.ExtensionConfiguration,
			MaximumSizeLimitInBytes: c.MaximumSizeLimitInBytes,
		}); err != nil {
			log.Printf("Warning: could not update the attached files configuration of %s: %v", c.AttachmentScope, err)
			errs = append(errs, fmt.Errorf("could not update the attached files configuration of %s: %w",
				c.AttachmentScope, err))
		}
	}
	return errors.Join(errs...)
}

// extensions is an attached files configuration's allowed extensions, sorted
func extensions(c types.AttachedFilesConfigurationSummary) []string {
	var list []string
	if c.ExtensionConfiguration != nil {
		for _, e := range c.ExtensionConfiguration.AllowedExtensions {
			list = append(list, aws.ToString(e.Extension))
		}
	}
	slices.Sort(list)
	return list
}

func sameAttachedFiles(now, backedUp types.AttachedFilesConfigurationSummary) bool {
	return slices.Equal(extensions(now), extensions(backedUp)) &&
		aws.ToInt64(now.MaximumSizeLimitInBytes) == aws.ToInt64(backedUp.MaximumSizeLimitInBytes)
}

// storageChange is one call a storage config restore makes: associate the config, or update association id to it
type storageChange struct {
	resourceType types.InstanceStorageResourceType
	config       types.InstanceStorageConfig
	id           *string // the association to update; nil to associate
}

// storageConfigBody is a storage config without its association ID (the instance's own), to compare by
func storageConfigBody(c types.InstanceStorageConfig) string {
	c.AssociationId = nil
	b, _ := encodeBackup(c)
	return string(b)
}

// restoreStorageConfigs gives each resource type in common/instance-storage-configs.json the backed-up storage
// configs. A backed-up config the instance has already, the same in all but its association ID, is left alone; one
// it hasn't replaces (UpdateInstanceStorageConfig) a config of the same storage type the backup doesn't hold, or is
// associated if there's none (Connect may refuse that where the instance has a config of another storage type: a
// switch of storage type is left to the console). A Kinesis video stream config that differs is left, and is an error,
// with the rest restored (planStorage). A config the backup doesn't hold is never disassociated, --remove-extras or not:
// that would stop recordings or records being kept. A resource type the file doesn't hold is left alone. Every
// bucket, Kinesis stream and Firehose stream a change names is checked first (lookUpStorageTarget): one that doesn't
// exist refuses the restore before any change, naming every one. A change that fails is logged and the rest still go
// ahead; every failure is returned.
func (cr *ConnectRestore) restoreStorageConfigs(ctx context.Context) error {
	var backedUp []storageConfigsBackup
	if err := readCommonFile(ctx, cr, &backedUp, false); err != nil {
		return err
	}
	for i, b := range backedUp {
		if b.ResourceType == "" {
			return fmt.Errorf("instance-storage-configs source %s: entry %d has no ResourceType", cr.Source, i)
		}
		for j, c := range b.StorageConfigs {
			if c.StorageType == "" {
				return fmt.Errorf("instance-storage-configs source %s: %s config %d has no StorageType", cr.Source,
					b.ResourceType, j)
			}
		}
	}
	svc := cr.connectAPI()
	var changes []storageChange
	var errs []error
	for _, b := range backedUp {
		var current []types.InstanceStorageConfig
		err := eachPage(ctx, connect.NewListInstanceStorageConfigsPaginator(svc, &connect.ListInstanceStorageConfigsInput{
			InstanceId: cr.ConnectInstanceId, ResourceType: b.ResourceType,
		}), func(o *connect.ListInstanceStorageConfigsOutput) {
			current = append(current, o.StorageConfigs...)
		})
		if err != nil {
			return fmt.Errorf("could not list the storage configs of %s: %w", b.ResourceType, err)
		}
		more, skipped := planStorage(b, current)
		changes, errs = append(changes, more...), append(errs, skipped...)
	}
	var missing []error
	for _, c := range changes {
		if err := storageTargetResult(lookUpStorageTarget(ctx, cr.Config, c.config)); err != nil {
			missing = append(missing, fmt.Errorf("%s: %w", c.resourceType, err))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("instance-storage-configs: nothing restored, the target's storage must exist first: %w",
			errors.Join(append(missing, errs...)...))
	}
	for _, c := range changes {
		config := c.config
		config.AssociationId = nil
		var err error
		if c.id == nil {
			cr.progressf("Associating a %s storage config for %s", config.StorageType, c.resourceType)
			_, err = svc.AssociateInstanceStorageConfig(ctx, &connect.AssociateInstanceStorageConfigInput{
				InstanceId: cr.ConnectInstanceId, ResourceType: c.resourceType, StorageConfig: &config,
			})
		} else {
			cr.progressf("Updating the %s storage config %s for %s", config.StorageType, aws.ToString(c.id), c.resourceType)
			_, err = svc.UpdateInstanceStorageConfig(ctx, &connect.UpdateInstanceStorageConfigInput{
				InstanceId: cr.ConnectInstanceId, ResourceType: c.resourceType, AssociationId: c.id,
				StorageConfig: &config,
			})
		}
		if err != nil {
			log.Printf("Warning: could not restore a %s storage config for %s: %v", config.StorageType, c.resourceType, err)
			errs = append(errs, fmt.Errorf("could not restore a %s storage config for %s: %w", config.StorageType,
				c.resourceType, err))
		}
	}
	return errors.Join(errs...)
}

// planStorage is the changes that give one resource type the backed-up configs, given the instance's (current), and an
// error for each config restore can't give it
func planStorage(b storageConfigsBackup, current []types.InstanceStorageConfig) ([]storageChange, []error) {
	used := make([]bool, len(current))
	var rest []types.InstanceStorageConfig
	for _, want := range b.StorageConfigs {
		found := false
		for i, c := range current {
			if !used[i] && storageConfigBody(c) == storageConfigBody(want) {
				used[i], found = true, true
				break
			}
		}
		if !found {
			rest = append(rest, want)
		}
	}
	var changes []storageChange
	var skipped []error
	for _, want := range rest {
		if want.StorageType == types.StorageTypeKinesisVideoStream {
			// Connect lists a video stream config's prefix with the instance's alias added to it, and adds it again
			// to a prefix it's given, so sending the backed-up one back would change it
			skipped = append(skipped, fmt.Errorf("the %s storage config for %s isn't restored: it differs from the instance's, "+
				"but restore can't send a video stream prefix back unchanged: set it in the Connect console", want.StorageType,
				b.ResourceType))
			continue
		}
		change := storageChange{resourceType: b.ResourceType, config: want}
		for i, c := range current {
			if !used[i] && c.StorageType == want.StorageType {
				used[i], change.id = true, c.AssociationId
				break
			}
		}
		changes = append(changes, change)
	}
	return changes, skipped
}

// errNotAnARN is a storage config's stream ARN that can't be read
var errNotAnARN = errors.New("not an ARN")

// lookUpStorageTarget looks up the bucket, Kinesis stream or Firehose stream a storage config names, returning what
// it looked up ("" for a config that names none: a Kinesis video stream config, whose streams Connect makes itself)
// and the lookup's error. Tests replace it, so they make no AWS call.
var lookUpStorageTarget = func(ctx context.Context, cfg aws.Config, c types.InstanceStorageConfig) (string, error) {
	switch {
	case c.S3Config != nil:
		what := "S3 bucket " + aws.ToString(c.S3Config.BucketName)
		_, err := s3.NewFromConfig(cfg).HeadBucket(ctx, &s3.HeadBucketInput{Bucket: c.S3Config.BucketName})
		return what, err
	case c.KinesisStreamConfig != nil:
		what := "Kinesis stream " + aws.ToString(c.KinesisStreamConfig.StreamArn)
		a, err := arn.Parse(aws.ToString(c.KinesisStreamConfig.StreamArn))
		if err != nil {
			return what, fmt.Errorf("%w: %w", errNotAnARN, err)
		}
		_, err = kinesis.NewFromConfig(cfg, func(o *kinesis.Options) { o.Region = a.Region }).DescribeStreamSummary(ctx,
			&kinesis.DescribeStreamSummaryInput{StreamARN: c.KinesisStreamConfig.StreamArn})
		return what, err
	case c.KinesisFirehoseConfig != nil:
		what := "Firehose stream " + aws.ToString(c.KinesisFirehoseConfig.FirehoseArn)
		a, err := arn.Parse(aws.ToString(c.KinesisFirehoseConfig.FirehoseArn))
		if err != nil {
			return what, fmt.Errorf("%w: %w", errNotAnARN, err)
		}
		_, err = firehose.NewFromConfig(cfg, func(o *firehose.Options) { o.Region = a.Region }).DescribeDeliveryStream(ctx,
			&firehose.DescribeDeliveryStreamInput{
				DeliveryStreamName: aws.String(strings.TrimPrefix(a.Resource, "deliverystream/")),
			})
		return what, err
	}
	return "", nil
}

// storageTargetResult reads lookUpStorageTarget's answer: nil when the target exists or it can't tell (access denied,
// the bucket in another Region: logged, and Connect then decides), an error naming it when it's known not to exist
// or its ARN can't be read
func storageTargetResult(what string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errNotAnARN) {
		return fmt.Errorf("%s: %w", what, err)
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "NotFound", "NoSuchBucket", "ResourceNotFoundException":
			return fmt.Errorf("%s doesn't exist", what)
		}
	}
	log.Printf("Warning: could not check that %s exists (Connect will): %v", what, err)
	return nil
}

// sameRanges reports whether two IP range lists hold the same ranges, in any order
func sameRanges(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
