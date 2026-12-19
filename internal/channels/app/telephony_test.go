package appchannel

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/platform/appdevice"
)

type fakeAppTelephonyService struct {
	mu           sync.Mutex
	webhookCalls int
	mediaCalls   int
	answered     []string
	declined     []string
	listened     []string
	takenOver    []string
	hungUp       []string
	audioCount   int
}

func (f *fakeAppTelephonyService) HandleWebhook(_ context.Context, _ *http.Request, _ []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.webhookCalls++
	return nil
}

func (f *fakeAppTelephonyService) AcceptMediaStream(_ context.Context, _ string, w http.ResponseWriter, _ *http.Request) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mediaCalls++
	w.WriteHeader(http.StatusOK)
	return nil
}

func (f *fakeAppTelephonyService) AnswerOwnerCall(_ context.Context, callID, _ string, _ TelephonySink) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answered = append(f.answered, callID)
	return nil
}

func (f *fakeAppTelephonyService) DeclineOwnerCall(callID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.declined = append(f.declined, callID)
	return nil
}

func (f *fakeAppTelephonyService) SetListenEnabled(callID string, _ bool, _ TelephonySink) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listened = append(f.listened, callID)
	return nil
}

func (f *fakeAppTelephonyService) Takeover(_ context.Context, callID string, _ TelephonySink) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.takenOver = append(f.takenOver, callID)
	return nil
}

func (f *fakeAppTelephonyService) Hangup(_ context.Context, callID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hungUp = append(f.hungUp, callID)
	return nil
}

func (f *fakeAppTelephonyService) ForwardOwnerAudio(_ context.Context, _ string, _ []byte, _ uint32, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audioCount++
	return nil
}

func TestTelephonyHTTPRoutes(t *testing.T) {
	t.Parallel()

	fakeSvc := &fakeAppTelephonyService{}
	h := &Handler{
		telephony: fakeSvc,
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/telephony/webhook?call_id=call-1", bytes.NewReader([]byte("CallSid=CA1")))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("webhook status = %d, want 204", rec.Code)
	}

	mReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/telephony/media?call_id=call-1", http.NoBody)
	mRec := httptest.NewRecorder()
	h.ServeHTTP(mRec, mReq)
	if mRec.Code != http.StatusOK {
		t.Fatalf("media status = %d, want 200", mRec.Code)
	}

	fakeSvc.mu.Lock()
	wCalls := fakeSvc.webhookCalls
	mCalls := fakeSvc.mediaCalls
	fakeSvc.mu.Unlock()
	if wCalls != 1 || mCalls != 1 {
		t.Fatalf("expected 1 webhook and 1 media call, got webhook=%d media=%d", wCalls, mCalls)
	}

	var _ = appdevice.CapabilityVoice
}
