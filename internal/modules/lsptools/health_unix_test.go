//go:build unix

package lsptools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func writeExecutableScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatalf("create script %s: %v", name, err)
	}
	if _, err := f.WriteString("#!/bin/sh\n" + body + "\n"); err != nil {
		_ = f.Close()
		t.Fatalf("write script %s: %v", name, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		t.Fatalf("sync script %s: %v", name, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close script %s: %v", name, err)
	}
	return p
}

func probeProfileExecutableRetryETXTBSY(ctx context.Context, p *Profile, executable string, timeout time.Duration) error {
	var err error
	for attempt := range 10 {
		err = probeProfileExecutable(ctx, p, executable, timeout)
		if err == nil || !strings.Contains(err.Error(), syscall.ETXTBSY.Error()) {
			return err
		}
		time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
	}
	return err
}

func TestProbeProfileExecutable(t *testing.T) {
	t.Parallel()

	scriptDir := t.TempDir()
	rustupProxy := writeExecutableScript(t, scriptDir, "rustup-proxy", `if [ "$1" = "--version" ]; then echo "rust-analyzer 1.0"; exit 0; fi; echo "unexpected arg1=$1" >&2; exit 1`)
	brokenRust := writeExecutableScript(t, scriptDir, "broken-rust-analyzer", `echo "error: Unknown binary 'rust-analyzer' in official toolchain" >&2; exit 1`)
	hangingLSP := writeExecutableScript(t, scriptDir, "hanging-lsp", `sleep 10`)
	fakePyright := writeExecutableScript(t, scriptDir, "fake-pyright", `
if [ "$1" != "--stdio" ]; then echo "missing --stdio" >&2; exit 1; fi
body='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf 'Content-Length: %d\r\n\r\n%s' "${#body}" "$body"
sbody='{"jsonrpc":"2.0","id":2,"result":null}'
printf 'Content-Length: %d\r\n\r\n%s' "${#sbody}" "$sbody"
cat >/dev/null
`)
	brokenPyright := writeExecutableScript(t, scriptDir, "broken-pyright", `echo "Cannot find module pyright-internal" >&2; exit 1`)
	hangingPyright := writeExecutableScript(t, scriptDir, "hanging-pyright", `sleep 10`)

	t.Run("healthy binary passes probe and preserves profile argv0", func(t *testing.T) {
		t.Parallel()
		prof, ok := LookupProfileExact("rust")
		if !ok {
			t.Fatal("missing rust profile")
		}
		cmd := buildProbeCommand(&prof, rustupProxy)
		if cmd.Path != rustupProxy || len(cmd.Args) != 2 || cmd.Args[0] != "rust-analyzer" || cmd.Args[1] != "--version" {
			t.Fatalf("probe cmd path=%q args=%v, want path=%q args=[rust-analyzer --version]", cmd.Path, cmd.Args, rustupProxy)
		}
		if err := probeProfileExecutableRetryETXTBSY(t.Context(), &prof, rustupProxy, 10*time.Second); err != nil {
			t.Fatalf("probeProfileExecutable: %v", err)
		}
	})

	t.Run("broken rustup proxy fails with sanitized stderr", func(t *testing.T) {
		t.Parallel()
		prof, ok := LookupProfileExact("rust")
		if !ok {
			t.Fatal("missing rust profile")
		}
		err := probeProfileExecutableRetryETXTBSY(t.Context(), &prof, brokenRust, 10*time.Second)
		if err == nil {
			t.Fatal("expected probe error for broken shim")
		}
		if !fault.HasCode(err, ErrorCodeServerUnavailable) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeServerUnavailable)
		}
		if !strings.Contains(err.Error(), "Unknown binary 'rust-analyzer' in official toolchain") {
			t.Fatalf("err = %q, want rustup stderr detail", err.Error())
		}
	})

	t.Run("hanging binary times out cleanly", func(t *testing.T) {
		t.Parallel()
		prof, ok := LookupProfileExact("cpp")
		if !ok {
			t.Fatal("missing cpp profile")
		}
		err := probeProfileExecutableRetryETXTBSY(t.Context(), &prof, hangingLSP, 150*time.Millisecond)
		if err == nil {
			t.Fatal("expected probe timeout error")
		}
		if !fault.HasCode(err, ErrorCodeServerUnavailable) || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("err = %v, want server unavailable timeout", err)
		}
	})

	t.Run("healthy stdio LSP server passes initialize handshake", func(t *testing.T) {
		t.Parallel()
		prof, ok := LookupProfileExact("python")
		if !ok || !prof.ProbeStdio {
			t.Fatalf("python profile = %+v, want ProbeStdio=true", prof)
		}
		if err := probeProfileExecutableRetryETXTBSY(t.Context(), &prof, fakePyright, 10*time.Second); err != nil {
			t.Fatalf("probeProfileExecutable(python): %v", err)
		}
	})

	t.Run("broken stdio LSP binary reports sanitized stderr", func(t *testing.T) {
		t.Parallel()
		prof, ok := LookupProfileExact("python")
		if !ok {
			t.Fatal("missing python profile")
		}
		err := probeProfileExecutableRetryETXTBSY(t.Context(), &prof, brokenPyright, 10*time.Second)
		if err == nil {
			t.Fatal("expected probe error for broken stdio binary")
		}
		if !fault.HasCode(err, ErrorCodeServerUnavailable) || !strings.Contains(err.Error(), "Cannot find module pyright-internal") {
			t.Fatalf("err = %v, want stderr detail", err)
		}
	})

	t.Run("hanging stdio LSP binary times out cleanly", func(t *testing.T) {
		t.Parallel()
		prof, ok := LookupProfileExact("python")
		if !ok {
			t.Fatal("missing python profile")
		}
		err := probeProfileExecutableRetryETXTBSY(t.Context(), &prof, hangingPyright, 150*time.Millisecond)
		if err == nil {
			t.Fatal("expected timeout error for hanging stdio binary")
		}
		if !fault.HasCode(err, ErrorCodeServerUnavailable) || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("err = %v, want server unavailable timeout", err)
		}
	})
}
