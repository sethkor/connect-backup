package connect_backup

import (
	"context"
	"log"

	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// backupPrompts writes every page of prompts to one file
func (cb ConnectBackup) backupPrompts(ctx context.Context) error {
	log.Println("Backing up Prompts")
	var allOutputs []types.PromptSummary
	err := eachPage(ctx, connect.NewListPromptsPaginator(cb.Svc, &connect.ListPromptsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListPromptsOutput) {
		allOutputs = append(allOutputs, output.PromptSummaryList...)
	})

	if err != nil {
		return cb.done(Prompts, wrapf(err, "list prompts"))
	}
	return cb.done(Prompts, wrapf(cb.TheWriter.writeList(string(Prompts), allOutputs), "write prompts"))
}
