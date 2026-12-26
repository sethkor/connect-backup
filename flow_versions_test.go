package connect_backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// readVersions reads the versions files a backup in out wrote for the fake instance's flow and module
func readVersions(t *testing.T, out string) (f flowVersionsBackup, m flowModuleVersionsBackup) {
	t.Helper()
	for name, v := range map[string]interface{}{
		string(FlowVersions) + "/example-flow.json":         &f,
		string(FlowModuleVersions) + "/example-module.json": &m,
	} {
		data, err := os.ReadFile(filepath.Join(out, testInstanceID, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if err := decodeBackup(data, v); err != nil {
			t.Fatal(err)
		}
	}
	return f, m
}

func versionNumbers(f flowVersionsBackup, m flowModuleVersionsBackup) (flow, module []int64) {
	for _, v := range f.Versions {
		flow = append(flow, aws.ToInt64(v.Version))
	}
	for _, v := range m.Versions {
		module = append(module, aws.ToInt64(v.Version))
	}
	return flow, module
}

// TestBackupFlowVersions checks the default backup holds every alias and only the versions they point at, with their
// own content, and AllVersions every version once
func TestBackupFlowVersions(t *testing.T) {
	for _, tt := range []struct {
		name         string
		all          bool
		flow, module []int64
	}{
		{"aliased", false, []int64{2, 3}, []int64{2}},
		{"all", true, []int64{1, 2, 3}, []int64{1, 2, 3}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out := t.TempDir()
			cb := ConnectBackup{Svc: &fakeConnect{}, TheWriter: &FileWriter{BasePath: out}, AllVersions: tt.all,
				ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
			if err := cb.Backup(context.Background()); err != nil {
				t.Fatal(err)
			}
			f, m := readVersions(t, out)
			if aws.ToString(f.Id) != testFlowID || aws.ToString(m.Id) != testModuleID {
				t.Errorf("IDs = %q and %q", aws.ToString(f.Id), aws.ToString(m.Id))
			}
			if flow, module := versionNumbers(f, m); !slices.Equal(flow, tt.flow) || !slices.Equal(module, tt.module) {
				t.Errorf("versions = %v and %v, want %v and %v", flow, module, tt.flow, tt.module)
			}
			for _, v := range f.Versions {
				if got, want := aws.ToString(v.Content), testVersionContent(aws.ToInt64(v.Version)); got != want {
					t.Errorf("flow version %d's content = %s, want %s", aws.ToInt64(v.Version), got, want)
				}
			}
			if len(f.Aliases) != 2 || aws.ToString(f.Aliases[0].AliasName) != "live" || aws.ToInt64(f.Aliases[0].Version) != 2 ||
				aws.ToString(f.Aliases[1].AliasName) != "next" {
				t.Errorf("flow aliases = %+v", f.Aliases)
			}
			if len(m.Aliases) != 1 || aws.ToString(m.Aliases[0].AliasId) != testModuleAliasID {
				t.Errorf("module aliases = %+v", m.Aliases)
			}
		})
	}
}

// TestBackupFlowVersionsNone checks a flow with no aliases gets no versions file by default, and one with its
// versions with AllVersions
func TestBackupFlowVersionsNone(t *testing.T) {
	for _, all := range []bool{false, true} {
		out := t.TempDir()
		cb := ConnectBackup{Svc: &fakeConnect{noFlowAliases: true}, TheWriter: &FileWriter{BasePath: out}, AllVersions: all,
			ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
		if err := cb.Backup(context.Background()); err != nil {
			t.Fatal(err)
		}
		written := slices.ContainsFunc(listFiles(t, out), func(f string) bool {
			return strings.Contains(f, "/"+string(FlowVersions)+"/") || strings.Contains(f, "/"+string(FlowModuleVersions)+"/")
		})
		if written != all {
			t.Errorf("AllVersions %v: versions files written = %v", all, written)
		}
	}
}

// twoFlows lists the fake instance's flow twice
type twoFlows struct{ *fakeConnect }

func (f twoFlows) ListContactFlows(ctx context.Context, in *connect.ListContactFlowsInput, opts ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	o, err := f.fakeConnect.ListContactFlows(ctx, in, opts...)
	if err == nil {
		o.ContactFlowSummaryList = append(o.ContactFlowSummaryList, o.ContactFlowSummaryList[0])
	}
	return o, err
}

// TestBackupFlowVersionsDenied checks a role denied the aliases fails once, not once per flow, where any other failure
// goes on to the next flow
func TestBackupFlowVersionsDenied(t *testing.T) {
	for _, tt := range []struct {
		name  string
		err   error
		lists int
	}{
		{"denied", &types.AccessDeniedException{Message: aws.String("not allowed")}, 1},
		{"other", errBoom, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake := failing("ListContactFlowAliases", tt.err)
			cb := ConnectBackup{Svc: twoFlows{fake}, TheWriter: &FileWriter{BasePath: t.TempDir()}, tally: newTally(),
				ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
			if err := cb.Backup(context.Background()); !errors.Is(err, tt.err) {
				t.Fatalf("Backup() = %v, want it to wrap %v", err, tt.err)
			}
			if fake.aliasLists != tt.lists || cb.tally.failed[FlowVersions] != tt.lists {
				t.Errorf("asked for aliases %d times, %d failed, want %d", fake.aliasLists, cb.tally.failed[FlowVersions], tt.lists)
			}
		})
	}
}

// pagedFlows lists the fake instance's flow, and its module, on each of three pages, counting the pages listed
type pagedFlows struct {
	*fakeConnect
	pages int
}

func (f *pagedFlows) token() *string {
	if f.pages++; f.pages >= 3 {
		return nil
	}
	return aws.String(strconv.Itoa(f.pages))
}

func (f *pagedFlows) ListContactFlows(ctx context.Context, in *connect.ListContactFlowsInput, opts ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	o, err := f.fakeConnect.ListContactFlows(ctx, in, opts...)
	if err == nil {
		o.NextToken = f.token()
	}
	return o, err
}

func (f *pagedFlows) ListContactFlowModules(ctx context.Context, in *connect.ListContactFlowModulesInput, opts ...func(*connect.Options)) (*connect.ListContactFlowModulesOutput, error) {
	o, err := f.fakeConnect.ListContactFlowModules(ctx, in, opts...)
	if err == nil {
		o.NextToken = f.token()
	}
	return o, err
}

// TestBackupFlowVersionsDeniedPages checks no more pages of flows or modules are listed after a denied call
func TestBackupFlowVersionsDeniedPages(t *testing.T) {
	denied := &types.AccessDeniedException{Message: aws.String("not allowed")}
	for method, backup := range map[string]func(ConnectBackup, context.Context) error{
		"ListContactFlowAliases":       ConnectBackup.backupFlowVersions,
		"ListContactFlowModuleAliases": ConnectBackup.backupFlowModuleVersions,
	} {
		fake := &pagedFlows{fakeConnect: failing(method, denied)}
		cb := ConnectBackup{Svc: fake, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
		if err := backup(cb, context.Background()); !errors.Is(err, denied) {
			t.Errorf("%s denied: %v, want it to wrap %v", method, err, denied)
		}
		if fake.pages != 1 {
			t.Errorf("%s denied: %d pages listed, want 1", method, fake.pages)
		}
	}
}

// someFlowsDenied lists three flows, with the aliases of the one with ID deniedFlow denied
type someFlowsDenied struct {
	*fakeConnect
	deniedFlow string
}

func (f someFlowsDenied) ListContactFlows(context.Context, *connect.ListContactFlowsInput, ...func(*connect.Options)) (*connect.ListContactFlowsOutput, error) {
	o := &connect.ListContactFlowsOutput{}
	for _, id := range []string{"first", "second", "third"} {
		o.ContactFlowSummaryList = append(o.ContactFlowSummaryList, types.ContactFlowSummary{Id: aws.String(id), Name: aws.String(id)})
	}
	return o, nil
}

func (f someFlowsDenied) ListContactFlowAliases(ctx context.Context, in *connect.ListContactFlowAliasesInput, _ ...func(*connect.Options)) (*connect.ListContactFlowAliasesOutput, error) {
	if aws.ToString(in.ContactFlowId) == f.deniedFlow {
		return nil, &types.AccessDeniedException{Message: aws.String("not allowed")}
	}
	return f.fakeConnect.ListContactFlowAliases(ctx, in)
}

// TestBackupFlowVersionsSomeDenied checks a role allowed some flows alone has the versions of those after a denied one
// backed up, unless the first flow is the denied one
func TestBackupFlowVersionsSomeDenied(t *testing.T) {
	for denied, written := range map[string]int{"first": 0, "second": 2, "third": 2} {
		cb := ConnectBackup{Svc: someFlowsDenied{&fakeConnect{}, denied}, TheWriter: &FileWriter{BasePath: t.TempDir()},
			tally: newTally(), ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
		if err := cb.prepare(testInstanceID); err != nil {
			t.Fatal(err)
		}
		if err := cb.backupFlowVersions(context.Background()); !isAccessDenied(err) {
			t.Errorf("%s flow denied: %v, want access denied", denied, err)
		}
		if w, f := cb.tally.written[FlowVersions], cb.tally.failed[FlowVersions]; w != written || f != 1 {
			t.Errorf("%s flow denied: %d written, %d failed, want %d and 1", denied, w, f, written)
		}
	}
}

// TestBackupFlowVersionGone checks the versions deleted since they were listed are left out, the flow counted once as
// skipped, and the rest written, and that with AllVersions a failed list of versions writes no file
func TestBackupFlowVersionGone(t *testing.T) {
	out := t.TempDir()
	cb := ConnectBackup{TheWriter: &FileWriter{BasePath: out}, AllVersions: true, tally: newTally(),
		Svc:             failing("DescribeContactFlow version", &types.ResourceNotFoundException{Message: aws.String("gone")}),
		ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	if err := cb.Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f, _ := readVersions(t, out); len(f.Versions) != 0 || len(f.Aliases) != 2 {
		t.Errorf("%d versions and %d aliases, want 0 and 2", len(f.Versions), len(f.Aliases))
	}
	if s, w, f := cb.tally.skipped[FlowVersions], cb.tally.written[FlowVersions], cb.tally.failed[FlowVersions]; s != 1 || w != 1 || f != 0 {
		t.Errorf("%d skipped, %d written, %d failed, want 1, 1 and 0", s, w, f)
	}

	out = t.TempDir()
	cb.Svc, cb.TheWriter = failing("ListContactFlowVersions", errBoom), &FileWriter{BasePath: out}
	if err := cb.Backup(context.Background()); !errors.Is(err, errBoom) {
		t.Fatalf("Backup() = %v, want it to wrap %v", err, errBoom)
	}
	if got, want := listFiles(t, out), goldenWithout(t, "flow-versions/", "flows-raw/"); !slices.Equal(got, want) {
		t.Errorf("files written\ngot:  %q\nwant: %q", got, want)
	}
}
