package connect_backup

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// backupExtractionDefinitions writes each extraction definition (what Connect is told to draw out of a contact) to its
// own file, named for the definition (Connect keeps their names unique), as DescribeExtractionDefinition gives it
func (cb ConnectBackup) backupExtractionDefinitions(ctx context.Context) error {
	return backupListed(cb, ExtractionDefinitions, "Extraction Definitions", func() ([]types.ExtractionDefinitionSummary, error) {
		return allPages(ctx, connect.NewListExtractionDefinitionsPaginator(cb.Svc,
			&connect.ListExtractionDefinitionsInput{InstanceId: cb.ConnectInstance.Id, MaxResults: aws.Int32(listPage)}),
			func(o *connect.ListExtractionDefinitionsOutput) []types.ExtractionDefinitionSummary {
				return o.ExtractionDefinitionSummaryList
			})
	}, func(s types.ExtractionDefinitionSummary) error {
		name := aws.ToString(s.Name)
		cb.saw(ExtractionDefinitions, s.ExtractionDefinitionId)
		o, err := cb.Svc.DescribeExtractionDefinition(ctx, &connect.DescribeExtractionDefinitionInput{
			InstanceId: cb.ConnectInstance.Id, ExtractionDefinitionId: s.ExtractionDefinitionId,
		})
		if err != nil {
			return cb.describeFailed(ExtractionDefinitions, err, "describe extraction definition %q", name)
		}
		if o.ExtractionDefinition == nil || o.ExtractionDefinition.Name == nil {
			return cb.done(ExtractionDefinitions, fmt.Errorf("describe extraction definition %q: Connect returned no definition", name))
		}
		return cb.wrote(ExtractionDefinitions, cb.TheWriter.write(*o.ExtractionDefinition), "extraction definition %q", name)
	})
}
