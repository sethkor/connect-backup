package connect_backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"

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

// systemSecurityProfile reports whether a security profile of type t is managed by AWS: only AWS changes it, and a copy
// of one would be a customer-managed profile AWS no longer updates
func systemSecurityProfile(t types.SecurityProfileType) bool {
	return t == types.SecurityProfileTypeAwsManaged
}

// restoreSecurityProfile restores a security profile file: its description, permissions, applications, flow modules, AI
// agents, access control tags, hierarchy restriction and granular access control, then its tags. In place, the profile
// is read first and only what differs from the backup is sent, so a profile that matches the backup isn't written at
// all, and a list the instance doesn't use (applications, AI agents) isn't sent when both are empty. A profile AWS
// manages (Type AWS_MANAGED) is left as it is, and isn't copied with --create: only AWS changes it. Connect can't
// rename a profile, so its name stays the instance's. With --create, a new profile is made under the new name. In
// another instance the profile restored over is the one of its name there, and its flow modules and hierarchy group are
// matched by name (remap.go); AI agents are named by ARN, outside the instance, and are sent as backed up (into another
// account or Region, Connect refuses one that isn't there).
func (cr *ConnectRestore) restoreSecurityProfile(ctx context.Context) error {
	var b securityProfileBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	// v0.6.0, which first backed security profiles up, writes every list, "[]" when empty
	if b.SecurityProfile == nil || b.Permissions == nil || b.Applications == nil || b.AllowedFlowModules == nil ||
		b.AllowedAIAgents == nil {
		return fmt.Errorf("security profile source %s isn't a security profile backup ({SecurityProfile, Permissions, "+
			"Applications, AllowedFlowModules, AllowedAIAgents})", cr.Source)
	}
	p := b.SecurityProfile
	if p.Id == nil {
		return errors.New("no Id in security profile source " + cr.Source)
	}
	name := aws.ToString(p.SecurityProfileName)

	m := cr.mapper(p.Arn)
	// Before its references are mapped: one that can't be is no matter to a profile that isn't restored
	if systemSecurityProfile(p.Type) {
		m.say("security profile %q is managed by AWS: left as it is", name)
		return nil
	}

	// Every reference is mapped before anything changes, and every one that can't be is reported
	var errs []error
	group, err := m.refID(ctx, UserHierarchyGroups, p.AllowedAccessControlHierarchyGroupId, "")
	if err != nil {
		errs = append(errs, err)
	}
	modules := make([]types.FlowModule, 0, len(b.AllowedFlowModules))
	// A stub (RestoreBackup's first pass, before flow modules are made) is made without its flow modules, which its
	// restore in place adds
	if !cr.stub {
		for _, fm := range b.AllowedFlowModules {
			id, err := m.refID(ctx, FlowModules, fm.FlowModuleId, "")
			if err != nil {
				errs = append(errs, err)
				continue
			}
			modules = append(modules, types.FlowModule{FlowModuleId: id, Type: fm.Type})
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("could not map security profile %q to instance %s: %w", name,
			aws.ToString(cr.ConnectInstanceId), err)
	}
	b.AllowedFlowModules = modules
	p.AllowedAccessControlHierarchyGroupId = group
	svc := cr.connectAPI()

	if cr.NewName != "" {
		created, err := svc.CreateSecurityProfile(ctx, &connect.CreateSecurityProfileInput{
			InstanceId: cr.ConnectInstanceId, SecurityProfileName: aws.String(cr.NewName), Description: p.Description,
			Permissions: nilIfEmpty(b.Permissions), Applications: nilIfEmpty(b.Applications),
			AllowedFlowModules: nilIfEmpty(b.AllowedFlowModules), AllowedAIAgents: nilIfEmpty(b.AllowedAIAgents),
			AllowedAccessControlTags:             p.AllowedAccessControlTags,
			AllowedAccessControlHierarchyGroupId: p.AllowedAccessControlHierarchyGroupId,
			TagRestrictedResources:               nilIfEmpty(p.TagRestrictedResources),
			HierarchyRestrictedResources:         nilIfEmpty(p.HierarchyRestrictedResources),
			GranularAccessControlConfiguration:   p.GranularAccessControlConfiguration,
			Tags:                                 restoredTags(p.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create security profile: %w", err)
		}
		m.made(SecurityProfiles, objectRef{id: *p.Id, name: cr.NewName, own: cr.NewName}, created.SecurityProfileId)
		return nil
	}

	id, err := m.objectID(ctx, SecurityProfiles, p.Id, name)
	if err != nil {
		return err
	}
	current, err := ConnectBackup{Svc: svc, ConnectInstance: types.Instance{Id: cr.ConnectInstanceId}}.securityProfile(ctx, id)
	if err != nil {
		return fmt.Errorf("could not read security profile %q to compare it with the backup: %w", name, err)
	}
	if update := cr.securityProfileUpdate(id, &b, current); update != nil {
		if _, err := svc.UpdateSecurityProfile(ctx, update); err != nil {
			return fmt.Errorf("could not update security profile: %w", err)
		}
	}
	return cr.restoreTags(ctx, svc, p.Arn, id, p.Tags)
}

// securityProfileUpdate is the update that gives the profile id the backed-up settings b (its references already
// mapped), holding only what differs from current, the profile as it is: nil when nothing does. Lists and maps are
// compared as sets, and one that differs is sent whole, empty to clear it. The description, hierarchy group and
// granular access control are sent when the backup holds one that differs: the backup having none leaves the
// profile's.
func (cr *ConnectRestore) securityProfileUpdate(id *string, b, current *securityProfileBackup) *connect.UpdateSecurityProfileInput {
	p, c := b.SecurityProfile, current.SecurityProfile
	if c == nil {
		c = &types.SecurityProfile{}
	}
	in := &connect.UpdateSecurityProfileInput{InstanceId: cr.ConnectInstanceId, SecurityProfileId: id}
	changed := false
	if p.Description != nil && aws.ToString(p.Description) != aws.ToString(c.Description) {
		in.Description, changed = p.Description, true
	}
	if p.AllowedAccessControlHierarchyGroupId != nil &&
		aws.ToString(p.AllowedAccessControlHierarchyGroupId) != aws.ToString(c.AllowedAccessControlHierarchyGroupId) {
		in.AllowedAccessControlHierarchyGroupId, changed = p.AllowedAccessControlHierarchyGroupId, true
	}
	if p.GranularAccessControlConfiguration != nil &&
		canonicalJSON(p.GranularAccessControlConfiguration) != canonicalJSON(c.GranularAccessControlConfiguration) {
		in.GranularAccessControlConfiguration, changed = p.GranularAccessControlConfiguration, true
	}
	if !maps.Equal(p.AllowedAccessControlTags, c.AllowedAccessControlTags) {
		in.AllowedAccessControlTags, changed = p.AllowedAccessControlTags, true
		if in.AllowedAccessControlTags == nil {
			in.AllowedAccessControlTags = map[string]string{}
		}
	}
	if !sameSet(b.Permissions, current.Permissions) {
		in.Permissions, changed = emptyIfNil(b.Permissions), true
	}
	if !sameSet(b.Applications, current.Applications) {
		in.Applications, changed = emptyIfNil(b.Applications), true
	}
	if !sameSet(b.AllowedFlowModules, current.AllowedFlowModules) {
		in.AllowedFlowModules, changed = emptyIfNil(b.AllowedFlowModules), true
	}
	if !sameSet(b.AllowedAIAgents, current.AllowedAIAgents) {
		in.AllowedAIAgents, changed = emptyIfNil(b.AllowedAIAgents), true
	}
	if !sameSet(p.TagRestrictedResources, c.TagRestrictedResources) {
		in.TagRestrictedResources, changed = emptyIfNil(p.TagRestrictedResources), true
	}
	if !sameSet(p.HierarchyRestrictedResources, c.HierarchyRestrictedResources) {
		in.HierarchyRestrictedResources, changed = emptyIfNil(p.HierarchyRestrictedResources), true
	}
	if !changed {
		return nil
	}
	return in
}

// sameSet reports whether a and b hold the same items, in any order, each item compared by its canonicalJSON. nil and
// empty are the same.
func sameSet[T any](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	key := func(s []T) []string {
		out := make([]string, len(s))
		for i, v := range s {
			out[i] = canonicalJSON(v)
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(key(a), key(b))
}

// canonicalJSON is v's JSON for comparing a security profile's settings, whose lists are all sets: every list sorted, and
// what's null or empty left out, so neither the order Connect gives a list in nor nil for empty is a difference
func canonicalJSON(v any) string {
	j, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%#v", v)
	}
	var decoded any
	if err := json.Unmarshal(j, &decoded); err != nil {
		return string(j)
	}
	j, _ = json.Marshal(canonical(decoded)) // decoded JSON always encodes
	return string(j)
}

// canonical is canonicalJSON's work on decoded JSON: nil for a list or object that holds nothing
func canonical(v any) any {
	switch v := v.(type) {
	case []any:
		if len(v) == 0 {
			return nil
		}
		items := make([]json.RawMessage, len(v))
		for i, item := range v {
			items[i], _ = json.Marshal(canonical(item))
		}
		slices.SortFunc(items, func(a, b json.RawMessage) int { return bytes.Compare(a, b) })
		return items
	case map[string]any:
		for k, item := range v {
			if v[k] = canonical(item); v[k] == nil {
				delete(v, k)
			}
		}
		if len(v) == 0 {
			return nil
		}
	}
	return v
}

// nilIfEmpty is s, or nil when it's empty, so a create call leaves out a list the backup holds nothing in
func nilIfEmpty[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	return s
}

// emptyIfNil is s, or an empty list for nil, so an update sends "[]" (clearing the list) rather than leaving it out
func emptyIfNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
