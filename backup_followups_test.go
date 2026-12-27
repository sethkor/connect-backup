package connect_backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// noInstances is an account and Region with no Connect instance
type noInstances struct{ *fakeConnect }

func (noInstances) ListInstances(context.Context, *connect.ListInstancesInput, ...func(*connect.Options)) (*connect.ListInstancesOutput, error) {
	return &connect.ListInstancesOutput{}, nil
}

// TestBackupNoInstances checks a backup of every instance that finds none fails, rather than writing nothing in silence
func TestBackupNoInstances(t *testing.T) {
	for _, id := range []*string{nil, aws.String("")} {
		cb := ConnectBackup{Svc: noInstances{&fakeConnect{}}, TheWriter: &FileWriter{BasePath: t.TempDir()},
			ConnectInstance: types.Instance{Id: id}}
		if err := cb.Backup(context.Background()); err == nil || !strings.Contains(err.Error(), "no Connect instance") {
			t.Errorf("Backup() = %v, want it to say there's no instance", err)
		}
	}
}

// noDescribed answers three describes with nothing in them
type noDescribed struct{ *fakeConnect }

func (noDescribed) DescribeInstance(context.Context, *connect.DescribeInstanceInput, ...func(*connect.Options)) (*connect.DescribeInstanceOutput, error) {
	return &connect.DescribeInstanceOutput{}, nil
}

func (noDescribed) DescribeUserHierarchyGroup(context.Context, *connect.DescribeUserHierarchyGroupInput, ...func(*connect.Options)) (*connect.DescribeUserHierarchyGroupOutput, error) {
	return &connect.DescribeUserHierarchyGroupOutput{}, nil
}

func (noDescribed) DescribeRoutingProfile(context.Context, *connect.DescribeRoutingProfileInput, ...func(*connect.Options)) (*connect.DescribeRoutingProfileOutput, error) {
	return &connect.DescribeRoutingProfileOutput{}, nil
}

// TestBackupEmptyDescribes checks a describe that answers with nothing is that item's failure, not a crash
func TestBackupEmptyDescribes(t *testing.T) {
	cb := ConnectBackup{Svc: noDescribed{&fakeConnect{}}, TheWriter: &FileWriter{BasePath: t.TempDir()},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	err := cb.Backup(context.Background())
	for _, want := range []string{"no instance in the answer", "no hierarchy group in the answer", "no routing profile in the answer"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Backup() = %v, want %q", err, want)
		}
	}
}

// sameToken gives the same page token for ever
type sameToken struct {
	ConnectAPI
	calls int
}

func (s *sameToken) page() (*string, error) {
	if s.calls++; s.calls > 5 {
		return nil, errors.New("fake: still asking")
	}
	return aws.String("again"), nil
}

func (s *sameToken) SearchEmailAddresses(context.Context, *connect.SearchEmailAddressesInput, ...func(*connect.Options)) (*connect.SearchEmailAddressesOutput, error) {
	next, err := s.page()
	return &connect.SearchEmailAddressesOutput{NextToken: next}, err
}

func (s *sameToken) ListQueueEmailAddresses(context.Context, *connect.ListQueueEmailAddressesInput, ...func(*connect.Options)) (*connect.ListQueueEmailAddressesOutput, error) {
	next, err := s.page()
	return &connect.ListQueueEmailAddressesOutput{NextToken: next}, err
}

// TestEmailAddressesRepeatedToken checks the lists of email addresses stop when Connect gives a page's own token as the next
func TestEmailAddressesRepeatedToken(t *testing.T) {
	_, search := searchEmailAddresses(context.Background(), &sameToken{}, aws.String(testInstanceID))
	_, list := listQueueEmailAddresses(context.Background(), &sameToken{}, aws.String(testInstanceID), aws.String(testQueueID))
	for name, err := range map[string]error{"search": search, "list": list} {
		if err == nil || !strings.Contains(err.Error(), "same page token twice") {
			t.Errorf("%s: %v, want it stopped at the second page", name, err)
		}
	}
}

// TestBackupStartsQueuesOnce checks the routing profiles' queues are announced once, not for each profile
func TestBackupStartsQueuesOnce(t *testing.T) {
	logged := captureLog(t)
	cb := ConnectBackup{Svc: twoProfiles{&fakeConnect{}}, TheWriter: &FileWriter{BasePath: t.TempDir()},
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(logged.String(), "Routing Profile Queues"); n != 1 {
		t.Errorf("announced %d times, want once:\n%s", n, logged.String())
	}
}

// twoProfiles lists the instance's routing profile twice over
type twoProfiles struct{ *fakeConnect }

func (f twoProfiles) ListRoutingProfiles(ctx context.Context, in *connect.ListRoutingProfilesInput, _ ...func(*connect.Options)) (*connect.ListRoutingProfilesOutput, error) {
	o, err := f.fakeConnect.ListRoutingProfiles(ctx, in)
	if err == nil {
		o.RoutingProfileSummaryList = append(slices.Clone(o.RoutingProfileSummaryList), o.RoutingProfileSummaryList...)
	}
	return o, err
}

// TestPromptAudioNewest checks the audio written last is a prompt's, whatever its extension
func TestPromptAudioNewest(t *testing.T) {
	source := backUpPrompt(t, nil)
	wav := strings.TrimSuffix(source, jsonExtn) + ".wav"
	other := strings.TrimSuffix(source, jsonExtn) + ".bin"
	if err := os.WriteFile(other, []byte("other audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, tt := range []struct {
		wavAge, otherAge time.Duration
		want             string
	}{{time.Hour, 0, other}, {0, time.Hour, wav}, {0, 0, wav}} {
		for file, age := range map[string]time.Duration{wav: tt.wavAge, other: tt.otherAge} {
			if err := os.Chtimes(file, now.Add(-age), now.Add(-age)); err != nil {
				t.Fatal(err)
			}
		}
		cr := ConnectRestore{Source: source}
		if got, err := cr.promptAudioSource(context.Background()); err != nil || got != tt.want {
			t.Errorf(".wav %v old and .bin %v: %q, %v, want %q", tt.wavAge, tt.otherAge, got, err, tt.want)
		}
	}
}

// TestFileWriterNamesOneFile checks two names that differ only in case are both written where they're two files, and the
// second is refused, with the first left whole, where the file system takes them as one
func TestFileWriterNamesOneFile(t *testing.T) {
	fw := &FileWriter{BasePath: t.TempDir()}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	flow := func(name string) types.ContactFlow {
		return types.ContactFlow{Id: aws.String(name), Name: aws.String(name)}
	}
	if err := fw.write(flow("Sales")); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(fw.path, string(Flows))
	_, statErr := os.Stat(filepath.Join(folder, "sales.json"))
	oneFile := statErr == nil
	err := fw.write(flow("sales"))
	if refused := err != nil && strings.Contains(err.Error(), "differs only in case"); refused != oneFile || !oneFile && err != nil {
		t.Errorf("write() = %v, want it refused %v", err, oneFile)
	}
	data, err := os.ReadFile(filepath.Join(folder, "Sales.json"))
	if err != nil || !strings.Contains(string(data), `"Sales"`) {
		t.Errorf("Sales.json holds %s, %v, want the flow Sales", data, err)
	}
	// The next backup writes them again
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	if err := fw.write(flow("sales")); err != nil {
		t.Errorf("in the next backup, write() = %v", err)
	}
}

// TestWriteNewCutShort checks an incomplete item's first file is written whole or not at all: a write that fails part-way
// leaves nothing under its name while it's being written, for a killed backup to leave there
func TestWriteNewCutShort(t *testing.T) {
	fw := &FileWriter{BasePath: t.TempDir()}
	if err := fw.init(testInstanceID); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(fw.path, string(Flows), "Sales.json")
	during := false
	old := writeTo
	t.Cleanup(func() { writeTo = old })
	writeTo = func(f *os.File, data []byte) (int, error) {
		_, err := os.Lstat(name)
		during = err == nil
		n, _ := old(f, data[:len(data)/2])
		return n, errBoom
	}
	if err := fw.writeNew(types.ContactFlow{Id: aws.String("a"), Name: aws.String("Sales")}); !errors.Is(err, errBoom) {
		t.Errorf("writeNew() = %v, want the write's failure", err)
	}
	if during {
		t.Error("the file had its own name while it was only part written")
	}
	if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a cut-short file is left: %v", err)
	}
}
