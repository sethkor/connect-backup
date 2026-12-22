package connect_backup

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// The fake instance's flow and flow module have versions 1 to 3. An alias of each points at version 2, and the flow
// has a second at version 3, each on a page of its own, so the backup must follow NextToken to get both.
const (
	testAliasID       = "00000000-0000-0000-0000-0000000000d1"
	testNextAliasID   = "00000000-0000-0000-0000-0000000000d2"
	testModuleAliasID = "00000000-0000-0000-0000-0000000000d3"
	testLastVersion   = 3
)

// testVersionContent is the content of version n of the fake instance's flow and module
func testVersionContent(n int64) string {
	return fmt.Sprintf(`{"Version":"2019-10-30","StartAction":"v%d","Actions":[]}`, n)
}

func testFlowVersion(n int64) types.ContactFlow {
	v := testFlow()
	v.Content, v.Version = aws.String(testVersionContent(n)), aws.Int64(n)
	v.VersionDescription = aws.String(fmt.Sprintf("example version %d", n))
	return v
}

func testModuleVersion(n int64) types.ContactFlowModule {
	return types.ContactFlowModule{
		Arn:                aws.String(testInstanceArn + "/flow-module/" + testModuleID),
		Content:            aws.String(testVersionContent(n)),
		Id:                 aws.String(testModuleID),
		Name:               aws.String("example-module"),
		Settings:           aws.String(`{}`),
		State:              types.ContactFlowModuleStateActive,
		Version:            aws.Int64(n),
		VersionDescription: aws.String(fmt.Sprintf("example version %d", n)),
	}
}

func testFlowAliasPages() [][]types.ContactFlowAliasSummary {
	return [][]types.ContactFlowAliasSummary{
		{{AliasId: aws.String(testAliasID), AliasName: aws.String("live"), AliasDescription: aws.String("example alias"),
			Arn: aws.String(testInstanceArn + "/contact-flow/" + testFlowID + ":" + testAliasID), Version: aws.Int64(2)}},
		{{AliasId: aws.String(testNextAliasID), AliasName: aws.String("next"),
			Arn: aws.String(testInstanceArn + "/contact-flow/" + testFlowID + ":" + testNextAliasID), Version: aws.Int64(3)}},
	}
}

// versionOf is the version number an ID is qualified with, 0 for an ID alone, or a ResourceNotFoundException for a
// version the fake instance hasn't
func versionOf(id string) (int64, error) {
	_, q, ok := strings.Cut(id, ":")
	if !ok {
		return 0, nil
	}
	n, err := strconv.ParseInt(q, 10, 64)
	if err != nil || n < 1 || n > testLastVersion {
		return 0, &types.ResourceNotFoundException{Message: aws.String("fake: no version " + q)}
	}
	return n, nil
}

// flowVersion is DescribeContactFlow's answer for a qualified ID, nil for an ID alone
func (f *fakeConnect) flowVersion(id string) (*types.ContactFlow, error) {
	n, err := versionOf(id)
	if n == 0 || err != nil {
		return nil, err
	}
	if err := f.errs["DescribeContactFlow version"]; err != nil {
		return nil, err
	}
	v := testFlowVersion(n)
	return &v, nil
}

func (f *fakeConnect) moduleVersion(id string) (*types.ContactFlowModule, error) {
	n, err := versionOf(id)
	if n == 0 || err != nil {
		return nil, err
	}
	if err := f.errs["DescribeContactFlowModule version"]; err != nil {
		return nil, err
	}
	v := testModuleVersion(n)
	return &v, nil
}

func (f *fakeConnect) ListContactFlowAliases(_ context.Context, in *connect.ListContactFlowAliasesInput, _ ...func(*connect.Options)) (*connect.ListContactFlowAliasesOutput, error) {
	f.aliasLists++
	if err := f.errs["ListContactFlowAliases"]; err != nil {
		return nil, err
	}
	if f.noFlowAliases {
		return &connect.ListContactFlowAliasesOutput{}, nil
	}
	page, next, err := pageOf(testFlowAliasPages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListContactFlowAliasesOutput{ContactFlowAliasSummaryList: page, NextToken: next}, nil
}

func (f *fakeConnect) ListContactFlowModuleAliases(context.Context, *connect.ListContactFlowModuleAliasesInput, ...func(*connect.Options)) (*connect.ListContactFlowModuleAliasesOutput, error) {
	if err := f.errs["ListContactFlowModuleAliases"]; err != nil {
		return nil, err
	}
	if f.noFlowAliases {
		return &connect.ListContactFlowModuleAliasesOutput{}, nil
	}
	return &connect.ListContactFlowModuleAliasesOutput{ContactFlowModuleAliasSummaryList: []types.ContactFlowModuleAliasSummary{
		{AliasId: aws.String(testModuleAliasID), AliasName: aws.String("live"), Version: aws.Int64(2)},
	}}, nil
}

// The versions are listed newest first, one to a page
func (f *fakeConnect) ListContactFlowVersions(_ context.Context, in *connect.ListContactFlowVersionsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowVersionsOutput, error) {
	if err := f.errs["ListContactFlowVersions"]; err != nil {
		return nil, err
	}
	var pages [][]types.ContactFlowVersionSummary
	for n := int64(testLastVersion); n > 0; n-- {
		pages = append(pages, []types.ContactFlowVersionSummary{{Version: aws.Int64(n)}})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListContactFlowVersionsOutput{ContactFlowVersionSummaryList: page, NextToken: next}, nil
}

func (f *fakeConnect) ListContactFlowModuleVersions(_ context.Context, in *connect.ListContactFlowModuleVersionsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowModuleVersionsOutput, error) {
	if err := f.errs["ListContactFlowModuleVersions"]; err != nil {
		return nil, err
	}
	var pages [][]types.ContactFlowModuleVersionSummary
	for n := int64(testLastVersion); n > 0; n-- {
		pages = append(pages, []types.ContactFlowModuleVersionSummary{{Version: aws.Int64(n)}})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListContactFlowModuleVersionsOutput{ContactFlowModuleVersionSummaryList: page, NextToken: next}, nil
}
