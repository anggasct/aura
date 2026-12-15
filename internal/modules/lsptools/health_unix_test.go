//go:build unix

package lsptools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestProbeProfileExecutable(t *testing.T) {
	t.Parallel()

	writeScript := func(t *testing.T, name, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatalf("write script %s: %v", name, err)
		}
		return p
	}

	t.Run("healthy binary passes probe and preserves profile argv0", func(t *testing.T) {
		t.Parallel()
		target := writeScript(t, "rustup-proxy", `if [ "$1" = "--version" ]; then echo "rust-analyzer 1.0"; exit 0; fi; echo "unexpected arg1=$1" >&2; exit 1`)
		prof, ok := LookupProfileExact("rust")
		if !ok {
			t.Fatal("missing rust profile")
		}
		cmd := buildProbeCommand(&prof, target)
		if cmd.Path != target || len(cmd.Args) != 2 || cmd.Args[0] != "rust-analyzer" || cmd.Args[1] != "--version" {
			t.Fatalf("probe cmd path=%q args=%v, want path=%q args=[rust-analyzer --version]", cmd.Path, cmd.Args, target)
		}
		if err := probeProfileExecutable(t.Context(), &prof, target, 2*time.Second); err != nil {
			t.Fatalf("probeProfileExecutable: %v", err)
		}
	})

	t.Run("broken rustup proxy fails with sanitized stderr", func(t *testing.T) {
		t.Parallel()
		target := writeScript(t, "broken-rust-analyzer", `echo "error: Unknown binary 'rust-analyzer' in official toolchain" >&2; exit 1`)
		prof, ok := LookupProfileExact("rust")
		if !ok {
			t.Fatal("missing rust profile")
		}
		err := probeProfileExecutable(t.Context(), &prof, target, 2*time.Second)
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
		target := writeScript(t, "hanging-lsp", `sleep 10`)
		prof, ok := LookupProfileExact("cpp")
		if !ok {
			t.Fatal("missing cpp profile")
		}
		err := probeProfileExecutable(t.Context(), &prof, target, 150*time.Millisecond)
		if err == nil {
			t.Fatal("expected probe timeout error")
		}
		if !fault.HasCode(err, ErrorCodeServerUnavailable) || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("err = %v, want server unavailable timeout", err)
		}
	})

	t.Run("healthy stdio LSP server passes initialize handshake", func(t *testing.T) {
		t.Parallel()
		target := writeScript(t, "fake-pyright", `
if [ "$1" != "--stdio" ]; then echo "missing --stdio" >&2; exit 1; fi
body='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf 'Content-Length: %d\r\n\r\n%s' "${#body}" "$body"
sbody='{"jsonrpc":"2.0","id":2,"result":null}'
printf 'Content-Length: %d\r\n\r\n%s' "${#sbody}" "$sbody"
cat >/dev/null
`)
		prof, ok := LookupProfileExact("python")
		if !ok || !prof.ProbeStdio {
			t.Fatalf("python profile = %+v, want ProbeStdio=true", prof)
		}
		if err := probeProfileExecutable(t.Context(), &prof, target, 2*time.Second); err != nil {
			t.Fatalf("probeProfileExecutable(python): %v", err)
		}
	})

	t.Run("broken stdio LSP binary reports sanitized stderr", func(t *testing.T) {
		t.Parallel()
		target := writeScript(t, "broken-pyright", `echo "Cannot find module pyright-internal" >&2; exit 1`)
		prof, ok := LookupProfileExact("python")
		if !ok {
			t.Fatal("missing python profile")
		}
		err := probeProfileExecutable(t.Context(), &prof, target, 2*time.Second)
		if err == nil {
			t.Fatal("expected probe error for broken stdio binary")
		}
		if !fault.HasCode(err, ErrorCodeServerUnavailable) || !strings.Contains(err.Error(), "Cannot find module pyright-internal") {
			t.Fatalf("err = %v, want stderr detail", err)
		}
	})

	t.Run("hanging stdio LSP binary times out cleanly", func(t *testing.T) {
		t.Parallel()
		target := writeScript(t, "hanging-pyright", `sleep 10`)
		prof, ok := LookupProfileExact("python")
		if !ok {
			t.Fatal("missing python profile")
		}
		err := probeProfileExecutable(t.Context(), &prof, target, 150*time.Millisecond)
		if err == nil {
			t.Fatal("expected timeout error for hanging stdio binary")
		}
		if !fault.HasCode(err, ErrorCodeServerUnavailable) || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("err = %v, want server unavailable timeout", err)
		}
	})
}
