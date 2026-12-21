package nodeclient

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

func TestDefaultNodeConfigPathUsesNodeJSON(t *testing.T) {
	path, err := DefaultNodeConfigPath()
	if err != nil {
		t.Fatalf("DefaultNodeConfigPath: %v", err)
	}
	if filepath.Base(path) != "node.json" {
		t.Fatalf("DefaultNodeConfigPath basename = %q, want node.json", filepath.Base(path))
	}
}

func TestNodeConfigJSONSaveLoadAndPermissions(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node.json")
	wsDir := filepath.Join(dir, "repo")
	want := &NodeConfig{
		Role:               appdevice.RoleExecutor,
		RemoteExecEnabled:  true,
		MeshNodeID:         "mesh_abc123",
		MaxConcurrentTasks: 6,
		Capabilities:       []string{CapRemoteWorkspaceRead, CapRemoteExec},
		Workspaces: []WorkspaceConfig{
			{
				Alias:    "repo",
				Label:    "Main Repo",
				Path:     wsDir,
				ReadOnly: true,
			},
		},
	}

	if err := SaveNodeConfig(cfgPath, want); err != nil {
		t.Fatalf("SaveNodeConfig: %v", err)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(cfgPath)
		if err != nil {
			t.Fatalf("stat node.json: %v", err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("node.json mode = %#o, want 0600", mode)
		}
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("saved node.json is not valid JSON: %v", err)
	}
	workspacesWire, ok := wire["workspaces"].([]any)
	if !ok || len(workspacesWire) != 1 {
		t.Fatalf("workspaces = %#v, want 1 item", wire["workspaces"])
	}
	wsWire, ok := workspacesWire[0].(map[string]any)
	if !ok {
		t.Fatalf("workspace entry = %#v, want object", workspacesWire[0])
	}
	if wsWire["root_path"] != wsDir {
		t.Fatalf("workspace root_path = %v, want %q", wsWire["root_path"], wsDir)
	}
	if _, hasLegacyPath := wsWire["path"]; hasLegacyPath {
		t.Fatal("workspace JSON must use root_path, not path")
	}

	got, err := LoadNodeConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadNodeConfig: %v", err)
	}
	if got.Role != want.Role || got.RemoteExecEnabled != want.RemoteExecEnabled || got.MeshNodeID != want.MeshNodeID || got.MaxConcurrentTasks != want.MaxConcurrentTasks {
		t.Fatalf("loaded = %+v, want %+v", got, want)
	}
	if !slices.Equal(got.Capabilities, want.Capabilities) {
		t.Fatalf("capabilities = %v, want %v", got.Capabilities, want.Capabilities)
	}
	if !slices.Equal(got.Workspaces, want.Workspaces) {
		t.Fatalf("workspaces = %+v, want %+v", got.Workspaces, want.Workspaces)
	}
}

func TestNodeConfigLoadsExactDesktopPayloads(t *testing.T) {
	cases := []struct {
		name           string
		payload        string
		wantRole       string
		wantRemoteExec bool
		wantWorkspaces []WorkspaceConfig
	}{
		{
			name: "standalone mesh desktop payload",
			payload: `{
  "role": "standalone",
  "remote_exec_enabled": true,
  "workspaces": [
    {
      "alias": "repo",
      "label": "Main Repo",
      "root_path": "/srv/work/repo",
      "read_only": true
    }
  ]
}
`,
			wantRole:       appdevice.RoleStandalone,
			wantRemoteExec: true,
			wantWorkspaces: []WorkspaceConfig{
				{
					Alias:    "repo",
					Label:    "Main Repo",
					Path:     "/srv/work/repo",
					ReadOnly: true,
				},
			},
		},
		{
			name: "executor desktop payload",
			payload: `{
  "role": "executor",
  "remote_exec_enabled": true,
  "workspaces": [
    {
      "alias": "proj",
      "label": "Project",
      "root_path": "/srv/work/proj",
      "read_only": false
    }
  ]
}
`,
			wantRole:       appdevice.RoleExecutor,
			wantRemoteExec: true,
			wantWorkspaces: []WorkspaceConfig{
				{
					Alias:    "proj",
					Label:    "Project",
					Path:     "/srv/work/proj",
					ReadOnly: false,
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "node.json")
			if err := os.WriteFile(cfgPath, []byte(tc.payload), 0o600); err != nil {
				t.Fatalf("write payload: %v", err)
			}
			got, err := LoadNodeConfig(cfgPath)
			if err != nil {
				t.Fatalf("LoadNodeConfig: %v", err)
			}
			if got.Role != tc.wantRole {
				t.Fatalf("role = %q, want %q", got.Role, tc.wantRole)
			}
			if got.RemoteExecEnabled != tc.wantRemoteExec {
				t.Fatalf("remote_exec_enabled = %v, want %v", got.RemoteExecEnabled, tc.wantRemoteExec)
			}
			if got.MaxConcurrentTasks != DefaultMaxConcurrentTasks {
				t.Fatalf("max_concurrent_tasks = %d, want default %d", got.MaxConcurrentTasks, DefaultMaxConcurrentTasks)
			}
			if !slices.Equal(got.Workspaces, tc.wantWorkspaces) {
				t.Fatalf("workspaces = %+v, want %+v", got.Workspaces, tc.wantWorkspaces)
			}
		})
	}
}

func TestLoadNodeConfigStrictValidation(t *testing.T) {
	cases := []struct {
		name    string
		content string
		mode    os.FileMode
		want    ErrorCode
	}{
		{
			name:    "rejects legacy YAML",
			content: "role: \"executor\"\nremote_exec_enabled: true\n",
			mode:    0o600,
			want:    ErrorCodeInvalidConfig,
		},
		{
			name:    "rejects unknown top-level fields",
			content: `{"role":"executor","primary_station_url":"https://aura.example.com","sandbox_posture":"linux_landlock"}`,
			mode:    0o600,
			want:    ErrorCodeInvalidConfig,
		},
		{
			name:    "rejects legacy workspace path field",
			content: `{"role":"executor","workspaces":[{"alias":"repo","path":"/tmp/repo"}]}`,
			mode:    0o600,
			want:    ErrorCodeInvalidConfig,
		},
		{
			name:    "rejects null JSON document",
			content: "null",
			mode:    0o600,
			want:    ErrorCodeInvalidConfig,
		},
		{
			name:    "rejects JSON array document",
			content: `[]`,
			mode:    0o600,
			want:    ErrorCodeInvalidConfig,
		},
		{
			name:    "rejects trailing JSON tokens",
			content: `{"role":"companion"}{"role":"executor"}`,
			mode:    0o600,
			want:    ErrorCodeInvalidConfig,
		},
		{
			name:    "rejects oversized file",
			content: `{"role":"companion","mesh_node_id":"` + strings.Repeat("a", maxNodeConfigBytes) + `"}`,
			mode:    0o600,
			want:    ErrorCodeInvalidConfig,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "node.json")
			if err := os.WriteFile(cfgPath, []byte(tc.content), tc.mode); err != nil {
				t.Fatalf("write file: %v", err)
			}
			_, err := LoadNodeConfig(cfgPath)
			if !fault.HasCode(err, tc.want) {
				t.Fatalf("LoadNodeConfig error = %v, want code %s", err, tc.want)
			}
		})
	}

	t.Run("rejects loose permissions on unix", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			return
		}
		cfgPath := filepath.Join(t.TempDir(), "node.json")
		if err := os.WriteFile(cfgPath, []byte(`{"role":"companion"}`), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
		_, err := LoadNodeConfig(cfgPath)
		if !fault.HasCode(err, ErrorCodePermissionDenied) {
			t.Fatalf("LoadNodeConfig error = %v, want code %s", err, ErrorCodePermissionDenied)
		}
	})

	t.Run("missing file preserves os.ErrNotExist", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "missing.json")
		_, err := LoadNodeConfig(cfgPath)
		if !fault.HasCode(err, ErrorCodeInvalidConfig) || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("LoadNodeConfig missing error = %v, want invalid_config wrapping os.ErrNotExist", err)
		}
	})

	t.Run("empty path returns invalid_config", func(t *testing.T) {
		if _, err := LoadNodeConfig("   "); !fault.HasCode(err, ErrorCodeInvalidConfig) {
			t.Fatalf("LoadNodeConfig empty = %v, want %s", err, ErrorCodeInvalidConfig)
		}
		if err := SaveNodeConfig("   ", &NodeConfig{Role: appdevice.RoleCompanion}); !fault.HasCode(err, ErrorCodeInvalidConfig) {
			t.Fatalf("SaveNodeConfig empty = %v, want %s", err, ErrorCodeInvalidConfig)
		}
	})
}

func TestHandleNodeStatusHonorsEnvNodeConfigPath(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node.json")
	credPath := filepath.Join(dir, "missing-creds.json")
	if err := SaveNodeConfig(cfgPath, &NodeConfig{
		Role:              appdevice.RoleExecutor,
		RemoteExecEnabled: true,
		Workspaces: []WorkspaceConfig{
			{Alias: "work", Label: "Work", Path: filepath.Join(dir, "work"), ReadOnly: false},
		},
	}); err != nil {
		t.Fatalf("SaveNodeConfig: %v", err)
	}
	t.Setenv("AURA_NODE_CONFIG_PATH", cfgPath)

	rawInput, err := json.Marshal(map[string]string{"credentials": credPath})
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	res, err := handleNodeStatus(t.Context(), &operation.Call{Input: rawInput})
	if err != nil {
		t.Fatalf("handleNodeStatus: %v", err)
	}
	var out struct {
		Paired     bool              `json:"paired"`
		Role       string            `json:"role"`
		Workspaces []WorkspaceConfig `json:"workspaces"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if out.Paired {
		t.Fatal("expected paired=false when credentials are absent")
	}
	if out.Role != appdevice.RoleExecutor {
		t.Fatalf("role = %q, want %q", out.Role, appdevice.RoleExecutor)
	}
	if len(out.Workspaces) != 1 || out.Workspaces[0].Alias != "work" {
		t.Fatalf("workspaces = %+v, want work", out.Workspaces)
	}
}
