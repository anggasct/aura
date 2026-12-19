package nodeclient

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestNodeClientActionsValidationAndExecution(t *testing.T) {
	dir := t.TempDir()
	badPerms := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(badPerms, []byte("actions: []\n"), 0o644); err != nil {
		t.Fatalf("write bad perms: %v", err)
	}
	if runtime.GOOS != "windows" {
		if _, err := LoadActions(badPerms); !fault.HasCode(err, ErrorCodePermissionDenied) {
			t.Fatalf("expected permission_denied for 0644 actions.yaml, got %v", err)
		}
	}

	shellFile := filepath.Join(dir, "shell.yaml")
	shellYAML := `actions:
  - action_id: bad_shell
    summary: forbidden shell
    risk_class: change
    hazard_class: reversible_env
    argv: ["/bin/sh", "-c", "echo hi"]
`
	if err := os.WriteFile(shellFile, []byte(shellYAML), 0o600); err != nil {
		t.Fatalf("write shell yaml: %v", err)
	}
	if _, err := LoadActions(shellFile); !fault.HasCode(err, ErrorCodeInvalidConfig) {
		t.Fatalf("expected invalid_config for shell binary, got %v", err)
	}

	goodFile := filepath.Join(dir, "good.yaml")
	goodYAML := `actions:
  - action_id: echo_msg
    summary: print a message
    risk_class: read
    hazard_class: informational
    argv: ["/bin/echo", "{{msg}}"]
    args_schema:
      type: object
      properties:
        msg:
          type: string
      required: ["msg"]
      additionalProperties: false
`
	if err := os.WriteFile(goodFile, []byte(goodYAML), 0o600); err != nil {
		t.Fatalf("write good yaml: %v", err)
	}
	cfg, err := LoadActions(goodFile)
	if err != nil {
		t.Fatalf("LoadActions: %v", err)
	}
	if len(cfg.Actions) != 1 {
		t.Fatalf("len(Actions) = %d, want 1", len(cfg.Actions))
	}
	if _, err := ExecuteAction(t.Context(), &cfg.Actions[0], json.RawMessage(`{"extra":1}`)); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("expected invalid_argument for missing required / extra param, got %v", err)
	}
	if runtime.GOOS != "windows" {
		out, err := ExecuteAction(t.Context(), &cfg.Actions[0], json.RawMessage(`{"msg":"hello-node"}`))
		if err != nil {
			t.Fatalf("ExecuteAction: %v", err)
		}
		if strings.TrimSpace(out) != "hello-node" {
			t.Fatalf("stdout = %q, want hello-node", out)
		}
	}
}

func TestNodeClientCommandLeaseVerificationAndReplay(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	now := time.Now().UTC()
	makeSigned := func(intentID string, ttl time.Duration) *CommandFrame {
		cmd := &CommandFrame{
			ProtocolVersion: ProtocolVersionV1,
			IntentID:        intentID,
			CommandID:       "cmd_1",
			DeviceID:        "dev000000001",
			CapabilityID:    "commands.desktop_action",
			Action:          "desktop_action",
			Params:          json.RawMessage(`{"desktop_action_id":"echo_msg"}`),
			PolicyMode:      "ask_each_time",
			IssuedAt:        now.Format(time.RFC3339Nano),
			ExpiresAt:       now.Add(ttl).Format(time.RFC3339Nano),
			SigAlg:          SigAlgEd25519,
		}
		sig := ed25519.Sign(priv, CanonicalSigningPayload(cmd))
		cmd.ServerSignatureB64 = base64.StdEncoding.EncodeToString(sig)
		return cmd
	}

	replay := NewReplayCache()
	valid := makeSigned("int_valid_1", 20*time.Second)
	if err := VerifyCommandLease(valid, pub, now.Add(time.Second), replay); err != nil {
		t.Fatalf("VerifyCommandLease valid: %v", err)
	}
	if err := VerifyCommandLease(valid, pub, now.Add(time.Second), replay); !fault.HasCode(err, ErrorCodeLeaseReplayed) {
		t.Fatalf("expected lease_replayed on second use, got %v", err)
	}

	tampered := makeSigned("int_tampered", 20*time.Second)
	tampered.Action = "other_action"
	if err := VerifyCommandLease(tampered, pub, now.Add(time.Second), replay); !fault.HasCode(err, ErrorCodeInvalidSignature) {
		t.Fatalf("expected invalid_signature on tampered action, got %v", err)
	}

	expired := makeSigned("int_expired", 10*time.Second)
	if err := VerifyCommandLease(expired, pub, now.Add(15*time.Second), replay); !fault.HasCode(err, ErrorCodeLeaseExpired) {
		t.Fatalf("expected lease_expired, got %v", err)
	}

	tooLong := makeSigned("int_long", 61*time.Second)
	if err := VerifyCommandLease(tooLong, pub, now.Add(time.Second), replay); !fault.HasCode(err, ErrorCodeLeaseExpired) {
		t.Fatalf("expected lease_expired for >60s TTL, got %v", err)
	}

	unknownAlg := makeSigned("int_alg", 20*time.Second)
	unknownAlg.SigAlg = "ml_dsa_65"
	if err := VerifyCommandLease(unknownAlg, pub, now.Add(time.Second), replay); !fault.HasCode(err, ErrorCodeUnsupportedSigAlg) {
		t.Fatalf("expected unsupported_sig_alg, got %v", err)
	}
}

func TestNodeClientEventOutboxFlushAndPairVerify(t *testing.T) {
	id, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	received := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/app/node/events":
			var body struct {
				Events []BufferedEvent `json:"events"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			received += len(body.Events)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"results":[]}`))
		case "/v1/app/identity":
			proof, pErr := id.SignIdentityChallenge(r.URL.Query().Get("nonce"), srv.URL)
			if pErr != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			raw, _ := json.Marshal(proof)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(raw)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	outbox := NewEventOutbox()
	outbox.Enqueue(&BufferedEvent{
		ProtocolVersion: ProtocolVersionV1,
		EventKind:       "device.state",
		DedupeKey:       "dk-1",
		OccurredAt:      time.Now().UTC().Format(time.RFC3339Nano),
		Payload:         json.RawMessage(`{"battery":90}`),
	})
	n, err := outbox.FlushHTTP(t.Context(), srv.Client(), srv.URL, "aura_dev_tok")
	if err != nil || n != 1 || received != 1 {
		t.Fatalf("FlushHTTP: n=%d received=%d err=%v", n, received, err)
	}

	parsed, err := ParsePairURI("aura://pair?url=" + srv.URL + "&code=ABCD-1234&fp=" + id.Fingerprint())
	if err != nil {
		t.Fatalf("ParsePairURI: %v", err)
	}
	pub, err := VerifyServerIdentity(t.Context(), srv.Client(), parsed.BaseURL, parsed.Fingerprint)
	if err != nil || pub != id.PublicKeyBase64() {
		t.Fatalf("VerifyServerIdentity: pub=%q err=%v", pub, err)
	}
	if _, err := VerifyServerIdentity(t.Context(), srv.Client(), parsed.BaseURL, "wrong-fp"); !fault.HasCode(err, ErrorCodeInvalidSignature) {
		t.Fatalf("expected invalid_signature on fingerprint mismatch, got %v", err)
	}
}
