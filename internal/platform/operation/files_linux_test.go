//go:build linux

package operation

import (
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func workspaceAuthorityCases(workspace string, agent *surfaceFiles) []fileAuthorityCase {
	return []fileAuthorityCase{
		{name: "a workspace file", files: agent, source: "policy.md", wantName: "policy.md"},
		{name: "an escaping path", files: agent, source: "../policy.md", wantCode: ErrorCodePolicyDenied},
		{name: "an absolute path", files: agent, source: filepath.Join(workspace, "policy.md"), wantCode: ErrorCodePolicyDenied},
		{name: "a missing file", files: agent, source: "missing.md", wantCode: ErrorCodeSourceUnavailable},
		{name: "a directory", files: agent, source: "directory", wantCode: ErrorCodeSourceUnavailable},
	}
}

func assertAgentDirAuthority(t *testing.T, _, hostDir string, agent *surfaceFiles) {
	t.Helper()
	wsDir, err := agent.OpenDir(t.Context(), "skill")
	if err != nil {
		t.Fatalf("agent OpenDir(skill): %v", err)
	}
	if body, err := wsDir.Root().ReadFile("SKILL.md"); err != nil || string(body) != "ws" {
		t.Errorf("workspace dir read = %q, %v", body, err)
	}
	_ = wsDir.Close()

	if bad, err := agent.OpenDir(t.Context(), hostDir); !fault.HasCode(err, ErrorCodePolicyDenied) {
		if bad != nil {
			_ = bad.Close()
		}
		t.Errorf("agent OpenDir(hostDir) = %v, want %s", err, ErrorCodePolicyDenied)
	}
}
