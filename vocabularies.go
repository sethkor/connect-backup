package connect_backup

// Custom vocabularies (https://github.com/sethkor/connect-backup/issues/121): the words Contact Lens is told to
// recognise in a language's calls, and the vocabulary each language uses by default

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// backupVocabularies gets every ACTIVE vocabulary and writes each, with its content, to its own file, named for the
// vocabulary: the content is only in DescribeVocabulary's answer, not the search's. One that isn't ACTIVE is logged and
// counted as skipped: it's still being made (the next backup has it), Connect couldn't make it from its content (nor
// could a restore), or it's being deleted.
func (cb ConnectBackup) backupVocabularies(ctx context.Context) error {
	log.Println("Backing up Vocabularies")
	var errs []error
	err := eachPage(ctx, connect.NewSearchVocabulariesPaginator(cb.Svc, &connect.SearchVocabulariesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.SearchVocabulariesOutput) {
		for _, v := range output.VocabularySummaryList {
			errs = append(errs, cb.backupVocabulary(ctx, v))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(Vocabularies, wrapf(err, "search vocabularies")))
	}
	return errors.Join(errs...)
}

// backupVocabulary describes one listed vocabulary and writes it, unless it isn't ACTIVE
func (cb ConnectBackup) backupVocabulary(ctx context.Context, summary types.VocabularySummary) error {
	name := aws.ToString(summary.Name)
	if summary.State != types.VocabularyStateActive {
		cb.skipVocabulary(name, summary.State, summary.FailureReason)
		return nil
	}
	result, err := cb.Svc.DescribeVocabulary(ctx, &connect.DescribeVocabularyInput{
		InstanceId:   cb.ConnectInstance.Id,
		VocabularyId: summary.Id,
	})
	if err != nil {
		return cb.describeFailed(Vocabularies, err, "describe vocabulary %q", name)
	}
	v := result.Vocabulary
	if v == nil || v.Id == nil || v.Name == nil {
		return cb.done(Vocabularies, fmt.Errorf("describe vocabulary %q: Connect returned no vocabulary", name))
	}
	if v.State != types.VocabularyStateActive {
		// Deleted since it was listed
		cb.skipVocabulary(name, v.State, v.FailureReason)
		return nil
	}
	if aws.ToString(v.Content) == "" {
		// Written without it, there would be nothing to restore
		return cb.done(Vocabularies, fmt.Errorf("describe vocabulary %q: Connect returned no content", name))
	}
	return cb.done(Vocabularies, wrapf(cb.TheWriter.write(*v), "write vocabulary %q", name))
}

// skipVocabulary logs and counts a vocabulary that isn't backed up because of its state
func (cb ConnectBackup) skipVocabulary(name string, state types.VocabularyState, reason *string) {
	cb.tally.skip(Vocabularies)
	why := ""
	if r := aws.ToString(reason); r != "" {
		why = ": " + r
	}
	log.Printf("Skipped vocabulary %q: it's %s, not %s%s", name, state, types.VocabularyStateActive, why)
}

// backupDefaultVocabularies writes common/default-vocabularies.json: the vocabulary each language uses by default, []
// when none is set
func (cb ConnectBackup) backupDefaultVocabularies(ctx context.Context) error {
	log.Println("Backing up Default Vocabularies")

	all := []types.DefaultVocabulary{}
	err := eachPage(ctx, connect.NewListDefaultVocabulariesPaginator(cb.Svc, &connect.ListDefaultVocabulariesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(o *connect.ListDefaultVocabulariesOutput) {
		all = append(all, o.DefaultVocabularyList...)
	})
	if err != nil {
		return cb.done(DefaultVocabularies, wrapf(err, "list default vocabularies"))
	}
	return cb.done(DefaultVocabularies, wrapf(cb.TheWriter.write(all), "write default vocabularies"))
}
