//go:build !linux

package gittools

import (
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestNonLinuxFailsClosed(t *testing.T) {
	ws := t.TempDir()
	cfg := Default()
	cfg.Enabled = true
	mod, err := New(&Deps{
		Workspace: ws,
		Config:    cfg,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := mod.handleStatus(t.Context(), &toolbroker.ToolRequest{
		ToolName:  StatusToolName,
		Arguments: json.RawMessage(`{}`),
	}, approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
		t.Fatalf("handleStatus on non-Linux = %v, want %s", err, toolbroker.ResultCapabilityUnavailable)
	}

	if _, err := mod.previewCommit(t.Context(), &toolbroker.ToolRequest{
		ToolName:  CommitToolName,
		Arguments: json.RawMessage(`{"message":"test","staged_only":true}`),
	}); !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
		t.Fatalf("previewCommit on non-Linux = %v, want %s", err, toolbroker.ResultCapabilityUnavailable)
	}

	if _, err := mod.previewPush(t.Context(), &toolbroker.ToolRequest{
		ToolName:  PushToolName,
		Arguments: json.RawMessage(`{"remote":"origin","branch":"main"}`),
	}); !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
		t.Fatalf("previewPush on non-Linux = %v, want %s", err, toolbroker.ResultCapabilityUnavailable)
	}

	runner := newDefaultGitRunner()
	if _, err := runner.RunPush(t.Context(), &pushRunRequest{
		Workspace: ws,
		RepoDir:   ws,
		Args:      []string{"--version"},
	}); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("RunPush on non-Linux = %v, want %s", err, ErrorCodeCapabilityUnavailable)
	}
}
