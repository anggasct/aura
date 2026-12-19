package telephony_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/platform/fault"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/telephony/telephonytest"
)

type testRecordingSink struct {
	mu    sync.Mutex
	saved map[string][]byte
}

func newTestRecordingSink() *testRecordingSink {
	return &testRecordingSink{saved: make(map[string][]byte)}
}

func (s *testRecordingSink) SaveRecording(_ context.Context, callID string, pcm16 []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]byte, len(pcm16))
	copy(cp, pcm16)
	s.saved[callID] = cp
	return "blob://" + callID, nil
}

func TestTelephonyZeroSilentRecordingAndConsent(t *testing.T) {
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
	recSink := newTestRecordingSink()

	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:         store,
		Config:        cfg,
		Provider:      provider,
		Synthesizer:   testSynthesizer{},
		RecordingSink: recSink,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-bad",
		RecordingMode:   telephony.RecordingAnnounceAndRecord,
		Brief: telephony.CallBrief{
			CalleeName:       "Shop",
			CalleeNumberE164: "+14155550170",
			Purpose:          "Check stock",
			DisclosureScript: "Hello, this is Aura calling on behalf of Alex.",
		},
	}); !fault.HasCode(err, telephony.ErrorCodeRecordingDisclosureRequired) {
		t.Fatalf("missing recording disclosure err = %v, want %s", err, telephony.ErrorCodeRecordingDisclosureRequired)
	}

	recOff, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-off",
		Brief: telephony.CallBrief{
			CalleeName:       "Shop",
			CalleeNumberE164: "+14155550171",
			Purpose:          "Check stock",
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound off: %v", err)
	}
	streamOff := telephonytest.NewFakeMediaStream()
	_ = svc.AttachOutboundMediaStream(t.Context(), recOff.ID, streamOff)
	streamOff.Inject(platformtelephony.MediaFrame{Encoding: platformtelephony.EncodingPCM16K, Payload: make([]byte, 320), Seq: 1})
	_ = streamOff.Close()
	_ = svc.WaitCallDone(t.Context(), recOff.ID)

	recSink.mu.Lock()
	_, savedOff := recSink.saved[recOff.ID]
	recSink.mu.Unlock()
	if savedOff {
		t.Fatalf("recording_mode=off must never persist audio")
	}

	recNoConsent, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-no-consent",
		RecordingMode:   telephony.RecordingAnnounceAndRecord,
		Brief: telephony.CallBrief{
			CalleeName:       "Shop",
			CalleeNumberE164: "+14155550172",
			Purpose:          "Check stock",
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound no consent: %v", err)
	}
	streamNoConsent := telephonytest.NewFakeMediaStream()
	_ = svc.AttachOutboundMediaStream(t.Context(), recNoConsent.ID, streamNoConsent)
	streamNoConsent.Inject(platformtelephony.MediaFrame{Encoding: platformtelephony.EncodingPCM16K, Payload: make([]byte, 320), Seq: 1})
	_ = streamNoConsent.Close()
	_ = svc.WaitCallDone(t.Context(), recNoConsent.ID)

	recSink.mu.Lock()
	_, savedNoConsent := recSink.saved[recNoConsent.ID]
	recSink.mu.Unlock()
	if savedNoConsent {
		t.Fatalf("explicit_verbal without consent confirmation must discard buffered audio")
	}

	recConsent, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-consent",
		RecordingMode:   telephony.RecordingAnnounceAndRecord,
		Brief: telephony.CallBrief{
			CalleeName:       "Shop",
			CalleeNumberE164: "+14155550173",
			Purpose:          "Check stock",
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound with consent: %v", err)
	}
	streamConsent := telephonytest.NewFakeMediaStream()
	_ = svc.AttachOutboundMediaStream(t.Context(), recConsent.ID, streamConsent)
	if err := svc.ConfirmRecordingConsent(t.Context(), "owner-1", recConsent.ID); err != nil {
		t.Fatalf("ConfirmRecordingConsent: %v", err)
	}
	streamConsent.Inject(platformtelephony.MediaFrame{Encoding: platformtelephony.EncodingPCM16K, Payload: []byte{1, 2, 3, 4}, Seq: 1})
	time.Sleep(50 * time.Millisecond)
	_ = streamConsent.Close()
	_ = svc.WaitCallDone(t.Context(), recConsent.ID)

	recSink.mu.Lock()
	savedBytes, savedWithConsent := recSink.saved[recConsent.ID]
	recSink.mu.Unlock()
	if !savedWithConsent || len(savedBytes) == 0 {
		t.Fatalf("expected recording to be saved after explicit consent confirmation")
	}
}
