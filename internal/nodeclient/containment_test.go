package nodeclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/coder/websocket"
)

func TestContainmentCanaryHonestPosture(t *testing.T) {
	rep := RunContainmentCanary(t.Context())
	if rep.CheckedAt == "" {
		t.Fatal("expected non-empty checked_at timestamp")
	}
	if runtime.GOOS != "linux" {
		if rep.Containment != ContainmentOpen || rep.SandboxPosture != SandboxPostureHostOSCore {
			t.Fatalf("non-Linux canary = %+v, want open/host_os_core", rep)
		}
		return
	}
	primitives, err := sandbox.Negotiate()
	if err != nil {
		t.Fatalf("Negotiate: %v", err)
	}
	if len(sandbox.MissingMandatory(primitives)) == 0 {
		if rep.Containment != ContainmentLocked || rep.SandboxPosture != SandboxPostureLinuxLandlock {
			t.Fatalf("locked Linux canary = %+v, want locked/linux_landlock", rep)
		}
	} else {
		if rep.Containment != ContainmentOpen || rep.SandboxPosture != SandboxPostureHostOSCore {
			t.Fatalf("incomplete Linux canary = %+v, want open/host_os_core", rep)
		}
		if rep.Reason == "" {
			t.Fatalf("expected concrete reason when containment is open, got %+v", rep)
		}
	}
}

func TestRunnerContainmentLifecycleConnectFolderChangeAndDaily(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	var mu sync.Mutex
	var hellos []map[string]any
	helloCh := make(chan struct{}, 16)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/app/identity":
			nonceHex := r.URL.Query().Get("nonce")
			rawNonce, _ := hex.DecodeString(nonceHex)
			canonicalURL := "http://" + r.Host
			msg := make([]byte, 0, len("aura-app-identity-v1")+1+len(rawNonce)+1+len(canonicalURL))
			msg = append(msg, "aura-app-identity-v1"...)
			msg = append(msg, 0)
			msg = append(msg, rawNonce...)
			msg = append(msg, 0)
			msg = append(msg, canonicalURL...)
			sig := ed25519.Sign(priv, msg)
			fpSum := sha256.Sum256(pub)
			fp := "sha256:" + hex.EncodeToString(fpSum[:])
			_ = json.NewEncoder(w).Encode(appdevice.IdentityProof{
				PublicKeyEd25519: base64.StdEncoding.EncodeToString(pub),
				Fingerprint:      fp,
				Signature:        base64.StdEncoding.EncodeToString(sig),
				APILevel:         2,
			})
		case "/v1/app/realtime":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.CloseNow() }()
			for {
				_, raw, rErr := conn.Read(r.Context())
				if rErr != nil {
					return
				}
				var env struct {
					Type    string         `json:"type"`
					Payload map[string]any `json:"payload"`
				}
				if json.Unmarshal(raw, &env) != nil {
					continue
				}
				if env.Type == "node.hello" {
					mu.Lock()
					hellos = append(hellos, env.Payload)
					mu.Unlock()
					select {
					case helloCh <- struct{}{}:
					default:
					}
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fpSum := sha256.Sum256(pub)
	fp := "sha256:" + hex.EncodeToString(fpSum[:])

	var nowMu sync.Mutex
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	var probeCount atomic.Int32

	ws1 := t.TempDir()
	ws2 := t.TempDir()
	runner := &Runner{
		Creds: &Credentials{
			ServerURL:       srv.URL,
			ServerPubKeyB64: base64.StdEncoding.EncodeToString(pub),
			Fingerprint:     fp,
			DeviceID:        "dev-canary-life",
			BearerToken:     "tok-canary-life",
			Role:            appdevice.RoleExecutor,
		},
		Config: &NodeConfig{
			Role:              appdevice.RoleExecutor,
			RemoteExecEnabled: true,
			Workspaces: []WorkspaceConfig{
				{Alias: "one", Label: "One", Path: ws1},
			},
		},
		Clock:                    func() time.Time { nowMu.Lock(); defer nowMu.Unlock(); return now },
		HeartbeatInterval:        15 * time.Millisecond,
		ContainmentCheckInterval: 24 * time.Hour,
		ContainmentProbe: func(_ context.Context) ContainmentReport {
			n := probeCount.Add(1)
			if n == 1 {
				return ContainmentReport{
					Containment:    ContainmentOpen,
					Reason:         "cgroup_v2_missing",
					SandboxPosture: SandboxPostureHostOSCore,
				}
			}
			return ContainmentReport{
				Containment:    ContainmentLocked,
				SandboxPosture: SandboxPostureLinuxLandlock,
			}
		},
	}

	runCtx, runCancel := context.WithCancel(t.Context())
	defer runCancel()
	done := make(chan error, 1)
	go func() {
		done <- runner.RunOnce(runCtx)
	}()

	waitHello := func(wantCount int) {
		t.Helper()
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		for {
			mu.Lock()
			got := len(hellos)
			mu.Unlock()
			if got >= wantCount {
				return
			}
			select {
			case <-helloCh:
			case <-deadline.C:
				t.Fatalf("timed out waiting for %d node.hello frames, got %d", wantCount, got)
			}
		}
	}

	waitHello(1)
	if probeCount.Load() != 1 {
		t.Fatalf("expected 1 canary run on connect, got %d", probeCount.Load())
	}

	if err := runner.UpdateWorkspaces(runCtx, []WorkspaceConfig{
		{Alias: "one", Label: "One", Path: ws1},
		{Alias: "two", Label: "Two", Path: ws2},
	}); err != nil {
		t.Fatalf("UpdateWorkspaces: %v", err)
	}
	waitHello(2)
	if probeCount.Load() != 2 {
		t.Fatalf("expected canary re-run after folder change, got %d", probeCount.Load())
	}

	nowMu.Lock()
	now = now.Add(25 * time.Hour)
	nowMu.Unlock()

	waitHello(3)
	if probeCount.Load() < 3 {
		t.Fatalf("expected daily canary re-run after 24h, got %d", probeCount.Load())
	}

	runCancel()
	<-done

	mu.Lock()
	firstHello := hellos[0]
	secondHello := hellos[1]
	mu.Unlock()
	if firstHello["protocol_major"] != float64(ProtocolMajorV2) {
		t.Fatalf("protocol_major = %v, want %d", firstHello["protocol_major"], ProtocolMajorV2)
	}
	ep1, _ := firstHello["execution_profile"].(map[string]any)
	if ep1["containment"] != ContainmentOpen || ep1["containment_reason"] != "cgroup_v2_missing" {
		t.Fatalf("first hello execution_profile = %#v, want open/cgroup_v2_missing", ep1)
	}
	ep2, _ := secondHello["execution_profile"].(map[string]any)
	if ep2["containment"] != ContainmentLocked || ep2["sandbox_posture"] != SandboxPostureLinuxLandlock {
		t.Fatalf("second hello execution_profile = %#v, want locked/linux_landlock", ep2)
	}
}

func TestExecV2SigningVerificationAndTimeoutSeparation(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	baseFrame := func() *ExecFrame {
		f := &ExecFrame{
			ProtocolVersion: ProtocolVersionV2,
			IntentID:        "int_v2_1",
			CommandID:       "cmd_v2_1",
			DeviceID:        "dev-v2-1",
			CapabilityID:    CapRemoteExec,
			ToolName:        "exec",
			WorkspaceAlias:  "main",
			Containment:     ContainmentLocked,
			AccessMode:      AccessModeFolders,
			Args:            json.RawMessage(`{"command":"sleep 1"}`),
			ArgsSHA256:      CanonicalArgsSHA256(json.RawMessage(`{"command":"sleep 1"}`)),
			TimeoutMS:       int64((12 * time.Hour) / time.Millisecond),
			Background:      true,
			IssuedAt:        now.Format(time.RFC3339Nano),
			ExpiresAt:       now.Add(MaxRemoteExecLeaseTTL).Format(time.RFC3339Nano),
			SigAlg:          SigAlgEd25519,
		}
		f.ServerSignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, CanonicalExecSigningPayload(f)))
		return f
	}

	if err := VerifyExecLease(baseFrame(), pub, now.Add(time.Second), NewReplayCache()); err != nil {
		t.Fatalf("valid v2 exec lease rejected: %v", err)
	}

	mutations := []struct {
		name   string
		mutate func(f *ExecFrame)
	}{
		{"command_id", func(f *ExecFrame) { f.CommandID = "cmd_tampered" }},
		{"containment", func(f *ExecFrame) { f.Containment = ContainmentOpen }},
		{"access_mode", func(f *ExecFrame) { f.AccessMode = AccessModeWhole }},
		{"timeout_ms", func(f *ExecFrame) { f.TimeoutMS = 1000 }},
		{"background", func(f *ExecFrame) { f.Background = false }},
	}
	for _, tc := range mutations {
		t.Run("tamper_"+tc.name, func(t *testing.T) {
			f := baseFrame()
			tc.mutate(f)
			err := VerifyExecLease(f, pub, now.Add(time.Second), nil)
			if !fault.HasCode(err, ErrorCodeInvalidSignature) {
				t.Fatalf("tampered %s expected invalid_signature, got %v", tc.name, err)
			}
		})
	}

	t.Run("rejects v1 protocol version", func(t *testing.T) {
		f := baseFrame()
		f.ProtocolVersion = ProtocolVersionV1
		f.ServerSignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, CanonicalExecSigningPayload(f)))
		if err := VerifyExecLease(f, pub, now.Add(time.Second), nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("expected invalid_argument for v1 protocol, got %v", err)
		}
	})

	t.Run("rejects timeout_ms exceeding 24h", func(t *testing.T) {
		f := baseFrame()
		f.TimeoutMS = MaxExecTimeoutMS + 1
		f.ServerSignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, CanonicalExecSigningPayload(f)))
		if err := VerifyExecLease(f, pub, now.Add(time.Second), nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("expected invalid_argument for >24h timeout_ms, got %v", err)
		}
	})

	t.Run("rejects dispatch lease TTL exceeding 300s even with 24h timeout", func(t *testing.T) {
		f := baseFrame()
		f.ExpiresAt = now.Add(MaxRemoteExecLeaseTTL + time.Second).Format(time.RFC3339Nano)
		f.ServerSignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, CanonicalExecSigningPayload(f)))
		if err := VerifyExecLease(f, pub, now.Add(time.Second), nil); !fault.HasCode(err, ErrorCodeLeaseExpired) {
			t.Fatalf("expected lease_expired for >300s dispatch ttl, got %v", err)
		}
	})
}

func TestLockedCommandRefusedWithContainmentUnavailableAndNoSideEffects(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	newRunnerAndFrames := func(
		t *testing.T,
		sandboxRun func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error),
		cmd string,
	) (*Runner, string, *ExecFrame, *ExecFrame) {
		t.Helper()
		wsDir := t.TempDir()
		outsideDir := t.TempDir()
		outsideMarker := filepath.Join(outsideDir, "escaped.txt")
		runner := &Runner{
			Creds: &Credentials{
				DeviceID:        "dev-locked-refuse",
				ServerPubKeyB64: base64.StdEncoding.EncodeToString(pub),
				Role:            appdevice.RoleExecutor,
			},
			Config: &NodeConfig{
				Role:              appdevice.RoleExecutor,
				RemoteExecEnabled: true,
				Capabilities:      []string{CapRemoteExec, CapRemoteWorkspaceRead, CapRemoteWorkspaceWrite},
				Workspaces: []WorkspaceConfig{
					{Alias: "main", Label: "Main", Path: wsDir},
				},
			},
			Replay:          NewReplayCache(),
			Clock:           func() time.Time { return now },
			linuxSandboxRun: sandboxRun,
		}
		if cmd == "" {
			cmd = "touch " + outsideMarker
		}
		args, err := json.Marshal(map[string]string{
			"command": cmd,
		})
		if err != nil {
			t.Fatalf("Marshal args: %v", err)
		}
		lockedFrame := signTestExecFrame(t, priv, &ExecFrame{
			ProtocolVersion: ProtocolVersionV2,
			IntentID:        "int_locked_refuse",
			CommandID:       "cmd_locked_refuse",
			DeviceID:        "dev-locked-refuse",
			CapabilityID:    CapRemoteExec,
			ToolName:        "exec",
			WorkspaceAlias:  "main",
			Containment:     ContainmentLocked,
			AccessMode:      AccessModeFolders,
			Args:            args,
			TimeoutMS:       5000,
			IssuedAt:        now.Format(time.RFC3339Nano),
			ExpiresAt:       now.Add(60 * time.Second).Format(time.RFC3339Nano),
		})
		gitLockedFrame := signTestExecFrame(t, priv, &ExecFrame{
			ProtocolVersion: ProtocolVersionV2,
			IntentID:        "int_git_locked_refuse",
			CommandID:       "cmd_git_locked_refuse",
			DeviceID:        "dev-locked-refuse",
			CapabilityID:    CapRemoteWorkspaceRead,
			ToolName:        "git_status",
			WorkspaceAlias:  "main",
			Containment:     ContainmentLocked,
			AccessMode:      AccessModeFolders,
			Args:            json.RawMessage(`{}`),
			IssuedAt:        now.Format(time.RFC3339Nano),
			ExpiresAt:       now.Add(60 * time.Second).Format(time.RFC3339Nano),
		})
		return runner, outsideMarker, lockedFrame, gitLockedFrame
	}

	assertRefused := func(
		t *testing.T,
		sandboxRun func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error),
	) {
		t.Helper()
		runner, outsideMarker, lockedFrame, gitLockedFrame := newRunnerAndFrames(t, sandboxRun, "")
		res := runner.HandleExec(t.Context(), lockedFrame, nil)
		if res.Status != "denied" || res.ErrorCode != string(ErrorCodeContainmentUnavailable) {
			t.Fatalf("locked command when sandbox unavailable = %+v, want denied/%s", res, ErrorCodeContainmentUnavailable)
		}
		if _, statErr := os.Stat(outsideMarker); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("outside marker file created despite containment refusal: %v", statErr)
		}
		gitRes := runner.HandleExec(t.Context(), gitLockedFrame, nil)
		if gitRes.Status != "denied" || gitRes.ErrorCode != string(ErrorCodeContainmentUnavailable) {
			t.Fatalf("locked git_status when sandbox unavailable = %+v, want denied/%s", gitRes, ErrorCodeContainmentUnavailable)
		}
	}

	t.Run("sandbox unavailable fails closed via guard", func(t *testing.T) {
		assertRefused(t, func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
			return sandbox.Result{ExitCode: -1}, sandbox.Errorf(sandbox.ErrorCodeSandboxUnavailable, "simulated missing cgroup v2")
		})
	})

	t.Run("sandbox init failed fails closed via guard", func(t *testing.T) {
		assertRefused(t, func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
			return sandbox.Result{ExitCode: -1}, sandbox.Errorf(sandbox.ErrorCodeSandboxInitFailed, "simulated landlock init failure")
		})
	})

	t.Run("host runtime containment enforcement", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			assertRefused(t, nil)
			return
		}
		primitives, pErr := sandbox.Negotiate()
		if pErr != nil || len(sandbox.MissingMandatory(primitives)) > 0 {
			assertRefused(t, nil)
			return
		}
		runner, outsideMarker, lockedFrame, _ := newRunnerAndFrames(t, nil, "")
		res := runner.HandleExec(t.Context(), lockedFrame, nil)
		if res.Status == "succeeded" {
			var out struct {
				ExitCode int `json:"exit_code"`
			}
			if uErr := json.Unmarshal(res.Output, &out); uErr == nil && out.ExitCode == 0 {
				t.Fatalf("locked sandbox allowed outside touch command: %+v", res)
			}
		}
		if _, statErr := os.Stat(outsideMarker); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("outside marker file created under locked sandbox: %v", statErr)
		}
	})
}
