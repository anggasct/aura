package relayserver_test

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/relayserver"
)

type movableClock struct {
	mu  sync.Mutex
	now time.Time
}

func newMovableClock(t time.Time) *movableClock {
	return &movableClock{now: t.UTC()}
}

func (c *movableClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *movableClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fcmStubState struct {
	mu           sync.Mutex
	status       int
	body         string
	retryAfter   string
	requests     []string
	lastBodyJSON map[string]any
}

func newFCMStub(t *testing.T) (*httptest.Server, *fcmStubState) {
	t.Helper()
	st := &fcmStubState{
		status: http.StatusOK,
		body:   `{"name":"projects/aura-test-proj/messages/1"}`,
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"ya29.stub-token","expires_in":3600}`))
			return
		}
		raw, _ := io.ReadAll(r.Body)
		st.mu.Lock()
		st.requests = append(st.requests, string(raw))
		var parsed map[string]any
		_ = json.Unmarshal(raw, &parsed)
		st.lastBodyJSON = parsed
		status := st.status
		body := st.body
		retryAfter := st.retryAfter
		st.mu.Unlock()
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, st
}

func writePushTestFiles(t *testing.T, dir, projectID, tokenURI string, secrets []string) (credsPath, secretPath string) {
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
	saJSON, err := json.Marshal(map[string]string{
		"project_id":   projectID,
		"client_email": "push@aura-test-proj.iam.gserviceaccount.com",
		"private_key":  pemStr,
		"token_uri":    tokenURI,
	})
	if err != nil {
		t.Fatalf("marshal sa: %v", err)
	}
	credsPath = filepath.Join(dir, "fcm-creds.json")
	if err := os.WriteFile(credsPath, saJSON, 0o600); err != nil {
		t.Fatalf("write creds: %v", err)
	}
	secretPath = filepath.Join(dir, "push-secrets.txt")
	if err := os.WriteFile(secretPath, []byte(strings.Join(secrets, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write secrets: %v", err)
	}
	return credsPath, secretPath
}

type httpResult struct {
	statusCode int
	header     http.Header
	body       []byte
}

func postJSON(t *testing.T, client *http.Client, url string, payload any, headers http.Header) httpResult {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("post %s: %v", url, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return httpResult{statusCode: resp.StatusCode, header: resp.Header.Clone(), body: body}
}

func registerHandle(t *testing.T, tsURL, token, projectID string, serverPub ed25519.PublicKey) string {
	t.Helper()
	res := postJSON(t, http.DefaultClient, tsURL+"/v1/push/register", relayproto.PushRegisterRequest{
		Token:     token,
		ProjectID: projectID,
		ServerKey: base64.StdEncoding.EncodeToString(serverPub),
	}, nil)
	if res.statusCode != http.StatusOK {
		t.Fatalf("register status = %d body = %s", res.statusCode, res.body)
	}
	var out relayproto.PushRegisterResponse
	if err := json.Unmarshal(res.body, &out); err != nil || out.Handle == "" {
		t.Fatalf("decode register response: err=%v body=%s", err, res.body)
	}
	return out.Handle
}

func encryptSampleBody(t *testing.T, uaPub, authSecret []byte, payload *relayproto.PushPayload) string {
	t.Helper()
	plain, err := relayproto.EncodePushPayload(payload)
	if err != nil {
		t.Fatalf("EncodePushPayload: %v", err)
	}
	ct, err := relayproto.EncryptWebPush(uaPub, authSecret, plain)
	if err != nil {
		t.Fatalf("EncryptWebPush: %v", err)
	}
	encoded, err := relayproto.EncodeWebPushGatewayBody(ct)
	if err != nil {
		t.Fatalf("EncodeWebPushGatewayBody: %v", err)
	}
	return encoded
}

func TestPushGatewayEndToEndEncryptionAndSingleRetryClockSync(t *testing.T) {
	t.Parallel()

	fcmSrv, fcmState := newFCMStub(t)
	clk := newMovableClock(time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC))
	secret1 := strings.Repeat("11", 32)
	credsPath, secretPath := writePushTestFiles(t, t.TempDir(), "aura-test-proj", fcmSrv.URL+"/token", []string{secret1})

	cfg := relayserver.DefaultConfig()
	cfg.PublicHosts = []string{"relay.push.test"}
	cfg.PushCredentialsFile = credsPath
	cfg.PushSecretFile = secretPath
	cfg.PushFCMBaseURL = fcmSrv.URL
	cfg.PushHTTPClient = fcmSrv.Client()
	cfg.PushClock = clk.Now

	srv, err := relayserver.New(&cfg)
	if err != nil {
		t.Fatalf("relayserver.New: %v", err)
	}
	if !srv.PushEnabled() {
		t.Fatal("expected PushEnabled() == true")
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	serverPub, serverPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	uaPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("p256 GenerateKey: %v", err)
	}
	authSecret := make([]byte, relayproto.PushAuthSecretBytes)
	_, _ = rand.Read(authSecret)

	const fcmToken = "fcm_phone_token_only_seen_by_gateway"
	handle := registerHandle(t, ts.URL, fcmToken, "aura-test-proj", serverPub)
	if strings.Contains(handle, fcmToken) {
		t.Fatal("handle must seal token, not embed it in plaintext")
	}

	const titleSecret = "Aura needs your OK"
	const textSecret = "Approve secret transfer to Acme <$500>"
	wantPayload := &relayproto.PushPayload{
		V:          1,
		DeliveryID: "del_e2e_1",
		Event:      "approval",
		Ref:        "apr_999",
		Title:      titleSecret,
		Text:       textSecret,
		SentAt:     "2026-12-25T15:00:00Z",
	}
	encodedBody := encryptSampleBody(t, uaPriv.PublicKey().Bytes(), authSecret, wantPayload)

	skewedServerClock := func() time.Time { return clk.Now().Add(10 * time.Minute) }
	gwClient, err := relayproto.NewPushGatewayClient(&relayproto.PushGatewayClientOptions{
		BaseURL:          ts.URL,
		ServerPrivateKey: serverPriv,
		Clock:            skewedServerClock,
	})
	if err != nil {
		t.Fatalf("NewPushGatewayClient: %v", err)
	}

	if err := gwClient.Send(t.Context(), handle, encodedBody, relayproto.PushPriorityHigh, 3600); err != nil {
		t.Fatalf("gwClient.Send with initial empty epoch & +10m clock skew: %v", err)
	}
	if gwClient.Epoch() == "" {
		t.Fatal("expected client to cache gateway epoch after 409 clock sync")
	}

	fcmState.mu.Lock()
	if len(fcmState.requests) != 1 {
		fcmState.mu.Unlock()
		t.Fatalf("fcm requests = %d, want 1", len(fcmState.requests))
	}
	fcmRaw := fcmState.requests[0]
	fcmParsed := fcmState.lastBodyJSON
	fcmState.mu.Unlock()

	for _, forbidden := range []string{titleSecret, textSecret, "del_e2e_1", "apr_999", "approval"} {
		if strings.Contains(fcmRaw, forbidden) {
			t.Fatalf("FCM stand-in received readable plaintext %q in %s", forbidden, fcmRaw)
		}
	}
	msg, ok := fcmParsed["message"].(map[string]any)
	if !ok {
		t.Fatalf("missing message in %v", fcmParsed)
	}
	if msg["token"] != fcmToken {
		t.Fatalf("fcm token = %v, want %s", msg["token"], fcmToken)
	}
	data, ok := msg["data"].(map[string]any)
	if !ok {
		t.Fatalf("missing data in %v", msg)
	}
	wireE, ok := data["e"].(string)
	if !ok || wireE != encodedBody {
		t.Fatalf("fcm data.e mismatch: ok=%v", ok)
	}
	android, ok := msg["android"].(map[string]any)
	if !ok || android["priority"] != "HIGH" || android["ttl"] != "3600s" {
		t.Fatalf("fcm android = %v", android)
	}

	ctBytes, err := relayproto.DecodeWebPushGatewayBody(wireE)
	if err != nil {
		t.Fatalf("DecodeWebPushGatewayBody: %v", err)
	}
	plainBytes, err := relayproto.DecryptWebPush(uaPriv, authSecret, ctBytes)
	if err != nil {
		t.Fatalf("DecryptWebPush: %v", err)
	}
	var gotPayload relayproto.PushPayload
	if err := json.Unmarshal(plainBytes, &gotPayload); err != nil {
		t.Fatalf("unmarshal decrypted payload: %v", err)
	}
	if gotPayload != *wantPayload {
		t.Fatalf("decrypted payload = %+v, want %+v", gotPayload, *wantPayload)
	}
}

func TestPushGatewayHandleBindingRotationExpiryAndRestartReplayProtection(t *testing.T) {
	t.Parallel()

	fcmSrv, fcmState := newFCMStub(t)
	clk := newMovableClock(time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC))
	dir := t.TempDir()
	secretOld := strings.Repeat("aa", 32)
	secretNew := strings.Repeat("bb", 32)
	credsPath, secretPath := writePushTestFiles(t, dir, "aura-test-proj", fcmSrv.URL+"/token", []string{secretOld})

	startGateway := func(secrets []string) (*relayserver.Server, *httptest.Server) {
		if err := os.WriteFile(secretPath, []byte(strings.Join(secrets, "\n")+"\n"), 0o600); err != nil {
			t.Fatalf("write secrets: %v", err)
		}
		cfg := relayserver.DefaultConfig()
		cfg.PublicHosts = []string{"relay.push.test"}
		cfg.PushCredentialsFile = credsPath
		cfg.PushSecretFile = secretPath
		cfg.PushFCMBaseURL = fcmSrv.URL
		cfg.PushHTTPClient = fcmSrv.Client()
		cfg.PushClock = clk.Now
		srv, err := relayserver.New(&cfg)
		if err != nil {
			t.Fatalf("relayserver.New: %v", err)
		}
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		return srv, ts
	}

	_, ts1 := startGateway([]string{secretOld})

	serverAPub, serverAPriv, _ := ed25519.GenerateKey(rand.Reader)
	_, serverBPriv, _ := ed25519.GenerateKey(rand.Reader)
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := bytes.Repeat([]byte{0x42}, 16)
	bodyB64 := encryptSampleBody(t, uaPriv.PublicKey().Bytes(), authSecret, &relayproto.PushPayload{
		DeliveryID: "del_rot_1", Event: "test", Title: "It works", Text: "Hello", SentAt: "2026-12-25T15:00:00Z",
	})

	handleOld := registerHandle(t, ts1.URL, "tok_phone_rot", "aura-test-proj", serverAPub)

	clientB, err := relayproto.NewPushGatewayClient(&relayproto.PushGatewayClientOptions{
		BaseURL: ts1.URL, ServerPrivateKey: serverBPriv, Clock: clk.Now,
	})
	if err != nil {
		t.Fatalf("NewPushGatewayClient B: %v", err)
	}
	if err := clientB.Send(t.Context(), handleOld, bodyB64, relayproto.PushPriorityNormal, 60); !fault.HasCode(err, relayproto.ErrorCodeInvalidSignature) {
		t.Fatalf("expected invalid_signature when server B signs server A's handle, got %v", err)
	}

	clientA, err := relayproto.NewPushGatewayClient(&relayproto.PushGatewayClientOptions{
		BaseURL: ts1.URL, ServerPrivateKey: serverAPriv, Clock: clk.Now,
	})
	if err != nil {
		t.Fatalf("NewPushGatewayClient A: %v", err)
	}
	if err := clientA.Send(t.Context(), handleOld, bodyB64, relayproto.PushPriorityHigh, 300); err != nil {
		t.Fatalf("clientA send before restart: %v", err)
	}
	epoch1 := clientA.Epoch()

	capturedReplay := relayproto.PushSendRequest{
		Epoch:    epoch1,
		Handle:   handleOld,
		Body:     bodyB64,
		Priority: relayproto.PushPriorityHigh,
		TTL:      300,
		Time:     clk.Now().Add(2 * time.Minute).Unix(),
		Nonce:    "pre-restart-plus-skew-nonce",
	}
	if err := relayproto.SignPushSendRequest(serverAPriv, &capturedReplay); err != nil {
		t.Fatalf("sign replay req: %v", err)
	}
	res := postJSON(t, http.DefaultClient, ts1.URL+"/v1/push/send", capturedReplay, nil)
	if res.statusCode != http.StatusAccepted {
		t.Fatalf("initial +2m skew send status = %d, want 202", res.statusCode)
	}

	_, ts2 := startGateway([]string{secretNew, secretOld})

	fcmState.mu.Lock()
	fcmCountBefore := len(fcmState.requests)
	fcmState.mu.Unlock()

	replayRes := postJSON(t, http.DefaultClient, ts2.URL+"/v1/push/send", capturedReplay, nil)
	if replayRes.statusCode != http.StatusConflict {
		t.Fatalf("replay after restart status = %d body = %s, want 409 clock", replayRes.statusCode, replayRes.body)
	}
	var clockErr relayproto.PushGatewayErrorResponse
	if err := json.Unmarshal(replayRes.body, &clockErr); err != nil || clockErr.Error != "clock" || clockErr.Epoch == "" || clockErr.Epoch == epoch1 {
		t.Fatalf("expected fresh epoch in 409 clock response, got %+v (old=%s)", clockErr, epoch1)
	}

	fcmState.mu.Lock()
	fcmCountAfter := len(fcmState.requests)
	fcmState.mu.Unlock()
	if fcmCountAfter != fcmCountBefore {
		t.Fatal("replayed pre-restart request must not be delivered to FCM")
	}

	clientAOnTS2, err := relayproto.NewPushGatewayClient(&relayproto.PushGatewayClientOptions{
		BaseURL: ts2.URL, ServerPrivateKey: serverAPriv, Clock: func() time.Time { return clk.Now().Add(2 * time.Minute) },
	})
	if err != nil {
		t.Fatalf("NewPushGatewayClient ts2: %v", err)
	}
	if err := clientAOnTS2.Send(t.Context(), handleOld, bodyB64, relayproto.PushPriorityHigh, 300); err != nil {
		t.Fatalf("old handle should still open during rotation and recover on single retry: %v", err)
	}

	handleNew := registerHandle(t, ts2.URL, "tok_phone_new", "aura-test-proj", serverAPub)

	_, ts3 := startGateway([]string{secretNew})
	clientAOnTS3, _ := relayproto.NewPushGatewayClient(&relayproto.PushGatewayClientOptions{
		BaseURL: ts3.URL, ServerPrivateKey: serverAPriv, Clock: clk.Now,
	})
	if err := clientAOnTS3.Send(t.Context(), handleNew, bodyB64, relayproto.PushPriorityNormal, 60); err != nil {
		t.Fatalf("new handle should succeed after old secret removed: %v", err)
	}
	if err := clientAOnTS3.Send(t.Context(), handleOld, bodyB64, relayproto.PushPriorityNormal, 60); !fault.HasCode(err, relayproto.ErrorCodeTokenGone) {
		t.Fatalf("old handle should return token_gone after old secret removed, got %v", err)
	}

	clk.Advance(90*24*time.Hour + time.Second)
	if err := clientAOnTS3.Send(t.Context(), handleNew, bodyB64, relayproto.PushPriorityNormal, 60); !fault.HasCode(err, relayproto.ErrorCodeTokenGone) {
		t.Fatalf("handle older than 90 days must return token_gone, got %v", err)
	}
}

func TestPushGatewayRefusalsReplayStoreLimitsAndMetrics(t *testing.T) {
	t.Parallel()

	fcmSrv, fcmState := newFCMStub(t)
	clk := newMovableClock(time.Date(2026, 12, 25, 16, 0, 0, 0, time.UTC))
	secret := strings.Repeat("cc", 32)
	credsPath, secretPath := writePushTestFiles(t, t.TempDir(), "aura-test-proj", fcmSrv.URL+"/token", []string{secret})

	cfg := relayserver.DefaultConfig()
	cfg.PublicHosts = []string{"relay.push.test"}
	cfg.ClientIPHeader = "CF-Connecting-IP"
	cfg.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	cfg.PushCredentialsFile = credsPath
	cfg.PushSecretFile = secretPath
	cfg.PushFCMBaseURL = fcmSrv.URL
	cfg.PushHTTPClient = fcmSrv.Client()
	cfg.PushClock = clk.Now
	cfg.PushMaxNonceEntries = 3

	srv, err := relayserver.New(&cfg)
	if err != nil {
		t.Fatalf("relayserver.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	serverPub, serverPriv, _ := ed25519.GenerateKey(rand.Reader)
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := bytes.Repeat([]byte{0x11}, 16)
	validBody := encryptSampleBody(t, uaPriv.PublicKey().Bytes(), authSecret, &relayproto.PushPayload{
		DeliveryID: "del_ref_1", Event: "test", Title: "T", Text: "B", SentAt: "2026-12-25T16:00:00Z",
	})

	badRegCases := []relayproto.PushRegisterRequest{
		{Token: "", ProjectID: "aura-test-proj", ServerKey: base64.RawURLEncoding.EncodeToString(serverPub)},
		{Token: strings.Repeat("a", 4097), ProjectID: "aura-test-proj", ServerKey: base64.RawURLEncoding.EncodeToString(serverPub)},
		{Token: "tok", ProjectID: "foreign-proj", ServerKey: base64.RawURLEncoding.EncodeToString(serverPub)},
		{Token: "tok", ProjectID: strings.Repeat("p", 129), ServerKey: base64.RawURLEncoding.EncodeToString(serverPub)},
		{Token: "tok", ProjectID: "aura-test-proj", ServerKey: "not-32-bytes"},
	}
	for i, tc := range badRegCases {
		hdr := http.Header{"CF-Connecting-IP": {fmt.Sprintf("198.51.100.%d", i+1)}}
		res := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/register", tc, hdr)
		if res.statusCode != http.StatusBadRequest {
			t.Fatalf("bad register case %d status = %d, want 400", i, res.statusCode)
		}
	}

	handle := registerHandle(t, ts.URL, "tok_refusal", "aura-test-proj", serverPub)

	overBody := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x55}, 2049))
	overReq := relayproto.PushSendRequest{
		Epoch: "any", Handle: handle, Body: overBody, Priority: relayproto.PushPriorityHigh, TTL: 60, Time: clk.Now().Unix(), Nonce: "n-over",
	}
	_ = relayproto.SignPushSendRequest(serverPriv, &overReq)
	overRes := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", overReq, nil)
	if overRes.statusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", overRes.statusCode)
	}

	probe := relayproto.PushSendRequest{
		Epoch: "", Handle: handle, Body: validBody, Priority: relayproto.PushPriorityHigh, TTL: 60, Time: clk.Now().Unix(), Nonce: "probe-nonce",
	}
	_ = relayproto.SignPushSendRequest(serverPriv, &probe)
	probeRes := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", probe, nil)
	if probeRes.statusCode != http.StatusConflict {
		t.Fatalf("probe status = %d, want 409", probeRes.statusCode)
	}
	var clkResp relayproto.PushGatewayErrorResponse
	_ = json.Unmarshal(probeRes.body, &clkResp)
	epoch := clkResp.Epoch

	makeSigned := func(nonce string) relayproto.PushSendRequest {
		r := relayproto.PushSendRequest{
			Epoch: epoch, Handle: handle, Body: validBody, Priority: relayproto.PushPriorityHigh, TTL: 60, Time: clk.Now().Unix(), Nonce: nonce,
		}
		_ = relayproto.SignPushSendRequest(serverPriv, &r)
		return r
	}

	first := makeSigned("dup-nonce-1")
	if r := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", first, nil); r.statusCode != http.StatusAccepted {
		t.Fatalf("first send status = %d, want 202", r.statusCode)
	}
	if r := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", first, nil); r.statusCode != http.StatusUnauthorized {
		t.Fatalf("replayed nonce status = %d, want 401", r.statusCode)
	}

	if r := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", makeSigned("n2"), nil); r.statusCode != http.StatusAccepted {
		t.Fatalf("n2 status = %d, want 202", r.statusCode)
	}
	if r := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", makeSigned("n3"), nil); r.statusCode != http.StatusAccepted {
		t.Fatalf("n3 status = %d, want 202", r.statusCode)
	}
	fullRes := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", makeSigned("n4-full"), nil)
	if fullRes.statusCode != http.StatusTooManyRequests || fullRes.header.Get("Retry-After") == "" {
		t.Fatalf("bounded nonce store full status = %d Retry-After = %q, want 429 with Retry-After", fullRes.statusCode, fullRes.header.Get("Retry-After"))
	}

	clk.Advance(6 * time.Minute)
	if r := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", makeSigned("n5-after-evict"), nil); r.statusCode != http.StatusAccepted {
		t.Fatalf("send after nonce expiry status = %d, want 202", r.statusCode)
	}

	fcmState.mu.Lock()
	fcmState.status = http.StatusNotFound
	fcmState.body = `{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`
	fcmState.mu.Unlock()
	if r := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", makeSigned("n-unreg"), nil); r.statusCode != http.StatusNotFound {
		t.Fatalf("unregistered FCM status = %d, want 404", r.statusCode)
	}

	fcmState.mu.Lock()
	fcmState.status = http.StatusServiceUnavailable
	fcmState.body = `{"error":{"status":"UNAVAILABLE"}}`
	fcmState.retryAfter = "15"
	fcmState.mu.Unlock()
	unavailRes := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", makeSigned("n-503"), nil)
	if unavailRes.statusCode != http.StatusServiceUnavailable {
		t.Fatalf("503 FCM status = %d, want 503", unavailRes.statusCode)
	}
}

func TestPushGatewayRateLimitsAndGlobalCapMetric(t *testing.T) {
	t.Parallel()

	fcmSrv, _ := newFCMStub(t)
	clk := newMovableClock(time.Date(2026, 12, 25, 17, 0, 0, 0, time.UTC))
	secret := strings.Repeat("dd", 32)
	credsPath, secretPath := writePushTestFiles(t, t.TempDir(), "aura-test-proj", fcmSrv.URL+"/token", []string{secret})

	newTestServer := func(globalCap int) (*relayserver.Server, *httptest.Server) {
		cfg := relayserver.DefaultConfig()
		cfg.PublicHosts = []string{"relay.push.test"}
		cfg.ClientIPHeader = "CF-Connecting-IP"
		cfg.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
		cfg.PushCredentialsFile = credsPath
		cfg.PushSecretFile = secretPath
		cfg.PushFCMBaseURL = fcmSrv.URL
		cfg.PushHTTPClient = fcmSrv.Client()
		cfg.PushClock = clk.Now
		cfg.PushGlobalPerMinute = globalCap
		srv, err := relayserver.New(&cfg)
		if err != nil {
			t.Fatalf("relayserver.New: %v", err)
		}
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		return srv, ts
	}

	serverPub, serverPriv, _ := ed25519.GenerateKey(rand.Reader)
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := bytes.Repeat([]byte{0x22}, 16)
	validBody := encryptSampleBody(t, uaPriv.PublicKey().Bytes(), authSecret, &relayproto.PushPayload{
		DeliveryID: "del_rl", Event: "test", Title: "T", Text: "B", SentAt: "2026-12-25T17:00:00Z",
	})

	t.Run("register_10_per_min_per_ipv6_64", func(t *testing.T) {
		_, ts := newTestServer(10000)
		for i := range 10 {
			hdr := http.Header{"CF-Connecting-IP": {fmt.Sprintf("2001:db8:aaaa:bbbb::%d", i+1)}}
			res := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/register", relayproto.PushRegisterRequest{
				Token: fmt.Sprintf("tok-%d", i), ProjectID: "aura-test-proj", ServerKey: base64.RawURLEncoding.EncodeToString(serverPub),
			}, hdr)
			if res.statusCode != http.StatusOK {
				t.Fatalf("register %d status = %d, want 200", i, res.statusCode)
			}
		}
		res11 := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/register", relayproto.PushRegisterRequest{
			Token: "tok-11", ProjectID: "aura-test-proj", ServerKey: base64.RawURLEncoding.EncodeToString(serverPub),
		}, http.Header{"CF-Connecting-IP": {"2001:db8:aaaa:bbbb::ffff"}})
		if res11.statusCode != http.StatusTooManyRequests || res11.header.Get("Retry-After") == "" {
			t.Fatalf("11th register in same /64 status = %d, want 429 with Retry-After", res11.statusCode)
		}
		otherSubnet := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/register", relayproto.PushRegisterRequest{
			Token: "tok-other", ProjectID: "aura-test-proj", ServerKey: base64.RawURLEncoding.EncodeToString(serverPub),
		}, http.Header{"CF-Connecting-IP": {"2001:db8:aaaa:cccc::1"}})
		if otherSubnet.statusCode != http.StatusOK {
			t.Fatalf("different /64 status = %d, want 200", otherSubnet.statusCode)
		}
	})

	t.Run("per_phone_30_per_min_and_500_per_day", func(t *testing.T) {
		_, ts := newTestServer(10000)
		handle := registerHandle(t, ts.URL, "tok_phone_quota", "aura-test-proj", serverPub)
		client, _ := relayproto.NewPushGatewayClient(&relayproto.PushGatewayClientOptions{
			BaseURL: ts.URL, ServerPrivateKey: serverPriv, Clock: clk.Now,
		})
		for i := range 30 {
			if err := client.Send(t.Context(), handle, validBody, relayproto.PushPriorityNormal, 60); err != nil {
				t.Fatalf("send %d: %v", i, err)
			}
		}
		if err := client.Send(t.Context(), handle, validBody, relayproto.PushPriorityNormal, 60); !fault.HasCode(err, relayproto.ErrorCodeRateLimited) {
			t.Fatalf("31st send in minute: got %v, want rate_limited", err)
		}
		sent := 30
		for sent < 500 {
			clk.Advance(61 * time.Second)
			batch := min(30, 500-sent)
			for range batch {
				if err := client.Send(t.Context(), handle, validBody, relayproto.PushPriorityNormal, 60); err != nil {
					t.Fatalf("send %d: %v", sent, err)
				}
				sent++
			}
		}
		clk.Advance(61 * time.Second)
		if err := client.Send(t.Context(), handle, validBody, relayproto.PushPriorityNormal, 60); !fault.HasCode(err, relayproto.ErrorCodeRateLimited) {
			t.Fatalf("501st send in day: got %v, want rate_limited", err)
		}
		clk.Advance(24 * time.Hour)
		if err := client.Send(t.Context(), handle, validBody, relayproto.PushPriorityNormal, 60); err != nil {
			t.Fatalf("send after 24h reset: %v", err)
		}
	})

	t.Run("per_ip_120_per_min_and_global_cap_metric", func(t *testing.T) {
		_, ts := newTestServer(10000)
		handles := make([]string, 5)
		for i := range 5 {
			res := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/register", relayproto.PushRegisterRequest{
				Token: fmt.Sprintf("tok_ip_phone_%d", i), ProjectID: "aura-test-proj", ServerKey: base64.RawURLEncoding.EncodeToString(serverPub),
			}, http.Header{"CF-Connecting-IP": {fmt.Sprintf("203.0.113.%d", i+1)}})
			var reg relayproto.PushRegisterResponse
			_ = json.Unmarshal(res.body, &reg)
			if res.statusCode != http.StatusOK {
				t.Fatalf("reg %d failed: %d", i, res.statusCode)
			}
			handles[i] = reg.Handle
		}
		probe := relayproto.PushSendRequest{
			Epoch: "", Handle: handles[0], Body: validBody, Priority: relayproto.PushPriorityNormal, TTL: 60, Time: clk.Now().Unix(), Nonce: "p",
		}
		_ = relayproto.SignPushSendRequest(serverPriv, &probe)
		probeRes := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", probe, http.Header{"CF-Connecting-IP": {"198.51.100.250"}})
		var clkResp relayproto.PushGatewayErrorResponse
		_ = json.Unmarshal(probeRes.body, &clkResp)
		epoch := clkResp.Epoch

		for i := range 120 {
			r := relayproto.PushSendRequest{
				Epoch: epoch, Handle: handles[i%5], Body: validBody, Priority: relayproto.PushPriorityNormal, TTL: 60, Time: clk.Now().Unix(), Nonce: fmt.Sprintf("ipn-%d", i),
			}
			_ = relayproto.SignPushSendRequest(serverPriv, &r)
			hdr := http.Header{"CF-Connecting-IP": {fmt.Sprintf("2001:db8:9999:1111::%d", i+1)}}
			res := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", r, hdr)
			if res.statusCode != http.StatusAccepted {
				t.Fatalf("ip send %d status = %d, want 202", i, res.statusCode)
			}
		}
		r121 := relayproto.PushSendRequest{
			Epoch: epoch, Handle: handles[0], Body: validBody, Priority: relayproto.PushPriorityNormal, TTL: 60, Time: clk.Now().Unix(), Nonce: "ipn-121",
		}
		_ = relayproto.SignPushSendRequest(serverPriv, &r121)
		res121 := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", r121, http.Header{"CF-Connecting-IP": {"2001:db8:9999:1111::cafe"}})
		if res121.statusCode != http.StatusTooManyRequests || res121.header.Get("Retry-After") == "" {
			t.Fatalf("121st send in IPv6 /64 status = %d, want 429 with Retry-After", res121.statusCode)
		}

		srvCap, tsCap := newTestServer(3)
		hCap := registerHandle(t, tsCap.URL, "tok_global_cap", "aura-test-proj", serverPub)
		cCap, _ := relayproto.NewPushGatewayClient(&relayproto.PushGatewayClientOptions{
			BaseURL: tsCap.URL, ServerPrivateKey: serverPriv, Clock: clk.Now,
		})
		for i := range 3 {
			if err := cCap.Send(t.Context(), hCap, validBody, relayproto.PushPriorityNormal, 60); err != nil {
				t.Fatalf("global cap send %d: %v", i, err)
			}
		}
		if err := cCap.Send(t.Context(), hCap, validBody, relayproto.PushPriorityNormal, 60); !fault.HasCode(err, relayproto.ErrorCodeRateLimited) {
			t.Fatalf("4th send above global cap: got %v, want rate_limited", err)
		}
		if srvCap.Metrics().PushGlobalCapExceeded() != 1 {
			t.Fatalf("PushGlobalCapExceeded = %d, want 1", srvCap.Metrics().PushGlobalCapExceeded())
		}
	})
}

func TestPushGatewayZeroSecretDisclosureMarkerTest(t *testing.T) {
	t.Parallel()

	fcmSrv, fcmState := newFCMStub(t)
	clk := newMovableClock(time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC))
	secret := strings.Repeat("ee", 32)
	credsPath, secretPath := writePushTestFiles(t, t.TempDir(), "aura-test-proj", fcmSrv.URL+"/token", []string{secret})

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	cfg := relayserver.DefaultConfig()
	cfg.PublicHosts = []string{"relay.push.test"}
	cfg.PushCredentialsFile = credsPath
	cfg.PushSecretFile = secretPath
	cfg.PushFCMBaseURL = fcmSrv.URL
	cfg.PushHTTPClient = fcmSrv.Client()
	cfg.PushClock = clk.Now
	cfg.Logger = logger

	srv, err := relayserver.New(&cfg)
	if err != nil {
		t.Fatalf("relayserver.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	serverPub, serverPriv, _ := ed25519.GenerateKey(rand.Reader)
	serverKeyB64 := base64.StdEncoding.EncodeToString(serverPub)
	serverKeyURL := base64.RawURLEncoding.EncodeToString(serverPub)
	serverKeyHex := hex.EncodeToString(serverPub)

	const tokenMarker = "CANARY_FCM_TOKEN_9876543210_SECRET"
	const bodyMarker = "CANARY_PUSH_BODY_PAYLOAD_MARKER_XYZ"
	const nonceMarker = "CANARY_NONCE_MARKER_123456"

	handle := registerHandle(t, ts.URL, tokenMarker, "aura-test-proj", serverPub)

	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := bytes.Repeat([]byte{0x33}, 16)
	validBody := encryptSampleBody(t, uaPriv.PublicKey().Bytes(), authSecret, &relayproto.PushPayload{
		DeliveryID: "del_m1", Event: "approval", Ref: "ref_m1", Title: bodyMarker, Text: bodyMarker, SentAt: "2026-12-25T18:00:00Z",
	})

	client, _ := relayproto.NewPushGatewayClient(&relayproto.PushGatewayClientOptions{
		BaseURL: ts.URL, ServerPrivateKey: serverPriv, Clock: clk.Now,
	})
	if err := client.Send(t.Context(), handle, validBody, relayproto.PushPriorityHigh, 300); err != nil {
		t.Fatalf("marker happy send: %v", err)
	}

	_ = postJSON(t, http.DefaultClient, ts.URL+"/v1/push/register", relayproto.PushRegisterRequest{
		Token: tokenMarker, ProjectID: "wrong-proj", ServerKey: serverKeyB64,
	}, nil)
	_ = postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", relayproto.PushSendRequest{
		Epoch: client.Epoch(), Handle: handle, Body: validBody, Priority: relayproto.PushPriorityHigh, TTL: 60, Time: clk.Now().Unix(), Nonce: nonceMarker, Signature: "bad-sig",
	}, nil)
	_ = postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", relayproto.PushSendRequest{
		Epoch: client.Epoch(), Handle: handle + "tampered", Body: validBody, Priority: relayproto.PushPriorityHigh, TTL: 60, Time: clk.Now().Unix(), Nonce: nonceMarker, Signature: "bad-sig",
	}, nil)

	fcmState.mu.Lock()
	fcmState.status = http.StatusNotFound
	fcmState.body = `{"error":{"status":"NOT_FOUND","message":"token ` + tokenMarker + ` gone","details":[{"errorCode":"UNREGISTERED"}]}}`
	fcmState.mu.Unlock()
	_ = client.Send(t.Context(), handle, validBody, relayproto.PushPriorityHigh, 300)

	metricsRec := httptest.NewRecorder()
	metricsReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", http.NoBody)
	srv.MetricsHandler().ServeHTTP(metricsRec, metricsReq)
	metricsText := metricsRec.Body.String()
	logText := logBuf.String()

	if logText == "" || !strings.Contains(metricsText, "aura_relay_push_requests_total") {
		t.Fatalf("expected non-empty logs and push metrics")
	}

	markers := []string{
		tokenMarker,
		handle,
		handle[:24],
		serverKeyB64,
		serverKeyURL,
		serverKeyHex,
		bodyMarker,
		validBody,
		validBody[:24],
		nonceMarker,
	}
	for _, m := range markers {
		if strings.Contains(logText, m) {
			t.Fatalf("log output leaked marker %q:\n%s", m, logText)
		}
		if strings.Contains(metricsText, m) {
			t.Fatalf("metrics output leaked marker %q:\n%s", m, metricsText)
		}
	}
}

func TestPushGatewayFarFutureTimestampRejectedWithoutPollutingNonceStore(t *testing.T) {
	t.Parallel()

	fcmSrv, fcmState := newFCMStub(t)
	clk := newMovableClock(time.Date(2026, 12, 25, 19, 0, 0, 0, time.UTC))
	secret := strings.Repeat("f1", 32)
	credsPath, secretPath := writePushTestFiles(t, t.TempDir(), "aura-test-proj", fcmSrv.URL+"/token", []string{secret})

	cfg := relayserver.DefaultConfig()
	cfg.PublicHosts = []string{"relay.push.test"}
	cfg.PushCredentialsFile = credsPath
	cfg.PushSecretFile = secretPath
	cfg.PushFCMBaseURL = fcmSrv.URL
	cfg.PushHTTPClient = fcmSrv.Client()
	cfg.PushClock = clk.Now
	cfg.PushMaxNonceEntries = 2

	srv, err := relayserver.New(&cfg)
	if err != nil {
		t.Fatalf("relayserver.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	serverPub, serverPriv, _ := ed25519.GenerateKey(rand.Reader)
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := bytes.Repeat([]byte{0x71}, 16)
	validBody := encryptSampleBody(t, uaPriv.PublicKey().Bytes(), authSecret, &relayproto.PushPayload{
		DeliveryID: "del_far", Event: "test", Title: "T", Text: "B", SentAt: "2026-12-25T19:00:00Z",
	})
	handle := registerHandle(t, ts.URL, "tok_far_future", "aura-test-proj", serverPub)

	probe := relayproto.PushSendRequest{
		Epoch: "", Handle: handle, Body: validBody, Priority: relayproto.PushPriorityHigh, TTL: 60, Time: clk.Now().Unix(), Nonce: "probe",
	}
	_ = relayproto.SignPushSendRequest(serverPriv, &probe)
	probeRes := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", probe, nil)
	if probeRes.statusCode != http.StatusConflict {
		t.Fatalf("probe status = %d, want 409", probeRes.statusCode)
	}
	var clkResp relayproto.PushGatewayErrorResponse
	_ = json.Unmarshal(probeRes.body, &clkResp)
	epoch := clkResp.Epoch

	farFutureTimes := []int64{
		clk.Now().Unix() + 10_000_000_000,
		math.MaxInt64 / 2,
		math.MaxInt64,
		clk.Now().Unix() - 10_000_000_000,
	}
	for i, tsUnix := range farFutureTimes {
		req := relayproto.PushSendRequest{
			Epoch:    epoch,
			Handle:   handle,
			Body:     validBody,
			Priority: relayproto.PushPriorityHigh,
			TTL:      60,
			Time:     tsUnix,
			Nonce:    fmt.Sprintf("far-future-%d", i),
		}
		_ = relayproto.SignPushSendRequest(serverPriv, &req)
		res := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", req, nil)
		if res.statusCode != http.StatusConflict {
			t.Fatalf("far timestamp %d status = %d body = %s, want 409 clock", tsUnix, res.statusCode, res.body)
		}
	}

	fcmState.mu.Lock()
	delivered := len(fcmState.requests)
	fcmState.mu.Unlock()
	if delivered != 0 {
		t.Fatalf("far-future requests delivered %d messages to FCM, want 0", delivered)
	}

	for i := range 2 {
		req := relayproto.PushSendRequest{
			Epoch:    epoch,
			Handle:   handle,
			Body:     validBody,
			Priority: relayproto.PushPriorityHigh,
			TTL:      60,
			Time:     clk.Now().Unix(),
			Nonce:    fmt.Sprintf("valid-%d", i),
		}
		_ = relayproto.SignPushSendRequest(serverPriv, &req)
		res := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", req, nil)
		if res.statusCode != http.StatusAccepted {
			t.Fatalf("valid send %d after far-future rejections status = %d, want 202 (nonce store must remain empty)", i, res.statusCode)
		}
	}
}

func TestPushGatewayOverQuotaBurstsDoNotConsumeNonceStoreSlots(t *testing.T) {
	t.Parallel()

	fcmSrv, _ := newFCMStub(t)
	clk := newMovableClock(time.Date(2026, 12, 25, 19, 30, 0, 0, time.UTC))
	secret := strings.Repeat("f2", 32)
	credsPath, secretPath := writePushTestFiles(t, t.TempDir(), "aura-test-proj", fcmSrv.URL+"/token", []string{secret})

	cfg := relayserver.DefaultConfig()
	cfg.PublicHosts = []string{"relay.push.test"}
	cfg.ClientIPHeader = "CF-Connecting-IP"
	cfg.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	cfg.PushCredentialsFile = credsPath
	cfg.PushSecretFile = secretPath
	cfg.PushFCMBaseURL = fcmSrv.URL
	cfg.PushHTTPClient = fcmSrv.Client()
	cfg.PushClock = clk.Now
	cfg.PushMaxNonceEntries = 32

	srv, err := relayserver.New(&cfg)
	if err != nil {
		t.Fatalf("relayserver.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	serverPub, serverPriv, _ := ed25519.GenerateKey(rand.Reader)
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := bytes.Repeat([]byte{0x72}, 16)
	validBody := encryptSampleBody(t, uaPriv.PublicKey().Bytes(), authSecret, &relayproto.PushPayload{
		DeliveryID: "del_quota", Event: "test", Title: "T", Text: "B", SentAt: "2026-12-25T19:30:00Z",
	})
	handleA := registerHandle(t, ts.URL, "tok_phone_a", "aura-test-proj", serverPub)
	handleB := registerHandle(t, ts.URL, "tok_phone_b", "aura-test-proj", serverPub)

	probe := relayproto.PushSendRequest{
		Epoch: "", Handle: handleA, Body: validBody, Priority: relayproto.PushPriorityNormal, TTL: 60, Time: clk.Now().Unix(), Nonce: "p",
	}
	_ = relayproto.SignPushSendRequest(serverPriv, &probe)
	probeRes := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", probe, http.Header{"CF-Connecting-IP": {"198.51.100.1"}})
	var clkResp relayproto.PushGatewayErrorResponse
	_ = json.Unmarshal(probeRes.body, &clkResp)
	epoch := clkResp.Epoch

	var firstReq relayproto.PushSendRequest
	for i := range 30 {
		req := relayproto.PushSendRequest{
			Epoch: epoch, Handle: handleA, Body: validBody, Priority: relayproto.PushPriorityNormal, TTL: 60, Time: clk.Now().Unix(), Nonce: fmt.Sprintf("a-%d", i),
		}
		_ = relayproto.SignPushSendRequest(serverPriv, &req)
		if i == 0 {
			firstReq = req
		}
		res := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", req, http.Header{"CF-Connecting-IP": {"198.51.100.2"}})
		if res.statusCode != http.StatusAccepted {
			t.Fatalf("phone A send %d status = %d, want 202", i, res.statusCode)
		}
	}

	if res := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", firstReq, http.Header{"CF-Connecting-IP": {"198.51.100.2"}}); res.statusCode != http.StatusUnauthorized {
		t.Fatalf("replay on phone A status = %d, want 401 before phone quota", res.statusCode)
	}

	for i := range 10 {
		req := relayproto.PushSendRequest{
			Epoch: epoch, Handle: handleA, Body: validBody, Priority: relayproto.PushPriorityNormal, TTL: 60, Time: clk.Now().Unix(), Nonce: fmt.Sprintf("a-over-%d", i),
		}
		_ = relayproto.SignPushSendRequest(serverPriv, &req)
		res := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", req, http.Header{"CF-Connecting-IP": {"198.51.100.2"}})
		if res.statusCode != http.StatusTooManyRequests {
			t.Fatalf("over-quota send %d status = %d, want 429", i, res.statusCode)
		}
	}

	for i := range 2 {
		req := relayproto.PushSendRequest{
			Epoch: epoch, Handle: handleB, Body: validBody, Priority: relayproto.PushPriorityNormal, TTL: 60, Time: clk.Now().Unix(), Nonce: fmt.Sprintf("b-%d", i),
		}
		_ = relayproto.SignPushSendRequest(serverPriv, &req)
		res := postJSON(t, http.DefaultClient, ts.URL+"/v1/push/send", req, http.Header{"CF-Connecting-IP": {"198.51.100.3"}})
		if res.statusCode != http.StatusAccepted {
			t.Fatalf("phone B send %d status = %d, want 202 (over-quota bursts must not consume nonce slots)", i, res.statusCode)
		}
	}
}
