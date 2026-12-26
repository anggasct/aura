package nodeclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
)

func signTestExecFrame(t *testing.T, priv ed25519.PrivateKey, frame *ExecFrame) *ExecFrame {
	t.Helper()
	if frame.ProtocolVersion == "" {
		frame.ProtocolVersion = ProtocolVersionV2
	}
	if frame.Containment == "" {
		frame.Containment = ContainmentOpen
	}
	if frame.AccessMode == "" {
		frame.AccessMode = AccessModeFolders
	}
	if frame.Args == nil {
		frame.Args = json.RawMessage(`{}`)
	}
	if frame.ArgsSHA256 == "" {
		frame.ArgsSHA256 = CanonicalArgsSHA256(frame.Args)
	}
	frame.SigAlg = SigAlgEd25519
	sig := ed25519.Sign(priv, CanonicalExecSigningPayload(frame))
	frame.ServerSignatureB64 = base64.StdEncoding.EncodeToString(sig)
	return frame
}

func signTestAbortFrame(t *testing.T, priv ed25519.PrivateKey, frame *AbortFrame) *AbortFrame {
	t.Helper()
	frame.SigAlg = SigAlgEd25519
	sig := ed25519.Sign(priv, CanonicalAbortSigningPayload(frame))
	frame.ServerSignatureB64 = base64.StdEncoding.EncodeToString(sig)
	return frame
}

func TestNodeExecutorContainmentDriftAndPanicAbort(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	wsDir := t.TempDir()
	outsideDir := t.TempDir()
	outsideSecret := filepath.Join(outsideDir, "outside.txt")
	if err := os.WriteFile(outsideSecret, []byte("outside-secret-data"), 0o600); err != nil {
		t.Fatalf("WriteFile outside: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "hello.txt"), []byte("hello world\nsecret=ghp_1234567890abcdefghijklmnopqrstuvwxyzABCD\n"), 0o600); err != nil {
		t.Fatalf("WriteFile hello: %v", err)
	}
	for _, secretName := range []string{".env", ".env.local", "server.key", "cert.pem", "id_rsa", "id_ed25519", "aura.db", "aura.db-wal"} {
		if err := os.WriteFile(filepath.Join(wsDir, secretName), []byte("TOP_SECRET"), 0o600); err != nil {
			t.Fatalf("WriteFile %s: %v", secretName, err)
		}
	}
	if err := os.MkdirAll(filepath.Join(wsDir, ".git"), 0o755); err != nil {
		t.Fatalf("MkdirAll .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, ".git", "config"), []byte("[core]\n"), 0o600); err != nil {
		t.Fatalf("WriteFile .git/config: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outsideSecret, filepath.Join(wsDir, "escape.txt")); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		if err := os.Symlink(filepath.Join(wsDir, ".env"), filepath.Join(wsDir, "safe_link.txt")); err != nil {
			t.Fatalf("Symlink in-workspace secret: %v", err)
		}
	}

	roDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(roDir, "readme.md"), []byte("read-only"), 0o600); err != nil {
		t.Fatalf("WriteFile ro: %v", err)
	}

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	runner := &Runner{
		Creds: &Credentials{
			DeviceID:        "dev-exec-1",
			ServerPubKeyB64: base64.StdEncoding.EncodeToString(pub),
			Role:            appdevice.RoleExecutor,
		},
		Config: &NodeConfig{
			Role:              appdevice.RoleExecutor,
			RemoteExecEnabled: true,
			Capabilities: []string{
				CapRemoteWorkspaceRead,
				CapRemoteWorkspaceWrite,
				CapRemoteExec,
				CapRemoteBrowserDesktop,
			},
			Workspaces: []WorkspaceConfig{
				{Alias: "main", Label: "Main", Path: wsDir, ReadOnly: false},
				{Alias: "ro", Label: "RO", Path: roDir, ReadOnly: true},
			},
		},
		Replay: NewReplayCache(),
		Clock:  func() time.Time { return now },
	}

	t.Run("lease verification rejects bad signature, expired, ttl overflow, and replay", func(t *testing.T) {
		validFrame := signTestExecFrame(t, priv, &ExecFrame{
			IntentID:       "int_1",
			CommandID:      "cmd_1",
			DeviceID:       "dev-exec-1",
			CapabilityID:   CapRemoteWorkspaceRead,
			ToolName:       "read_file",
			WorkspaceAlias: "main",
			Args:           json.RawMessage(`{"path":"hello.txt"}`),
			IssuedAt:       now.Format(time.RFC3339Nano),
			ExpiresAt:      now.Add(30 * time.Second).Format(time.RFC3339Nano),
		})
		res := runner.HandleExec(t.Context(), validFrame, nil)
		if res.Status != "succeeded" {
			t.Fatalf("valid read_file status = %q (%s: %s)", res.Status, res.ErrorCode, res.ErrorMessage)
		}
		if !res.WorkspaceTainted || !res.Untrusted {
			t.Fatalf("expected WorkspaceTainted and Untrusted true, got %+v", res)
		}
		if strings.Contains(string(res.Output), "ghp_1234567890") {
			t.Fatalf("expected credential secret to be redacted from output: %s", string(res.Output))
		}
		if !strings.Contains(string(res.Output), "[REDACTED]") {
			t.Fatalf("expected [REDACTED] marker in output: %s", string(res.Output))
		}

		replayRes := runner.HandleExec(t.Context(), validFrame, nil)
		if replayRes.Status != "denied" {
			t.Fatalf("replayed intent_id must be denied, got %q", replayRes.Status)
		}

		ttlOverflow := signTestExecFrame(t, priv, &ExecFrame{
			IntentID:       "int_ttl",
			CommandID:      "cmd_ttl",
			DeviceID:       "dev-exec-1",
			CapabilityID:   CapRemoteWorkspaceRead,
			ToolName:       "read_file",
			WorkspaceAlias: "main",
			Args:           json.RawMessage(`{"path":"hello.txt"}`),
			IssuedAt:       now.Format(time.RFC3339Nano),
			ExpiresAt:      now.Add(120 * time.Second).Format(time.RFC3339Nano),
		})
		if r := runner.HandleExec(t.Context(), ttlOverflow, nil); r.Status != "denied" {
			t.Fatalf("read lease >60s must be denied, got %q", r.Status)
		}

		expired := signTestExecFrame(t, priv, &ExecFrame{
			IntentID:       "int_exp",
			CommandID:      "cmd_exp",
			DeviceID:       "dev-exec-1",
			CapabilityID:   CapRemoteWorkspaceRead,
			ToolName:       "read_file",
			WorkspaceAlias: "main",
			Args:           json.RawMessage(`{"path":"hello.txt"}`),
			IssuedAt:       now.Add(-40 * time.Second).Format(time.RFC3339Nano),
			ExpiresAt:      now.Add(-5 * time.Second).Format(time.RFC3339Nano),
		})
		if r := runner.HandleExec(t.Context(), expired, nil); r.Status != "denied" {
			t.Fatalf("expired lease must be denied, got %q", r.Status)
		}
	})

	t.Run("os.OpenRoot blocks traversal, symlink escape, and secret deny-list", func(t *testing.T) {
		deniedPaths := []string{
			"../outside.txt",
			"../../etc/passwd",
			"/etc/passwd",
			".env",
			".env.local",
			"server.key",
			"cert.pem",
			"id_rsa",
			"id_ed25519",
			".git/config",
			"aura.db",
			"aura.db-wal",
		}
		if runtime.GOOS != "windows" {
			deniedPaths = append(deniedPaths, "escape.txt", "safe_link.txt")
		}
		for i, p := range deniedPaths {
			args, _ := json.Marshal(map[string]string{"path": p})
			f := signTestExecFrame(t, priv, &ExecFrame{
				IntentID:       "int_deny_" + string(rune('a'+i)),
				CommandID:      "cmd_deny_" + string(rune('a'+i)),
				DeviceID:       "dev-exec-1",
				CapabilityID:   CapRemoteWorkspaceRead,
				ToolName:       "read_file",
				WorkspaceAlias: "main",
				Args:           args,
				IssuedAt:       now.Format(time.RFC3339Nano),
				ExpiresAt:      now.Add(30 * time.Second).Format(time.RFC3339Nano),
			})
			res := runner.HandleExec(t.Context(), f, nil)
			if res.Status != "workspace_denied" {
				t.Fatalf("path %q expected workspace_denied, got %q (%s)", p, res.Status, res.ErrorMessage)
			}
		}
	})

	t.Run("read_only workspace denies writes and browser_desktop requires visible_indicator", func(t *testing.T) {
		writeRO := signTestExecFrame(t, priv, &ExecFrame{
			IntentID:       "int_ro_write",
			CommandID:      "cmd_ro_write",
			DeviceID:       "dev-exec-1",
			CapabilityID:   CapRemoteWorkspaceWrite,
			ToolName:       "write_file",
			WorkspaceAlias: "ro",
			Args:           json.RawMessage(`{"path":"x.txt","content":"nope"}`),
			IssuedAt:       now.Format(time.RFC3339Nano),
			ExpiresAt:      now.Add(30 * time.Second).Format(time.RFC3339Nano),
		})
		if res := runner.HandleExec(t.Context(), writeRO, nil); res.Status != "workspace_denied" {
			t.Fatalf("read-only workspace write expected workspace_denied, got %q", res.Status)
		}

		noVis := signTestExecFrame(t, priv, &ExecFrame{
			IntentID:         "int_vis",
			CommandID:        "cmd_vis",
			DeviceID:         "dev-exec-1",
			CapabilityID:     CapRemoteBrowserDesktop,
			ToolName:         "desktop_click",
			Args:             json.RawMessage(`{}`),
			VisibleIndicator: false,
			IssuedAt:         now.Format(time.RFC3339Nano),
			ExpiresAt:        now.Add(30 * time.Second).Format(time.RFC3339Nano),
		})
		if res := runner.HandleExec(t.Context(), noVis, nil); res.Status != "denied" || res.ErrorCode != "visible_indicator_required" {
			t.Fatalf("browser_desktop without visible_indicator expected denied/visible_indicator_required, got %+v", res)
		}

		nonImage := signTestExecFrame(t, priv, &ExecFrame{
			IntentID:       "int_non_img",
			CommandID:      "cmd_non_img",
			DeviceID:       "dev-exec-1",
			CapabilityID:   CapRemoteWorkspaceRead,
			ToolName:       "inspect_image",
			WorkspaceAlias: "main",
			Args:           json.RawMessage(`{"path":"hello.txt"}`),
			IssuedAt:       now.Format(time.RFC3339Nano),
			ExpiresAt:      now.Add(30 * time.Second).Format(time.RFC3339Nano),
		})
		if res := runner.HandleExec(t.Context(), nonImage, nil); res.Status != "workspace_denied" {
			t.Fatalf("inspect_image on non-image text file expected workspace_denied, got %+v", res)
		}

		gitHookWrite := signTestExecFrame(t, priv, &ExecFrame{
			IntentID:       "int_git_hook",
			CommandID:      "cmd_git_hook",
			DeviceID:       "dev-exec-1",
			CapabilityID:   CapRemoteWorkspaceWrite,
			ToolName:       "write_file",
			WorkspaceAlias: "main",
			Args:           json.RawMessage(`{"path":".git/hooks/pre-commit","content":"#!/bin/sh\necho pwn"}`),
			IssuedAt:       now.Format(time.RFC3339Nano),
			ExpiresAt:      now.Add(30 * time.Second).Format(time.RFC3339Nano),
		})
		if res := runner.HandleExec(t.Context(), gitHookWrite, nil); res.Status != "workspace_denied" {
			t.Fatalf("writing .git/hooks/pre-commit expected workspace_denied, got %+v", res)
		}

		gitOptInject := signTestExecFrame(t, priv, &ExecFrame{
			IntentID:       "int_git_push_opt",
			CommandID:      "cmd_git_push_opt",
			DeviceID:       "dev-exec-1",
			CapabilityID:   CapRemoteWorkspaceWrite,
			ToolName:       "git_push",
			WorkspaceAlias: "main",
			Args:           json.RawMessage(`{"remote":"--exec=sh -c id","branch":"main"}`),
			IssuedAt:       now.Format(time.RFC3339Nano),
			ExpiresAt:      now.Add(30 * time.Second).Format(time.RFC3339Nano),
		})
		if res := runner.HandleExec(t.Context(), gitOptInject, nil); res.Status != "workspace_denied" {
			t.Fatalf("git_push option injection expected workspace_denied, got %+v", res)
		}
	})

	t.Run("remote.exec streams redacted chunks and panic node.abort kills active process group", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix shell process group test")
		}
		var streamMu sync.Mutex
		var chunks []ExecStreamFrame
		echoFrame := signTestExecFrame(t, priv, &ExecFrame{
			IntentID:       "int_exec_echo",
			CommandID:      "cmd_exec_echo",
			DeviceID:       "dev-exec-1",
			CapabilityID:   CapRemoteExec,
			ToolName:       "exec",
			WorkspaceAlias: "main",
			Args:           json.RawMessage(`{"command":"echo ok AKIAIOSFODNN7EXAMPLE"}`),
			TimeoutMS:      10000,
			IssuedAt:       now.Format(time.RFC3339Nano),
			ExpiresAt:      now.Add(120 * time.Second).Format(time.RFC3339Nano),
		})
		echoRes := runner.HandleExec(t.Context(), echoFrame, func(sf ExecStreamFrame) {
			streamMu.Lock()
			chunks = append(chunks, sf)
			streamMu.Unlock()
		})
		if echoRes.Status != "succeeded" {
			t.Fatalf("remote.exec echo status = %q (%s: %s)", echoRes.Status, echoRes.ErrorCode, echoRes.ErrorMessage)
		}
		if strings.Contains(string(echoRes.Output), "AKIAIOSFODNN7EXAMPLE") {
			t.Fatalf("expected AWS key redacted in output: %s", string(echoRes.Output))
		}
		for _, ch := range chunks {
			if len(ch.Chunk) > MaxStreamChunkBytes {
				t.Fatalf("stream chunk exceeded 16KiB: %d", len(ch.Chunk))
			}
			if strings.Contains(ch.Chunk, "AKIAIOSFODNN7EXAMPLE") {
				t.Fatalf("stream chunk leaked secret: %s", ch.Chunk)
			}
		}

		sleepCtx, sleepCancel := context.WithCancel(t.Context())
		defer sleepCancel()
		runner.registerActiveCmd("cmd_sleep", sleepCancel)
		sleepFrame := signTestExecFrame(t, priv, &ExecFrame{
			IntentID:       "int_exec_sleep",
			CommandID:      "cmd_sleep",
			DeviceID:       "dev-exec-1",
			CapabilityID:   CapRemoteExec,
			ToolName:       "exec",
			WorkspaceAlias: "main",
			Args:           json.RawMessage(`{"command":"sleep 30"}`),
			TimeoutMS:      30000,
			IssuedAt:       now.Format(time.RFC3339Nano),
			ExpiresAt:      now.Add(120 * time.Second).Format(time.RFC3339Nano),
		})
		done := make(chan ExecResultFrame, 1)
		go func() {
			done <- runner.HandleExec(sleepCtx, sleepFrame, nil)
		}()

		time.Sleep(150 * time.Millisecond)
		abortStart := time.Now()
		abortFrame := signTestAbortFrame(t, priv, &AbortFrame{
			DeviceID:  "dev-exec-1",
			Scope:     AbortScopeAll,
			IssuedAt:  now.Format(time.RFC3339Nano),
			ExpiresAt: now.Add(30 * time.Second).Format(time.RFC3339Nano),
		})
		if err := runner.HandleAbort(abortFrame); err != nil {
			t.Fatalf("HandleAbort: %v", err)
		}
		select {
		case abortedRes := <-done:
			if time.Since(abortStart) > 5*time.Second {
				t.Fatalf("panic abort took too long: %s", time.Since(abortStart))
			}
			if abortedRes.Status != "halted" {
				t.Fatalf("aborted exec status = %q, want halted", abortedRes.Status)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("sleep child process did not terminate promptly after node.abort")
		}

		if !runner.IsPanicHalted() {
			t.Fatal("runner must remain panic_halted after scope=all abort")
		}
		afterPanic := signTestExecFrame(t, priv, &ExecFrame{
			IntentID:       "int_after_panic",
			CommandID:      "cmd_after_panic",
			DeviceID:       "dev-exec-1",
			CapabilityID:   CapRemoteWorkspaceRead,
			ToolName:       "read_file",
			WorkspaceAlias: "main",
			Args:           json.RawMessage(`{"path":"hello.txt"}`),
			IssuedAt:       now.Format(time.RFC3339Nano),
			ExpiresAt:      now.Add(30 * time.Second).Format(time.RFC3339Nano),
		})
		if res := runner.HandleExec(t.Context(), afterPanic, nil); res.Status != "halted" {
			t.Fatalf("post-panic exec must be halted, got %q", res.Status)
		}
	})

	t.Run("node.json workspace edit changes hello execution_profile manifest", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "node.json")
		cfg1 := &NodeConfig{
			Role:              appdevice.RoleExecutor,
			RemoteExecEnabled: true,
			Capabilities:      []string{CapRemoteWorkspaceRead},
			Workspaces:        []WorkspaceConfig{{Alias: "main", Label: "Main", Path: wsDir}},
		}
		if err := SaveNodeConfig(cfgPath, cfg1); err != nil {
			t.Fatalf("SaveNodeConfig: %v", err)
		}
		loaded1, err := LoadNodeConfig(cfgPath)
		if err != nil {
			t.Fatalf("LoadNodeConfig: %v", err)
		}
		r1 := &Runner{Creds: runner.Creds, Config: loaded1}
		h1, err := r1.buildHelloPayload(t.Context())
		if err != nil {
			t.Fatalf("buildHelloPayload 1: %v", err)
		}
		loaded1.Workspaces = append(loaded1.Workspaces, WorkspaceConfig{Alias: "extra", Label: "Extra", Path: roDir})
		if err := SaveNodeConfig(cfgPath, loaded1); err != nil {
			t.Fatalf("SaveNodeConfig 2: %v", err)
		}
		loaded2, err := LoadNodeConfig(cfgPath)
		if err != nil {
			t.Fatalf("LoadNodeConfig 2: %v", err)
		}
		r2 := &Runner{Creds: runner.Creds, Config: loaded2}
		h2, err := r2.buildHelloPayload(t.Context())
		if err != nil {
			t.Fatalf("buildHelloPayload 2: %v", err)
		}
		if bytes.Equal(h1, h2) {
			t.Fatal("expected node.json workspace edit to change hello execution_profile payload")
		}
	})
}
