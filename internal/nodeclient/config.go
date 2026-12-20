package nodeclient

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"go.yaml.in/yaml/v3"
)

const (
	SandboxPostureLinuxLandlock = "linux_landlock"
	SandboxPostureHostOSCore    = "host_os_core"
	DefaultMaxConcurrentTasks   = 4
)

type WorkspaceConfig struct {
	Alias    string `yaml:"alias" json:"alias"`
	Label    string `yaml:"label,omitempty" json:"label,omitempty"`
	Path     string `yaml:"path" json:"root_path"`
	ReadOnly bool   `yaml:"read_only,omitempty" json:"read_only"`
}

type NodeConfig struct {
	Role               string            `yaml:"role" json:"role"`
	RemoteExecEnabled  bool              `yaml:"remote_exec_enabled,omitempty" json:"remote_exec_enabled"`
	MeshNodeID         string            `yaml:"mesh_node_id,omitempty" json:"mesh_node_id,omitempty"`
	MaxConcurrentTasks int               `yaml:"max_concurrent_tasks,omitempty" json:"max_concurrent_tasks"`
	Capabilities       []string          `yaml:"capabilities,omitempty" json:"capabilities,omitempty"`
	Workspaces         []WorkspaceConfig `yaml:"workspaces,omitempty" json:"workspaces,omitempty"`
}

func LocalSandboxPosture() string {
	if runtime.GOOS == "linux" {
		return SandboxPostureLinuxLandlock
	}
	return SandboxPostureHostOSCore
}

func DefaultNodeConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", wrapErr(ErrorCodeInvalidConfig, "resolve home directory", err)
	}
	return filepath.Join(home, ".config", "aura", "node.yaml"), nil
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
	cleaned := filepath.Clean(strings.TrimSpace(path))
	dir := filepath.Dir(cleaned)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return wrapErr(ErrorCodeInvalidConfig, "create node config directory", err)
	}
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return wrapErr(ErrorCodeInvalidConfig, "encode node config", err)
	}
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
	cleaned := filepath.Clean(strings.TrimSpace(path))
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
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, newErr(ErrorCodePermissionDenied, "node config file must have owner-only 0600 permissions")
	}
	raw, err := root.ReadFile(base)
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "read node config file", err)
	}
	var cfg NodeConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "parse node config file", err)
	}
	if err := ValidateNodeConfig(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}
