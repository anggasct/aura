package app

import (
	"slices"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestAppPluginsHubProviderReflectsCatalogGoogleOAuthAndMCPPresets(t *testing.T) {
	restore := secret.RegisterVaultResolver(func(name string) (string, error) {
		switch name {
		case "aura_google_client_id":
			return "cid-test", nil
		case "aura_google_client_secret":
			return "csec-test", nil
		default:
			return "", secret.Errorf(secret.ErrorCodeScopeViolation, "missing")
		}
	})
	t.Cleanup(restore)

	cfg := appconfig.Default()
	cfg.MCP = &mcp.Config{
		Servers: []mcp.ServerConfig{
			{Name: "context7", Transport: "stdio", Command: "npx", Args: []string{"-y", "@upstash/context7-mcp"}},
		},
	}
	cfg.Agents = &agent.Config{
		Definitions: []agent.Persona{
			{ID: "main", Tools: []string{"mcp_context7"}},
		},
	}

	provider := &appPluginsHubProvider{cfg: &cfg}
	got, err := provider.PluginsCatalog(t.Context())
	if err != nil {
		t.Fatalf("PluginsCatalog failed: %v", err)
	}
	if !got.GoogleOAuthConfigured {
		t.Fatal("expected GoogleOAuthConfigured = true when shared google vault secrets resolve")
	}
	if len(got.Installed.MCPServers) != 1 || got.Installed.MCPServers[0].Name != "context7" {
		t.Fatalf("installed mcp servers = %+v", got.Installed.MCPServers)
	}
	if !slices.Contains(got.Installed.MCPServers[0].EnabledPersonas, "main") {
		t.Fatalf("expected main in enabled_personas, got %+v", got.Installed.MCPServers[0].EnabledPersonas)
	}
	foundGmail := false
	foundContext7Installed := false
	for i := range got.Discover {
		item := &got.Discover[i]
		if item.ID == "gmail" && item.Category == "google_workspace" {
			foundGmail = true
		}
		if item.ID == "context7" && item.Kind == "mcp_preset" && item.Installed && item.MCPPreset != nil {
			foundContext7Installed = true
		}
	}
	if !foundGmail {
		t.Fatal("expected official gmail connector in discover catalog")
	}
	if !foundContext7Installed {
		t.Fatal("expected curated context7 MCP preset marked installed in discover catalog")
	}

	for i := range got.Discover {
		item := &got.Discover[i]
		if item.Kind != "mcp_preset" || item.MCPPreset == nil {
			continue
		}
		preset := item.MCPPreset
		cmd := preset.Command
		if preset.Transport == mcp.TransportStdio && cmd == "" {
			cmd = "/usr/bin/npx"
		}
		srv := mcp.ServerConfig{
			Name:           preset.Name,
			Transport:      preset.Transport,
			Command:        cmd,
			Args:           slices.Clone(preset.Args),
			URL:            preset.URL,
			StartupTimeout: mcp.DefaultStartupTimeout,
			RequestTimeout: mcp.DefaultRequestTimeout,
			MaxMessageSize: mcp.DefaultMaxMessageSize,
		}
		if err := mcp.ValidateServer(&srv, "mcp.servers."+preset.Name); err != nil {
			t.Fatalf("curated MCP preset %q failed ValidateServer: %v", preset.Name, err)
		}
	}
}
