package connect_backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// withTransport answers prompt audio downloads with rt for the rest of the test
func withTransport(t *testing.T, rt roundTripFunc) {
	t.Helper()
	old := promptAudioHTTP.Transport
	promptAudioHTTP.Transport = rt
	t.Cleanup(func() { promptAudioHTTP.Transport = old })
}

// TestDownloadPromptAudio checks the audio comes back with the URL's extension and S3's content type
func TestDownloadPromptAudio(t *testing.T) {
	audio, err := downloadPromptAudio(context.Background(), testPromptURL(testPromptID))
	if err != nil {
		t.Fatal(err)
	}
	if string(audio.data) != testAudioContent || audio.extn != ".wav" || audio.contentType != "audio/wav" {
		t.Errorf("got %q %q %q", audio.data, audio.extn, audio.contentType)
	}
}

// TestDownloadPromptAudioFailures checks each way a download fails gives an error, and that none holds the presigned
// URL's signature: the URL is a credential
func TestDownloadPromptAudioFailures(t *testing.T) {
	tests := []struct {
		name string
		url  string
		rt   roundTripFunc
		want string // in the error
	}{
		{"network error quoting the URL", testPromptURL(testPromptID),
			func(r *http.Request) (*http.Response, error) {
				return nil, errors.New("connection reset fetching " + r.URL.String())
			}, "connection reset"},
		{"S3 refuses", testPromptURL(testPromptID),
			func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusForbidden, Request: r,
					Body: io.NopCloser(strings.NewReader("<Error>" + r.URL.RawQuery + "</Error>"))}, nil
			}, "HTTP status 403"},
		{"redirect not followed", testPromptURL(testPromptID),
			func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != testAudioHost {
					t.Errorf("the redirect was followed to %s", r.URL.Host)
				}
				return &http.Response{StatusCode: http.StatusFound, Request: r, Body: http.NoBody,
					Header: http.Header{"Location": {"https://elsewhere.example/?" + r.URL.RawQuery}}}, nil
			}, "HTTP status 302"},
		{"too big by its length", testPromptURL(testPromptID),
			func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Request: r, ContentLength: maxPromptAudio + 1,
					Body: http.NoBody}, nil
			}, "more than"},
		{"too big as it streams", testPromptURL(testPromptID),
			func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Request: r, ContentLength: -1,
					Body: io.NopCloser(bytes.NewReader(make([]byte, maxPromptAudio+1)))}, nil
			}, "more than"},
		{"not https", strings.Replace(testPromptURL(testPromptID), "https:", "http:", 1),
			func(r *http.Request) (*http.Response, error) {
				t.Error("an http URL was fetched")
				return nil, errors.New("fetched")
			}, "isn't an https URL"},
		{"not a URL", "https://" + testAudioHost + "/%zz?X-Amz-Signature=" + testSignature,
			func(r *http.Request) (*http.Response, error) {
				t.Error("a bad URL was fetched")
				return nil, errors.New("fetched")
			}, "isn't an https URL"},
	}
	old := maxPromptAudio
	maxPromptAudio = 1024
	t.Cleanup(func() { maxPromptAudio = old })
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withTransport(t, tt.rt)
			_, err := downloadPromptAudio(context.Background(), tt.url)
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q doesn't say %q", err, tt.want)
			}
			if strings.Contains(err.Error(), testSignature) {
				t.Errorf("error %q holds the presigned URL's signature", err)
			}
		})
	}
}

// TestDownloadPromptAudioCancelled checks a cancelled backup stops a download, without the URL in the error
func TestDownloadPromptAudioCancelled(t *testing.T) {
	withTransport(t, func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := downloadPromptAudio(ctx, testPromptURL(testPromptID))
	if err == nil || strings.Contains(err.Error(), testSignature) {
		t.Errorf("error %v: want one without the signature", err)
	}
}

func TestAudioType(t *testing.T) {
	tests := []struct {
		path, header      string
		extn, contentType string
	}{
		{"/connect/prompts/a.wav", "audio/wav", ".wav", "audio/wav"},
		{"/connect/prompts/a.WAV", "audio/x-wav", ".wav", "audio/x-wav"},
		{"/connect/prompts/a", "audio/x-wav", ".wav", "audio/x-wav"},
		{"/connect/prompts/a", "audio/mpeg", ".mp3", "audio/mpeg"},
		{"/connect/prompts/a", "binary/octet-stream", ".bin", "binary/octet-stream"},
		{"/connect/prompts/a", "", ".bin", "application/octet-stream"},
		{"/connect/prompts/a.flac2", "audio/wav", ".wav", "audio/wav"}, // longer than ".json"
		{"/connect/prompts/a.json", "audio/wav", ".wav", "audio/wav"},
		{"/connect/prompts/a.w/v", "audio/wav", ".wav", "audio/wav"},
		{"/connect/prompts/a.has space", "", ".bin", "application/octet-stream"},
		{"/connect/prompts/a.wav", "not a type", ".wav", ""}, // the extension's type, whatever the OS calls it
	}
	for _, tt := range tests {
		extn, contentType := audioType(tt.path, tt.header)
		if extn != tt.extn || (tt.contentType != "" && contentType != tt.contentType) || contentType == "" {
			t.Errorf("audioType(%q, %q) = %q, %q, want %q, %q", tt.path, tt.header, extn, contentType, tt.extn, tt.contentType)
		}
	}
}

// TestBackupPromptAudioFailureKeepsURLOut checks a failed download is returned and counted, the prompt's JSON is still
// written, and neither the error nor the log holds the presigned URL's signature
func TestBackupPromptAudioFailureKeepsURLOut(t *testing.T) {
	withTransport(t, func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("refused " + r.URL.String())
	})
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	out := t.TempDir()
	cb := ConnectBackup{
		Svc:             &fakeConnect{},
		TheWriter:       &FileWriter{BasePath: out},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
		tally:           newTally(),
	}
	err := cb.Backup(context.Background())
	if err == nil || !strings.Contains(err.Error(), `download prompt "example-prompt"'s audio`) {
		t.Fatalf("Backup() = %v, want the failed download", err)
	}
	if strings.Contains(err.Error(), testSignature) || strings.Contains(logs.String(), testSignature) {
		t.Errorf("the signature leaked\nerror: %v\nlog: %s", err, logs.String())
	}
	if cb.tally.failed[PromptAudio] != 1 || cb.tally.written[Prompts] != 1 {
		t.Errorf("prompt audio failed %d, prompts written %d, want 1 and 1", cb.tally.failed[PromptAudio], cb.tally.written[Prompts])
	}
	if _, err := os.Stat(filepath.Join(out, testInstanceID, "prompts", "example-prompt.json")); err != nil {
		t.Errorf("the prompt's JSON: %v", err)
	}
}

// TestBackupPromptsToS3 checks the prompt's JSON and audio land next to each other, the audio with its content type
func TestBackupPromptsToS3(t *testing.T) {
	dest, err := url.Parse("s3://" + testBucket + "/prefix")
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeS3()
	s3w := &S3Writer{Destination: *dest, S3Client: fake}
	if err := s3w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	cb := ConnectBackup{Svc: &fakeConnect{}, TheWriter: s3w, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if err := cb.backupPrompts(context.Background()); err != nil {
		t.Fatal(err)
	}
	prefix := "prefix/" + testInstanceID + "/prompts/"
	if want := []string{prefix + "example-prompt.json", prefix + "example-prompt.wav"}; !slices.Equal(fake.keys(), want) {
		t.Fatalf("keys = %q, want %q", fake.keys(), want)
	}
	if got := aws.ToString(fake.puts[1].ContentType); got != "audio/wav" {
		t.Errorf("audio content type = %q, want audio/wav", got)
	}
	if got := string(fake.objects[testBucket+"\x00"+prefix+"example-prompt.wav"]); got != testAudioContent {
		t.Errorf("audio = %q, want %q", got, testAudioContent)
	}

	// The same audio again isn't put again (a versioned bucket would keep every copy); the JSON is
	if err := cb.backupPrompts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []string{prefix + "example-prompt.json", prefix + "example-prompt.wav", prefix + "example-prompt.json"}; !slices.Equal(fake.keys(), want) {
		t.Errorf("after an unchanged run, keys = %q, want %q", fake.keys(), want)
	}

	// Changed audio is put
	withTransport(t, func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Request: r, Header: http.Header{"Content-Type": {"audio/wav"}},
			Body: io.NopCloser(strings.NewReader("RIFF changed audio"))}, nil
	})
	if err := cb.backupPrompts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := string(fake.objects[testBucket+"\x00"+prefix+"example-prompt.wav"]); got != "RIFF changed audio" {
		t.Errorf("after a change, audio = %q, want the new audio", got)
	}
}

// TestBackupPromptsToStdout checks a backup to stdout writes the prompts' JSON and asks for no audio
func TestBackupPromptsToStdout(t *testing.T) {
	cb := ConnectBackup{
		Svc:             failing("GetPromptFile", errBoom),
		TheWriter:       &StdoutWriter{},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)},
	}
	if err := cb.backupPrompts(context.Background()); err != nil {
		t.Errorf("backupPrompts() = %v: GetPromptFile was called", err)
	}
}

// TestSafeNameKeepsExtension checks a prompt's audio is named as its JSON is, with its own extension, long names too
func TestSafeNameKeepsExtension(t *testing.T) {
	// 250 and 251 bytes are either side of the cut for ".json", 300 well over it
	for _, name := range []string{"example-prompt", "Sales/Support", strings.Repeat("x", 250), strings.Repeat("x", 251),
		strings.Repeat("x", 300), strings.Repeat("é", 200)} {
		jsonName, audioName := safeFileName(name), safeName(name, ".wav")
		if strings.TrimSuffix(jsonName, jsonExtn) != strings.TrimSuffix(audioName, ".wav") {
			t.Errorf("%q: %q and %q differ before the extension", name, jsonName, audioName)
		}
		if safeName(name, jsonExtn) != jsonName {
			t.Errorf("%q: safeName with .json = %q, safeFileName = %q", name, safeName(name, jsonExtn), jsonName)
		}
		if len(audioName) > maxFileName {
			t.Errorf("%q: %q is longer than %d bytes", name, audioName, maxFileName)
		}
	}
}

// testPromptKey is the backed-up prompt's JSON in the S3 backup the prompt restore tests read
const testPromptKey = "prefix/" + testInstanceID + "/prompts/example-prompt"

// backUpPrompt backs the default fake's prompt up, to a folder or to the fake bucket (s3 not nil), and returns the
// source to restore it from
func backUpPrompt(t *testing.T, s3Fake *fakeS3) string {
	t.Helper()
	cb := ConnectBackup{Svc: &fakeConnect{}, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if s3Fake == nil {
		dir := t.TempDir()
		fw := &FileWriter{BasePath: dir}
		if err := fw.init(testInstanceID); err != nil {
			t.Fatal(err)
		}
		cb.TheWriter = fw
		if err := cb.backupPrompts(context.Background()); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(dir, testInstanceID, "prompts", "example-prompt.json")
	}
	dest, err := url.Parse("s3://" + testBucket + "/prefix")
	if err != nil {
		t.Fatal(err)
	}
	s3w := &S3Writer{Destination: *dest, S3Client: s3Fake}
	if err := s3w.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	cb.TheWriter = s3w
	if err := cb.backupPrompts(context.Background()); err != nil {
		t.Fatal(err)
	}
	return "s3://" + testBucket + "/" + testPromptKey + ".json"
}

// restorePromptInto restores source into dst, with the fake bucket, and returns the error
func restorePromptInto(dst *fakeConnect, source, newName string, s3Fake *fakeS3, out io.Writer) error {
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Prompts,
		NewName: newName, ConnectSvc: dst, DryRun: out != nil, Out: out}
	if s3Fake != nil {
		cr.S3Svc = s3Fake
	}
	return cr.Restore(context.Background())
}

// TestRestorePromptUnchanged restores a prompt over one with the same name, description and audio: nothing is written
func TestRestorePromptUnchanged(t *testing.T) {
	for _, s3Fake := range []*fakeS3{nil, newFakeS3()} {
		source := backUpPrompt(t, s3Fake)
		dst := &fakeConnect{}
		if err := restorePromptInto(dst, source, "", s3Fake, nil); err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		if len(dst.calls) != 0 {
			t.Errorf("%s: calls %s, want none", source, describeCalls(dst.calls))
		}
	}
}

// TestRestorePromptAudio restores a prompt whose audio has changed from an S3 backup: Connect is given the S3 URI of
// the backed-up audio, and nothing else that matches is sent
func TestRestorePromptAudio(t *testing.T) {
	s3Fake := newFakeS3()
	source := backUpPrompt(t, s3Fake)
	dst := &fakeConnect{promptAudioPath: testOtherAudioPath, promptDescription: aws.String("changed since")}
	if err := restorePromptInto(dst, source, "", s3Fake, nil); err != nil {
		t.Fatal(err)
	}
	want := []any{&connect.UpdatePromptInput{InstanceId: aws.String(testInstanceID), PromptId: aws.String(testPromptID),
		Description: aws.String("example prompt description"),
		S3Uri:       aws.String(testAudioS3URI(testBucket, testPromptKey+".wav"))}}
	if !reflect.DeepEqual(dst.calls, want) {
		t.Errorf("calls %s, want %s", describeCalls(dst.calls), describeCalls(want))
	}
}

// TestRestorePromptCreate makes a new prompt from an S3 backup, with its audio
func TestRestorePromptCreate(t *testing.T) {
	s3Fake := newFakeS3()
	source := backUpPrompt(t, s3Fake)
	dst := &fakeConnect{}
	if err := restorePromptInto(dst, source, "example-copy", s3Fake, nil); err != nil {
		t.Fatal(err)
	}
	want := []any{&connect.CreatePromptInput{InstanceId: aws.String(testInstanceID), Name: aws.String("example-copy"),
		Description: aws.String("example prompt description"),
		S3Uri:       aws.String(testAudioS3URI(testBucket, testPromptKey+".wav"))}}
	if !reflect.DeepEqual(dst.calls, want) {
		t.Errorf("calls %s, want %s", describeCalls(dst.calls), describeCalls(want))
	}
}

// TestRestorePromptAudioNotInS3 refuses audio that has to be written from a local backup, writing nothing: Connect
// reads prompt audio only from S3
func TestRestorePromptAudioNotInS3(t *testing.T) {
	source := backUpPrompt(t, nil)
	for _, newName := range []string{"", "example-copy"} {
		dst := &fakeConnect{promptAudioPath: testOtherAudioPath}
		err := restorePromptInto(dst, source, newName, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "from the backup in S3") {
			t.Errorf("--create %q: Restore() = %v, want it to ask for the backup in S3", newName, err)
		}
		if len(dst.calls) != 0 {
			t.Errorf("--create %q: calls %s, want none", newName, describeCalls(dst.calls))
		}
	}
}

// TestRestorePromptNoAudio refuses a prompt file with no audio beside it, before any call
func TestRestorePromptNoAudio(t *testing.T) {
	source := backUpPrompt(t, nil)
	if err := os.Remove(strings.TrimSuffix(source, ".json") + ".wav"); err != nil {
		t.Fatal(err)
	}
	dst := &fakeConnect{}
	err := restorePromptInto(dst, source, "", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "no audio beside") {
		t.Errorf("Restore() = %v, want it to say there's no audio", err)
	}
	if len(dst.calls) != 0 {
		t.Errorf("calls %s, want none", describeCalls(dst.calls))
	}
}

// TestRestorePromptDryRun prints the update a prompt's changed audio needs, with the backup's S3 URI, and writes
// nothing
func TestRestorePromptDryRun(t *testing.T) {
	s3Fake := newFakeS3()
	source := backUpPrompt(t, s3Fake)
	var out bytes.Buffer
	dst := &fakeConnect{promptAudioPath: testOtherAudioPath}
	if err := restorePromptInto(dst, source, "", s3Fake, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "would call UpdatePrompt") ||
		!strings.Contains(out.String(), testAudioS3URI(testBucket, testPromptKey+".wav")) {
		t.Errorf("dry run doesn't show the update with the audio's S3 URI:\n%s", out.String())
	}
	if len(dst.calls) != 0 {
		t.Errorf("a dry run wrote %s", describeCalls(dst.calls))
	}
}

// listRecorder is the fake bucket store, recording the prefix of each list
type listRecorder struct {
	*fakeS3
	prefixes []string
}

func (l *listRecorder) ListObjectsV2(ctx context.Context, in *s3.ListObjectsV2Input, opts ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	l.prefixes = append(l.prefixes, aws.ToString(in.Prefix))
	return l.fakeS3.ListObjectsV2(ctx, in, opts...)
}

// TestRestorePromptListsItsOwnFiles checks a prompt's restore from S3 lists only the files named for the prompt, not
// the whole folder, and takes no other prompt's audio
func TestRestorePromptListsItsOwnFiles(t *testing.T) {
	s3Fake := &listRecorder{fakeS3: newFakeS3()}
	source := backUpPrompt(t, s3Fake.fakeS3)
	s3Fake.objects[testBucket+"\x00"+testPromptKey+"-2.wav"] = []byte("RIFF another prompt")
	dst := &fakeConnect{}
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: source, Element: Prompts,
		NewName: "example-copy", ConnectSvc: dst, S3Svc: s3Fake}
	if err := cr.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []string{testPromptKey + "."}; !slices.Equal(s3Fake.prefixes, want) {
		t.Errorf("listed %q, want %q", s3Fake.prefixes, want)
	}
	if in := dst.calls[0].(*connect.CreatePromptInput); aws.ToString(in.S3Uri) != testAudioS3URI(testBucket, testPromptKey+".wav") {
		t.Errorf("made with audio %s, want the prompt's own", aws.ToString(in.S3Uri))
	}
}

// noPrompts is the fake instance without its prompt
type noPrompts struct{ *fakeConnect }

func (noPrompts) ListPrompts(context.Context, *connect.ListPromptsInput, ...func(*connect.Options)) (*connect.ListPromptsOutput, error) {
	return &connect.ListPromptsOutput{}, nil
}

// DescribePrompt describes the prompt the restore made
func (noPrompts) DescribePrompt(_ context.Context, in *connect.DescribePromptInput, _ ...func(*connect.Options)) (*connect.DescribePromptOutput, error) {
	return &connect.DescribePromptOutput{Prompt: &types.Prompt{PromptId: in.PromptId, Name: aws.String("made")}}, nil
}

func (noPrompts) GetPromptFile(context.Context, *connect.GetPromptFileInput, ...func(*connect.Options)) (*connect.GetPromptFileOutput, error) {
	return &connect.GetPromptFileOutput{}, nil // no audio
}

// TestRestorePromptMadeNow checks a prompt restore --all --create-missing has just made isn't restored again in place
// from the file it was made from, in a dry run too, and is from another file of the same prompt (its file from under
// another name)
func TestRestorePromptMadeNow(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		for _, renamed := range []bool{false, true} {
			s3Fake := newFakeS3()
			backUpPrompt(t, s3Fake)
			key := testBucket + "\x00" + testPromptKey
			want := []string{"CreatePrompt"}
			if renamed {
				s3Fake.objects[key+"-renamed.json"] = bytes.ReplaceAll(s3Fake.objects[key+".json"], []byte(`"example-prompt"`),
					[]byte(`"example-prompt-renamed"`))
				s3Fake.objects[key+"-renamed.wav"] = s3Fake.objects[key+".wav"]
				want = append(want, "UpdatePrompt")
			}
			dst := &fakeConnect{}
			var out bytes.Buffer
			cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: noPrompts{dst}, S3Svc: s3Fake,
				Source: "s3://" + testBucket + "/prefix/" + testInstanceID, CreateMissing: true, all: true, DryRun: dryRun,
				Out: &out}
			if err := cr.backupStep(context.Background(), cr.mapper(aws.String(testInstanceArn)),
				backupStep{element: Prompts, create: true, restore: true}); err != nil {
				t.Fatalf("dry run %v, renamed %v: %v", dryRun, renamed, err)
			}
			var got []string
			for _, c := range dst.calls {
				got = append(got, strings.TrimSuffix(reflect.TypeOf(c).Elem().Name(), "Input"))
			}
			if dryRun {
				for _, line := range strings.Split(out.String(), "\n") {
					if _, call, ok := strings.Cut(line, "would call "); ok {
						got = append(got, strings.Fields(call)[0])
					}
				}
			}
			// Tags are put back on the prompt restored in place too
			got = slices.DeleteFunc(got, func(name string) bool { return name == "TagResource" })
			if !slices.Equal(got, want) {
				t.Errorf("dry run %v, renamed %v: calls %q, want %q", dryRun, renamed, got, want)
			}
		}
	}
}
