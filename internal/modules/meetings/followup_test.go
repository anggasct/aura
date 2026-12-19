package meetings

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type testApprovalGate struct {
	lastReq  *ApprovalRequest
	approved map[string]bool
}

func (g *testApprovalGate) RequestExternalFollowUpApproval(_ context.Context, req *ApprovalRequest) (*ApprovalReceipt, error) {
	g.lastReq = req
	return &ApprovalReceipt{TokenID: "appr_tok_1", Approved: false}, nil
}

func (g *testApprovalGate) VerifyApproval(_ context.Context, _, tokenID string) (bool, error) {
	return g.approved[tokenID], nil
}

type testFollowUpDispatcher struct {
	externalCalls int
	ownerCalls    int
}

func (d *testFollowUpDispatcher) SendExternal(_ context.Context, _ string, _ *FollowUpDraft) (string, error) {
	d.externalCalls++
	return "eff_ext_1", nil
}

func (d *testFollowUpDispatcher) ApplyOwnerItem(_ context.Context, _ string, _ *FollowUpDraft) (string, error) {
	d.ownerCalls++
	return "eff_own_1", nil
}

func TestFollowUpDraftsRequireFreshApprovalCard(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	gate := &testApprovalGate{approved: map[string]bool{}}
	disp := &testFollowUpDispatcher{}
	capture := &recordingCaptureProvider{mode: CaptureModeLocalDevice}
	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceOptions{
		Config:       cfg,
		Store:        store,
		LocalCapture: capture,
		ApprovalGate: gate,
		Dispatcher:   disp,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	m, err := svc.StartMeeting(t.Context(), &StartMeetingRequest{
		OwnerID:     "owner-1",
		Title:       "Partner Sync",
		CaptureMode: CaptureModeLocalDevice,
		DeviceID:    "dev-1",
		Consent: ConsentAttestation{
			JurisdictionMode:     JurisdictionAllParty,
			ParticipantsNotified: true,
			AllPartyConfirmed:    true,
			DisclosureMethod:     DisclosureVerbalRoom,
		},
	})
	if err != nil {
		t.Fatalf("StartMeeting: %v", err)
	}

	now := time.Now().UTC()
	extDraft := &FollowUpDraft{
		ID:             "mfd_email_1",
		MeetingID:      m.ID,
		Kind:           FollowUpEmail,
		IsExternalSink: true,
		Status:         FollowUpStatusDraft,
		Title:          "Recap Email",
		Recipients:     []string{"partner@example.com"},
		Payload:        json.RawMessage(`{"subject":"Partner Recap","body":"Exact verbatim email body."}`),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	ownerDraft := &FollowUpDraft{
		ID:             "mfd_task_1",
		MeetingID:      m.ID,
		Kind:           FollowUpTask,
		IsExternalSink: false,
		Status:         FollowUpStatusDraft,
		Title:          "Review contract",
		Recipients:     []string{},
		Payload:        json.RawMessage(`{"due":"2026-12-22"}`),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := store.InsertFollowUpDraft(t.Context(), extDraft); err != nil {
		t.Fatalf("InsertFollowUpDraft ext: %v", err)
	}
	if err := store.InsertFollowUpDraft(t.Context(), ownerDraft); err != nil {
		t.Fatalf("InsertFollowUpDraft owner: %v", err)
	}

	if _, err := svc.SendApprovedFollowUp(t.Context(), "owner-1", m.ID, extDraft.ID, ""); !fault.HasCode(err, ErrorCodeApprovalRequired) {
		t.Fatalf("expected unapproved external send to be refused, got %v", err)
	}
	if disp.externalCalls != 0 {
		t.Fatalf("external dispatcher must not be called without approval")
	}

	if _, err := svc.ApplyOwnerFollowUp(t.Context(), "owner-1", m.ID, extDraft.ID); !fault.HasCode(err, ErrorCodeApprovalRequired) {
		t.Fatalf("expected external draft to be refused by followup-apply, got %v", err)
	}

	receipt, err := svc.RequestFollowUpSendApproval(t.Context(), "owner-1", m.ID, extDraft.ID)
	if err != nil {
		t.Fatalf("RequestFollowUpSendApproval: %v", err)
	}
	if gate.lastReq == nil || !gate.lastReq.FreshApproval || !gate.lastReq.ExactDisplay || !gate.lastReq.NoStandingGrant {
		t.Fatalf("expected FreshApproval + ExactDisplay + NoStandingGrant on approval card, got %+v", gate.lastReq)
	}
	if gate.lastReq.Body != "Exact verbatim email body." || len(gate.lastReq.Recipients) != 1 || gate.lastReq.Recipients[0] != "partner@example.com" {
		t.Fatalf("approval card missing exact recipients/body: %+v", gate.lastReq)
	}

	if _, err := svc.SendApprovedFollowUp(t.Context(), "owner-1", m.ID, extDraft.ID, receipt.TokenID); !fault.HasCode(err, ErrorCodeApprovalRequired) {
		t.Fatalf("expected pending approval token to be refused before owner approves, got %v", err)
	}

	gate.approved[receipt.TokenID] = true
	sent, err := svc.SendApprovedFollowUp(t.Context(), "owner-1", m.ID, extDraft.ID, receipt.TokenID)
	if err != nil {
		t.Fatalf("SendApprovedFollowUp after owner approval: %v", err)
	}
	if sent.Status != FollowUpStatusApplied || disp.externalCalls != 1 {
		t.Fatalf("expected approved external draft to be dispatched once, status=%s calls=%d", sent.Status, disp.externalCalls)
	}

	applied, err := svc.ApplyOwnerFollowUp(t.Context(), "owner-1", m.ID, ownerDraft.ID)
	if err != nil {
		t.Fatalf("ApplyOwnerFollowUp: %v", err)
	}
	if applied.Status != FollowUpStatusApplied || disp.ownerCalls != 1 {
		t.Fatalf("expected owner task draft to be applied, status=%s calls=%d", applied.Status, disp.ownerCalls)
	}
}
