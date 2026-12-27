package connect_backup

// Custom vocabularies (https://github.com/sethkor/connect-backup/issues/121): the words Contact Lens is told to
// recognise in a language's calls, and the vocabulary each language uses by default

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// backupVocabularies gets every ACTIVE vocabulary and writes each, with its content, to its own file, named for the
// vocabulary: the content is only in DescribeVocabulary's answer, not the search's. One that isn't ACTIVE is logged and
// counted as skipped: it's still being made (the next backup has it), Connect couldn't make it from its content (nor
// could a restore), or it's being deleted.
func (cb ConnectBackup) backupVocabularies(ctx context.Context) error {
	cb.start(Vocabularies, "Vocabularies")
	var errs []error
	err := eachPage(ctx, connect.NewSearchVocabulariesPaginator(cb.Svc, &connect.SearchVocabulariesInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.SearchVocabulariesOutput) {
		for _, v := range output.VocabularySummaryList {
			errs = append(errs, cb.backupVocabulary(ctx, v))
		}
	})
	return errors.Join(append(errs, cb.listed(Vocabularies, err, "search vocabularies"))...)
}

// backupVocabulary describes one listed vocabulary and writes it, unless it isn't ACTIVE
func (cb ConnectBackup) backupVocabulary(ctx context.Context, summary types.VocabularySummary) error {
	name := aws.ToString(summary.Name)
	cb.saw(Vocabularies, summary.Id)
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
	return cb.wrote(Vocabularies, cb.TheWriter.write(*v), "vocabulary %q", name)
}

// skipVocabulary logs and counts a vocabulary that isn't backed up because of its state
func (cb ConnectBackup) skipVocabulary(name string, state types.VocabularyState, reason *string) {
	if state == types.VocabularyStateDeleteInProgress {
		cb.seen.gone(Vocabularies) // a restore mustn't make it again from an older file
	}
	why := ""
	if r := aws.ToString(reason); r != "" {
		why = ": " + r
	}
	cb.skipf(Vocabularies, "vocabulary %q: it's %s, not %s%s", name, state, types.VocabularyStateActive, why)
}

// backupDefaultVocabularies writes common/default-vocabularies.json: the vocabulary each language uses by default, []
// when none is set
func (cb ConnectBackup) backupDefaultVocabularies(ctx context.Context) error {
	cb.start(DefaultVocabularies, "Default Vocabularies")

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

// Connect makes a vocabulary in the background, which takes minutes: a restore looks at it every vocabularyPoll until
// it's ACTIVE, for vocabularyWait at most
const (
	vocabularyPoll = 15 * time.Second
	vocabularyWait = 20 * time.Minute
)

// restoreVocabulary restores a vocabulary file (as DescribeVocabulary gives it). Connect has no call to change a
// vocabulary, only to make and delete one, so in place it checks that the instance's has the backup's language and
// content, and puts its tags back. One that differs is refused, never deleted: that would leave its language with
// neither while Connect makes the new one, or for good if it couldn't. With --create a new vocabulary is made and
// waited for, unless one of that name is there, which is then checked as in place, so a restore run again after a
// failure doesn't make it twice. A whole-backup restore makes each missing one first without waiting (stub), and waits
// for them all at its end.
func (cr *ConnectRestore) restoreVocabulary(ctx context.Context) error {
	var b types.Vocabulary
	if err := cr.readJSON(ctx, cr.Source, &b); err != nil {
		return err
	}
	if aws.ToString(b.Id) == "" || aws.ToString(b.Name) == "" || b.LanguageCode == "" || aws.ToString(b.Content) == "" {
		return errors.New("no Id, Name, LanguageCode and Content in vocabulary source " + cr.Source)
	}
	name := *b.Name
	m := cr.mapper(b.Arn)
	svc := cr.connectAPI()

	if cr.NewName != "" {
		existing, ok, err := m.targetByName(ctx, Vocabularies, cr.NewName)
		if err != nil {
			return err
		}
		if ok {
			return cr.checkVocabulary(ctx, svc, b, aws.String(existing.id), cr.NewName)
		}
		out, err := svc.CreateVocabulary(ctx, &connect.CreateVocabularyInput{
			InstanceId: cr.ConnectInstanceId, VocabularyName: aws.String(cr.NewName), LanguageCode: b.LanguageCode,
			Content: b.Content, Tags: restoredTags(b.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create vocabulary: %w", err)
		}
		m.made(Vocabularies, objectRef{id: *b.Id, name: cr.NewName, own: cr.NewName}, out.VocabularyId)
		if cr.stub || isDryRunID(out.VocabularyId) {
			return nil
		}
		_, err = cr.awaitVocabulary(ctx, svc, out.VocabularyId, cr.NewName)
		return err
	}

	// By ID, or by name when it was made again since the backup: a missing one is refused before any change
	found, err := m.find(ctx, Vocabularies, objectRef{id: *b.Id, name: name, own: name})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: no vocabulary %q in instance %s: restore it with --create %q, or the whole backup with "+
			"--all --create-missing", ErrUnmapped, name, aws.ToString(cr.ConnectInstanceId), name)
	}
	id, err := m.refID(ctx, Vocabularies, b.Id, name)
	if err != nil {
		return err
	}
	if isDryRunID(id) {
		return nil // the dry run would have made it
	}
	if m.madeNow[Vocabularies][*id] {
		// This restore made it, from this file, tags included: it has only to be ready
		_, err := cr.awaitVocabulary(ctx, svc, id, name)
		return err
	}
	return cr.checkVocabulary(ctx, svc, b, id, name)
}

// checkVocabulary checks the instance's vocabulary id, named name, is the backup's b, waiting for one still being made
// (a dry run doesn't wait), and puts b's tags on it. One that can't be b is refused, saying what to do.
func (cr *ConnectRestore) checkVocabulary(ctx context.Context, svc ConnectAPI, b types.Vocabulary, id *string, name string) error {
	v, err := cr.describeVocabulary(ctx, svc, id, name)
	if err != nil {
		return err
	}
	if v.State == types.VocabularyStateCreationInProgress && !cr.DryRun {
		if v, err = cr.awaitVocabulary(ctx, svc, id, name); err != nil {
			return err
		}
	}
	if err := vocabularyUnusable(v, name); err != nil {
		return err
	}
	// Connect needn't give the content of one that's still being made
	differs := ""
	if v.LanguageCode != b.LanguageCode {
		differs = fmt.Sprintf("its language is %s, the backup's %s", v.LanguageCode, b.LanguageCode)
	} else if v.State == types.VocabularyStateActive && !sameVocabularyContent(v.Content, b.Content) {
		differs = "its content isn't the same"
	}
	if differs != "" {
		return fmt.Errorf("instance %s's vocabulary %q differs from the backup's (%s), and Connect can't change a "+
			"vocabulary: delete it there and restore it again to have the backup's, or restore the backup's beside it "+
			"under another name with --type %s --create", aws.ToString(cr.ConnectInstanceId), name, differs, Vocabularies)
	}
	return cr.restoreTags(ctx, svc, b.Arn, id, b.Tags)
}

func (cr *ConnectRestore) describeVocabulary(ctx context.Context, svc ConnectAPI, id *string, name string) (*types.Vocabulary, error) {
	out, err := svc.DescribeVocabulary(ctx, &connect.DescribeVocabularyInput{
		InstanceId: cr.ConnectInstanceId, VocabularyId: id,
	})
	if err != nil {
		return nil, fmt.Errorf("could not describe vocabulary %q: %w", name, err)
	}
	if out.Vocabulary == nil {
		return nil, fmt.Errorf("could not describe vocabulary %q: Connect returned no vocabulary", name)
	}
	return out.Vocabulary, nil
}

// vocabularyUnusable is the error for a vocabulary that won't become ACTIVE, nil for any other
func vocabularyUnusable(v *types.Vocabulary, name string) error {
	switch v.State {
	case types.VocabularyStateCreationFailed:
		reason := aws.ToString(v.FailureReason)
		if reason == "" {
			reason = "Connect gives no reason"
		}
		return fmt.Errorf("vocabulary %q couldn't be made (%s): %s; delete it in the instance before restoring "+
			"it again", name, v.State, reason)
	case types.VocabularyStateDeleteInProgress:
		return fmt.Errorf("vocabulary %q is being deleted (%s): restore it again once it's gone", name, v.State)
	}
	return nil
}

// awaitVocabulary waits until the vocabulary is ACTIVE and returns it. It fails when Connect couldn't make it, when
// vocabularyWait has passed, and when ctx ends.
func (cr *ConnectRestore) awaitVocabulary(ctx context.Context, svc ConnectAPI, id *string, name string) (*types.Vocabulary, error) {
	sleep := cr.sleep
	if sleep == nil {
		sleep = sleepContext
	}
	seen := false
	for waited := time.Duration(0); ; waited += vocabularyPoll {
		v, err := cr.describeVocabulary(ctx, svc, id, name)
		var notFound *types.ResourceNotFoundException
		switch {
		case err == nil:
			seen = true
			if v.State == types.VocabularyStateActive {
				return v, nil
			}
			if err := vocabularyUnusable(v, name); err != nil {
				return nil, err
			}
		case !errors.As(err, &notFound) || seen || waited >= vocabularyWait:
			return nil, err
		}
		// Not ACTIVE yet, or just made and not there to describe yet
		if waited >= vocabularyWait {
			return nil, fmt.Errorf("vocabulary %q is still being made (%s) after %s: Connect goes on making it; run the "+
				"restore again later to check it", name, v.State, vocabularyWait)
		}
		if waited == 0 {
			cr.progressf("Waiting for Connect to make vocabulary %q, up to %s", name, vocabularyWait)
		}
		if err := sleep(ctx, vocabularyPoll); err != nil {
			return nil, fmt.Errorf("stopped waiting for vocabulary %q, which Connect goes on making: %w", name, err)
		}
	}
}

// sleepContext waits for d, or until ctx ends, returning its error
func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// sameVocabularyContent reports whether two contents are the same table: line ends and blank lines at the end aside,
// which Connect may not keep as they were sent
func sameVocabularyContent(a, b *string) bool {
	norm := func(s *string) string {
		return strings.TrimRight(strings.ReplaceAll(aws.ToString(s), "\r\n", "\n"), "\n")
	}
	return norm(a) == norm(b)
}

// restoreDefaultVocabularies sets each language's default vocabulary to the one common/default-vocabularies.json
// names, by its ID or, in another instance, its name. A language the file doesn't name keeps the default it has. A
// vocabulary the instance hasn't refuses the restore before any change; a whole-backup restore, which may have been
// unable to make one, sets the others and returns the failure.
func (cr *ConnectRestore) restoreDefaultVocabularies(ctx context.Context) error {
	var backedUp []types.DefaultVocabulary
	if err := readCommonFile(ctx, cr, &backedUp, false); err != nil {
		return err
	}
	for i, d := range backedUp {
		if d.LanguageCode == "" || aws.ToString(d.VocabularyId) == "" || aws.ToString(d.VocabularyName) == "" {
			return fmt.Errorf("default-vocabularies source %s: entry %d has no LanguageCode, VocabularyId and "+
				"VocabularyName", cr.Source, i)
		}
	}
	if len(backedUp) == 0 {
		return nil
	}
	m := cr.mapper(nil)
	svc := cr.connectAPI()

	var errs []error
	ids := make([]*string, len(backedUp))
	for i, d := range backedUp {
		name := *d.VocabularyName
		found, err := m.find(ctx, Vocabularies, objectRef{id: *d.VocabularyId, name: name, own: name})
		if err == nil && !found {
			err = fmt.Errorf("%w: no vocabulary %q, %s's default, in instance %s: restore it first (--type %s --create)",
				ErrUnmapped, name, d.LanguageCode, aws.ToString(cr.ConnectInstanceId), Vocabularies)
		}
		if err == nil {
			ids[i], err = m.refID(ctx, Vocabularies, d.VocabularyId, name)
		}
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil && !cr.all {
		return err
	}

	current := map[types.VocabularyLanguageCode]string{}
	if err := eachPage(ctx, connect.NewListDefaultVocabulariesPaginator(svc, &connect.ListDefaultVocabulariesInput{
		InstanceId: cr.ConnectInstanceId,
	}), func(o *connect.ListDefaultVocabulariesOutput) {
		for _, d := range o.DefaultVocabularyList {
			current[d.LanguageCode] = aws.ToString(d.VocabularyId)
		}
	}); err != nil {
		return errors.Join(append(errs, fmt.Errorf("could not list default vocabularies: %w", err))...)
	}
	for i, d := range backedUp {
		if ids[i] == nil || current[d.LanguageCode] == *ids[i] {
			continue
		}
		if _, err := svc.AssociateDefaultVocabulary(ctx, &connect.AssociateDefaultVocabularyInput{
			InstanceId: cr.ConnectInstanceId, LanguageCode: d.LanguageCode, VocabularyId: ids[i],
		}); err != nil {
			errs = append(errs, fmt.Errorf("could not make vocabulary %q the default for %s: %w", *d.VocabularyName,
				d.LanguageCode, err))
		}
	}
	return errors.Join(errs...)
}
