package telephony_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/telephony/telephonytest"
)

type testPushDispatcher struct {
	mu     sync.Mutex
	pushes []telephony.IncomingCallPush
	pushCh chan telephony.IncomingCallPush
}

func newTestPushDispatcher() *testPushDispatcher {
	return &testPushDispatcher{pushCh: make(chan telephony.IncomingCallPush, 8)}
}

func (d *testPushDispatcher) SendIncomingCall(_ context.Context, _ string, payload *telephony.IncomingCallPush) error {
	d.mu.Lock()
	d.pushes = append(d.pushes, *payload)
	d.mu.Unlock()
	d.pushCh <- *payload
	return nil
}

type testFallbackNotifier struct {
	mu       sync.Mutex
	notified []string
}

func (n *testFallbackNotifier) NotifyOwnerMissedCall(_ context.Context, _, callID, _ string, _ bool) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.notified = append(n.notified, callID)
	return nil
}

type testQuietHours struct {
	active bool
}

func (q *testQuietHours) InQuietHours(_ time.Time) bool { return q.active }

type testOwnerTalkOpener struct {
	mu     sync.Mutex
	opened int
	sess   *testLiveSession
}

func (o *testOwnerTalkOpener) OpenOwnerTalk(_ context.Context, _, _, _ string, _ telephony.OwnerAudioSink) (multimodal.LiveSession, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.opened++
	return o.sess, nil
}

func TestTelephonyCallOwnerAppPrimaryAndPSTNFallback(t *testing.T) {
	t.Parallel()

	db := openTestDB(t)
	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	store, err := telephony.NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	cfg := telephony.Default()
	cfg.Enabled = true
	cfg.MinOwnerCallGap = configkit.Duration(5 * time.Minute)
	cfg.Provider.CallerIDE164 = "+14155550100"

	push := newTestPushDispatcher()
	fallback := &testFallbackNotifier{}
	quiet := &testQuietHours{active: true}
	provider := telephonytest.NewFakeProvider("secret")
	talkOpener := &testOwnerTalkOpener{sess: newTestLiveSession()}

	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:               store,
		Config:              cfg,
		Provider:            provider,
		OwnerTalkOpener:     talkOpener,
		PushDispatcher:      push,
		FallbackNotifier:    fallback,
		QuietHours:          quiet,
		RingTimeoutOverride: 80 * time.Millisecond,
		Now:                 func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.CallOwner(t.Context(), &telephony.OwnerCallRequest{
		OwnerID: "owner-1",
		Reason:  "non-urgent check",
		Urgent:  false,
	}); !fault.HasCode(err, telephony.ErrorCodeQuietHours) {
		t.Fatalf("quiet hours non-urgent err = %v, want %s", err, telephony.ErrorCodeQuietHours)
	}

	quiet.active = false
	ownerSink := newTestOwnerSink()
	callDone := make(chan telephony.CallRecord, 1)
	go func() {
		rec, cerr := svc.CallOwner(t.Context(), &telephony.OwnerCallRequest{
			OwnerID: "owner-1",
			Reason:  "urgent deadline",
			Urgent:  true,
		})
		if cerr == nil {
			callDone <- rec
		}
	}()

	incoming := <-push.pushCh
	if err := svc.AnswerOwnerCall(t.Context(), incoming.CallID, incoming.CallToken, ownerSink); err != nil {
		t.Fatalf("AnswerOwnerCall: %v", err)
	}
	answeredRec := <-callDone
	if answeredRec.Transport != telephony.TransportAppNative || answeredRec.CostMicros != 0 || answeredRec.State != telephony.StateActive {
		t.Fatalf("app-native answer mismatch: %+v", answeredRec)
	}
	if len(provider.DialCalls) != 0 {
		t.Fatalf("expected 0 PSTN dials on app-native answer, got %d", len(provider.DialCalls))
	}

	if _, err := svc.CallOwner(t.Context(), &telephony.OwnerCallRequest{
		OwnerID: "owner-1",
		Reason:  "too soon",
	}); !fault.HasCode(err, telephony.ErrorCodeCooldownActive) {
		t.Fatalf("cooldown err = %v, want %s", err, telephony.ErrorCodeCooldownActive)
	}

	now = now.Add(6 * time.Minute)
	pref := telephony.DefaultPreference("owner-1", &cfg)
	pref.OwnerPhoneE164 = "+14155550199"
	pref.PSTNFallbackEnabled = true
	pref.AppCallRingTimeoutSec = 10
	if err := store.UpsertPreference(t.Context(), &pref); err != nil {
		t.Fatalf("UpsertPreference: %v", err)
	}

	pstnRec, err := svc.CallOwner(t.Context(), &telephony.OwnerCallRequest{
		OwnerID: "owner-1",
		Reason:  "urgent fallback",
		Urgent:  true,
	})
	if err != nil {
		t.Fatalf("CallOwner PSTN fallback: %v", err)
	}
	if pstnRec.Transport != telephony.TransportPSTN || len(provider.DialCalls) != 1 {
		t.Fatalf("expected one-shot PSTN fallback, got transport=%s dials=%d", pstnRec.Transport, len(provider.DialCalls))
	}

	now = now.Add(6 * time.Minute)
	pref.PSTNFallbackEnabled = false
	_ = store.UpsertPreference(t.Context(), &pref)
	noAnsRec, err := svc.CallOwner(t.Context(), &telephony.OwnerCallRequest{
		OwnerID: "owner-1",
		Reason:  "no answer fallback",
	})
	if err != nil {
		t.Fatalf("CallOwner no answer: %v", err)
	}
	if noAnsRec.State != telephony.StateNoAnswer || len(fallback.notified) != 1 || len(provider.DialCalls) != 1 {
		t.Fatalf("expected push fallback on no answer without redial, state=%s notified=%d dials=%d", noAnsRec.State, len(fallback.notified), len(provider.DialCalls))
	}
}

func TestTelephonyVoiceCannotApprovePendingCard(t *testing.T) {
	t.Parallel()

	db := openTestDB(t)
	store, err := telephony.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	cfg := telephony.Default()
	cfg.Enabled = true
	push := newTestPushDispatcher()
	talkOpener := &testOwnerTalkOpener{sess: newTestLiveSession()}

	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:           store,
		Config:          cfg,
		OwnerTalkOpener: talkOpener,
		PushDispatcher:  push,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	pendingApprovalSettled := false
	go func() {
		_, _ = svc.CallOwner(t.Context(), &telephony.OwnerCallRequest{
			OwnerID: "owner-1",
			Reason:  "explain pending approval card",
		})
	}()

	incoming := <-push.pushCh
	if err := svc.AnswerOwnerCall(t.Context(), incoming.CallID, incoming.CallToken, newTestOwnerSink()); err != nil {
		t.Fatalf("AnswerOwnerCall: %v", err)
	}
	if err := svc.ForwardOwnerAudio(t.Context(), "owner-1", incoming.CallID, []byte{1, 2, 3, 4}, 1, false); err != nil {
		t.Fatalf("ForwardOwnerAudio: %v", err)
	}
	if pendingApprovalSettled {
		t.Fatalf("voice audio on owner call must never settle pending approval card")
	}
	_, _ = svc.Hangup(t.Context(), "owner-1", incoming.CallID)
}
