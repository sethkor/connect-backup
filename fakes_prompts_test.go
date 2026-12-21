package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

func (f *fakeConnect) ListPrompts(_ context.Context, in *connect.ListPromptsInput, _ ...func(*connect.Options)) (*connect.ListPromptsOutput, error) {
	if err := f.errs["ListPrompts"]; err != nil {
		return nil, err
	}
	pages := f.promptPages
	if pages == nil {
		pages = [][]types.PromptSummary{{{
			Id:   aws.String(testPromptID),
			Name: aws.String("example-prompt"),
		}}}
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListPromptsOutput{PromptSummaryList: page, NextToken: next}, nil
}
