package connect_backup

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// Prompt audio fixtures. GetPromptFile's fake URL points at testAudioHost, which the fake transport below answers, so
// no test reaches the network. testSignature stands in for the presigned URL's signature: no error or log may hold it.
const (
	testAudioHost    = "prompts.example"
	testSignature    = "EXAMPLESIGNATURE0123456789"
	testAudioContent = "RIFF example prompt audio"
)

// testAudio is a prompt's audio as downloadPromptAudio gives it, for the writer tests
var testAudio = promptAudio{data: []byte(testAudioContent), extn: ".wav", contentType: "audio/wav"}

// roundTripFunc is an http.RoundTripper made from a function
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// testOtherAudio is another prompt's audio, which testAudioHost answers for testOtherAudioPath
const (
	testOtherAudio     = "RIFF another prompt's audio"
	testOtherAudioPath = "/other.wav"
	// testGoldenAudioPath answers with the golden backup's audio file as it is on disk: the newline the golden files
	// end in, and a Windows checkout's CRLF, included
	testGoldenAudioPath = "/golden.wav"
)

// fakeAudioServer answers testAudioHost with testAudioContent as audio/wav (testOtherAudio for testOtherAudioPath,
// and the golden file's bytes for testGoldenAudioPath). Any other host goes to the network as usual: the integration
// tests (awsintegration_test.go), built with these files, download real prompts' audio.
func fakeAudioServer(r *http.Request) (*http.Response, error) {
	if r.URL.Host != testAudioHost {
		return http.DefaultTransport.RoundTrip(r)
	}
	content := testAudioContent
	switch r.URL.Path {
	case testOtherAudioPath:
		content = testOtherAudio
	case testLogoPath: // a workspace's image (fakes_workspaces_test.go)
		content = testLogo
	case testGoldenAudioPath:
		data, err := os.ReadFile(filepath.Join(goldenBackup, "prompts", "example-prompt.wav"))
		if err != nil {
			return nil, err
		}
		content = string(data)
	}
	return &http.Response{
		StatusCode:    http.StatusOK,
		Header:        http.Header{"Content-Type": {"audio/wav"}},
		Body:          io.NopCloser(strings.NewReader(content)),
		ContentLength: int64(len(content)),
		Request:       r,
	}, nil
}

func init() {
	// Every test downloads prompt audio from the fake server; a test that needs another answer swaps the Transport
	// and puts this back
	promptAudioHTTP.Transport = roundTripFunc(fakeAudioServer)
}

// testPromptURL is GetPromptFile's answer for a prompt
func testPromptURL(id string) string {
	return "https://" + testAudioHost + "/" + id + ".wav?X-Amz-Expires=300&X-Amz-Signature=" + testSignature
}

func (f *fakeConnect) prompts() [][]types.PromptSummary {
	if f.promptPages != nil {
		return f.promptPages
	}
	return [][]types.PromptSummary{{{
		Id:   aws.String(testPromptID),
		Name: aws.String("example-prompt"),
	}}}
}

func (f *fakeConnect) ListPrompts(_ context.Context, in *connect.ListPromptsInput, _ ...func(*connect.Options)) (*connect.ListPromptsOutput, error) {
	if err := f.errs["ListPrompts"]; err != nil {
		return nil, err
	}
	page, next, err := pageOf(f.prompts(), in.NextToken)
	if err != nil {
		return nil, err
	}
	return &connect.ListPromptsOutput{PromptSummaryList: page, NextToken: next}, nil
}

// DescribePrompt describes the listed prompt with the ID asked for, with a description and ARN of its own
func (f *fakeConnect) DescribePrompt(_ context.Context, in *connect.DescribePromptInput, _ ...func(*connect.Options)) (*connect.DescribePromptOutput, error) {
	if err := f.errs["DescribePrompt"]; err != nil {
		return nil, err
	}
	for _, page := range f.prompts() {
		for _, p := range page {
			if aws.ToString(p.Id) == aws.ToString(in.PromptId) {
				description := aws.String("example prompt description")
				if f.promptDescription != nil {
					description = f.promptDescription
				}
				return &connect.DescribePromptOutput{Prompt: &types.Prompt{
					Description: description,
					Name:        p.Name,
					PromptARN:   aws.String(testInstanceArn + "/prompt/" + aws.ToString(p.Id)),
					PromptId:    p.Id,
					Tags:        f.promptTags,
				}}, nil
			}
		}
	}
	return nil, &types.ResourceNotFoundException{Message: aws.String("fake: no such prompt")}
}

func (f *fakeConnect) GetPromptFile(_ context.Context, in *connect.GetPromptFileInput, _ ...func(*connect.Options)) (*connect.GetPromptFileOutput, error) {
	if err := f.errs["GetPromptFile"]; err != nil {
		return nil, err
	}
	if f.promptAudioPath != "" {
		return &connect.GetPromptFileOutput{PromptPresignedUrl: aws.String("https://" + testAudioHost + f.promptAudioPath +
			"?X-Amz-Signature=" + testSignature)}, nil
	}
	return &connect.GetPromptFileOutput{PromptPresignedUrl: aws.String(testPromptURL(aws.ToString(in.PromptId)))}, nil
}

// testNewPromptID is the ID CreatePrompt gives the prompt it makes
const testNewPromptID = "00000000-0000-0000-0000-000000000019"

func (f *fakeConnect) CreatePrompt(_ context.Context, in *connect.CreatePromptInput, _ ...func(*connect.Options)) (*connect.CreatePromptOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["CreatePrompt"]; err != nil {
		return nil, err
	}
	return &connect.CreatePromptOutput{PromptId: aws.String(testNewPromptID)}, nil
}

func (f *fakeConnect) UpdatePrompt(_ context.Context, in *connect.UpdatePromptInput, _ ...func(*connect.Options)) (*connect.UpdatePromptOutput, error) {
	f.calls = append(f.calls, in)
	if err := f.errs["UpdatePrompt"]; err != nil {
		return nil, err
	}
	return &connect.UpdatePromptOutput{}, nil
}

// testAudioS3URI is the S3 URI a restore gives Connect for a backed-up audio object
func testAudioS3URI(bucket, key string) string {
	return "s3://" + bucket + "/" + key
}
