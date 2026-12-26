package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

const (
	testCaseID       = "00000000-0000-0000-0000-0000000001f1"
	testSavedCaseID  = "00000000-0000-0000-0000-0000000001f2"
	testEditedCaseID = "00000000-0000-0000-0000-0000000001f3"
)

// fakeTestCase is a test case's contents: the published one (nil for one never published) and the saved one
type fakeTestCase struct{ published, saved *types.TestCase }

func testTestCase(id, name, content string, status types.TestCaseStatus) *types.TestCase {
	return &types.TestCase{
		Arn: aws.String(testInstanceArn + "/test-case/" + id), Content: aws.String(content),
		EntryPoint: &types.TestCaseEntryPoint{Type: types.TestCaseEntryPointTypeChat,
			ChatEntryPointParameters: &types.ChatEntryPointParameters{FlowId: aws.String(testFlowID)}},
		Id: aws.String(id), InitializationData: aws.String("{}"), LastModifiedTime: aws.Time(testTime), Name: aws.String(name),
		Status: status, Tags: map[string]string{"team": "example"},
	}
}

// testTestCases are the instance's test cases: one published, one only saved, and one published and then edited
func testTestCases() []fakeTestCase {
	const content = `{"Version":"2019-10-30"}`
	return []fakeTestCase{
		{testTestCase(testCaseID, "example-test", content, types.TestCaseStatusPublished),
			testTestCase(testCaseID, "example-test", content, types.TestCaseStatusSaved)},
		{nil, testTestCase(testSavedCaseID, "example-saved-test", content, types.TestCaseStatusSaved)},
		{testTestCase(testEditedCaseID, "example-edited-test", content, types.TestCaseStatusPublished),
			testTestCase(testEditedCaseID, "example-edited-test", "{}", types.TestCaseStatusSaved)},
	}
}

// ListTestCases lists the test cases one to a page
func (f *fakeConnect) ListTestCases(_ context.Context, in *connect.ListTestCasesInput, _ ...func(*connect.Options)) (*connect.ListTestCasesOutput, error) {
	if err := f.errs["ListTestCases"]; err != nil {
		return nil, err
	}
	if err := f.errs["ListTestCases later page"]; err != nil && in.NextToken != nil {
		return nil, err
	}
	if err := checkList(in.InstanceId, in.MaxResults); err != nil {
		return nil, err
	}
	var pages [][]types.TestCaseSummary
	for _, c := range testTestCases() {
		d := c.published
		if d == nil {
			d = c.saved
		}
		pages = append(pages, []types.TestCaseSummary{{Arn: d.Arn, Id: d.Id, Name: d.Name, Status: d.Status}})
	}
	page, next, err := pageOf(pages, in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListTestCasesOutput{TestCaseSummaryList: page, NextToken: next}, nil
}

// DescribeTestCase gives a test case's content of the status asked for, and doesn't find the published one of one never
// published. As in Connect, the saved content of one that has been published says it's PUBLISHED. errs can fail that one apart, as "DescribeTestCase published".
func (f *fakeConnect) DescribeTestCase(_ context.Context, in *connect.DescribeTestCaseInput, _ ...func(*connect.Options)) (*connect.DescribeTestCaseOutput, error) {
	if err := f.errs["DescribeTestCase"]; err != nil {
		return nil, err
	}
	if err := f.errs["DescribeTestCase published"]; err != nil && in.Status == types.TestCaseStatusPublished {
		return nil, err
	}
	if err := inInstance(in.InstanceId); err != nil {
		return nil, err
	}
	if f.noNewerTypeInAnswer {
		return &connect.DescribeTestCaseOutput{}, nil
	}
	for _, c := range testTestCases() {
		if aws.ToString(c.saved.Id) != aws.ToString(in.TestCaseId) {
			continue
		}
		if in.Status == types.TestCaseStatusSaved {
			if c.published != nil {
				c.saved.Status = types.TestCaseStatusPublished
			}
			return &connect.DescribeTestCaseOutput{TestCase: c.saved}, nil
		}
		if c.published != nil {
			return &connect.DescribeTestCaseOutput{TestCase: c.published}, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such test case")}
}

// testNewTestCaseID is the ID CreateTestCase gives the test case it makes
const testNewTestCaseID = "00000000-0000-0000-0000-0000000001f9"

func (f *fakeConnect) CreateTestCase(_ context.Context, in *connect.CreateTestCaseInput, _ ...func(*connect.Options)) (*connect.CreateTestCaseOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreateTestCase"]; err != nil {
		return nil, err
	}
	if f.noNewerTypeInAnswer {
		return &connect.CreateTestCaseOutput{}, nil
	}
	return &connect.CreateTestCaseOutput{TestCaseId: aws.String(testNewTestCaseID)}, nil
}

// UpdateTestCase records the call. errs can fail the one that saves content alone, as "UpdateTestCase SAVED".
func (f *fakeConnect) UpdateTestCase(_ context.Context, in *connect.UpdateTestCaseInput, _ ...func(*connect.Options)) (*connect.UpdateTestCaseOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["UpdateTestCase "+string(in.Status)]; err != nil {
		return nil, err
	}
	return &connect.UpdateTestCaseOutput{}, f.errs["UpdateTestCase"]
}

// The other instance's test cases (fakeTarget)

func (f *fakeTarget) ListTestCases(context.Context, *connect.ListTestCasesInput, ...func(*connect.Options)) (*connect.ListTestCasesOutput, error) {
	return &connect.ListTestCasesOutput{TestCaseSummaryList: summaries(f, TestCases, func(id, arn, name *string) types.TestCaseSummary {
		return types.TestCaseSummary{Id: id, Arn: arn, Name: name}
	})}, nil
}

func (f *fakeTarget) CreateTestCase(_ context.Context, in *connect.CreateTestCaseInput, _ ...func(*connect.Options)) (*connect.CreateTestCaseOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.CreateTestCaseOutput{TestCaseId: f.made()}, nil
}

func (f *fakeTarget) UpdateTestCase(_ context.Context, in *connect.UpdateTestCaseInput, _ ...func(*connect.Options)) (*connect.UpdateTestCaseOutput, error) {
	f.writes = append(f.writes, in)
	return &connect.UpdateTestCaseOutput{}, nil
}
