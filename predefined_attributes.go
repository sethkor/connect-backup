package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// predefinedAttributeBackup is one predefined attribute's backup file: the attribute as DescribePredefinedAttribute
// returns it, but for its values. Connect's Values is a union, which can be written but not read back, so they're held
// as the union's one kind, a list of strings, under Values.StringList. Predefined attributes are named, with no ID or
// ARN, and have no tags.
type predefinedAttributeBackup struct {
	Name                   *string
	Values                 *predefinedAttributeValues
	Purposes               []string
	AttributeConfiguration *types.PredefinedAttributeConfiguration
	LastModifiedRegion     *string
	LastModifiedTime       *time.Time
}

// predefinedAttributeValues is a predefined attribute's values: Connect has one kind, a list of strings
type predefinedAttributeValues struct {
	StringList []string
}

// backupPredefinedAttributes describes every predefined attribute (proficiency routing's attributes, which users'
// proficiencies name) and writes each to its own file, named for the attribute
func (cb ConnectBackup) backupPredefinedAttributes(ctx context.Context) error {
	cb.start(PredefinedAttributes, "Predefined Attributes")
	var errs []error
	err := eachPage(ctx, connect.NewListPredefinedAttributesPaginator(cb.Svc, &connect.ListPredefinedAttributesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListPredefinedAttributesOutput) {
		for _, v := range output.PredefinedAttributeSummaryList {
			errs = append(errs, cb.backupPredefinedAttribute(ctx, aws.ToString(v.Name)))
		}
	})
	return errors.Join(append(errs, cb.listed(PredefinedAttributes, err, "list predefined attributes"))...)
}

// backupPredefinedAttribute describes one listed predefined attribute and writes it
func (cb ConnectBackup) backupPredefinedAttribute(ctx context.Context, name string) error {
	cb.saw(PredefinedAttributes, aws.String(name))
	result, err := cb.Svc.DescribePredefinedAttribute(ctx, &connect.DescribePredefinedAttributeInput{
		InstanceId: cb.ConnectInstance.Id,
		Name:       aws.String(name),
	})
	if err != nil {
		return cb.describeFailed(PredefinedAttributes, err, "describe predefined attribute %q", name)
	}
	a := result.PredefinedAttribute
	if a == nil || a.Name == nil {
		return cb.done(PredefinedAttributes,
			fmt.Errorf("describe predefined attribute %q: Connect returned no predefined attribute", name))
	}
	b := predefinedAttributeBackup{
		Name:                   a.Name,
		Purposes:               a.Purposes,
		AttributeConfiguration: a.AttributeConfiguration,
		LastModifiedRegion:     a.LastModifiedRegion,
		LastModifiedTime:       a.LastModifiedTime,
	}
	switch v := a.Values.(type) {
	case nil:
	case *types.PredefinedAttributeValuesMemberStringList:
		b.Values = &predefinedAttributeValues{StringList: v.Value}
	default:
		// A kind of values this version doesn't know: writing the attribute without them would restore it wrong
		return cb.done(PredefinedAttributes,
			fmt.Errorf("predefined attribute %q: values of a kind this version can't back up (%T)", name, v))
	}
	return cb.wrote(PredefinedAttributes, cb.TheWriter.write(b), "predefined attribute %q", name)
}

// awsManagedPrefix starts the names of the predefined attributes Connect makes itself
const awsManagedPrefix = "connect:"

// restorePredefinedAttribute restores a predefined attribute file: its values, purposes and configuration. A
// predefined attribute is named, with no ID, so one restores over the attribute of its name, in any instance, and is
// refused when there's none. With --create, a new attribute is made under the new name. A read-only attribute, or one
// of Connect's own (named connect:…), is left alone. Values the attribute has that the backup doesn't are replaced:
// Connect takes the whole list.
func (cr *ConnectRestore) restorePredefinedAttribute(ctx context.Context) error {
	var b predefinedAttributeBackup
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	if b.Name == nil || *b.Name == "" {
		return errors.New("no Name in predefined attribute source " + cr.Source)
	}
	name := *b.Name
	// Connect's own attributes (connect:Language and the like) are named, and their values start, with "connect:",
	// which Connect refuses from customers; every instance has them
	if strings.HasPrefix(name, awsManagedPrefix) {
		log.Printf("predefined attribute %q is Connect's own: restore can't change it, so it's left as it is", name)
		return nil
	}
	if b.AttributeConfiguration != nil && b.AttributeConfiguration.IsReadOnly {
		log.Printf("predefined attribute %q is read-only: restore can't change it, so it's left as it is", name)
		return nil
	}
	var values types.PredefinedAttributeValues
	if b.Values != nil {
		values = &types.PredefinedAttributeValuesMemberStringList{Value: b.Values.StringList}
	}
	var config *types.InputPredefinedAttributeConfiguration
	if b.AttributeConfiguration != nil {
		config = &types.InputPredefinedAttributeConfiguration{
			EnableValueValidationOnAssociation: b.AttributeConfiguration.EnableValueValidationOnAssociation,
		}
	}
	m := cr.mapper(nil)
	svc := cr.connectAPI()

	if cr.NewName != "" {
		if _, err := svc.CreatePredefinedAttribute(ctx, &connect.CreatePredefinedAttributeInput{
			InstanceId: cr.ConnectInstanceId, Name: aws.String(cr.NewName), Values: values, Purposes: b.Purposes,
			AttributeConfiguration: config,
		}); err != nil {
			return fmt.Errorf("could not create predefined attribute: %w", err)
		}
		m.made(PredefinedAttributes, objectRef{id: name, name: cr.NewName, own: cr.NewName}, aws.String(cr.NewName))
		return nil
	}

	// The file has no ARN to tell which instance it came from, so the attribute is looked for by name, in this
	// instance or any other: a missing one is refused before any change
	found, err := m.find(ctx, PredefinedAttributes, objectRef{id: name, name: name, own: name})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: no predefined attribute %q in instance %s: restore it with --create %q, or the whole "+
			"backup with --all --create-missing", ErrUnmapped, name, aws.ToString(cr.ConnectInstanceId), name)
	}
	target, err := m.refID(ctx, PredefinedAttributes, b.Name, name)
	if err != nil {
		return err
	}
	if _, err := svc.UpdatePredefinedAttribute(ctx, &connect.UpdatePredefinedAttributeInput{
		InstanceId: cr.ConnectInstanceId, Name: target, Values: values, Purposes: b.Purposes,
		AttributeConfiguration: config,
	}); err != nil {
		return fmt.Errorf("could not update predefined attribute %q: %w", name, err)
	}
	return nil
}
