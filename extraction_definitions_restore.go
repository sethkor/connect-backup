package connect_backup

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// restoreExtractionDefinition restores an extraction definition's file in place, by its ID (in another instance, the
// definition of its name there), or with --create as a new definition of that name: its name, how it's shown and what it
// draws out. It refers to nothing. Its tags are added last (tags.go).
func (cr *ConnectRestore) restoreExtractionDefinition(ctx context.Context) error {
	var d types.ExtractionDefinition
	if err := cr.readJSON(ctx, cr.Source, &d); err != nil {
		return err
	}
	if d.ExtractionDefinitionId == nil || d.Name == nil || d.ExtractionConfiguration == nil {
		return errors.New("no ExtractionDefinitionId, Name and ExtractionConfiguration in extraction definition source " + cr.Source)
	}
	m := cr.mapper(d.ExtractionDefinitionArn)
	svc := cr.connectAPI()

	if cr.NewName != "" {
		out, err := svc.CreateExtractionDefinition(ctx, &connect.CreateExtractionDefinitionInput{
			InstanceId: cr.ConnectInstanceId, Name: aws.String(cr.NewName), Display: d.Display,
			ExtractionConfiguration: d.ExtractionConfiguration, Tags: restoredTags(d.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create extraction definition: %w", err)
		}
		if out.ExtractionDefinitionId == nil {
			return errors.New("could not create extraction definition: Connect returned no ID")
		}
		m.made(ExtractionDefinitions, objectRef{id: *d.ExtractionDefinitionId, name: cr.NewName, own: cr.NewName},
			out.ExtractionDefinitionId)
		return nil
	}

	id, err := m.objectID(ctx, ExtractionDefinitions, d.ExtractionDefinitionId, *d.Name)
	if err != nil {
		return err
	}
	if m.isMadeFrom(id, cr.Source) {
		return nil // made by this restore's create pass (restore --all --create-missing), with everything
	}
	if _, err := svc.UpdateExtractionDefinition(ctx, &connect.UpdateExtractionDefinitionInput{
		InstanceId: cr.ConnectInstanceId, ExtractionDefinitionId: id, Name: d.Name, Display: d.Display,
		ExtractionConfiguration: d.ExtractionConfiguration,
	}); err != nil {
		return fmt.Errorf("could not update extraction definition %q: %w", *d.Name, err)
	}
	if err := cr.restoreTags(ctx, svc, d.ExtractionDefinitionArn, id, d.Tags); err != nil {
		return fmt.Errorf("extraction definition %q: %w", *d.Name, err)
	}
	return nil
}
