package telephony_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/telephony/telephonytest"
)

func TestDisclosureFailsClosedWithoutSynthesizer(t *testing.T) {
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

	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:        store,
		Config:       cfg,
		Provider:     provider,
		RealtimePort: rtPort,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	rec, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-nosynth",
		Brief: telephony.CallBrief{
			CalleeName:       "Cafe",
			CalleeNumberE164: "+14155550165",
			Purpose:          "Check hours",
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound: %v", err)
	}

	stream := telephonytest.NewFakeMediaStream()
	if err := svc.AttachOutboundMediaStream(t.Context(), rec.ID, stream); err != nil {
		t.Fatalf("AttachOutboundMediaStream: %v", err)
	}
	if err := svc.WaitCallDone(t.Context(), rec.ID); err != nil {
		t.Fatalf("WaitCallDone: %v", err)
	}

	got, err := store.GetCall(t.Context(), rec.ID)
	if err != nil {
		t.Fatalf("GetCall: %v", err)
	}
	if got.DisclosurePlayedAt != "" {
		t.Fatalf("DisclosurePlayedAt must remain empty when synthesizer is nil, got %q", got.DisclosurePlayedAt)
	}
	rtPort.mu.Lock()
	opens := rtPort.openCount
	rtPort.mu.Unlock()
	if opens != 0 {
		t.Fatalf("LiveSession must never open when synthesizer is nil, got %d opens", opens)
	}
}

func TestSingleUseStreamNonceAndDetachedBridgeContext(t *testing.T) {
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
	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:        store,
		Config:       cfg,
		Provider:     provider,
		RealtimePort: rtPort,
		Synthesizer:  testSynthesizer{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	rec, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-nonce",
		Brief: telephony.CallBrief{
			CalleeName:       "Cafe",
			CalleeNumberE164: "+14155550166",
			Purpose:          "Check hours",
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound: %v", err)
	}
	nonce := provider.DialCalls[0].StreamNonce

	reqCtx, cancelReq := context.WithCancel(t.Context())
	req1 := httptest.NewRequestWithContext(reqCtx, http.MethodGet, "https://aura.example/v1/telephony/media?call_id="+rec.ID, http.NoBody)
	req1.Header.Set("X-Aura-Stream-Nonce", nonce)
	if err := svc.AcceptProviderMediaStream(reqCtx, rec.ID, httptest.NewRecorder(), req1); err != nil {
		t.Fatalf("AcceptProviderMediaStream first: %v", err)
	}
	cancelReq()

	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://aura.example/v1/telephony/media?call_id="+rec.ID, http.NoBody)
	req2.Header.Set("X-Aura-Stream-Nonce", nonce)
	if err := svc.AcceptProviderMediaStream(t.Context(), rec.ID, httptest.NewRecorder(), req2); !fault.HasCode(err, telephony.ErrorCodeInvalidState) {
		t.Fatalf("duplicate stream_nonce err = %v, want %s", err, telephony.ErrorCodeInvalidState)
	}

	select {
	case <-rtPort.openedCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("bridge must survive HTTP request context cancellation and open LiveSession")
	}

	_, _ = svc.Hangup(t.Context(), "owner-1", rec.ID)
	_ = svc.WaitCallDone(t.Context(), rec.ID)
}

func TestOwnerPSTNFallbackRoutesToOwnerTalkNotCalleeBridge(t *testing.T) {
	t.Parallel()

	db := openTestDB(t)
	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	store, err := telephony.NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	cfg := telephony.Default()
	cfg.Enabled = true
	cfg.Provider.CallerIDE164 = "+14155550100"

	pref := telephony.DefaultPreference("owner-1", &cfg)
	pref.OwnerPhoneE164 = "+14155550199"
	pref.PSTNFallbackEnabled = true
	pref.AppCallRingTimeoutSec = 10
	if err := store.UpsertPreference(t.Context(), &pref); err != nil {
		t.Fatalf("UpsertPreference: %v", err)
	}

	provider := telephonytest.NewFakeProvider("secret")
	talkOpener := &testOwnerTalkOpener{sess: newTestLiveSession()}
	taintRec := newTestTaintRecorder()
	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:               store,
		Config:              cfg,
		Provider:            provider,
		OwnerTalkOpener:     talkOpener,
		TaintRecorder:       taintRec,
		RingTimeoutOverride: 30 * time.Millisecond,
		Now:                 func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	rec, err := svc.CallOwner(t.Context(), &telephony.OwnerCallRequest{
		OwnerID:        "owner-1",
		Reason:         "urgent server alert",
		Urgent:         true,
		EffectIntentID: "intent-owner-1",
	})
	if err != nil {
		t.Fatalf("CallOwner: %v", err)
	}
	if rec.EffectIntentID != "intent-owner-1" {
		t.Fatalf("EffectIntentID = %q, want intent-owner-1", rec.EffectIntentID)
	}

	stream := telephonytest.NewFakeMediaStream()
	if err := svc.AttachOutboundMediaStream(t.Context(), rec.ID, stream); err != nil {
		t.Fatalf("AttachOutboundMediaStream: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		talkOpener.mu.Lock()
		opened := talkOpener.opened
		talkOpener.mu.Unlock()
		if opened > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	talkOpener.mu.Lock()
	opened := talkOpener.opened
	talkOpener.mu.Unlock()
	if opened != 1 {
		t.Fatalf("expected owner PSTN fallback to open owner Talk session, opened=%d", opened)
	}

	taintRec.mu.Lock()
	taintCount := len(taintRec.marks)
	taintRec.mu.Unlock()
	if taintCount != 0 {
		t.Fatalf("owner PSTN fallback must not record callee taint, got %d", taintCount)
	}

	_, _ = svc.Hangup(t.Context(), "owner-1", rec.ID)
	_ = svc.WaitCallDone(t.Context(), rec.ID)
}

func TestOwnerScopingOnCallControlsAndTranscript(t *testing.T) {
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
	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:       store,
		Config:      cfg,
		Provider:    provider,
		Synthesizer: testSynthesizer{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	rec, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-A",
		ApprovalGrantID: "grant-scope",
		Brief: telephony.CallBrief{
			CalleeName:       "Shop",
			CalleeNumberE164: "+14155550167",
			Purpose:          "Check stock",
		},
	})
	if err != nil {
		t.Fatalf("CallOutbound: %v", err)
	}

	if _, err := svc.GetTranscript(t.Context(), "owner-B", rec.ID); !fault.HasCode(err, telephony.ErrorCodeNotFound) {
		t.Fatalf("cross-owner GetTranscript err = %v, want %s", err, telephony.ErrorCodeNotFound)
	}
	if err := svc.SetListenEnabled("owner-B", rec.ID, true, newTestOwnerSink()); !fault.HasCode(err, telephony.ErrorCodeNotFound) {
		t.Fatalf("cross-owner SetListenEnabled err = %v, want %s", err, telephony.ErrorCodeNotFound)
	}
	if _, err := svc.Takeover(t.Context(), "owner-B", rec.ID, newTestOwnerSink()); !fault.HasCode(err, telephony.ErrorCodeNotFound) {
		t.Fatalf("cross-owner Takeover err = %v, want %s", err, telephony.ErrorCodeNotFound)
	}
	if _, err := svc.Hangup(t.Context(), "owner-B", rec.ID); !fault.HasCode(err, telephony.ErrorCodeNotFound) {
		t.Fatalf("cross-owner Hangup err = %v, want %s", err, telephony.ErrorCodeNotFound)
	}
	if err := svc.DeclineOwnerCall("owner-B", rec.ID); !fault.HasCode(err, telephony.ErrorCodeNotFound) {
		t.Fatalf("cross-owner DeclineOwnerCall err = %v, want %s", err, telephony.ErrorCodeNotFound)
	}

	_, _ = svc.Hangup(t.Context(), "owner-A", rec.ID)
}

func TestConfigBlockedNumbersFieldAttribution(t *testing.T) {
	t.Parallel()

	cfg := telephony.Default()
	cfg.BlockedNumbers = []string{"not-a-phone"}
	err := cfg.Validate()
	if err == nil {
		t.Fatalf("expected validation error for invalid blocked_numbers")
	}
	if !strings.Contains(err.Error(), "blocked_numbers") {
		t.Fatalf("expected error attributed to blocked_numbers, got %v", err)
	}
}
