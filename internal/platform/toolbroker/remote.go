package toolbroker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/tools"
)

type RemoteTargetDecision struct {
	Routed                  bool
	DeviceID                string
	DeviceName              string
	OSPlatform              string
	WorkspaceAlias          string
	WorkspaceRootPath       string
	SandboxPosture          string
	Containment             string
	ContainmentReason       string
	AccessMode              string
	ProtocolMajor           int
	OpenContainmentAllowed  bool
	ExecutionManifestSHA256 string
	CapabilityID            string
	PolicyMode              string
	VisibleIndicator        bool
	RequireApproval         bool
	NoStandingGrant         bool
	ExactDisplay            bool
	PreviewLines            []string
}

type RemoteExecutor interface {
	EvaluateTarget(ctx context.Context, req *ToolRequest, def *tools.Definition) (RemoteTargetDecision, error)
	ExecuteRemote(ctx context.Context, req *ToolRequest, decision *RemoteTargetDecision, constraints approval.Constraints) (ToolResult, error)
}

func IsRemoteRoutableTool(def *tools.Definition) bool {
	if def == nil || def.Server != "" || def.Plugin != nil {
		return false
	}
	name := strings.TrimSpace(def.Name)
	switch name {
	case "read_file", "list_dir", "grep_search", "find_files", "inspect_image",
		"git_status", "git_diff", "git_log", "lsp_query",
		"write_file", "edit_file", "multi_edit", "delete_file", "move_file",
		"git_branch", "git_commit", "git_push",
		"exec", "code_execute":
		return true
	}
	if strings.HasPrefix(name, "browser_") || strings.HasPrefix(name, "desktop_") ||
		strings.HasPrefix(name, "aura_browser_") || strings.HasPrefix(name, "aura_desktop_") ||
		strings.HasPrefix(def.Operation, "browser.") || strings.HasPrefix(def.Operation, "desktop.") {
		return true
	}
	return false
}

func remoteTargetBindingDigest(d *RemoteTargetDecision) string {
	if d == nil || !d.Routed {
		return ""
	}
	payload := strings.Join([]string{
		"aura-remote-target-v2",
		strings.TrimSpace(d.DeviceID),
		strings.TrimSpace(d.WorkspaceAlias),
		strings.TrimSpace(d.WorkspaceRootPath),
		strings.TrimSpace(d.Containment),
		strings.TrimSpace(d.AccessMode),
		strings.TrimSpace(d.ExecutionManifestSHA256),
	}, "\x00")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func combinePreviewDigests(existing, remoteDigest string) string {
	if remoteDigest == "" {
		return existing
	}
	if existing == "" {
		return remoteDigest
	}
	sum := sha256.Sum256([]byte(existing + "\x00" + remoteDigest))
	return hex.EncodeToString(sum[:])
}
