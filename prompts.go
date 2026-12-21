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
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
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
