package connect_backup

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// The fake instance's vocabularies' IDs
const (
	testVocabularyID         = "00000000-0000-0000-0000-0000000000e0"
	testOtherVocabularyID    = "00000000-0000-0000-0000-0000000000e1"
	testMakingVocabularyID   = "00000000-0000-0000-0000-0000000000e2"
	testFailedVocabularyID   = "00000000-0000-0000-0000-0000000000e3"
	testDeletingVocabularyID = "00000000-0000-0000-0000-0000000000e4"
	testNewVocabularyID      = "00000000-0000-0000-0000-0000000000e5" // the one CreateVocabulary makes
)

// testVocabularyContent is a vocabulary's content: a table, its columns separated by tabs
const testVocabularyContent = "Phrase\tIPA\tSoundsLike\tDisplayAs\nExample-Corp\t\t\tExample Corp\n"

// testVocabulary is a vocabulary as DescribeVocabulary answers for it
func testVocabulary(id, name string, language types.VocabularyLanguageCode, state types.VocabularyState) types.Vocabulary {
	return types.Vocabulary{
		Arn:          aws.String(testInstanceArn + "/vocabulary/" + id),
		Id:           aws.String(id),
		Name:         aws.String(name),
		LanguageCode: language,
		State:        state,
		Content:      aws.String(testVocabularyContent),
	}
}

// testVocabularies are the fake instance's ACTIVE vocabularies, the ones backed up: one with tags, and one of another
// language
func testVocabularies() []types.Vocabulary {
	v := testVocabulary(testVocabularyID, "example-vocabulary", types.VocabularyLanguageCodeEnAu, types.VocabularyStateActive)
	v.Tags = map[string]string{"team": "example"}
	return []types.Vocabulary{v, testVocabulary(testOtherVocabularyID, "example-french-vocabulary",
		types.VocabularyLanguageCodeFrFr, types.VocabularyStateActive)}
}

// testInactiveVocabularies are the fake instance's vocabularies in each other state, which aren't backed up
func testInactiveVocabularies() []types.Vocabulary {
	failed := testVocabulary(testFailedVocabularyID, "example-failed-vocabulary", types.VocabularyLanguageCodeEnAu,
		types.VocabularyStateCreationFailed)
	failed.FailureReason = aws.String("example failure reason")
	return []types.Vocabulary{
		testVocabulary(testMakingVocabularyID, "example-new-vocabulary", types.VocabularyLanguageCodeEnAu,
			types.VocabularyStateCreationInProgress),
		failed,
		testVocabulary(testDeletingVocabularyID, "example-deleted-vocabulary", types.VocabularyLanguageCodeEnAu,
			types.VocabularyStateDeleteInProgress),
	}
}

// testVocabularyPages are the vocabularies as SearchVocabularies lists them, one to a page, so the backup must follow
// NextToken to get them all
func testVocabularyPages() [][]types.VocabularySummary {
	var pages [][]types.VocabularySummary
	for _, v := range append(testInactiveVocabularies(), testVocabularies()...) {
		pages = append(pages, []types.VocabularySummary{{Arn: v.Arn, Id: v.Id, Name: v.Name,
			LanguageCode: v.LanguageCode, State: v.State, FailureReason: v.FailureReason}})
	}
	return pages
}

// testDefaultVocabularyPages are the fake instance's default vocabularies as ListDefaultVocabularies lists them, one to
// a page
func testDefaultVocabularyPages() [][]types.DefaultVocabulary {
	var pages [][]types.DefaultVocabulary
	for _, v := range testVocabularies() {
		pages = append(pages, []types.DefaultVocabulary{{InstanceId: aws.String(testInstanceID),
			LanguageCode: v.LanguageCode, VocabularyId: v.Id, VocabularyName: v.Name}})
	}
	return pages
}

func (f *fakeConnect) SearchVocabularies(_ context.Context, in *connect.SearchVocabulariesInput, _ ...func(*connect.Options)) (*connect.SearchVocabulariesOutput, error) {
	if err := f.errs["SearchVocabularies"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(testVocabularyPages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.SearchVocabulariesOutput{VocabularySummaryList: page, NextToken: next}, nil
}

// DescribeVocabulary describes the vocabulary with the ID asked for (one CreateVocabulary made is ACTIVE), as
// editVocabulary changes it
func (f *fakeConnect) DescribeVocabulary(_ context.Context, in *connect.DescribeVocabularyInput, _ ...func(*connect.Options)) (*connect.DescribeVocabularyOutput, error) {
	if err := f.errs["DescribeVocabulary"]; err != nil {
		return nil, err
	}
	for _, v := range append(append(testInactiveVocabularies(), testVocabularies()...), testVocabulary(testNewVocabularyID,
		"example-copy", types.VocabularyLanguageCodeEnAu, types.VocabularyStateActive)) {
		if aws.ToString(v.Id) == aws.ToString(in.VocabularyId) {
			out := &connect.DescribeVocabularyOutput{Vocabulary: &v}
			if f.editVocabulary != nil {
				f.editVocabulary(out)
			}
			return out, nil
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such vocabulary")}
}

func (f *fakeConnect) ListDefaultVocabularies(_ context.Context, in *connect.ListDefaultVocabulariesInput, _ ...func(*connect.Options)) (*connect.ListDefaultVocabulariesOutput, error) {
	if err := f.errs["ListDefaultVocabularies"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(testDefaultVocabularyPages(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListDefaultVocabulariesOutput{DefaultVocabularyList: page, NextToken: next}, nil
}

func (f *fakeConnect) CreateVocabulary(_ context.Context, in *connect.CreateVocabularyInput, _ ...func(*connect.Options)) (*connect.CreateVocabularyOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.CreateVocabularyOutput{VocabularyId: aws.String(testNewVocabularyID),
		VocabularyArn: aws.String(testInstanceArn + "/vocabulary/" + testNewVocabularyID),
		State:         types.VocabularyStateCreationInProgress}, nil
}

func (f *fakeConnect) AssociateDefaultVocabulary(_ context.Context, in *connect.AssociateDefaultVocabularyInput, _ ...func(*connect.Options)) (*connect.AssociateDefaultVocabularyOutput, error) {
	f.calls = append(f.calls, in)
	return &connect.AssociateDefaultVocabularyOutput{}, nil
}
