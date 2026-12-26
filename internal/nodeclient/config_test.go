package nodeclient

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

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

func TestLoadCredentialsRejectsEmptyAndDirectoryPaths(t *testing.T) {
	t.Run("rejects empty and whitespace paths cleanly", func(t *testing.T) {
		for _, bad := range []string{"", "   ", "."} {
			_, err := LoadCredentials(bad)
			if !fault.HasCode(err, ErrorCodeInvalidConfig) {
				t.Fatalf("LoadCredentials(%q) = %v, want %s", bad, err, ErrorCodeInvalidConfig)
			}
			if fault.HasCode(err, ErrorCodePermissionDenied) {
				t.Fatalf("LoadCredentials(%q) must not return permission_denied", bad)
			}
		}
		if err := SaveCredentials("   ", &Credentials{DeviceID: "dev1"}); !fault.HasCode(err, ErrorCodeInvalidConfig) {
			t.Fatalf("SaveCredentials empty = %v, want %s", err, ErrorCodeInvalidConfig)
		}
	})

	t.Run("rejects directory path", func(t *testing.T) {
		dir := t.TempDir()
		_, err := LoadCredentials(dir)
		if !fault.HasCode(err, ErrorCodeInvalidConfig) {
			t.Fatalf("LoadCredentials(dir) = %v, want %s", err, ErrorCodeInvalidConfig)
		}
	})

	t.Run("missing file preserves os.ErrNotExist", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "node-credentials.json")
		_, err := LoadCredentials(missing)
		if !fault.HasCode(err, ErrorCodeInvalidConfig) || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("LoadCredentials(missing) = %v, want invalid_config wrapping os.ErrNotExist", err)
		}
	})

	t.Run("resolveCredsPath honors AURA_NODE_CREDENTIALS_PATH env", func(t *testing.T) {
		want := filepath.Join(t.TempDir(), "node-credentials.json")
		t.Setenv("AURA_NODE_CREDENTIALS_PATH", want)
		got, err := resolveCredsPath("")
		if err != nil {
			t.Fatalf("resolveCredsPath: %v", err)
		}
		if got != want {
			t.Fatalf("resolveCredsPath = %q, want %q", got, want)
		}
	})
}

func TestRemoteExecCapabilitiesDefaultAndExplicitOverride(t *testing.T) {
	t.Run("LoadNodeConfig defaults remote capabilities when omitted", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "node.json")
		raw := `{"role":"executor","remote_exec_enabled":true,"workspaces":[{"alias":"proj","root_path":"/srv/proj"}]}`
		if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
			t.Fatalf("write node.json: %v", err)
		}
		cfg, err := LoadNodeConfig(cfgPath)
		if err != nil {
			t.Fatalf("LoadNodeConfig: %v", err)
		}
		want := DefaultRemoteExecCapabilities()
		if !slices.Equal(cfg.Capabilities, want) {
			t.Fatalf("capabilities = %v, want %v", cfg.Capabilities, want)
		}
	})

	t.Run("explicit capabilities subset is preserved", func(t *testing.T) {
		cfg := &NodeConfig{
			Role:              appdevice.RoleExecutor,
			RemoteExecEnabled: true,
			Capabilities:      []string{CapRemoteWorkspaceRead},
		}
		if err := ValidateNodeConfig(cfg); err != nil {
			t.Fatalf("ValidateNodeConfig: %v", err)
		}
		if !slices.Equal(cfg.Capabilities, []string{CapRemoteWorkspaceRead}) {
			t.Fatalf("capabilities = %v, want [%s]", cfg.Capabilities, CapRemoteWorkspaceRead)
		}
	})

	t.Run("buildHelloPayload and HandleExec default remote capabilities when empty", func(t *testing.T) {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("GenerateKey: %v", err)
		}
		wsDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(wsDir, "hello.txt"), []byte("ok\n"), 0o600); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		runner := &Runner{
			Creds: &Credentials{
				DeviceID:        "dev_exec_default_caps",
				ServerPubKeyB64: base64.StdEncoding.EncodeToString(pub),
			},
			Config: &NodeConfig{
				Role:              appdevice.RoleExecutor,
				RemoteExecEnabled: true,
				Workspaces: []WorkspaceConfig{
					{Alias: "work", Label: "Work", Path: wsDir},
				},
			},
			Replay: NewReplayCache(),
		}

		helloRaw, err := runner.buildHelloPayload(t.Context())
		if err != nil {
			t.Fatalf("buildHelloPayload: %v", err)
		}
		var hello struct {
			Capabilities []struct {
				ID string `json:"id"`
			} `json:"capabilities"`
		}
		if err := json.Unmarshal(helloRaw, &hello); err != nil {
			t.Fatalf("unmarshal hello: %v", err)
		}
		gotCaps := make([]string, 0, len(hello.Capabilities))
		for _, c := range hello.Capabilities {
			gotCaps = append(gotCaps, c.ID)
		}
		for _, wantCap := range DefaultRemoteExecCapabilities() {
			if !slices.Contains(gotCaps, wantCap) {
				t.Fatalf("hello capabilities %v missing default %q", gotCaps, wantCap)
			}
		}

		now := time.Now().UTC()
		args := json.RawMessage(`{"path":"hello.txt"}`)
		frame := &ExecFrame{
			ProtocolVersion: ProtocolVersionV2,
			IntentID:        "intent-default-cap-read",
			CommandID:       "cmd-default-cap-read",
			DeviceID:        "dev_exec_default_caps",
			CapabilityID:    CapRemoteWorkspaceRead,
			ToolName:        "read_file",
			WorkspaceAlias:  "work",
			Containment:     ContainmentOpen,
			AccessMode:      AccessModeFolders,
			Args:            args,
			ArgsSHA256:      CanonicalArgsSHA256(args),
			IssuedAt:        now.Add(-time.Second).Format(time.RFC3339Nano),
			ExpiresAt:       now.Add(30 * time.Second).Format(time.RFC3339Nano),
			SigAlg:          SigAlgEd25519,
		}
		frame.ServerSignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, CanonicalExecSigningPayload(frame)))

		res := runner.HandleExec(t.Context(), frame, nil)
		if res.Status != "succeeded" {
			t.Fatalf("HandleExec(read_file) = %+v, want succeeded", res)
		}

		browserFrame := &ExecFrame{
			ProtocolVersion:  ProtocolVersionV2,
			IntentID:         "intent-browser-optin",
			CommandID:        "cmd-browser-optin",
			DeviceID:         "dev_exec_default_caps",
			CapabilityID:     CapRemoteBrowserDesktop,
			ToolName:         "browser_open",
			Containment:      ContainmentOpen,
			AccessMode:       AccessModeFolders,
			Args:             json.RawMessage(`{}`),
			ArgsSHA256:       CanonicalArgsSHA256(json.RawMessage(`{}`)),
			VisibleIndicator: true,
			IssuedAt:         now.Add(-time.Second).Format(time.RFC3339Nano),
			ExpiresAt:        now.Add(30 * time.Second).Format(time.RFC3339Nano),
			SigAlg:           SigAlgEd25519,
		}
		browserFrame.ServerSignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, CanonicalExecSigningPayload(browserFrame)))
		browserRes := runner.HandleExec(t.Context(), browserFrame, nil)
		if browserRes.Status != "denied" || browserRes.ErrorCode != "remote_node_capability_disabled" {
			t.Fatalf("browser_desktop must remain opt-in, got %+v", browserRes)
		}
	})
}
