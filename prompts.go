package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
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
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Prompt audio is downloaded from the presigned URL GetPromptFile gives. That URL is a credential (anyone holding it
// can fetch the audio until it expires), so it never goes into a log line or an error: a failed download says only
// the HTTP status or the network error's cause, with the URL taken out. promptAudioTimeout caps one download, from
// the request to the last byte; downloads run one at a time, so a backup with many slow ones can outlast a Lambda's
// timeout (the template's is 300 s), and the timeout is then the one to raise.
const promptAudioTimeout = 2 * time.Minute

// maxPromptAudio caps one prompt's audio, in bytes: Connect takes prompt files up to 50 MB. Tests lower it.
var maxPromptAudio int64 = 50 << 20

// promptAudioHTTP downloads prompt audio. It follows no redirects: a presigned S3 URL answers itself, and a redirect's
// error would carry the URL. Tests replace its Transport.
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
// StdoutWriter isn't, so a backup to stdout writes the prompts' JSON only and downloads no audio.
type audioWriter interface {
	writePromptAudio(name string, audio promptAudio) error
}

// backupPrompts describes every prompt and writes each to its own file, with its audio next to it when the writer
// keeps audio
func (cb ConnectBackup) backupPrompts(ctx context.Context) error {
	log.Println("Backing up Prompts")
	aw, keepsAudio := cb.TheWriter.(audioWriter)
	if !keepsAudio {
		log.Println("Prompt audio isn't written to stdout: only the prompts' JSON is")
	}
	var errs []error
	err := eachPage(ctx, connect.NewListPromptsPaginator(cb.Svc, &connect.ListPromptsInput{
		InstanceId: cb.ConnectInstance.Id,
	}), func(output *connect.ListPromptsOutput) {
		for _, v := range output.PromptSummaryList {
			errs = append(errs, cb.backupPrompt(ctx, v, aw))
		}
	})
	if err != nil {
		errs = append(errs, cb.done(Prompts, wrapf(err, "list prompts")))
	}
	return errors.Join(errs...)
}

// backupPrompt writes one prompt's description, then its audio when aw isn't nil
func (cb ConnectBackup) backupPrompt(ctx context.Context, v types.PromptSummary, aw audioWriter) error {
	name := aws.ToString(v.Name)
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
	if err := cb.done(Prompts, wrapf(cb.TheWriter.write(*result.Prompt), "write prompt %q", name)); err != nil || aw == nil {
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
	return cb.done(PromptAudio, wrapf(aw.writePromptAudio(name, audio), "write prompt %q's audio", name))
}

// downloadPromptAudio fetches the audio at presigned, a GetPromptFile URL. No error it returns holds the URL.
func downloadPromptAudio(ctx context.Context, presigned string) (promptAudio, error) {
	u, err := url.Parse(presigned)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		// url.Parse's error quotes the URL, so it isn't passed on
		return promptAudio{}, errors.New("the presigned URL from Connect isn't an https URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return promptAudio{}, redact(err, presigned)
	}
	resp, err := promptAudioHTTP.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // its message quotes the URL
		}
		return promptAudio{}, redact(err, presigned)
	}
	defer func() { _ = resp.Body.Close() }()

	// S3's error body names the bucket and key and may echo the request, so only the status is kept
	if resp.StatusCode != http.StatusOK {
		return promptAudio{}, fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	if resp.ContentLength > maxPromptAudio {
		return promptAudio{}, fmt.Errorf("%d bytes, more than the %d a prompt can be", resp.ContentLength, maxPromptAudio)
	}
	// A known length sizes the buffer once: growing it by doubling would take up to three times the audio (a Lambda's
	// memory). ReadFrom wants bytes.MinRead free before each read, so that's added, or the last read would grow it.
	var buf bytes.Buffer
	if resp.ContentLength > 0 {
		buf.Grow(int(resp.ContentLength) + bytes.MinRead)
	}
	if _, err := buf.ReadFrom(io.LimitReader(resp.Body, maxPromptAudio+1)); err != nil {
		return promptAudio{}, redact(err, presigned)
	}
	data := buf.Bytes()
	if int64(len(data)) > maxPromptAudio {
		return promptAudio{}, fmt.Errorf("more than the %d bytes a prompt can be", maxPromptAudio)
	}
	extn, contentType := audioType(u.Path, resp.Header.Get("Content-Type"))
	return promptAudio{data: data, extn: extn, contentType: contentType}, nil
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
var errAudioNotInS3 = errors.New("Connect reads prompt audio only from S3")

// errNoPromptAudio is returned, wrapped, for a prompt file with no audio beside it (its backup couldn't download it,
// or wrote to stdout): restore --all skips the prompt and goes on, as for errAudioNotInS3
var errNoPromptAudio = errors.New("no audio beside the prompt's file")

// promptAudioSkippable reports whether err is a prompt's audio restore --all passes over, going on without the prompt
func promptAudioSkippable(err error) bool {
	return errors.Is(err, errAudioNotInS3) || errors.Is(err, errNoPromptAudio)
}

// promptAudioURLExpiry is how long the presigned URL a restore gives Connect for a prompt's audio lasts: Connect reads
// it during the create or update call
const promptAudioURLExpiry = 15 * time.Minute

// S3PresignAPI presigns S3 requests: *s3.PresignClient is one, tests use a fake
type S3PresignAPI interface {
	PresignGetObject(ctx context.Context, params *s3.GetObjectInput, optFns ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error)
}

// s3Presigner returns the presigner for a prompt's audio: S3Presign when set, otherwise one over the S3 client
func (cr *ConnectRestore) s3Presigner() S3PresignAPI {
	if cr.S3Presign != nil {
		return cr.S3Presign
	}
	if c, ok := cr.s3API().(*s3.Client); ok {
		return s3.NewPresignClient(c)
	}
	return s3.NewPresignClient(s3.NewFromConfig(cr.Config))
}

// restorePrompt restores a prompt file and its audio, the file beside it with the same name (prompts/<name>.wav). In
// place, the prompt and its audio are read first, and UpdatePrompt sends only what differs: the name, the description
// (when the backup holds one) and the audio, so a prompt that matches the backup isn't written at all. With --create,
// a new prompt is made with the backup's audio. Connect takes the audio from S3 (CreatePrompt and UpdatePrompt read
// an S3 URI or a presigned URL), so the audio is given as a presigned URL of the backup's own object: audio that has
// to be written can be restored only from a backup in S3, and from a local one the restore is refused, before any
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
		uri, err := cr.promptAudioURL(ctx, name, audioSource)
		if err != nil {
			return err
		}
		created, err := svc.CreatePrompt(ctx, &connect.CreatePromptInput{
			InstanceId: cr.ConnectInstanceId, Name: aws.String(cr.NewName), Description: p.Description,
			S3Uri: aws.String(uri), Tags: restoredTags(p.Tags),
		})
		if err != nil {
			return fmt.Errorf("could not create prompt %q: %w", cr.NewName, redact(err, uri))
		}
		m.made(Prompts, objectRef{id: *p.PromptId, name: cr.NewName, own: cr.NewName}, created.PromptId)
		return nil
	}

	id, err := m.objectID(ctx, Prompts, p.PromptId, name)
	if err != nil {
		return err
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
		if uri, err = cr.promptAudioURL(ctx, name, audioSource); err != nil {
			return err
		}
		update.S3Uri, changed = aws.String(uri), true
	}
	if changed {
		if _, err := svc.UpdatePrompt(ctx, update); err != nil {
			if uri != "" {
				err = redact(err, uri)
			}
			return fmt.Errorf("could not update prompt %q: %w", name, err)
		}
	}
	return cr.restoreTags(ctx, svc, p.PromptARN, id, p.Tags)
}

// promptAudioSource finds the prompt's audio beside cr.Source: the one file in its folder named as the JSON is, with
// an audio extension (audioExtn) in place of ".json"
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
	files, err := cr.listFiles(ctx, folder)
	if err != nil {
		return "", fmt.Errorf("could not list %s for the prompt's audio: %w", folder, err)
	}
	var found []string
	for _, f := range files {
		rest, ok := strings.CutPrefix(f, stem)
		if ok && rest != jsonExtn && audioExtn.MatchString(rest) {
			found = append(found, f)
		}
	}
	// Audio saved once with another extension (an unknown content type's) stays beside the .wav: the .wav is the one
	if len(found) > 1 && slices.Contains(found, stem+".wav") {
		found = []string{stem + ".wav"}
	}
	switch len(found) {
	case 1:
		return joinSource(folder, found[0]), nil
	case 0:
		return "", fmt.Errorf("%w: %s (%s.wav): a backup to stdout, or by a version before v0.6.0, holds none, and "+
			"one whose audio download failed holds the prompt's file alone", errNoPromptAudio, cr.Source, stem)
	default:
		return "", fmt.Errorf("more than one audio file beside %s: %q; delete the ones that aren't the prompt's", cr.Source, found)
	}
}

// listFiles lists the names of the files in a backup folder (or s3:// prefix), without the folder
func (cr *ConnectRestore) listFiles(ctx context.Context, folder string) ([]string, error) {
	var names []string
	if bucket, key, ok := s3Object(folder); ok {
		prefix, _ := cleanS3Key(key + "/")
		p := s3.NewListObjectsV2Paginator(cr.s3API(), &s3.ListObjectsV2Input{
			Bucket: aws.String(bucket), Prefix: aws.String(prefix), Delimiter: aws.String("/"),
		})
		for p.HasMorePages() {
			page, err := p.NextPage(ctx)
			if err != nil {
				return nil, err
			}
			for _, o := range page.Contents {
				names = append(names, strings.TrimPrefix(aws.ToString(o.Key), prefix))
			}
		}
		return names, nil
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// samePromptAudio reports whether the prompt id's audio in the instance is the backup's, byte for byte. A prompt with
// no audio to download (one a dry run would have made) differs.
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

// promptAudioURL is a presigned URL of the backup's audio object, for Connect to read: only an S3 backup has one
func (cr *ConnectRestore) promptAudioURL(ctx context.Context, name, audioSource string) (string, error) {
	bucket, key, ok := s3Object(audioSource)
	if !ok {
		return "", fmt.Errorf("prompt %q: %w, so its audio can be written only from the backup in S3 (or copy the "+
			"backup there first)", name, errAudioNotInS3)
	}
	key, ok = cleanS3Key(key)
	if !ok {
		return "", fmt.Errorf("prompt %q: no object key in %s", name, audioSource)
	}
	in := &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}
	req, err := cr.s3Presigner().PresignGetObject(ctx, in, s3.WithPresignExpires(promptAudioURLExpiry))
	if err != nil {
		return "", fmt.Errorf("prompt %q: could not presign its audio %s: %w", name, audioSource, err)
	}
	return req.URL, nil
}
