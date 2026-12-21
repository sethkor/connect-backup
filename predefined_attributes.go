package connect_backup

import (
	"context"
	"errors"
	"fmt"
	"log"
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
	log.Println("Backing up Predefined Attributes")
	var errs []error
	err := eachPage(ctx, connect.NewListPredefinedAttributesPaginator(cb.Svc, &connect.ListPredefinedAttributesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListPredefinedAttributesOutput) {
		for _, v := range output.PredefinedAttributeSummaryList {
			errs = append(errs, cb.backupPredefinedAttribute(ctx, aws.ToString(v.Name)))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(PredefinedAttributes, wrapf(err, "list predefined attributes")))
	}
	return errors.Join(errs...)
}

// backupPredefinedAttribute describes one listed predefined attribute and writes it
func (cb ConnectBackup) backupPredefinedAttribute(ctx context.Context, name string) error {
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
	return cb.done(PredefinedAttributes, wrapf(cb.TheWriter.write(b), "write predefined attribute %q", name))
}
