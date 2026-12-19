package telephony_test

import (
	"context"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/telephony"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/telephony/telephonytest"
)

type blockingSynthesizer struct {
	blockCh chan struct{}
	started chan struct{}
}

func (s *blockingSynthesizer) SynthesizePCM16K(ctx context.Context, _ string) ([]byte, error) {
	select {
	case s.started <- struct{}{}:
	default:
	}
	if s.blockCh != nil {
		select {
		case <-s.blockCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return make([]byte, 1280), nil
}

func TestTelephonyMandatoryDisclosureBeforeLLMAttach(t *testing.T) {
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
	synth := &blockingSynthesizer{
		blockCh: make(chan struct{}),
		started: make(chan struct{}, 1),
	}

	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:        store,
		Config:       cfg,
		Provider:     provider,
		RealtimePort: rtPort,
		Synthesizer:  synth,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	rec1, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-1",
		Brief: telephony.CallBrief{
			CalleeName:       "Cafe",
			CalleeNumberE164: "+14155550160",
			Purpose:          "Check hours",
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound 1: %v", err)
	}
	stream1 := telephonytest.NewFakeMediaStream()
	if err := svc.AttachOutboundMediaStream(t.Context(), rec1.ID, stream1); err != nil {
		t.Fatalf("AttachOutboundMediaStream 1: %v", err)
	}
	<-synth.started
	if _, err := svc.Hangup(t.Context(), "owner-1", rec1.ID); err != nil {
		t.Fatalf("Hangup during disclosure: %v", err)
	}
	_ = svc.WaitCallDone(t.Context(), rec1.ID)

	rtPort.mu.Lock()
	opensAfterEarlyHangup := rtPort.openCount
	rtPort.mu.Unlock()
	if opensAfterEarlyHangup != 0 {
		t.Fatalf("expected 0 LiveSession opens when hung up during disclosure, got %d", opensAfterEarlyHangup)
	}

	close(synth.blockCh)
	rec2, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-2",
		Brief: telephony.CallBrief{
			CalleeName:       "Cafe",
			CalleeNumberE164: "+14155550161",
			Purpose:          "Check hours",
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound 2: %v", err)
	}
	stream2 := telephonytest.NewFakeMediaStream()
	if err := svc.AttachOutboundMediaStream(t.Context(), rec2.ID, stream2); err != nil {
		t.Fatalf("AttachOutboundMediaStream 2: %v", err)
	}
	select {
	case <-rtPort.openedCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for LiveSession open after disclosure")
	}

	updated, err := store.GetCall(t.Context(), rec2.ID)
	if err != nil {
		t.Fatalf("GetCall 2: %v", err)
	}
	if updated.DisclosurePlayedAt == "" {
		t.Fatalf("expected disclosure_played_at to be persisted before LiveSession attach")
	}
	if len(stream2.Sent()) == 0 {
		t.Fatalf("expected disclosure audio frames to be sent to media stream")
	}
	stream2.Inject(platformtelephony.MediaFrame{Encoding: platformtelephony.EncodingPCM16K, Payload: make([]byte, 320), Seq: 1})
	_, _ = svc.Hangup(t.Context(), "owner-1", rec2.ID)
	_ = svc.WaitCallDone(t.Context(), rec2.ID)
}
