package telephony_test

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/platform/fault"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/telephony/telephonytest"
	"github.com/anggasct/aura/internal/platform/turn"
)

type testRecordingSink struct {
	mu      sync.Mutex
	saved   map[string][]byte
	started chan struct{}
	release chan struct{}
}

func newTestRecordingSink() *testRecordingSink {
	return &testRecordingSink{saved: make(map[string][]byte)}
}

func (s *testRecordingSink) SaveRecording(ctx context.Context, callID string, pcm16 []byte) (string, error) {
	if s.started != nil {
		select {
		case s.started <- struct{}{}:
		default:
		}
	}
	if s.release != nil {
		select {
		case <-s.release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]byte, len(pcm16))
	copy(cp, pcm16)
	s.saved[callID] = cp
	return "blob://" + callID, nil
}

type stateWatchingOwnerSink struct {
	activeOnce sync.Once
	activeCh   chan struct{}
	audioCh    chan []byte
}

func newStateWatchingOwnerSink() *stateWatchingOwnerSink {
	return &stateWatchingOwnerSink{
		activeCh: make(chan struct{}),
		audioCh:  make(chan []byte, 8),
	}
}

func (s *stateWatchingOwnerSink) SendJSON(_ context.Context, frame *turn.HubFrame) error {
	if frame == nil || frame.Type != "telephony.state" {
		return nil
	}
	var st telephony.CallStateFrame
	if err := json.Unmarshal(frame.Payload, &st); err != nil {
		return err
	}
	if st.State == telephony.StateActive {
		s.activeOnce.Do(func() { close(s.activeCh) })
	}
	return nil
}

func (s *stateWatchingOwnerSink) SendAudio(_ context.Context, pcm16 []byte, _ uint32, _ bool) error {
	cp := make([]byte, len(pcm16))
	copy(cp, pcm16)
	select {
	case s.audioCh <- cp:
	default:
	}
	return nil
}

func runOutboundCallWithAudio(
	t *testing.T,
	svc *telephony.Service,
	callID string,
	payload []byte,
	confirmConsent bool,
) {
	t.Helper()
	ownerSink := newStateWatchingOwnerSink()
	if err := svc.SetListenEnabled("owner-1", callID, true, ownerSink); err != nil {
		t.Fatalf("SetListenEnabled: %v", err)
	}
	stream := telephonytest.NewFakeMediaStream()
	if err := svc.AttachOutboundMediaStream(t.Context(), callID, stream); err != nil {
		t.Fatalf("AttachOutboundMediaStream: %v", err)
	}
	select {
	case <-ownerSink.activeCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for call %s to become active", callID)
	}
	if confirmConsent {
		if err := svc.ConfirmRecordingConsent(t.Context(), "owner-1", callID); err != nil {
			t.Fatalf("ConfirmRecordingConsent: %v", err)
		}
	}
	stream.Inject(platformtelephony.MediaFrame{
		Encoding: platformtelephony.EncodingPCM16K,
		Payload:  payload,
		Seq:      1,
	})
	select {
	case <-ownerSink.audioCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for audio frame to be bridged for call %s", callID)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("stream.Close: %v", err)
	}
	if err := svc.WaitCallDone(t.Context(), callID); err != nil {
		t.Fatalf("WaitCallDone: %v", err)
	}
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
	runOutboundCallWithAudio(t, svc, recOff.ID, make([]byte, 320), false)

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
	runOutboundCallWithAudio(t, svc, recNoConsent.ID, make([]byte, 320), false)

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
	wantPCM := []byte{1, 2, 3, 4}
	runOutboundCallWithAudio(t, svc, recConsent.ID, wantPCM, true)

	recSink.mu.Lock()
	savedBytes, savedWithConsent := recSink.saved[recConsent.ID]
	recSink.mu.Unlock()
	if !savedWithConsent || !bytes.Equal(savedBytes, wantPCM) {
		t.Fatalf("expected recording %v to be saved after explicit consent confirmation, got saved=%v bytes=%v", wantPCM, savedWithConsent, savedBytes)
	}
}

func TestTelephonyWaitCallDoneWaitsForRecordingPersist(t *testing.T) {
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
	recSink.started = make(chan struct{}, 1)
	recSink.release = make(chan struct{})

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

	rec, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-wait",
		RecordingMode:   telephony.RecordingAnnounceAndRecord,
		Brief: telephony.CallBrief{
			CalleeName:       "Shop",
			CalleeNumberE164: "+14155550174",
			Purpose:          "Check stock",
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound: %v", err)
	}

	ownerSink := newStateWatchingOwnerSink()
	if err := svc.SetListenEnabled("owner-1", rec.ID, true, ownerSink); err != nil {
		t.Fatalf("SetListenEnabled: %v", err)
	}
	stream := telephonytest.NewFakeMediaStream()
	if err := svc.AttachOutboundMediaStream(t.Context(), rec.ID, stream); err != nil {
		t.Fatalf("AttachOutboundMediaStream: %v", err)
	}
	select {
	case <-ownerSink.activeCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for call to become active")
	}
	if err := svc.ConfirmRecordingConsent(t.Context(), "owner-1", rec.ID); err != nil {
		t.Fatalf("ConfirmRecordingConsent: %v", err)
	}
	wantPCM := []byte{5, 6, 7, 8}
	stream.Inject(platformtelephony.MediaFrame{
		Encoding: platformtelephony.EncodingPCM16K,
		Payload:  wantPCM,
		Seq:      1,
	})
	select {
	case <-ownerSink.audioCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for audio frame to be bridged")
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("stream.Close: %v", err)
	}
	select {
	case <-recSink.started:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for SaveRecording to begin")
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- svc.WaitCallDone(t.Context(), rec.ID)
	}()

	select {
	case err := <-waitDone:
		t.Fatalf("WaitCallDone returned early (%v) before SaveRecording completed", err)
	case <-time.After(25 * time.Millisecond):
	}

	close(recSink.release)

	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatalf("WaitCallDone: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for WaitCallDone after recording persistence completed")
	}

	recSink.mu.Lock()
	savedBytes, saved := recSink.saved[rec.ID]
	recSink.mu.Unlock()
	if !saved || !bytes.Equal(savedBytes, wantPCM) {
		t.Fatalf("expected persisted recording %v, got saved=%v bytes=%v", wantPCM, saved, savedBytes)
	}
}
