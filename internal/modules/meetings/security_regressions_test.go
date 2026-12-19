package meetings

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type ownerCheckingAuthorizer struct {
	stopOwnerID string
}

func (*ownerCheckingAuthorizer) CheckMeetingCapture(context.Context, string, string) error {
	return nil
}

func (*ownerCheckingAuthorizer) StartMeetingCapture(context.Context, string, string, string, bool) error {
	return nil
}

func (a *ownerCheckingAuthorizer) StopMeetingCapture(_ context.Context, ownerID, _, _, _ string) error {
	a.stopOwnerID = ownerID
	return nil
}

func TestSecurityAndConcurrencyRegressions(t *testing.T) {
	pcm := make([]byte, pcm16BytesPerMS*100)
	cloudOnlySTT := &stubSTTPort{providerID: "default-cloud", text: "leaked", confidence: 0.99}
	routerEmptyLocalID := NewSTTRouter(&STTRouterOptions{
		LocalSTT:             cloudOnlySTT,
		LocalProviderID:      "",
		CloudSTT:             cloudOnlySTT,
		AllowCloudFallback:   false,
		MinSegmentConfidence: 0.45,
	})
	confMeeting := &Meeting{ID: "mtg-conf", OwnerID: "owner-1", AgentID: "main", Confidential: true}
	if _, err := routerEmptyLocalID.TranscribeChunk(t.Context(), confMeeting, pcm, 100); !fault.HasCode(err, ErrorCodeConfidentialLocalOnly) {
		t.Fatalf("expected confidential meeting to refuse empty LocalProviderID, got %v", err)
	}
	if cloudOnlySTT.calls != 0 {
		t.Fatalf("STT provider must not be called when LocalProviderID is empty")
	}

	auth := &ownerCheckingAuthorizer{}
	localProv, err := NewLocalDeviceCaptureProvider(auth)
	if err != nil {
		t.Fatalf("NewLocalDeviceCaptureProvider: %v", err)
	}
	handle, err := localProv.Start(t.Context(), &StartCaptureRequest{
		MeetingID: "mtg-owner",
		OwnerID:   "owner-42",
		DeviceID:  "dev-42",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := localProv.Stop(t.Context(), handle, StopReasonNormal); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if auth.stopOwnerID != "owner-42" {
		t.Fatalf("expected StopMeetingCapture to receive handle.OwnerID owner-42, got %q", auth.stopOwnerID)
	}

	wireLLM := &wireCapturingLLM{name: "cloud-gpt", replyText: "ok"}
	if _, err := NewLLMSynthesizer(&LLMSynthesizerOptions{
		CloudLLM:      wireLLM,
		PrivacyConfig: privacy.Default(),
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("expected cloud synthesizer without SecretScreen/SecretSource to fail closed, got %v", err)
	}
	synth, err := NewLLMSynthesizer(&LLMSynthesizerOptions{
		CloudLLM:      wireLLM,
		PrivacyConfig: privacy.Default(),
		SecretScreen:  testSecretScreen{values: []string{"aura-secret-token-xyz987654321"}},
	})
	if err != nil {
		t.Fatalf("NewLLMSynthesizer with vault: %v", err)
	}
	normalMeeting := &Meeting{ID: "mtg-sec", OwnerID: "owner-1", AgentID: "main", Title: "Sec"}
	if _, err := synth.UpdateRollingNotes(t.Context(), normalMeeting, "", []TranscriptSegment{
		{Seq: 1, SpeakerLabel: "Owner", StartMS: 0, EndMS: 1000, Text: "My token is aura-secret-token-xyz987654321"},
	}); err == nil {
		t.Fatalf("expected vault secret to be blocked before cloud LLM egress")
	}

	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	disabledSvc, err := NewService(&ServiceOptions{
		Config:       Default(),
		Store:        store,
		LocalCapture: &recordingCaptureProvider{mode: CaptureModeLocalDevice},
	})
	if err != nil {
		t.Fatalf("NewService disabled: %v", err)
	}
	if _, err := disabledSvc.StartMeeting(t.Context(), &StartMeetingRequest{
		OwnerID:     "owner-1",
		Title:       "Disabled",
		CaptureMode: CaptureModeLocalDevice,
		DeviceID:    "dev-1",
		Consent: ConsentAttestation{
			JurisdictionMode:     JurisdictionAllParty,
			ParticipantsNotified: true,
			AllPartyConfirmed:    true,
			DisclosureMethod:     DisclosureVerbalRoom,
		},
	}); !fault.HasCode(err, ErrorCodeDisabled) {
		t.Fatalf("expected ErrorCodeDisabled when meetings.enabled=false, got %v", err)
	}

	cfg := Default()
	cfg.Enabled = true
	capture := &recordingCaptureProvider{mode: CaptureModeLocalDevice}
	gate := &testApprovalGate{approved: map[string]bool{"appr_tok_1": true, "other_tok": true}}
	disp := &testFollowUpDispatcher{}
	svc, err := NewService(&ServiceOptions{
		Config:       cfg,
		Store:        store,
		LocalCapture: capture,
		ApprovalGate: gate,
		Dispatcher:   disp,
	})
	if err != nil {
		t.Fatalf("NewService enabled: %v", err)
	}
	m, err := svc.StartMeeting(t.Context(), &StartMeetingRequest{
		OwnerID:     "owner-1",
		Title:       "Active Call",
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

	if err := svc.EraseMeeting(t.Context(), "other-owner", m.ID); !fault.HasCode(err, ErrorCodeNotFound) {
		t.Fatalf("expected non-owner EraseMeeting to return ErrorCodeNotFound, got %v", err)
	}
	capture.mu.Lock()
	stoppedByOther := capture.stopped
	capture.mu.Unlock()
	if stoppedByOther != 0 {
		t.Fatalf("non-owner EraseMeeting must not stop active capture, stopped=%d", stoppedByOther)
	}

	if _, err := svc.IngestSegment(t.Context(), "owner-1", m.ID, "Remote 1", false, 0, 1000, "First line", 0.9, "local", EgressZoneLocal, 0); err != nil {
		t.Fatalf("IngestSegment 1: %v", err)
	}
	if _, err := svc.RenameSpeaker(t.Context(), "owner-1", m.ID, "Remote 1", "Sarah Chen"); err != nil {
		t.Fatalf("RenameSpeaker: %v", err)
	}
	if _, err := svc.IngestSegment(t.Context(), "owner-1", m.ID, "Remote 1", false, 1000, 2000, "Second line", 0.9, "local", EgressZoneLocal, 0); err != nil {
		t.Fatalf("IngestSegment 2: %v", err)
	}
	detail, err := svc.GetMeetingDetail(t.Context(), "owner-1", m.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	foundSarah := false
	for _, sp := range detail.Speakers {
		if sp.SpeakerLabel == "Remote 1" && sp.DisplayName == "Sarah Chen" {
			foundSarah = true
		}
	}
	if !foundSarah {
		t.Fatalf("expected mid-meeting speaker rename to survive subsequent segments, got %+v", detail.Speakers)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, iErr := svc.IngestSegment(t.Context(), "owner-1", m.ID, "Owner", true, int64(3000+idx*100), int64(3050+idx*100), "concurrent", 0.95, "local", EgressZoneLocal, 0)
			if iErr != nil {
				errs <- iErr
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for iErr := range errs {
		t.Fatalf("concurrent IngestSegment failed: %v", iErr)
	}

	now := time.Now().UTC()
	extDraft := &FollowUpDraft{
		ID:             "mfd_reg_1",
		MeetingID:      m.ID,
		Kind:           FollowUpEmail,
		IsExternalSink: true,
		Status:         FollowUpStatusDraft,
		Title:          "Recap",
		Recipients:     []string{"bob@example.com"},
		Payload:        json.RawMessage(`{"subject":"Recap","body":"Body"}`),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := store.InsertFollowUpDraft(t.Context(), extDraft); err != nil {
		t.Fatalf("InsertFollowUpDraft: %v", err)
	}
	receipt, err := svc.RequestFollowUpSendApproval(t.Context(), "owner-1", m.ID, extDraft.ID)
	if err != nil {
		t.Fatalf("RequestFollowUpSendApproval: %v", err)
	}
	if _, err := svc.SendApprovedFollowUp(t.Context(), "owner-1", m.ID, extDraft.ID, "other_tok"); !fault.HasCode(err, ErrorCodeApprovalRequired) {
		t.Fatalf("expected mismatched approval_token_id to be rejected, got %v", err)
	}
	if _, err := svc.SendApprovedFollowUp(t.Context(), "owner-1", m.ID, extDraft.ID, receipt.TokenID); err != nil {
		t.Fatalf("SendApprovedFollowUp first send: %v", err)
	}
	if _, err := svc.SendApprovedFollowUp(t.Context(), "owner-1", m.ID, extDraft.ID, receipt.TokenID); !fault.HasCode(err, ErrorCodeConflict) {
		t.Fatalf("expected duplicate SendApprovedFollowUp to return ErrorCodeConflict, got %v", err)
	}
	if _, err := svc.RequestFollowUpSendApproval(t.Context(), "owner-1", m.ID, extDraft.ID); !fault.HasCode(err, ErrorCodeConflict) {
		t.Fatalf("expected RequestFollowUpSendApproval on applied draft to return ErrorCodeConflict, got %v", err)
	}
}
