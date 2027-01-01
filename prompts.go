package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Prompt audio is downloaded from the presigned URL GetPromptFile gives. That URL is a credential (anyone holding it
// can fetch the audio until it expires), so it never goes into a log line or an error: a failed download says only
// the HTTP status or the network error's cause, with the URL taken out. promptAudioTimeout caps one download, from
// the request to the last byte; downloads run one at a time, so a backup with many slow ones can outlast a Lambda's
// timeout (the template's is 300 s), and the timeout is then the one to raise. An upload has its own (lexUploadTimeout).
const promptAudioTimeout = 2 * time.Minute

// maxPromptAudio caps one prompt's audio, in bytes: Connect takes prompt files up to 50 MB. Tests lower it.
var maxPromptAudio int64 = 50 << 20

// promptAudioHTTP downloads prompt audio, workspaces' images (workspaces.go) and Lex's exports (lex_v2_definitions.go), and
// uploads those (lex_v2_definitions_restore.go). It follows no redirects: a presigned
// S3 URL answers itself, and a redirect's error would carry the URL. Tests replace its Transport.
var promptAudioHTTP = &http.Client{
	Timeout:       promptAudioTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// promptAudio is one prompt's audio as downloaded: its bytes, the file extension to keep it under (".wav") and its
// content type, for an S3 object
type promptAudio struct {
	data        []byte
	extn        string
	contentType string
}

// audioWriter is a Writer that can keep a prompt's audio next to the prompt's JSON. FileWriter and S3Writer are;
// StdoutWriter and NDJSONWriter aren't, so a backup to stdout writes the prompts' JSON only and downloads no audio.
type audioWriter interface {
	writePromptAudio(name string, audio promptAudio) error
}

// backupPrompts describes every prompt and writes each to its own file, with its audio next to it when the writer
// keeps audio
func (cb ConnectBackup) backupPrompts(ctx context.Context) error {
	cb.start(Prompts, "Prompts")
	aw, keepsAudio := cb.TheWriter.(audioWriter)
	if !keepsAudio {
		cb.warnf("Prompt audio isn't written to stdout: only the prompts' JSON is")
	}
	var errs []error
	err := eachPage(ctx, connect.NewListPromptsPaginator(cb.Svc, &connect.ListPromptsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListPromptsOutput) {
		for _, v := range output.PromptSummaryList {
			errs = append(errs, cb.backupPrompt(ctx, v, aw))
		}
	})
	return errors.Join(append(errs, cb.listed(Prompts, err, "list prompts"))...)
}

// backupPrompt writes one prompt's description, then its audio when aw isn't nil
func (cb ConnectBackup) backupPrompt(ctx context.Context, v types.PromptSummary, aw audioWriter) error {
	name := aws.ToString(v.Name)
	cb.saw(Prompts, v.Id)
	result, err := cb.Svc.DescribePrompt(ctx, &connect.DescribePromptInput{
		InstanceId: cb.ConnectInstance.Id,
		PromptId:   v.Id,
	})
	if err != nil {
		return cb.describeFailed(Prompts, err, "describe prompt %q", name)
	}
	if result.Prompt == nil || result.Prompt.Name == nil {
		return cb.done(Prompts, fmt.Errorf("describe prompt %q: Connect returned no prompt", name))
	}
	if err := cb.wrote(Prompts, cb.TheWriter.write(*result.Prompt), "prompt %q", name); err != nil || aw == nil {
		return err
	}
	return cb.backupPromptAudio(ctx, *result.Prompt, aw)
}

// backupPromptAudio downloads one prompt's audio and writes it next to the prompt's JSON
func (cb ConnectBackup) backupPromptAudio(ctx context.Context, prompt types.Prompt, aw audioWriter) error {
	name := aws.ToString(prompt.Name)
	out, err := cb.Svc.GetPromptFile(ctx, &connect.GetPromptFileInput{
		InstanceId: cb.ConnectInstance.Id,
		PromptId:   prompt.PromptId,
	})
	if err != nil {
		return cb.describeFailed(PromptAudio, err, "get prompt %q's audio", name)
	}
	audio, err := downloadPromptAudio(ctx, aws.ToString(out.PromptPresignedUrl))
	if err != nil {
		return cb.done(PromptAudio, fmt.Errorf("download prompt %q's audio: %w", name, err))
	}
	return cb.wrote(PromptAudio, aw.writePromptAudio(name, audio), "prompt %q's audio", name)
}

// downloadPromptAudio fetches the audio at presigned, a GetPromptFile URL. No error it returns holds the URL.
func downloadPromptAudio(ctx context.Context, presigned string) (promptAudio, error) {
	d, err := download(ctx, presigned, maxPromptAudio, "a prompt")
	if err != nil {
		return promptAudio{}, err
	}
	extn, contentType := audioType(d.urlPath, d.contentType)
	return promptAudio{data: d.data, extn: extn, contentType: contentType}, nil
}

// downloaded is what download fetched: its bytes, the content type the answer gave and the URL's path
type downloaded struct {
	data        []byte
	contentType string
	urlPath     string
}

// download fetches what's at presigned, a link Connect gave for a prompt's audio or a
// workspace's image, or Lex for a bot's export, limit bytes at
// most. what names it in the error for more ("a prompt"). No error it returns holds the URL.
func download(ctx context.Context, presigned string, limit int64, what string) (downloaded, error) {
	u, err := url.Parse(presigned)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		// url.Parse's error quotes the URL, so it isn't passed on
		return downloaded{}, errors.New("the presigned URL isn't an https URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return downloaded{}, redact(err, presigned)
	}
	resp, err := promptAudioHTTP.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // its message quotes the URL
		}
		return downloaded{}, redact(err, presigned)
	}
	defer func() { _ = resp.Body.Close() }()

	// S3's error body names the bucket and key and may echo the request, so only the status is kept
	if resp.StatusCode != http.StatusOK {
		return downloaded{}, fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return downloaded{}, fmt.Errorf("%d bytes, more than the %d %s can be", resp.ContentLength, limit, what)
	}
	// A known length sizes the buffer once: growing it by doubling would take up to three times its size (a Lambda's
	// memory). ReadFrom wants bytes.MinRead free before each read, so that's added, or the last read would grow it.
	var buf bytes.Buffer
	if resp.ContentLength > 0 {
		buf.Grow(int(resp.ContentLength) + bytes.MinRead)
	}
	if _, err := buf.ReadFrom(io.LimitReader(resp.Body, limit+1)); err != nil {
		return downloaded{}, redact(err, presigned)
	}
	if int64(buf.Len()) > limit {
		return downloaded{}, fmt.Errorf("more than the %d bytes %s can be", limit, what)
	}
	return downloaded{data: buf.Bytes(), contentType: resp.Header.Get("Content-Type"), urlPath: u.Path}, nil
}

// redact returns err's message with the presigned URL and its query (the signature) taken out, as a new error: it
// doesn't wrap err, so nothing that unwraps it can print the URL either
func redact(err error, presigned string) error {
	msg := err.Error()
	if u, perr := url.Parse(presigned); perr == nil && u.RawQuery != "" {
		msg = strings.ReplaceAll(msg, u.RawQuery, "(signature)")
	}
	return errors.New(strings.ReplaceAll(msg, presigned, "(presigned URL)"))
}

// audioExtn is an extension a prompt's audio file may keep: up to four lowercase letters or digits, so it's no longer
// than ".json" (safeName needs that)
var audioExtn = regexp.MustCompile(`^\.[a-z0-9]{1,4}$`)

// audioType gives the extension to keep a prompt's audio under and its content type. The extension is the presigned
// URL's own (Connect keeps prompts as .wav), else one for the content type S3 gave, else ".bin". ".json" is never
// used, so the audio can't take the name of a prompt's JSON. The content type is S3's when it parses, else the
// extension's, else application/octet-stream.
func audioType(urlPath, header string) (extn, contentType string) {
	mediaType, _, err := mime.ParseMediaType(header)
	if err != nil {
		mediaType = ""
	}

	extn = strings.ToLower(path.Ext(urlPath))
	if !audioExtn.MatchString(extn) || extn == jsonExtn {
		switch mediaType {
		case "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave":
			extn = ".wav"
		case "audio/mpeg":
			extn = ".mp3"
		default:
			extn = ".bin"
		}
	}

	switch {
	case mediaType != "":
		contentType = header
	case mime.TypeByExtension(extn) != "":
		contentType = mime.TypeByExtension(extn)
	default:
		contentType = "application/octet-stream"
	}
	return extn, contentType
}

// errAudioNotInS3 is returned, wrapped, for a prompt whose audio has to be written from a backup that isn't in S3:
// Connect reads prompt audio only from S3. restore --all skips the prompt and goes on (restore_all.go).
var errAudioNotInS3 = errors.New("prompt audio must be in S3 for Connect to read it")

// errNoPromptAudio is returned, wrapped, for a prompt file with no audio beside it (its backup couldn't download it,
// or wrote to stdout): restore --all skips the prompt and goes on, as for errAudioNotInS3
var errNoPromptAudio = errors.New("no audio beside the prompt's file")

// promptAudioSkippable reports whether err is a prompt's audio restore --all passes over, going on without the prompt
func promptAudioSkippable(err error) bool {
	return errors.Is(err, errAudioNotInS3) || errors.Is(err, errNoPromptAudio)
}

// restorePrompt restores a prompt file and its audio, the file beside it with the same name (prompts/<name>.wav). In
// place, the prompt and its audio are read first, and UpdatePrompt sends only what differs: the name, the description
// (when the backup holds one) and the audio, so a prompt that matches the backup isn't written at all. With --create,
// a new prompt is made with the backup's audio. Connect takes the audio from S3: CreatePrompt and UpdatePrompt read an
// S3 URI, or a presigned URL only when GetPromptFile gave it. So the audio is given as the S3 URI of the backup's own
// object, which Connect reads with the caller's own S3 access (no bucket policy for Connect is needed). Audio that
// has to be written can be restored only from a backup in S3, and from a local one the restore is refused, before any
// change, saying so. In another instance the prompt restored over is the one of its name there (remap.go).
func (cr *ConnectRestore) restorePrompt(ctx context.Context) error {
	var p types.Prompt
	if err := cr.readJSON(ctx, cr.Source, &p); err != nil {
		return err
	}
	if p.PromptId == nil || p.Name == nil {
		return errors.New("no PromptId and Name in prompt source " + cr.Source)
	}
	name := aws.ToString(p.Name)
	audioSource, err := cr.promptAudioSource(ctx)
	if err != nil {
		return fmt.Errorf("prompt %q: %w", name, err)
	}
	m := cr.mapper(p.PromptARN)
	svc := cr.connectAPI()

	if cr.NewName != "" {
		uri, err := cr.promptAudioURL(name, audioSource)
		if err != nil {
			return err
		}
		created, err := svc.CreatePrompt(ctx, &connect.CreatePromptInput{
			InstanceId: cr.ConnectInstanceId, Name: aws.String(cr.NewName), Description: p.Description,
			S3Uri: aws.String(uri), Tags: restoredTags(p.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create prompt %q from %s: %w", cr.NewName, uri, err)
		}
		m.made(Prompts, objectRef{id: *p.PromptId, name: cr.NewName, own: cr.NewName}, created.PromptId)
		return nil
	}

	id, err := m.objectID(ctx, Prompts, p.PromptId, name)
	if err != nil {
		return err
	}
	if m.isMadeFrom(id, cr.Source) {
		return nil // just made from this file (restore --all --create-missing), with everything
	}
	current, err := svc.DescribePrompt(ctx, &connect.DescribePromptInput{InstanceId: cr.ConnectInstanceId, PromptId: id})
	if err != nil {
		return fmt.Errorf("could not describe prompt %q: %w", name, err)
	}
	if current.Prompt == nil {
		return fmt.Errorf("could not describe prompt %q: no prompt in the answer", name)
	}
	update := &connect.UpdatePromptInput{InstanceId: cr.ConnectInstanceId, PromptId: id}
	changed := false
	if name != aws.ToString(current.Prompt.Name) {
		update.Name, changed = p.Name, true
	}
	if p.Description != nil && aws.ToString(p.Description) != aws.ToString(current.Prompt.Description) {
		update.Description, changed = p.Description, true
	}
	same, err := cr.samePromptAudio(ctx, svc, id, audioSource)
	if err != nil {
		return fmt.Errorf("prompt %q: %w", name, err)
	}
	var uri string
	if !same {
		if uri, err = cr.promptAudioURL(name, audioSource); err != nil {
			return err
		}
		update.S3Uri, changed = aws.String(uri), true
	}
	if changed {
		if _, err := svc.UpdatePrompt(ctx, update); err != nil {
			return fmt.Errorf("could not update prompt %q: %w", name, err)
		}
	}
	return cr.restoreTags(ctx, svc, p.PromptARN, id, p.Tags)
}

// promptAudioSource finds the prompt's audio beside cr.Source: the file in its folder named as the JSON is, with an
// audio extension (audioExtn) in place of ".json", and of several the last backup's
func (cr *ConnectRestore) promptAudioSource(ctx context.Context) (string, error) {
	var folder, base string
	if bucket, key, ok := s3Object(cr.Source); ok {
		key, _ = cleanS3Key(key)
		folder, base = "s3://"+bucket+"/"+path.Dir(key), path.Base(key)
	} else {
		folder, base = filepath.Dir(cr.Source), filepath.Base(cr.Source)
	}
	stem, ok := strings.CutSuffix(base, jsonExtn)
	if !ok {
		return "", fmt.Errorf("source %s isn't a prompt's .json file", cr.Source)
	}
	files, err := cr.listFiles(ctx, folder, stem+".")
	if err != nil {
		return "", fmt.Errorf("could not list %s for the prompt's audio: %w", folder, err)
	}
	var found []folderFile
	for _, f := range files {
		rest, ok := strings.CutPrefix(f.name, stem)
		if ok && rest != jsonExtn && audioExtn.MatchString(rest) {
			found = append(found, f)
		}
	}
	if len(found) == 0 {
		return "", fmt.Errorf("%w: %s (%s.wav): a backup to stdout, or by a version before v0.6.0, holds none, and "+
			"one whose audio download failed holds the prompt's file alone", errNoPromptAudio, cr.Source, stem)
	}
	if len(found) == 1 {
		return joinSource(folder, found[0].name), nil
	}
	// Audio backed up once with another extension stays beside the current one's. The manifest says which is the prompt's.
	m := cr.mapper(nil)
	if err := m.readManifestOnce(ctx); err != nil {
		return "", err
	}
	if m.manifest != nil && m.manifest.Types[Prompts] != nil {
		for _, o := range m.manifest.Types[Prompts].Objects {
			if o.File == base && slices.ContainsFunc(found, func(f folderFile) bool { return f.name == o.Audio }) {
				return joinSource(folder, o.Audio), nil
			}
		}
	}
	// Without it, the one written last, and of two written at once the .wav, which Connect keeps prompts as. It's a guess:
	// a copy may have lost the times, and a backup to S3 doesn't put audio again that's there already.
	newest := found[0]
	for _, f := range found[1:] {
		if f.modified.After(newest.modified) || f.modified.Equal(newest.modified) && f.name == stem+".wav" {
			newest = f
		}
	}
	names := make([]string, len(found))
	for i, f := range found {
		names[i] = f.name
	}
	m.say("Prompt file %s: the backup doesn't say which of its audio files is current (%s): using %s, the one written last",
		base, strings.Join(names, ", "), newest.name)
	return joinSource(folder, newest.name), nil
}

// listFiles lists the files, by name, in a backup folder (or s3:// prefix) that start with start, without the
// folder. S3 is asked for those alone, so restoring many prompts doesn't list the whole folder for each.
func (cr *ConnectRestore) listFiles(ctx context.Context, folder, start string) ([]folderFile, error) {
	var files []folderFile
	if bucket, key, ok := s3Object(folder); ok {
		prefix, _ := cleanS3Key(key + "/")
		p := s3.NewListObjectsV2Paginator(cr.s3API(), &s3.ListObjectsV2Input{
			Bucket: aws.String(bucket), Prefix: aws.String(prefix + start), Delimiter: aws.String("/"),
		})
		for p.HasMorePages() {
			page, err := p.NextPage(ctx)
			if err != nil {
				return nil, err
			}
			for _, o := range page.Contents {
				files = append(files, folderFile{strings.TrimPrefix(aws.ToString(o.Key), prefix), aws.ToTime(o.LastModified)})
			}
		}
		return files, nil
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), start) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		files = append(files, folderFile{e.Name(), info.ModTime()})
	}
	return files, nil
}

// samePromptAudio reports whether the prompt id's audio in the instance is the backup's, byte for byte. A prompt with
// no audio to download differs.
func (cr *ConnectRestore) samePromptAudio(ctx context.Context, svc ConnectAPI, id *string, audioSource string) (bool, error) {
	out, err := svc.GetPromptFile(ctx, &connect.GetPromptFileInput{InstanceId: cr.ConnectInstanceId, PromptId: id})
	if err != nil {
		return false, fmt.Errorf("could not get the instance's audio: %w", err)
	}
	if aws.ToString(out.PromptPresignedUrl) == "" {
		return false, nil
	}
	current, err := downloadPromptAudio(ctx, aws.ToString(out.PromptPresignedUrl))
	if err != nil {
		return false, fmt.Errorf("could not download the instance's audio: %w", err)
	}
	backedUp, err := cr.readSource(ctx, audioSource)
	if err != nil {
		return false, err
	}
	return bytes.Equal(current.data, backedUp), nil
}

// promptAudioURL is the S3 URI of the backup's audio object (s3://bucket/key), for Connect to read: only an S3 backup
// has one. Connect takes an S3Uri of up to 2,000 characters, more than one can have: S3 caps a bucket's name at 63
// characters and a key at 1,024 bytes.
func (cr *ConnectRestore) promptAudioURL(name, audioSource string) (string, error) {
	bucket, key, ok := s3Object(audioSource)
	if !ok {
		return "", fmt.Errorf("prompt %q: %w: restore it from the backup in S3 (or copy the backup there first)", name,
			errAudioNotInS3)
	}
	key, ok = cleanS3Key(key)
	if !ok {
		return "", fmt.Errorf("prompt %q: no object key in %s", name, audioSource)
	}
	return "s3://" + bucket + "/" + key, nil
}
