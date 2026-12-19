package telephony_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/telephony/adapters/twilio"
	"github.com/anggasct/aura/internal/platform/telephony/telephonytest"
)

func TestTelephonyProviderPortConformance(t *testing.T) {
	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)

	t.Run("fake_provider", func(t *testing.T) {
		p := telephonytest.NewFakeProvider("fake-signing-secret")
		p.Now = func() time.Time { return now }

		res, err := p.Dial(t.Context(), &telephony.DialRequest{
			CallID:         "call-1",
			IdempotencyKey: "idem-1",
			FromE164:       "+14155550100",
			ToE164:         "+14155550101",
			StreamNonce:    "nonce-1",
		})
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		if res.ProviderCallSID == "" {
			t.Fatalf("expected non-empty ProviderCallSID")
		}

		body, _ := json.Marshal(map[string]any{
			"provider_call_sid": res.ProviderCallSID,
			"call_id":           "call-1",
			"kind":              telephony.ProviderEventAnswered,
		})
		mac := hmac.New(sha256.New, []byte("fake-signing-secret"))
		_, _ = mac.Write(body)
		validSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://aura.example/telephony/webhook", bytes.NewReader(body))
		req.Header.Set("X-Fake-Signature", validSig)
		req.Header.Set("X-Aura-Webhook-Timestamp", strconv.FormatInt(now.Unix(), 10))
		ev, err := p.VerifyWebhook(req, body)
		if err != nil {
			t.Fatalf("VerifyWebhook valid: %v", err)
		}
		if ev.Kind != telephony.ProviderEventAnswered || ev.CallID != "call-1" {
			t.Fatalf("unexpected event: %+v", ev)
		}

		badSigReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://aura.example/telephony/webhook", bytes.NewReader(body))
		badSigReq.Header.Set("X-Fake-Signature", "invalid")
		badSigReq.Header.Set("X-Aura-Webhook-Timestamp", strconv.FormatInt(now.Unix(), 10))
		if _, err := p.VerifyWebhook(badSigReq, body); !fault.HasCode(err, telephony.ErrorCodeWebhookInvalidSignature) {
			t.Fatalf("bad sig err = %v, want %s", err, telephony.ErrorCodeWebhookInvalidSignature)
		}

		staleReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://aura.example/telephony/webhook", bytes.NewReader(body))
		staleReq.Header.Set("X-Fake-Signature", validSig)
		staleReq.Header.Set("X-Aura-Webhook-Timestamp", strconv.FormatInt(now.Add(-6*time.Minute).Unix(), 10))
		if _, err := p.VerifyWebhook(staleReq, body); !fault.HasCode(err, telephony.ErrorCodeWebhookReplayRejected) {
			t.Fatalf("stale webhook err = %v, want %s", err, telephony.ErrorCodeWebhookReplayRejected)
		}

		badNonceReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://aura.example/telephony/media", http.NoBody)
		badNonceReq.Header.Set("X-Aura-Stream-Nonce", "wrong-nonce")
		if _, err := p.AcceptMediaStream(t.Context(), "call-1", "nonce-1", httptest.NewRecorder(), badNonceReq); !fault.HasCode(err, telephony.ErrorCodeStreamNonceMismatch) {
			t.Fatalf("bad nonce err = %v, want %s", err, telephony.ErrorCodeStreamNonceMismatch)
		}

		okNonceReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://aura.example/telephony/media", http.NoBody)
		okNonceReq.Header.Set("X-Aura-Stream-Nonce", "nonce-1")
		stream, err := p.AcceptMediaStream(t.Context(), "call-1", "nonce-1", httptest.NewRecorder(), okNonceReq)
		if err != nil {
			t.Fatalf("AcceptMediaStream valid: %v", err)
		}
		if err := stream.Send(t.Context(), telephony.MediaFrame{Encoding: telephony.EncodingPCM16K, Payload: make([]byte, 320), Seq: 1}); err != nil {
			t.Fatalf("stream.Send: %v", err)
		}
		_ = stream.Close()
		if err := p.Hangup(t.Context(), res.ProviderCallSID); err != nil {
			t.Fatalf("Hangup: %v", err)
		}
	})

	t.Run("twilio_adapter", func(t *testing.T) {
		t.Setenv("TEST_TWILIO_SID", "AC1234567890")
		t.Setenv("TEST_TWILIO_TOKEN", "twilio-auth-secret-token")

		var dialedFrom, dialedTo string
		var hungUp bool
		mockTwilio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, pass, ok := r.BasicAuth()
			if !ok || user != "AC1234567890" || pass != "twilio-auth-secret-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = r.ParseForm()
			if strings.HasSuffix(r.URL.Path, "/Calls.json") {
				dialedFrom = r.FormValue("From")
				dialedTo = r.FormValue("To")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"sid":"CA999988887777"}`))
				return
			}
			if strings.Contains(r.URL.Path, "/Calls/CA999988887777.json") {
				hungUp = r.FormValue("Status") == "completed"
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"sid":"CA999988887777","status":"completed"}`))
				return
			}
			http.NotFound(w, r)
		}))
		defer mockTwilio.Close()

		sidRef, _ := secret.ParseRef("env://TEST_TWILIO_SID")
		tokRef, _ := secret.ParseRef("env://TEST_TWILIO_TOKEN")
		webhookURL := "https://aura.example/v1/telephony/webhook?call_id=call-tw-1"

		adapter, err := twilio.New(&twilio.Config{
			APIBaseURL:       mockTwilio.URL,
			AccountSIDRef:    sidRef,
			AuthTokenRef:     tokRef,
			WebhookPublicURL: webhookURL,
			AllowLoopback:    true,
			Now:              func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("twilio.New: %v", err)
		}

		res, err := adapter.Dial(t.Context(), &telephony.DialRequest{
			CallID:         "call-tw-1",
			IdempotencyKey: "idem-tw-1",
			FromE164:       "+14155550100",
			ToE164:         "+14155550102",
			StreamNonce:    "nonce-tw-1",
			WebhookURL:     webhookURL,
			MediaStreamURL: "wss://aura.example/v1/telephony/media",
			MaxDuration:    5 * time.Minute,
		})
		if err != nil {
			t.Fatalf("twilio.Dial: %v", err)
		}
		if res.ProviderCallSID != "CA999988887777" || dialedFrom != "+14155550100" || dialedTo != "+14155550102" {
			t.Fatalf("unexpected dial result: %+v from=%s to=%s", res, dialedFrom, dialedTo)
		}

		form := url.Values{}
		form.Set("CallSid", "CA999988887777")
		form.Set("CallStatus", "in-progress")
		form.Set("Timestamp", now.Format(time.RFC3339))
		body := []byte(form.Encode())
		sig := telephony.ComputeTwilioSignature("twilio-auth-secret-token", webhookURL, form)

		wReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, webhookURL, bytes.NewReader(body))
		wReq.Header.Set("X-Twilio-Signature", sig)
		ev, err := adapter.VerifyWebhook(wReq, body)
		if err != nil {
			t.Fatalf("twilio.VerifyWebhook valid: %v", err)
		}
		if ev.Kind != telephony.ProviderEventAnswered || ev.ProviderCallSID != "CA999988887777" || ev.CallID != "call-tw-1" {
			t.Fatalf("unexpected webhook event: %+v", ev)
		}

		badReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, webhookURL, bytes.NewReader(body))
		badReq.Header.Set("X-Twilio-Signature", "bad-sig")
		if _, err := adapter.VerifyWebhook(badReq, body); !fault.HasCode(err, telephony.ErrorCodeWebhookInvalidSignature) {
			t.Fatalf("bad sig err = %v, want %s", err, telephony.ErrorCodeWebhookInvalidSignature)
		}

		staleForm := url.Values{}
		staleForm.Set("CallSid", "CA999988887777")
		staleForm.Set("CallStatus", "in-progress")
		staleForm.Set("Timestamp", now.Add(-6*time.Minute).Format(time.RFC3339))
		staleBody := []byte(staleForm.Encode())
		staleSig := telephony.ComputeTwilioSignature("twilio-auth-secret-token", webhookURL, staleForm)
		staleReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, webhookURL, bytes.NewReader(staleBody))
		staleReq.Header.Set("X-Twilio-Signature", staleSig)
		staleReq.Header.Set("X-Aura-Webhook-Timestamp", strconv.FormatInt(now.Unix(), 10))
		if _, err := adapter.VerifyWebhook(staleReq, staleBody); !fault.HasCode(err, telephony.ErrorCodeWebhookReplayRejected) {
			t.Fatalf("stale webhook with spoofed header err = %v, want %s", err, telephony.ErrorCodeWebhookReplayRejected)
		}

		adapterBaseOnly, err := twilio.New(&twilio.Config{
			APIBaseURL:       mockTwilio.URL,
			AccountSIDRef:    sidRef,
			AuthTokenRef:     tokRef,
			WebhookPublicURL: "https://aura.example/v1/telephony/webhook",
			AllowLoopback:    true,
			Now:              func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("twilio.New base-only: %v", err)
		}
		qReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, webhookURL, bytes.NewReader(body))
		qReq.Header.Set("X-Twilio-Signature", sig)
		if _, err := adapterBaseOnly.VerifyWebhook(qReq, body); err != nil {
			t.Fatalf("VerifyWebhook preserving query string: %v", err)
		}

		streamDone := make(chan error, 1)
		wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			stream, aerr := adapter.AcceptMediaStream(r.Context(), "call-tw-1", "nonce-tw-1", w, r)
			if aerr != nil {
				streamDone <- aerr
				return
			}
			defer func() { _ = stream.Close() }()
			select {
			case frame := <-stream.Recv():
				pcm16, terr := telephony.TranscodeFrame(frame, telephony.EncodingPCM16K)
				if terr != nil {
					streamDone <- terr
					return
				}
				if serr := stream.Send(r.Context(), pcm16); serr != nil {
					streamDone <- serr
					return
				}
				streamDone <- nil
			case <-time.After(3 * time.Second):
				streamDone <- context.DeadlineExceeded
			}
		}))
		defer wsServer.Close()

		wsURL := "ws" + strings.TrimPrefix(wsServer.URL, "http")
		conn, resp, err := websocket.Dial(t.Context(), wsURL, nil)
		if err != nil {
			t.Fatalf("websocket.Dial: %v", err)
		}
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

		startMsg := `{"event":"start","start":{"streamSid":"MZ123","callSid":"CA999988887777","customParameters":{"call_id":"call-tw-1","stream_nonce":"nonce-tw-1"}}}`
		if err := conn.Write(t.Context(), websocket.MessageText, []byte(startMsg)); err != nil {
			t.Fatalf("write start: %v", err)
		}
		samplePCMU := []byte{0xff, 0x80, 0x7f, 0x10, 0x20, 0x30, 0x40, 0x50}
		mediaMsg := `{"event":"media","media":{"payload":"` + base64.StdEncoding.EncodeToString(samplePCMU) + `"}}`
		if err := conn.Write(t.Context(), websocket.MessageText, []byte(mediaMsg)); err != nil {
			t.Fatalf("write media: %v", err)
		}
		_, echoData, err := conn.Read(t.Context())
		if err != nil {
			t.Fatalf("read echoed media: %v", err)
		}
		if !strings.Contains(string(echoData), `"event":"media"`) {
			t.Fatalf("unexpected echoed payload: %s", string(echoData))
		}
		if err := <-streamDone; err != nil {
			t.Fatalf("stream handler error: %v", err)
		}

		if err := adapter.Hangup(t.Context(), "CA999988887777"); err != nil {
			t.Fatalf("twilio.Hangup: %v", err)
		}
		if !hungUp {
			t.Fatalf("expected Twilio hangup request to set Status=completed")
		}
	})
}
