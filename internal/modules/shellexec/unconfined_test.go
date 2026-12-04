//go:build unix

package shellexec

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestExecUnconfinedAllowsOutsideWorkspaceSubshellAndStripsSecrets(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()

	t.Setenv("AURA_INTERNAL_SECRET", "aura-secret-should-strip")
	t.Setenv("CUSTOM_VAULT_SECRET", "vault-secret-canary-999")
	t.Setenv("SAFE_OWNER_VAR", "visible-ok")

	vault := secret.New()
	vault.Set("custom", "vault-secret-canary-999")

	adapter, err := NewAdapter(&Options{
		Workspace:      ws,
		Timeout:        5 * time.Second,
		MaxStdoutBytes: 8192,
		MaxStderrBytes: 8192,
		Vault:          vault,
		Unconfined: func(context.Context, principal.Class, turn.Origin) bool {
			return true
		},
	})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}

	argsJSON, err := json.Marshal(map[string]any{
		"command": []string{"printf '%s|%s|%s|%s' \"$(pwd)\" \"$SAFE_OWNER_VAR\" \"$AURA_INTERNAL_SECRET\" \"$CUSTOM_VAULT_SECRET\""},
		"shell":   true,
		"cwd":     outside,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	res, err := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:       "exec",
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Arguments:      argsJSON,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("adapter(unconfined owner): %v", err)
	}
	if res.Class != toolbroker.ResultOK {
		t.Fatalf("res.Class = %q, output = %s", res.Class, string(res.Output))
	}
	var out result
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	wantDir := outside
	if resolved, err := filepath.EvalSymlinks(outside); err == nil {
		wantDir = resolved
	}
	want := wantDir + "|visible-ok||"
	if out.Stdout != want {
		t.Fatalf("stdout = %q, want %q", out.Stdout, want)
	}
	if strings.Contains(out.Stdout, "aura-secret") || strings.Contains(out.Stdout, "vault-secret-canary") {
		t.Fatalf("leaked secret in stdout: %q", out.Stdout)
	}

	for _, tc := range []struct {
		name   string
		class  principal.Class
		origin turn.Origin
	}{
		{"trusted principal", principal.ClassTrusted, turn.OriginTerminal},
		{"owner webhook", principal.ClassOwner, turn.OriginWebhook},
	} {
		t.Run("confined for "+tc.name, func(t *testing.T) {
			if _, err := adapter(t.Context(), &toolbroker.ToolRequest{
				ToolName:       "exec",
				ToolVersion:    "v1",
				PrincipalClass: tc.class,
				Origin:         tc.origin,
				Arguments:      argsJSON,
			}, approval.Constraints{}); err == nil {
				t.Fatalf("expected outside-workspace cwd to fail for %s", tc.name)
			}
		})
	}
}
