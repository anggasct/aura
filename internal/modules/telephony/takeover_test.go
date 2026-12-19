package telephony_test

import (
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/telephony"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/telephony/telephonytest"
)

func TestTelephonyLiveListenAndTakeover(t *testing.T) {
	t.Parallel()

	db := openTestDB(t)
	store, err := telephony.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	cfg := telephony.Default()
	cfg.Enabled = true
	cfg.Provider.CallerIDE164 = "+14155550100"

	provider := telephonytest.NewFakeProvider("secret")
	rtPort := newTestRealtimePort()
	audit := &testAuditLogger{}

	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:        store,
		Config:       cfg,
		Provider:     provider,
		RealtimePort: rtPort,
		Synthesizer:  testSynthesizer{},
		AuditLogger:  audit,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	rec, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-takeover",
		Brief: telephony.CallBrief{
			CalleeName:       "Doctor Office",
			CalleeNumberE164: "+14155550185",
			Purpose:          "Reschedule visit",
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound: %v", err)
	}

	stream := telephonytest.NewFakeMediaStream()
	if err := svc.AttachOutboundMediaStream(t.Context(), rec.ID, stream); err != nil {
		t.Fatalf("AttachOutboundMediaStream: %v", err)
	}
	select {
	case <-rtPort.openedCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for LiveSession")
	}

	ownerSink := newTestOwnerSink()
	if err := svc.SetListenEnabled("owner-1", rec.ID, true, ownerSink); err != nil {
		t.Fatalf("SetListenEnabled: %v", err)
	}
	stream.Inject(platformtelephony.MediaFrame{
		Encoding: platformtelephony.EncodingPCM16K,
		Payload:  []byte{10, 20, 30, 40},
		Seq:      1,
	})
	select {
	case chunk := <-ownerSink.audioCh:
		if len(chunk) != 4 {
			t.Fatalf("expected 4-byte listened audio chunk, got %d", len(chunk))
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for live listen audio on owner sink")
	}

	takeoverStart := time.Now()
	takenRec, err := svc.Takeover(t.Context(), "owner-1", rec.ID, ownerSink)
	elapsed := time.Since(takeoverStart)
	if err != nil {
		t.Fatalf("Takeover: %v", err)
	}
	if elapsed > 250*time.Millisecond {
		t.Fatalf("takeover took %v, want <= 250ms", elapsed)
	}
	if takenRec.State != telephony.StateTakenOver {
		t.Fatalf("state after takeover = %s, want %s", takenRec.State, telephony.StateTakenOver)
	}
	if !rtPort.session.closed.Load() {
		t.Fatalf("expected LiveSession to be detached and closed on takeover")
	}

	sentBefore := len(stream.Sent())
	if err := svc.ForwardOwnerAudio(t.Context(), "owner-1", rec.ID, []byte{9, 8, 7, 6}, 2, false); err != nil {
		t.Fatalf("ForwardOwnerAudio: %v", err)
	}
	if len(stream.Sent()) <= sentBefore {
		t.Fatalf("expected owner audio to bridge directly to media stream after takeover")
	}

	audit.mu.Lock()
	hasTakeoverAudit := slices.Contains(audit.events, "owner_takeover")
	audit.mu.Unlock()
	if !hasTakeoverAudit {
		t.Fatalf("expected owner_takeover audit event, got %v", audit.events)
	}

	_, _ = svc.Hangup(t.Context(), "owner-1", rec.ID)
	_ = svc.WaitCallDone(t.Context(), rec.ID)
}
