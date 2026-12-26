package connect_backup

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// TestBackupWorkspacesReadBack reads each workspace's file back: the pages and associations of every page, the images'
// bytes, whether Connect gave a link or the data, and empty lists, not none, for a workspace with nothing. Neither the
// link's signature nor the user's name is in the file or the log, and one search does for every workspace.
func TestBackupWorkspacesReadBack(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	svc := &fakeConnect{}
	out, cb, err := backupFake(t, svc)
	if err != nil {
		t.Fatal(err)
	}
	checkNewer(t, out, cb, Workspaces, nil, len(testWorkspaces()), 0, 0)
	if svc.workspaceSearches != 2 {
		t.Errorf("%d searches for associations, want one of two pages", svc.workspaceSearches)
	}

	var got workspaceBackup
	readBackup(t, out, Workspaces, "example-workspace", &got)
	if aws.ToString(got.Id) != testWorkspaceID || len(got.Pages) != 2 || len(got.Associations) != 2 || len(got.Media) != 2 {
		t.Fatalf("read back %+v", got)
	}
	if string(got.Media[0].Data) != testLogo || string(got.Media[1].Data) != testFavicon {
		t.Errorf("images read back as %q and %q", got.Media[0].Data, got.Media[1].Data)
	}
	if aws.ToString(got.Associations[0].ResourceId) != testUserID || aws.ToString(got.Associations[1].ResourceType) != "ROUTING_PROFILE" {
		t.Errorf("associations read back as %+v", got.Associations)
	}
	if logo := got.Theme.Light.Images.Logo; aws.ToString(logo.Default) != "https://"+testAudioHost+testLogoPath || aws.ToString(logo.Favicon) != "favicon" {
		t.Errorf("the theme's images read back as %q and %q", aws.ToString(logo.Default), aws.ToString(logo.Favicon))
	}
	file, err := os.ReadFile(filepath.Join(out, testInstanceID, string(Workspaces), "example-workspace.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{testSignature, testAssignedUser} {
		if strings.Contains(string(file), secret) || strings.Contains(logs.String(), secret) {
			t.Errorf("%s is in the file or the log", secret)
		}
	}

	var empty workspaceBackup
	readBackup(t, out, Workspaces, "example-empty-workspace", &empty)
	if empty.Pages == nil || empty.Associations == nil || empty.Media == nil {
		t.Errorf("the empty workspace read back as %+v", empty)
	}
}

// TestBackupWorkspacePartFails checks a workspace part of which can't be read is written without it, not with none, and
// counted as failed (TestIncompleteItemKeepsLastFile checks the last backup's file is kept), and that one deleted
// meanwhile is skipped, but not one that's still there
func TestBackupWorkspacePartFails(t *testing.T) {
	n := len(testWorkspaces())
	for method, missing := range map[string]func(workspaceBackup) bool{
		"ListWorkspacePages":          func(b workspaceBackup) bool { return b.Pages == nil && b.Media != nil && b.Associations != nil },
		"ListWorkspaceMedia":          func(b workspaceBackup) bool { return b.Pages != nil && b.Media == nil && b.Associations != nil },
		"SearchWorkspaceAssociations": func(b workspaceBackup) bool { return b.Pages != nil && b.Media != nil && b.Associations == nil },
	} {
		t.Run(method, func(t *testing.T) {
			out, cb, err := backupFake(t, failing(method, errBoom))
			if !errors.Is(err, errBoom) {
				t.Errorf("Backup() = %v, want %v", err, errBoom)
			}
			checkNewer(t, out, cb, Workspaces, nil, 0, n, 0)
			var got workspaceBackup
			readBackup(t, out, Workspaces, "example-workspace", &got)
			if !missing(got) {
				t.Errorf("read back %+v, want what failed alone left out", got)
			}
		})
	}
	gone := &types.ResourceNotFoundException{Message: aws.String("not found")}
	for _, method := range []string{"ListWorkspacePages", "ListWorkspaceMedia"} {
		t.Run(method+" deleted", func(t *testing.T) {
			out, cb, err := backupFake(t, &fakeConnect{errs: map[string]error{method: gone, "DescribeWorkspace again": gone}})
			if err != nil {
				t.Errorf("Backup() = %v, want nil: the workspaces are skipped", err)
			}
			checkNewer(t, out, cb, Workspaces, []string{"workspaces/"}, 0, 0, n)
			out, cb, err = backupFake(t, failing(method, gone))
			if !errors.Is(err, gone) {
				t.Errorf("Backup() = %v, want %v: the workspaces are still there", err, gone)
			}
			checkNewer(t, out, cb, Workspaces, nil, 0, n, 0)
		})
	}
	// The search isn't about one workspace, so finding nothing there isn't a deleted one
	_, cb, err := backupFake(t, failing("SearchWorkspaceAssociations", gone))
	if err == nil || cb.tally.failed[Workspaces] != n {
		t.Errorf("Backup() = %v, %d failed, want the search's error and %d", err, cb.tally.failed[Workspaces], n)
	}
}

// TestBackupWorkspaceAssociationUnnamed checks an association that names no workspace is a failure: a workspace written
// without it would look unassigned
func TestBackupWorkspaceAssociationUnnamed(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{noWorkspaceInAssociation: true})
	if err == nil || !strings.Contains(err.Error(), "an association names no workspace") {
		t.Errorf("Backup() = %v, want the unnamed workspace", err)
	}
	checkNewer(t, out, cb, Workspaces, nil, 0, len(testWorkspaces()), 0)
}

// TestBackupWorkspaceImageUnread checks a workspace with an image that can't be read is a failure that names the image
// by its type alone
func TestBackupWorkspaceImageUnread(t *testing.T) {
	out, cb, err := backupFake(t, &fakeConnect{workspaceMedia: []types.MediaItem{
		{Source: aws.String("not base64 " + testSignature), Type: types.MediaTypeImageLogoDarkFavicon}}})
	if err == nil || !strings.Contains(err.Error(), string(types.MediaTypeImageLogoDarkFavicon)) || strings.Contains(err.Error(), testSignature) {
		t.Errorf("Backup() = %v, want the image's type and not its source", err)
	}
	checkNewer(t, out, cb, Workspaces, nil, 1, 1, 0)
}

// TestReadMediaNoSource checks an image Connect lists without a source is kept by its type
func TestReadMediaNoSource(t *testing.T) {
	got, err := readMedia(context.Background(), []types.MediaItem{{Type: types.MediaTypeImageLogoDarkFavicon}})
	if err != nil || len(got) != 1 || got[0].Type != types.MediaTypeImageLogoDarkFavicon || got[0].Data != nil {
		t.Errorf("readMedia() = %+v, %v", got, err)
	}
}

// TestMediaBytes checks each form a source can take, that a download is capped and must be an image, and that no error
// holds the source
func TestMediaBytes(t *testing.T) {
	old := maxWorkspaceMedia
	maxWorkspaceMedia = 20
	t.Cleanup(func() { maxWorkspaceMedia = old })
	answer := func(status int, contentType, body string) roundTripFunc {
		return func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {contentType}},
				Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1, Request: r}, nil
		}
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(testLogo))
	for name, tt := range map[string]struct {
		source  string
		answer  roundTripFunc
		wantErr string // in the error; "" for the logo's bytes
	}{
		"base64":        {source: encoded},
		"data URL":      {source: "data:image/png;base64," + encoded},
		"link":          {source: testLogoURL, answer: answer(http.StatusOK, "image/png", testLogo)},
		"text data URL": {source: "data:text/plain," + testSignature, wantErr: "isn't base64"},
		"SVG data URL":  {source: `data:image/svg+xml,<svg xmlns="http://www.w3.org/2000/svg">`, wantErr: "isn't base64"},
		"not base64":    {source: "x " + testSignature, wantErr: "neither a link nor base64"},
		"http link":     {source: "http://" + testAudioHost + "/?" + testSignature, wantErr: "isn't an https URL"},
		"refused":       {source: testLogoURL, answer: answer(http.StatusForbidden, "text/xml", testSignature), wantErr: "HTTP status 403"},
		"redirect":      {source: testLogoURL, answer: answer(http.StatusFound, "", ""), wantErr: "HTTP status 302"},
		"sign-in page":  {source: testLogoURL, answer: answer(http.StatusOK, "text/html; charset=utf-8", "<html>"), wantErr: "text/html, not an image"},
		"too large":     {source: testLogoURL, answer: answer(http.StatusOK, "image/png", strings.Repeat("x", 21)), wantErr: "more than the 20 bytes an image can be"},
	} {
		t.Run(name, func(t *testing.T) {
			if tt.answer != nil {
				withTransport(t, tt.answer)
			}
			data, err := mediaBytes(context.Background(), tt.source)
			if tt.wantErr == "" {
				if err != nil || string(data) != testLogo {
					t.Errorf("mediaBytes() = %q, %v", data, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) || strings.Contains(err.Error(), testSignature) {
				t.Errorf("mediaBytes() = %v, want %q without the source", err, tt.wantErr)
			}
		})
	}
}
