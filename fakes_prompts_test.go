package connect_backup

import (
	"context"
	"io"
	"net/http"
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

// fakeAudioServer answers testAudioHost with testAudioContent as audio/wav. Any other host goes to the network as
// usual: the integration tests (awsintegration_test.go), built with these files, download real prompts' audio.
func fakeAudioServer(r *http.Request) (*http.Response, error) {
	if r.URL.Host != testAudioHost {
		return http.DefaultTransport.RoundTrip(r)
	}
	return &http.Response{
		StatusCode:    http.StatusOK,
		Header:        http.Header{"Content-Type": {"audio/wav"}},
		Body:          io.NopCloser(strings.NewReader(testAudioContent)),
		ContentLength: int64(len(testAudioContent)),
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
				return &connect.DescribePromptOutput{Prompt: &types.Prompt{
					Description: aws.String("example prompt description"),
					Name:        p.Name,
					PromptARN:   aws.String(testInstanceArn + "/prompt/" + aws.ToString(p.Id)),
					PromptId:    p.Id,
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
	return &connect.GetPromptFileOutput{PromptPresignedUrl: aws.String(testPromptURL(aws.ToString(in.PromptId)))}, nil
}
