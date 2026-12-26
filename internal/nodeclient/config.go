package nodeclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/sandbox"
)

const (
	SandboxPostureLinuxLandlock = "linux_landlock"
	SandboxPostureHostOSCore    = "host_os_core"
	ContainmentLocked           = "locked"
	ContainmentOpen             = "open"
	AccessModeFolders           = "folders"
	AccessModeWhole             = "whole"
	ContainmentCheckInterval    = 24 * time.Hour
	DefaultMaxConcurrentTasks   = 4
	maxNodeConfigBytes          = 1 << 20
)

type ContainmentReport struct {
	Containment    string `json:"containment"`
	Reason         string `json:"reason,omitempty"`
	CheckedAt      string `json:"checked_at"`
	SandboxPosture string `json:"sandbox_posture"`
}

type WorkspaceConfig struct {
	Alias    string `json:"alias"`
	Label    string `json:"label,omitempty"`
	Path     string `json:"root_path"`
	ReadOnly bool   `json:"read_only"`
}

type NodeConfig struct {
	Role               string            `json:"role"`
	RemoteExecEnabled  bool              `json:"remote_exec_enabled,omitempty"`
	MeshNodeID         string            `json:"mesh_node_id,omitempty"`
	MaxConcurrentTasks int               `json:"max_concurrent_tasks,omitempty"`
	Capabilities       []string          `json:"capabilities,omitempty"`
	Workspaces         []WorkspaceConfig `json:"workspaces,omitempty"`
}

func DefaultRemoteExecCapabilities() []string {
	return []string{
		CapRemoteWorkspaceRead,
		CapRemoteWorkspaceWrite,
		CapRemoteExec,
	}
}

func AssessContainment(ctx context.Context, now time.Time) ContainmentReport {
	checkedAt := now.UTC().Format(time.RFC3339Nano)
	probe := sandbox.ProbeContainment(ctx)
	if probe.Locked {
		return ContainmentReport{
			Containment:    ContainmentLocked,
			CheckedAt:      checkedAt,
			SandboxPosture: SandboxPostureLinuxLandlock,
		}
	}
	reason := strings.TrimSpace(probe.Reason)
	if reason == "" {
		reason = "sandbox_unavailable"
	}
	return ContainmentReport{
		Containment:    ContainmentOpen,
		Reason:         reason,
		CheckedAt:      checkedAt,
		SandboxPosture: SandboxPostureHostOSCore,
	}
}

func RunContainmentCanary(ctx context.Context) ContainmentReport {
	return AssessContainment(ctx, time.Now().UTC())
}

func LocalSandboxPosture() string {
	return RunContainmentCanary(context.Background()).SandboxPosture
}

func DefaultNodeConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", wrapErr(ErrorCodeInvalidConfig, "resolve home directory", err)
	}
	return filepath.Join(home, ".config", "aura", "node.json"), nil
}

func ParseWorkspaceSpec(raw string) (WorkspaceConfig, error) {
	alias, pathVal, ok := strings.Cut(strings.TrimSpace(raw), "=")
	alias = strings.TrimSpace(alias)
	pathVal = strings.TrimSpace(pathVal)
	if !ok || alias == "" || pathVal == "" || len(alias) > 64 {
		return WorkspaceConfig{}, newErr(ErrorCodeInvalidArgument, "workspace must be in alias=path format")
	}
	absPath, err := filepath.Abs(pathVal)
	if err != nil {
		return WorkspaceConfig{}, wrapErr(ErrorCodeInvalidArgument, "resolve workspace path", err)
	}
	return WorkspaceConfig{
		Alias: alias,
		Label: alias,
		Path:  filepath.Clean(absPath),
	}, nil
}

func ValidateNodeConfig(cfg *NodeConfig) error {
	if cfg == nil {
		return newErr(ErrorCodeInvalidConfig, "node config must not be nil")
	}
	role := strings.TrimSpace(cfg.Role)
	if role == "" {
		role = appdevice.RoleCompanion
	}
	if _, err := appdevice.ValidateDeviceRole(role); err != nil {
		return wrapErr(ErrorCodeInvalidConfig, "invalid node role", err)
	}
	cfg.Role = role
	if cfg.Role == appdevice.RoleExecutor {
		cfg.RemoteExecEnabled = true
	}
	if cfg.RemoteExecEnabled && len(cfg.Capabilities) == 0 {
		cfg.Capabilities = DefaultRemoteExecCapabilities()
	}
	if cfg.MaxConcurrentTasks <= 0 {
		cfg.MaxConcurrentTasks = DefaultMaxConcurrentTasks
	}
	seen := make(map[string]bool, len(cfg.Workspaces))
	for i := range cfg.Workspaces {
		ws := &cfg.Workspaces[i]
		ws.Alias = strings.TrimSpace(ws.Alias)
		ws.Path = strings.TrimSpace(ws.Path)
		ws.Label = strings.TrimSpace(ws.Label)
		if ws.Alias == "" || len(ws.Alias) > 64 || ws.Path == "" {
			return newErr(ErrorCodeInvalidConfig, "workspace alias and path are required")
		}
		if ws.Label == "" {
			ws.Label = ws.Alias
		}
		if seen[ws.Alias] {
			return errorf(ErrorCodeInvalidConfig, "duplicate workspace alias %q", ws.Alias)
		}
		seen[ws.Alias] = true
	}
	return nil
}

func SaveNodeConfig(path string, cfg *NodeConfig) error {
	if err := ValidateNodeConfig(cfg); err != nil {
		return err
	}
	trimmedPath := strings.TrimSpace(path)
	if trimmedPath == "" {
		return newErr(ErrorCodeInvalidConfig, "node config path is required")
	}
	cleaned := filepath.Clean(trimmedPath)
	dir := filepath.Dir(cleaned)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return wrapErr(ErrorCodeInvalidConfig, "create node config directory", err)
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return wrapErr(ErrorCodeInvalidConfig, "encode node config", err)
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".node-cfg-*.tmp")
	if err != nil {
		return wrapErr(ErrorCodeInvalidConfig, "create temp node config file", err)
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return wrapErr(ErrorCodeInvalidConfig, "chmod temp node config file", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return wrapErr(ErrorCodeInvalidConfig, "write node config file", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return wrapErr(ErrorCodeInvalidConfig, "sync node config file", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return wrapErr(ErrorCodeInvalidConfig, "close node config file", err)
	}
	if err := os.Rename(tmpName, cleaned); err != nil {
		_ = os.Remove(tmpName)
		return wrapErr(ErrorCodeInvalidConfig, "rename node config file", err)
	}
	if runtime.GOOS != "windows" {
		if dirRoot, dErr := os.OpenRoot(dir); dErr == nil {
			if dirFile, oErr := dirRoot.Open("."); oErr == nil {
				_ = dirFile.Sync()
				_ = dirFile.Close()
			}
			_ = dirRoot.Close()
		}
	}
	return nil
}

func LoadNodeConfig(path string) (*NodeConfig, error) {
	trimmedPath := strings.TrimSpace(path)
	if trimmedPath == "" {
		return nil, newErr(ErrorCodeInvalidConfig, "node config path is required")
	}
	cleaned := filepath.Clean(trimmedPath)
	root, err := os.OpenRoot(filepath.Dir(cleaned))
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "open node config directory", err)
	}
	defer func() { _ = root.Close() }()
	base := filepath.Base(cleaned)
	info, err := root.Stat(base)
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "stat node config file", err)
	}
	if info.IsDir() {
		return nil, newErr(ErrorCodeInvalidConfig, "node config path must be a regular file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, newErr(ErrorCodePermissionDenied, "node config file must have owner-only 0600 permissions")
	}
	f, err := root.Open(base)
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "open node config file", err)
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxNodeConfigBytes+1))
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "read node config file", err)
	}
	if len(raw) > maxNodeConfigBytes {
		return nil, newErr(ErrorCodeInvalidConfig, "node config file exceeds size limit")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, newErr(ErrorCodeInvalidConfig, "node config file must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var cfg NodeConfig
	if err := dec.Decode(&cfg); err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "parse node config file", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, newErr(ErrorCodeInvalidConfig, "node config file must contain a single JSON object")
	}
	if err := ValidateNodeConfig(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}
