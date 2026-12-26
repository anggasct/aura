package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/apps"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/plugin/auth"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	builtinplugins "github.com/anggasct/aura/plugins"
)

type testAuthRedactor struct{}

func (testAuthRedactor) RegisterSecret(string) {}

func TestAppsConnectBuiltInGitHubPresetAndCustomMCPPersistence(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	dataRoot := t.TempDir()

	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	cfg.Agents.Definitions = []auraagent.Persona{{
		ID:           auraagent.DefaultID,
		Name:         "Aura",
		Description:  "main",
		Instructions: "help",
	}}
	var liveCfg atomic.Pointer[appconfig.Config]
	liveCfg.Store(&cfg)

	identity, err := appdevice.LoadOrCreateIdentity(dataRoot)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	memVault := secret.New()
	vaultAdapter, err := openVaultStoreAdapter(t.Context(), &cfg, db, identity, memVault)
	if err != nil {
		t.Fatalf("openVaultStoreAdapter: %v", err)
	}
	cfgStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	appsStore, err := apps.NewStore(db)
	if err != nil {
		t.Fatalf("apps.NewStore: %v", err)
	}

	fakeExe := filepath.Join(t.TempDir(), "aura-fake")
	if err := os.WriteFile(fakeExe, []byte("fake-aura"), 0o700); err != nil {
		t.Fatalf("write fake exe: %v", err)
	}
	pluginStore, err := plugin.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	authReg, err := auth.NewRegistry(&auth.Options{
		Dir:        filepath.Join(dataRoot, "plugin-secrets"),
		Secrets:    auth.NewSecretResolver(),
		Vault:      vaultAdapter,
		HTTPClient: &http.Client{},
		Redactor:   testAuthRedactor{},
	})
	if err != nil {
		t.Fatalf("auth.NewRegistry: %v", err)
	}
	pluginSvc, err := plugin.NewService(&plugin.Options{
		Registry:         pluginStore,
		Auth:             authReg,
		Dir:              filepath.Join(dataRoot, "plugins"),
		BuiltInManifests: builtinplugins.BuiltInManifests(),
		ExecutablePath:   fakeExe,
	})
	if err != nil {
		t.Fatalf("plugin.NewService: %v", err)
	}

	ghServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghp_live_ok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 77, "login": "octocat"})
	}))
	defer ghServer.Close()

	posture := apps.HostPosture{
		OS:                   "linux",
		Arch:                 "amd64",
		LinuxSandbox:         true,
		BrowserLinux:         true,
		ManagedNodeSupported: true,
	}
	provider := &appPluginsHubProvider{
		cfg:                 &cfg,
		liveCfg:             &liveCfg,
		db:                  db,
		dataRoot:            dataRoot,
		plugins:             pluginSvc,
		configStore:         cfgStore,
		vault:               vaultAdapter,
		appsStore:           appsStore,
		hostPostureOverride: &posture,
		githubAPIBaseURL:    ghServer.URL,
		validationClient:    ghServer.Client(),
	}

	if _, err := provider.ConnectApp(t.Context(), &appchannel.AppConnectRequest{
		AppID:          "github",
		Kind:           "builtin",
		Credentials:    map[string]string{"token": "ghp_invalid"},
		EnablePersonas: []string{auraagent.DefaultID},
	}, ""); !fault.HasCode(err, appchannel.ErrorCodeConnectionFailed) {
		t.Fatalf("invalid github PAT err = %v, want %s", err, appchannel.ErrorCodeConnectionFailed)
	}
	if _, found, _ := vaultAdapter.Get(t.Context(), "aura_github_token"); found {
		t.Fatal("invalid github PAT was written to vault")
	}

	ghResp, err := provider.ConnectApp(t.Context(), &appchannel.AppConnectRequest{
		AppID:          "github",
		Kind:           "builtin",
		Credentials:    map[string]string{"token": "ghp_live_ok"},
		EnablePersonas: []string{auraagent.DefaultID},
	}, "")
	if err != nil {
		t.Fatalf("ConnectApp(github): %v", err)
	}
	if ghResp.App.ID != "github" || !ghResp.App.Installed {
		t.Fatalf("github resp = %+v", ghResp)
	}
	if gotTok, found, _ := vaultAdapter.Get(t.Context(), "aura_github_token"); !found || gotTok != "ghp_live_ok" {
		t.Fatalf("vault github token = %q, found=%t", gotTok, found)
	}
	if !slices.Contains(liveCfg.Load().Agents.Definitions[0].Plugins, "github") {
		t.Fatalf("persona plugins = %v, want github", liveCfg.Load().Agents.Definitions[0].Plugins)
	}

	presetResp, err := provider.ConnectApp(t.Context(), &appchannel.AppConnectRequest{
		PresetID:       "notion",
		Kind:           "mcp_preset",
		EnablePersonas: []string{auraagent.DefaultID},
	}, "")
	if err != nil {
		t.Fatalf("ConnectApp(notion): %v", err)
	}
	if presetResp.App.ID != "notion" || presetResp.State.State != apps.StateSignIn {
		t.Fatalf("notion resp = %+v", presetResp)
	}

	customResp, err := provider.ConnectApp(t.Context(), &appchannel.AppConnectRequest{
		AppID: "my-docs",
		Kind:  "custom_mcp",
		CustomMCP: &appchannel.AppCustomMCPInput{
			Name:      "my-docs",
			Transport: mcp.TransportStreamableHTTP,
			URL:       "https://docs.example.com/mcp",
		},
		EnablePersonas: []string{auraagent.DefaultID},
	}, "")
	if err != nil {
		t.Fatalf("ConnectApp(custom_mcp): %v", err)
	}
	if customResp.App.ID != "my-docs" || customResp.State.State != apps.StateConnected {
		t.Fatalf("custom mcp resp = %+v", customResp)
	}

	activeState, rev, err := cfgStore.Active(t.Context())
	if err != nil || activeState.ActiveRevision < 3 || rev == nil {
		t.Fatalf("configStore.Active = %+v, %+v, %v", activeState, rev, err)
	}
	var persisted map[string]any
	if err := json.Unmarshal([]byte(rev.SnapshotJSON), &persisted); err != nil {
		t.Fatalf("unmarshal persisted overlay: %v", err)
	}
	rawMCP, err := json.Marshal(persisted["mcp"])
	if err != nil {
		t.Fatalf("marshal persisted mcp: %v", err)
	}
	if !slices.Contains(liveCfg.Load().Agents.Definitions[0].Tools, "mcp_notion") ||
		!slices.Contains(liveCfg.Load().Agents.Definitions[0].Tools, "mcp_my-docs") {
		t.Fatalf("persona tools = %v", liveCfg.Load().Agents.Definitions[0].Tools)
	}
	if len(rawMCP) == 0 || liveCfg.Load().MCP == nil || len(liveCfg.Load().MCP.Servers) != 2 {
		t.Fatalf("persisted mcp servers = %+v", liveCfg.Load().MCP)
	}
}
