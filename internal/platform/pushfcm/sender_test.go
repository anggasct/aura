package pushfcm_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/pushfcm"
)

func testServiceAccountJSON(t *testing.T, projectID, tokenURI string) string {
	t.Helper()
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	raw, err := json.Marshal(map[string]string{
		"project_id":   projectID,
		"client_email": "push@example.iam.gserviceaccount.com",
		"private_key":  pemStr,
		"token_uri":    tokenURI,
	})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(raw)
}

func TestSenderSendEncryptedCachesTokenAndFormatsPayload(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var oauthCalls int
	var capturedPath string
	var capturedAuth string
	var capturedBody map[string]any
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			oauthCalls++
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"ya29.test-fcm","expires_in":3600}`))
		default:
			capturedPath = r.URL.Path
			capturedAuth = r.Header.Get("authorization")
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &capturedBody)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"name":"projects/aura-prod/messages/1"}`))
		}
	}))
	defer srv.Close()

	saJSON := testServiceAccountJSON(t, "aura-prod", srv.URL+"/token")
	sender := pushfcm.NewSender(&pushfcm.SenderOptions{
		ServiceAccountJSON: func() (string, error) { return saJSON, nil },
		BaseURL:            srv.URL,
		HTTPClient:         srv.Client(),
	})

	for range 2 {
		if err := sender.SendEncrypted(ctx, "fcm-device-tok", "opaque-b64url-body", pushfcm.PriorityHigh, 3600*time.Second); err != nil {
			t.Fatalf("SendEncrypted: %v", err)
		}
	}
	if oauthCalls != 1 {
		t.Fatalf("oauth calls = %d, want 1", oauthCalls)
	}
	if capturedPath != "/v1/projects/aura-prod/messages:send" {
		t.Fatalf("path = %q", capturedPath)
	}
	if capturedAuth != "Bearer ya29.test-fcm" {
		t.Fatalf("authorization = %q", capturedAuth)
	}
	msg, ok := capturedBody["message"].(map[string]any)
	if !ok {
		t.Fatalf("missing message in %v", capturedBody)
	}
	if msg["token"] != "fcm-device-tok" {
		t.Fatalf("token = %v", msg["token"])
	}
	data, ok := msg["data"].(map[string]any)
	if !ok {
		t.Fatalf("missing data in %v", msg)
	}
	if len(data) != 1 || data["e"] != "opaque-b64url-body" {
		t.Fatalf("data = %v, want only e=opaque-b64url-body", data)
	}
	android, ok := msg["android"].(map[string]any)
	if !ok {
		t.Fatalf("missing android in %v", msg)
	}
	if android["priority"] != "HIGH" || android["ttl"] != "3600s" {
		t.Fatalf("android = %v", android)
	}
}

func TestSenderErrorClassificationAndRetryAfter(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var respStatus int
	var respBody string
	var retryAfter string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"ya29.test","expires_in":3600}`))
			return
		}
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(respStatus)
		_, _ = w.Write([]byte(respBody))
	}))
	defer srv.Close()

	saJSON := testServiceAccountJSON(t, "aura-prod", srv.URL+"/token")
	sender := pushfcm.NewSender(&pushfcm.SenderOptions{
		ProjectID:          "aura-prod",
		ServiceAccountJSON: func() (string, error) { return saJSON, nil },
		BaseURL:            srv.URL,
		HTTPClient:         srv.Client(),
	})

	respStatus = http.StatusNotFound
	respBody = `{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`
	err := sender.SendEncrypted(ctx, "gone-token", "body", pushfcm.PriorityNormal, 60*time.Second)
	if !fault.HasCode(err, pushfcm.ErrorCodeUnregistered) {
		t.Fatalf("expected unregistered error, got %v", err)
	}

	respStatus = http.StatusTooManyRequests
	retryAfter = "45"
	respBody = `{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"errorCode":"QUOTA_EXCEEDED"}]}}`
	err = sender.SendEncrypted(ctx, "tok", "body", pushfcm.PriorityNormal, 60*time.Second)
	if !fault.HasCode(err, pushfcm.ErrorCodeRateLimited) {
		t.Fatalf("expected rate_limited error, got %v", err)
	}
	de, ok := pushfcm.AsDeliveryError(err)
	if !ok || de.RetryAfter != 45*time.Second {
		t.Fatalf("expected RetryAfter=45s, got ok=%v de=%+v", ok, de)
	}

	respStatus = http.StatusServiceUnavailable
	retryAfter = "12"
	respBody = `{"error":{"status":"UNAVAILABLE"}}`
	err = sender.SendEncrypted(ctx, "tok", "body", pushfcm.PriorityNormal, 60*time.Second)
	if !fault.HasCode(err, pushfcm.ErrorCodeTransient) {
		t.Fatalf("expected transient error, got %v", err)
	}
	de, ok = pushfcm.AsDeliveryError(err)
	if !ok || de.RetryAfter != 12*time.Second {
		t.Fatalf("expected RetryAfter=12s, got ok=%v de=%+v", ok, de)
	}
}

func TestSenderConcurrentRefreshSingleflightAndProjectIDRaceFree(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var oauthCalls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			oauthCalls.Add(1)
			time.Sleep(25 * time.Millisecond)
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"ya29.concurrent","expires_in":3600}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"name":"projects/aura-prod/messages/1"}`))
	}))
	defer srv.Close()

	saJSON := testServiceAccountJSON(t, "aura-prod", srv.URL+"/token")
	sender := pushfcm.NewSender(&pushfcm.SenderOptions{
		ServiceAccountJSON: func() (string, error) { return saJSON, nil },
		BaseURL:            srv.URL,
		HTTPClient:         srv.Client(),
	})

	const workers = 16
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			_ = sender.ProjectID()
			err := sender.SendEncrypted(ctx, "fcm-tok", "opaque", pushfcm.PriorityNormal, 60*time.Second)
			_ = sender.ProjectID()
			errCh <- err
		}()
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent SendEncrypted failed: %v", err)
		}
	}
	if got := oauthCalls.Load(); got != 1 {
		t.Fatalf("oauth token calls = %d, want 1", got)
	}
	if got := sender.ProjectID(); got != "aura-prod" {
		t.Fatalf("ProjectID = %q, want aura-prod", got)
	}
}

func TestSenderInvalidatesCachedOAuthTokenOn401(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var oauthCalls atomic.Int32
	var sendCalls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			n := oauthCalls.Add(1)
			w.Header().Set("content-type", "application/json")
			if n == 1 {
				_, _ = w.Write([]byte(`{"access_token":"ya29.stale","expires_in":3600}`))
			} else {
				_, _ = w.Write([]byte(`{"access_token":"ya29.fresh","expires_in":3600}`))
			}
			return
		}
		if sendCalls.Add(1) == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"status":"UNAUTHENTICATED"}}`))
			return
		}
		if r.Header.Get("authorization") != "Bearer ya29.fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"name":"projects/aura-prod/messages/2"}`))
	}))
	defer srv.Close()

	saJSON := testServiceAccountJSON(t, "aura-prod", srv.URL+"/token")
	sender := pushfcm.NewSender(&pushfcm.SenderOptions{
		ProjectID:          "aura-prod",
		ServiceAccountJSON: func() (string, error) { return saJSON, nil },
		BaseURL:            srv.URL,
		HTTPClient:         srv.Client(),
	})

	if err := sender.SendEncrypted(ctx, "tok", "body", pushfcm.PriorityNormal, 60*time.Second); !fault.HasCode(err, pushfcm.ErrorCodePermanent) {
		t.Fatalf("first send on 401: got %v, want permanent", err)
	}
	if err := sender.SendEncrypted(ctx, "tok", "body", pushfcm.PriorityNormal, 60*time.Second); err != nil {
		t.Fatalf("second send after 401 token invalidation: %v", err)
	}
	if got := oauthCalls.Load(); got != 2 {
		t.Fatalf("oauth calls = %d, want 2 after 401 invalidation", got)
	}
}
