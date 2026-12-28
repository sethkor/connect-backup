package connect_backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/connect"
	"github.com/aws/aws-sdk-go-v2/service/connect/types"
)

// archivedMapper is a mapper onto the fake instance
func archivedMapper(svc ConnectAPI) *mapper {
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), ConnectSvc: svc}
	return cr.mapper(nil)
}

// changeFlow publishes over the fake instance's flow
func changeFlow(ctx context.Context, m *mapper) error {
	_, err := m.svc.UpdateContactFlowContent(ctx, &connect.UpdateContactFlowContentInput{ContactFlowId: aws.String(testFlowID)})
	return err
}

// ctxFake answers a flow's changes as Connect's client does once its context has ended
type ctxFake struct{ *fakeConnect }

func (f ctxFake) UpdateContactFlowMetadata(ctx context.Context, in *connect.UpdateContactFlowMetadataInput, opts ...func(*connect.Options)) (*connect.UpdateContactFlowMetadataOutput, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return f.fakeConnect.UpdateContactFlowMetadata(ctx, in, opts...)
}

// TestKeepArchivedCancelled checks a flow made active is archived again when the restore is stopped, after its change or
// before it's known to have been made
func TestKeepArchivedCancelled(t *testing.T) {
	for _, fails := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		fake := &fakeConnect{flowArchived: true}
		m := archivedMapper(ctxFake{fake})
		err := m.keepArchived(ctx, Flows, aws.String(testFlowID), func() error {
			if err := changeFlow(ctx, m); err != nil {
				return err
			}
			cancel()
			if fails {
				return ctx.Err()
			}
			return nil
		})
		if fails != errors.Is(err, context.Canceled) || !fake.flowArchived {
			t.Errorf("fails %v: %v, archived %v, want it archived", fails, err, fake.flowArchived)
		}
		cancel()
	}
}

// archivesLate fails the first try to archive the flow
type archivesLate struct {
	*fakeConnect
	failed *bool
}

func (f archivesLate) UpdateContactFlowMetadata(ctx context.Context, in *connect.UpdateContactFlowMetadataInput, opts ...func(*connect.Options)) (*connect.UpdateContactFlowMetadataOutput, error) {
	if in.ContactFlowState == types.ContactFlowStateArchived && !*f.failed {
		*f.failed = true
		return nil, errBoom
	}
	return f.fakeConnect.UpdateContactFlowMetadata(ctx, in, opts...)
}

// TestKeepArchivedRetried checks a flow that couldn't be archived again is reported as left active, and is archived by the
// next change to it, which finds it active
func TestKeepArchivedRetried(t *testing.T) {
	fake := &fakeConnect{flowArchived: true}
	m := archivedMapper(archivesLate{fake, new(bool)})
	change := func() error { return changeFlow(context.Background(), m) }
	if err := m.keepArchived(context.Background(), Flows, aws.String(testFlowID), change); !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "left active") {
		t.Errorf("keepArchived() = %v, want it to say the flow is left active", err)
	}
	if err := m.keepArchived(context.Background(), Flows, aws.String(testFlowID), change); err != nil || !fake.flowArchived {
		t.Errorf("again: %v, archived %v, want it archived", err, fake.flowArchived)
	}
}

// TestWhileActiveOtherArchived checks a refusal about something else archived leaves an active flow as it is
func TestWhileActiveOtherArchived(t *testing.T) {
	fake := &fakeConnect{}
	m := archivedMapper(fake)
	refusal := archivedUpdate(aws.String(testModuleID))
	tries := 0
	err := m.keepArchived(context.Background(), Flows, aws.String(testFlowID), func() error { tries++; return refusal })
	if !errors.Is(err, refusal) || tries != 1 || len(fake.calls) != 0 {
		t.Errorf("keepArchived() = %v after %d tries and calls %s, want the refusal and no change", err, tries, describeCalls(fake.calls))
	}
}

// TestVersionCallsArchived checks a version or an alias of an archived flow is made while it's active
func TestVersionCallsArchived(t *testing.T) {
	fake := &fakeConnect{flowArchived: true}
	api := archivedMapper(fake).versionAPI(Flows)
	if err := api.publish(context.Background(), testFlowID, versionContent{content: aws.String("{}")}); err != nil || !fake.flowArchived || len(fake.calls) != 3 {
		t.Errorf("publish() = %v, archived %v, calls %s, want it made active, published and archived", err, fake.flowArchived, describeCalls(fake.calls))
	}
}

// TestRestoreFlowMadeBefore checks a flow that was only saved, which an earlier restore that stopped may have made, is left
// active though the backup's is archived, and that's said
func TestRestoreFlowMadeBefore(t *testing.T) {
	flow := testFlow()
	flow.State = types.ContactFlowStateArchived
	data, err := json.Marshal(flow)
	if err != nil {
		t.Fatal(err)
	}
	for _, saved := range []bool{true, false} {
		fake := &fakeConnect{}
		cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, string(data)), Element: Flows,
			ConnectSvc: fake, CreateMissing: true}
		x := newObjectIndex()
		x.add(objectRef{id: testFlowID, name: "example-flow", own: "example-flow", saved: saved})
		cr.mapper(flow.Arn).targets[Flows] = x
		logged := captureLog(t)
		if err := cr.restoreFlow(context.Background()); err != nil {
			t.Fatal(err)
		}
		if said := strings.Contains(logged.String(), "left active"); fake.flowArchived || said != saved {
			t.Errorf("saved %v: archived %v after the restore, log %q", saved, fake.flowArchived, logged)
		}
	}
}

// TestDryRunArchivedFlow checks a dry run says an archived flow would be active for a while
func TestDryRunArchivedFlow(t *testing.T) {
	data, err := json.Marshal(testFlow())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cr := ConnectRestore{ConnectInstanceId: aws.String(testInstanceID), Source: writeSource(t, string(data)), Element: Flows,
		ConnectSvc: &fakeConnect{flowArchived: true}, DryRun: true, Out: &out}
	if err := cr.Restore(context.Background()); err != nil || !strings.Contains(out.String(), "would be made active") {
		t.Errorf("Restore() = %v, printed %q", err, out.String())
	}
}

// bothLists has the flow in the search for archived ones too, as a search that's behind would, and another twice
type bothLists struct{ *fakeConnect }

func (f bothLists) SearchContactFlows(context.Context, *connect.SearchContactFlowsInput, ...func(*connect.Options)) (*connect.SearchContactFlowsOutput, error) {
	return &connect.SearchContactFlowsOutput{ContactFlows: []types.ContactFlow{testFlow(), {Id: aws.String("other")}, {Id: aws.String("other")}}}, nil
}

// TestListFlowsOnce checks a flow in both lists, or twice in one, is listed once
func TestListFlowsOnce(t *testing.T) {
	var ids []string
	if err := eachPage(context.Background(), listFlows(bothLists{&fakeConnect{}}, aws.String(testInstanceID)), func(o *connect.ListContactFlowsOutput) {
		for _, f := range o.ContactFlowSummaryList {
			ids = append(ids, aws.ToString(f.Id))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{testFlowID, "other"}; !slices.Equal(ids, want) {
		t.Errorf("listed %q, want %q", ids, want)
	}
}

// numberToArchived has a phone number routed to the archived flow
type numberToArchived struct{ *fakeConnect }

func (f numberToArchived) ListFlowAssociations(context.Context, *connect.ListFlowAssociationsInput, ...func(*connect.Options)) (*connect.ListFlowAssociationsOutput, error) {
	return &connect.ListFlowAssociationsOutput{FlowAssociationSummaryList: []types.FlowAssociationSummary{
		{ResourceId: aws.String("number"), FlowId: aws.String(testFlowID)}}}, nil
}

// TestPhoneNumberArchivedFlow checks a number routed to an archived flow is backed up with the flow's name, and without it,
// and no second error, when archived flows may not be searched for
func TestPhoneNumberArchivedFlow(t *testing.T) {
	fake := &fakeConnect{flowArchived: true, errs: map[string]error{}}
	cb := ConnectBackup{Svc: numberToArchived{fake}, ConnectInstance: types.Instance{Id: aws.String(testInstanceID)}}
	for _, want := range []string{"example-flow", ""} {
		flows, err := cb.phoneNumberFlows(context.Background())
		if err != nil || flows["number"] == nil || aws.ToString(flows["number"].FlowName) != want {
			t.Errorf("phoneNumberFlows() = %+v, %v, want the flow's name %q", flows["number"], err, want)
		}
		fake.errs["SearchContactFlows"] = &types.AccessDeniedException{}
	}
}
