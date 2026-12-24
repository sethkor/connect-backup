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

// fakeVersions is what a flow or module of the fake target holds
type fakeVersions struct {
	current  versionContent
	versions []versionContent
	aliases  []flowAlias
	before   versionContent // the content stale reads give
	stale    int
}

// The target flows' own numbers for the backup's versions 2 and 3, and its aliases' IDs
const (
	targetVersion2    = 5
	targetVersion3    = 7
	targetAliasID     = "33333333-0000-0000-0000-0000000000d1"
	targetNextAliasID = "33333333-0000-0000-0000-0000000000d2"
)

// versionsOf is the state of the flow or module id: one the fake was given holds the backed-up versions under numbers
// of its own, its alias live at the other version than the backup's; one the restore made holds none
func (f *fakeTarget) versionsOf(id *string) *fakeVersions {
	key := aws.ToString(id)
	if f.flows == nil {
		f.flows = map[string]*fakeVersions{}
	}
	if f.flows[key] == nil {
		f.flows[key] = &fakeVersions{current: versionContent{content: aws.String(testPlainContent)}}
		if !strings.HasPrefix(key, "22222222-") {
			f.flows[key].versions = []versionContent{
				{number: targetVersion2, content: aws.String(testVersionContent(2))},
				{number: targetVersion3, content: aws.String(testVersionContent(3))}}
			f.flows[key].aliases = []flowAlias{{id: targetAliasID, name: "live", version: targetVersion3},
				{id: targetNextAliasID, name: "next", version: targetVersion3}}
		}
	}
	return f.flows[key]
}

func (f *fakeTarget) publish(call any, id *string, c versionContent) error {
	if f.versionErr != nil {
		if err := f.versionErr(call); err != nil {
			return err
		}
	}
	c.sha = aws.String("sha of " + aws.ToString(c.content))
	v := f.versionsOf(id)
	if c.settings == nil {
		c.settings = v.current.settings // left as they are
	}
	v.before, v.current, v.stale = v.current, c, f.staleReads
	return nil
}

// describe is the current content of the flow or module id, or the version it's qualified with
func (f *fakeTarget) describe(id *string) (versionContent, error) {
	flow, q, ok := strings.Cut(aws.ToString(id), ":")
	v := f.versionsOf(&flow)
	if !ok && v.stale > 0 {
		v.stale--
		return v.before, nil
	}
	if !ok {
		return v.current, nil
	}
	for _, c := range v.versions {
		if strconv.FormatInt(c.number, 10) == q {
			return c, nil
		}
	}
	return versionContent{}, &types.ResourceNotFoundException{Message: aws.String("fake: no version " + q)}
}

// makeVersion makes a version of the current content, whose checksum must be sha when it's given
func (f *fakeTarget) makeVersion(call any, id, sha, description *string) (*int64, error) {
	f.writes = append(f.writes, call)
	f.made()
	if f.versionErr != nil {
		if err := f.versionErr(call); err != nil {
			return nil, err
		}
	}
	v := f.versionsOf(id)
	if sha != nil && *sha != aws.ToString(v.current.sha) {
		return nil, fmt.Errorf("fake: checksum %q isn't the current content's", *sha)
	}
	c := v.current
	c.number, c.description = 1, description
	for _, have := range v.versions {
		c.number = max(c.number, have.number+1)
	}
	v.versions = append(v.versions, c)
	return &c.number, nil
}

func (f *fakeTarget) makeAlias(call any, id *string, a flowAlias) *string {
	f.writes = append(f.writes, call)
	a.id = aws.ToString(f.made())
	v := f.versionsOf(id)
	v.aliases = append(v.aliases, a)
	return &a.id
}

func (f *fakeTarget) updateAlias(call any, id *string, a flowAlias) error {
	f.writes = append(f.writes, call)
	v := f.versionsOf(id)
	for i := range v.aliases {
		if v.aliases[i].id == a.id {
			v.aliases[i] = a
			return nil
		}
	}
	return &types.ResourceNotFoundException{Message: aws.String("fake: no alias " + a.id)}
}

func (f *fakeTarget) DescribeContactFlow(_ context.Context, in *connect.DescribeContactFlowInput, _ ...func(*connect.Options)) (*connect.DescribeContactFlowOutput, error) {
	c, err := f.describe(in.ContactFlowId)
	return &connect.DescribeContactFlowOutput{ContactFlow: &types.ContactFlow{Content: c.content, FlowContentSha256: c.sha}}, err
}

func (f *fakeTarget) DescribeContactFlowModule(_ context.Context, in *connect.DescribeContactFlowModuleInput, _ ...func(*connect.Options)) (*connect.DescribeContactFlowModuleOutput, error) {
	c, err := f.describe(in.ContactFlowModuleId)
	return &connect.DescribeContactFlowModuleOutput{ContactFlowModule: &types.ContactFlowModule{Content: c.content,
		Settings: c.settings, FlowModuleContentSha256: c.sha}}, err
}

func (f *fakeTarget) ListContactFlowVersions(_ context.Context, in *connect.ListContactFlowVersionsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowVersionsOutput, error) {
	out := &connect.ListContactFlowVersionsOutput{}
	for _, c := range f.versionsOf(in.ContactFlowId).versions {
		out.ContactFlowVersionSummaryList = append(out.ContactFlowVersionSummaryList, types.ContactFlowVersionSummary{Version: aws.Int64(c.number)})
	}
	return out, nil
}

func (f *fakeTarget) ListContactFlowAliases(_ context.Context, in *connect.ListContactFlowAliasesInput, _ ...func(*connect.Options)) (*connect.ListContactFlowAliasesOutput, error) {
	out := &connect.ListContactFlowAliasesOutput{}
	for _, a := range f.versionsOf(in.ContactFlowId).aliases {
		out.ContactFlowAliasSummaryList = append(out.ContactFlowAliasSummaryList, types.ContactFlowAliasSummary{
			AliasId: aws.String(a.id), AliasName: aws.String(a.name), AliasDescription: a.description, Version: aws.Int64(a.version)})
	}
	return out, nil
}

func (f *fakeTarget) CreateContactFlowVersion(_ context.Context, in *connect.CreateContactFlowVersionInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowVersionOutput, error) {
	n, err := f.makeVersion(in, in.ContactFlowId, in.FlowContentSha256, in.Description)
	return &connect.CreateContactFlowVersionOutput{Version: n}, err
}

func (f *fakeTarget) CreateContactFlowAlias(_ context.Context, in *connect.CreateContactFlowAliasInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowAliasOutput, error) {
	return &connect.CreateContactFlowAliasOutput{Id: f.makeAlias(in, in.ContactFlowId, flowAlias{name: aws.ToString(in.AliasName),
		description: in.Description, version: aws.ToInt64(in.ContactFlowVersion)})}, nil
}

func (f *fakeTarget) UpdateContactFlowAlias(_ context.Context, in *connect.UpdateContactFlowAliasInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowAliasOutput, error) {
	return &connect.UpdateContactFlowAliasOutput{}, f.updateAlias(in, in.ContactFlowId, flowAlias{id: aws.ToString(in.AliasId),
		name: aws.ToString(in.Name), description: in.Description, version: aws.ToInt64(in.ContactFlowVersion)})
}

func (f *fakeTarget) ListContactFlowModuleVersions(_ context.Context, in *connect.ListContactFlowModuleVersionsInput, _ ...func(*connect.Options)) (*connect.ListContactFlowModuleVersionsOutput, error) {
	out := &connect.ListContactFlowModuleVersionsOutput{}
	for _, c := range f.versionsOf(in.ContactFlowModuleId).versions {
		out.ContactFlowModuleVersionSummaryList = append(out.ContactFlowModuleVersionSummaryList, types.ContactFlowModuleVersionSummary{Version: aws.Int64(c.number)})
	}
	return out, nil
}

func (f *fakeTarget) ListContactFlowModuleAliases(_ context.Context, in *connect.ListContactFlowModuleAliasesInput, _ ...func(*connect.Options)) (*connect.ListContactFlowModuleAliasesOutput, error) {
	out := &connect.ListContactFlowModuleAliasesOutput{}
	for _, a := range f.versionsOf(in.ContactFlowModuleId).aliases {
		out.ContactFlowModuleAliasSummaryList = append(out.ContactFlowModuleAliasSummaryList, types.ContactFlowModuleAliasSummary{
			AliasId: aws.String(a.id), AliasName: aws.String(a.name), AliasDescription: a.description, Version: aws.Int64(a.version)})
	}
	return out, nil
}

func (f *fakeTarget) CreateContactFlowModuleVersion(_ context.Context, in *connect.CreateContactFlowModuleVersionInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowModuleVersionOutput, error) {
	n, err := f.makeVersion(in, in.ContactFlowModuleId, in.FlowModuleContentSha256, in.Description)
	return &connect.CreateContactFlowModuleVersionOutput{Version: n}, err
}

func (f *fakeTarget) CreateContactFlowModuleAlias(_ context.Context, in *connect.CreateContactFlowModuleAliasInput, _ ...func(*connect.Options)) (*connect.CreateContactFlowModuleAliasOutput, error) {
	return &connect.CreateContactFlowModuleAliasOutput{Id: f.makeAlias(in, in.ContactFlowModuleId, flowAlias{name: aws.ToString(in.AliasName),
		description: in.Description, version: aws.ToInt64(in.ContactFlowModuleVersion)})}, nil
}

func (f *fakeTarget) UpdateContactFlowModuleAlias(_ context.Context, in *connect.UpdateContactFlowModuleAliasInput, _ ...func(*connect.Options)) (*connect.UpdateContactFlowModuleAliasOutput, error) {
	return &connect.UpdateContactFlowModuleAliasOutput{}, f.updateAlias(in, in.ContactFlowModuleId, flowAlias{id: aws.ToString(in.AliasId),
		name: aws.ToString(in.Name), description: in.Description, version: aws.ToInt64(in.ContactFlowModuleVersion)})
}
