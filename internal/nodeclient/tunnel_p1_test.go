package nodeclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/coder/websocket"
)

func TestNodeOutboundTunnelHeartbeatLeaseAndReconnect(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	fpSum := sha256.Sum256(pub)
	fp := "sha256:" + hex.EncodeToString(fpSum[:])
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	var (
		mu             sync.Mutex
		sawSetupCode   string
		sawPollBearer  string
		helloCount     atomic.Int32
		heartbeatCount atomic.Int32
		wsConnCount    atomic.Int32
		tamperIdentity atomic.Bool
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/app/identity" && r.Method == http.MethodGet:
			nonceHex := r.URL.Query().Get("nonce")
			nonceBytes, decErr := hex.DecodeString(nonceHex)
			if decErr != nil {
				http.Error(w, "bad nonce", http.StatusBadRequest)
				return
			}
			canonicalURL, _ := appdevice.CanonicalPublicBaseURL(srv.URL)
			msg := make([]byte, 0, len("aura-app-identity-v1")+1+len(nonceBytes)+1+len(canonicalURL))
			msg = append(msg, "aura-app-identity-v1"...)
			msg = append(msg, 0)
			msg = append(msg, nonceBytes...)
			msg = append(msg, 0)
			msg = append(msg, canonicalURL...)
			sig := ed25519.Sign(priv, msg)
			if tamperIdentity.Load() {
				sig[0] ^= 0xff
			}
			_ = json.NewEncoder(w).Encode(appdevice.IdentityProof{
				ProtocolVersion:  1,
				Fingerprint:      fp,
				PublicKeyEd25519: pubB64,
				PublicBaseURL:    canonicalURL,
				Nonce:            nonceHex,
				Signature:        base64.StdEncoding.EncodeToString(sig),
			})
			return

		case r.URL.Path == "/v1/app/pair/redeem" && r.Method == http.MethodPost:
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			code, _ := body["setup_code"].(string)
			if code == "" {
				http.Error(w, "missing setup_code", http.StatusBadRequest)
				return
			}
			mu.Lock()
			sawSetupCode = code
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"request_id": "pair_req_1",
				"poll_token": "poll_tok_secret_1",
			})
			return

		case r.URL.Path == "/v1/app/pair/status/pair_req_1" && r.Method == http.MethodGet:
			auth := r.Header.Get("Authorization")
			if auth != "Bearer poll_tok_secret_1" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			mu.Lock()
			sawPollBearer = auth
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"request_id": "pair_req_1",
				"state":      "approved",
				"device_id":  "devnode00001",
				"credential": "aura_dev_devnode00001_supersecretcredentialtokenvalue123456",
			})
			return

		case r.URL.Path == "/v1/app/realtime" && r.Method == http.MethodGet:
			conn, aErr := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if aErr != nil {
				return
			}
			n := wsConnCount.Add(1)
			defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

			for {
				_, raw, rErr := conn.Read(r.Context())
				if rErr != nil {
					return
				}
				var env struct {
					Stream  string          `json:"stream"`
					Type    string          `json:"type"`
					Payload json.RawMessage `json:"payload"`
				}
				if json.Unmarshal(raw, &env) != nil {
					continue
				}
				switch env.Type {
				case "node.hello":
					helloCount.Add(1)
					if n == 2 {
						abortFrame := AbortFrame{
							DeviceID:  "devnode00001",
							Scope:     AbortScopeAll,
							IssuedAt:  time.Now().UTC().Format(time.RFC3339Nano),
							ExpiresAt: time.Now().UTC().Add(30 * time.Second).Format(time.RFC3339Nano),
							SigAlg:    SigAlgEd25519,
						}
						abortFrame.ServerSignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, CanonicalAbortSigningPayload(&abortFrame)))
						abRaw, _ := json.Marshal(abortFrame)
						frameRaw, _ := json.Marshal(map[string]any{
							"stream":  "node",
							"type":    "node.abort",
							"payload": json.RawMessage(abRaw),
						})
						_ = conn.Write(r.Context(), websocket.MessageText, frameRaw)
						_ = conn.Close(wsCloseDeviceRevoked, "device_revoked")
						return
					}
				case "node.heartbeat":
					c := heartbeatCount.Add(1)
					ackRaw, _ := json.Marshal(map[string]any{
						"stream":  "node",
						"type":    "node.heartbeat.ack",
						"payload": map[string]any{"panic_halted": false},
					})
					_ = conn.Write(r.Context(), websocket.MessageText, ackRaw)
					if n == 1 && c >= 1 {
						_ = conn.Close(websocket.StatusGoingAway, "transient_drop")
						return
					}
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	q := url.Values{}
	q.Set("url", srv.URL)
	q.Set("code", "abcd1234-efgh5678ijkl9012")
	q.Set("fp", fp)
	q.Set("role", "executor")
	parsed, err := ParsePairURI("aura://pair?" + q.Encode())
	if err != nil {
		t.Fatalf("ParsePairURI: %v", err)
	}
	if parsed.Role != "executor" {
		t.Fatalf("expected role executor, got %q", parsed.Role)
	}

	tamperIdentity.Store(true)
	if _, err := VerifyServerIdentity(t.Context(), srv.Client(), parsed.BaseURL, parsed.Fingerprint); !fault.HasCode(err, ErrorCodeInvalidSignature) {
		t.Fatalf("expected invalid_signature on tampered identity, got %v", err)
	}
	tamperIdentity.Store(false)

	verifiedPub, err := VerifyServerIdentity(t.Context(), srv.Client(), parsed.BaseURL, parsed.Fingerprint)
	if err != nil {
		t.Fatalf("VerifyServerIdentity: %v", err)
	}
	creds, err := CompletePairingWithOptions(t.Context(), srv.Client(), parsed, verifiedPub, &PairOptions{
		Role:         "executor",
		PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("CompletePairingWithOptions: %v", err)
	}
	mu.Lock()
	gotCode := sawSetupCode
	gotBearer := sawPollBearer
	mu.Unlock()
	if gotCode != "abcd1234-efgh5678ijkl9012" {
		t.Fatalf("expected setup_code wire field, got %q", gotCode)
	}
	if gotBearer != "Bearer poll_tok_secret_1" {
		t.Fatalf("expected Bearer poll_token header, got %q", gotBearer)
	}
	if creds.DeviceID != "devnode00001" {
		t.Fatalf("unexpected device_id %q", creds.DeviceID)
	}

	abortCh := make(chan string, 1)
	runner := &Runner{
		Creds:             creds,
		Config:            &NodeConfig{Role: "executor", RemoteExecEnabled: true},
		HTTPClient:        srv.Client(),
		HeartbeatInterval: 20 * time.Millisecond,
		BackoffBase:       15 * time.Millisecond,
		BackoffMax:        40 * time.Millisecond,
		OnAbort: func(scope, _ string) {
			select {
			case abortCh <- scope:
			default:
			}
		},
	}

	runCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	runErr := runner.Run(runCtx)
	if !fault.HasCode(runErr, ErrorCodeDeviceRevoked) {
		t.Fatalf("expected permanent fail-closed exit with device_revoked on 4001, got %v", runErr)
	}
	if wsConnCount.Load() < 2 {
		t.Fatalf("expected reconnect after transient drop, got %d connections", wsConnCount.Load())
	}
	if helloCount.Load() < 2 {
		t.Fatalf("expected node.hello on initial connect and reconnect, got %d", helloCount.Load())
	}
	if heartbeatCount.Load() < 1 {
		t.Fatalf("expected at least 1 node.heartbeat, got %d", heartbeatCount.Load())
	}
	if !runner.IsPanicHalted() {
		t.Fatalf("expected runner panic_halted=true after signed node.abort")
	}
	select {
	case scope := <-abortCh:
		if scope != AbortScopeAll {
			t.Fatalf("expected abort scope all, got %q", scope)
		}
	default:
		t.Fatalf("expected OnAbort callback to fire")
	}
	status, code, _, _ := runner.HandleCommand(t.Context(), &CommandFrame{DeviceID: "devnode00001"})
	if status != "halted" || code != string(ErrorCodeNodeHalted) {
		t.Fatalf("expected halted command refusal after panic abort, got status=%q code=%q", status, code)
	}

	replayAbort := &AbortFrame{
		DeviceID:  "devnode00001",
		Scope:     AbortScopeAll,
		IssuedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		ExpiresAt: time.Now().UTC().Add(30 * time.Second).Format(time.RFC3339Nano),
		SigAlg:    SigAlgEd25519,
	}
	replayAbort.ServerSignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, CanonicalAbortSigningPayload(replayAbort)))
	if err := runner.HandleAbort(replayAbort); err != nil {
		t.Fatalf("first HandleAbort failed: %v", err)
	}
	if err := runner.HandleAbort(replayAbort); !fault.HasCode(err, ErrorCodeLeaseReplayed) {
		t.Fatalf("expected replayed node.abort to fail with lease_replayed, got %v", err)
	}
	nullAbort := &AbortFrame{
		DeviceID:  "devnode\x000001",
		Scope:     AbortScopeAll,
		IssuedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		ExpiresAt: time.Now().UTC().Add(30 * time.Second).Format(time.RFC3339Nano),
		SigAlg:    SigAlgEd25519,
	}
	if err := VerifyAbortFrame(nullAbort, pub, time.Now().UTC(), NewReplayCache()); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("expected null byte in abort frame to fail with invalid_argument, got %v", err)
	}

	meshIDPath := filepath.Join(t.TempDir(), "node-mesh-identity.json")
	keys1, err := LoadOrCreateMeshIdentity(meshIDPath)
	if err != nil {
		t.Fatalf("LoadOrCreateMeshIdentity(1): %v", err)
	}
	keys2, err := LoadOrCreateMeshIdentity(meshIDPath)
	if err != nil {
		t.Fatalf("LoadOrCreateMeshIdentity(2): %v", err)
	}
	if keys1.NodeID != keys2.NodeID || keys1.KEMPrivB64 != keys2.KEMPrivB64 || keys1.SigPrivB64 != keys2.SigPrivB64 {
		t.Fatalf("expected persisted mesh private keys to reload identically")
	}
}

func TestNodeClientClearsPanicHaltedOnReconnectAndHeartbeatAck(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	fpSum := sha256.Sum256(pub)
	fp := "sha256:" + hex.EncodeToString(fpSum[:])
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	var hbAckStep atomic.Int32
	doneCh := make(chan struct{})
	var closeOnce sync.Once
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/app/identity":
			nonceHex := r.URL.Query().Get("nonce")
			nonceBytes, decErr := hex.DecodeString(nonceHex)
			if decErr != nil {
				http.Error(w, "bad nonce", http.StatusBadRequest)
				return
			}
			canonicalURL, _ := appdevice.CanonicalPublicBaseURL(srv.URL)
			msg := make([]byte, 0, len("aura-app-identity-v1")+1+len(nonceBytes)+1+len(canonicalURL))
			msg = append(msg, "aura-app-identity-v1"...)
			msg = append(msg, 0)
			msg = append(msg, nonceBytes...)
			msg = append(msg, 0)
			msg = append(msg, canonicalURL...)
			sig := ed25519.Sign(priv, msg)
			_ = json.NewEncoder(w).Encode(appdevice.IdentityProof{
				ProtocolVersion:  1,
				Fingerprint:      fp,
				PublicKeyEd25519: pubB64,
				PublicBaseURL:    canonicalURL,
				Nonce:            nonceHex,
				Signature:        base64.StdEncoding.EncodeToString(sig),
			})
			return
		case "/v1/app/realtime":
		default:
			http.NotFound(w, r)
			return
		}
		conn, aErr := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if aErr != nil {
			return
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

		for {
			_, raw, rErr := conn.Read(r.Context())
			if rErr != nil {
				return
			}
			var env struct {
				Stream  string          `json:"stream"`
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			switch env.Type {
			case "node.hello":
				policyRaw, _ := json.Marshal(map[string]any{
					"stream": "node",
					"type":   "node.policy.updated",
					"payload": map[string]any{
						"device_id":    "devnode00002",
						"reason":       "hello",
						"panic_halted": false,
					},
				})
				_ = conn.Write(r.Context(), websocket.MessageText, policyRaw)
			case "node.heartbeat":
				step := hbAckStep.Add(1)
				halted := step == 1
				ackRaw, _ := json.Marshal(map[string]any{
					"stream": "node",
					"type":   "node.heartbeat.ack",
					"payload": map[string]any{
						"server_time":      time.Now().UTC().Format(time.RFC3339Nano),
						"lease_expires_at": time.Now().UTC().Add(30 * time.Second).Format(time.RFC3339Nano),
						"panic_halted":     halted,
					},
				})
				_ = conn.Write(r.Context(), websocket.MessageText, ackRaw)
				if step >= 2 {
					closeOnce.Do(func() { close(doneCh) })
				}
			}
		}
	}))
	defer srv.Close()

	runner := &Runner{
		Creds: &Credentials{
			ServerURL:       srv.URL,
			Fingerprint:     fp,
			ServerPubKeyB64: pubB64,
			DeviceID:        "devnode00002",
			BearerToken:     "tok",
		},
		Config:            &NodeConfig{Role: "executor", RemoteExecEnabled: true},
		HTTPClient:        srv.Client(),
		HeartbeatInterval: 25 * time.Millisecond,
	}
	runner.panicHalted.Store(true)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- runner.Run(ctx)
	}()

	clearedAfterHello := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !runner.IsPanicHalted() && hbAckStep.Load() == 0 {
			clearedAfterHello = true
			break
		}
		if hbAckStep.Load() > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !clearedAfterHello && hbAckStep.Load() == 0 {
		t.Fatal("expected panicHalted to clear immediately on node.policy.updated hello frame")
	}

	select {
	case <-doneCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for heartbeat ack sequence")
	}

	clearedAfterAck := false
	ackDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(ackDeadline) {
		if !runner.IsPanicHalted() {
			clearedAfterAck = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-runDone
	if !clearedAfterAck {
		t.Fatal("expected panicHalted to clear on node.heartbeat.ack with panic_halted=false")
	}
}
