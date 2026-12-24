package app

import (
	"context"
	"slices"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestAppPersonaCapabilitiesCatalogProviderReflectsHostCapabilitiesAndMCP(t *testing.T) {
	t.Parallel()
	cfg := appconfig.Default()
	cfg.MCP = &mcp.Config{
		Servers: []mcp.ServerConfig{
			{Name: "context7", Transport: mcp.TransportStreamableHTTP, URL: "https://mcp.example.com/mcp"},
		},
	}
	provider := &appPersonaCapabilitiesCatalogProvider{
		cfg:                &cfg,
		activeCapabilities: []string{"provider-search", "public-web"},
	}

	catalog, err := provider.CapabilitiesCatalog(t.Context())
	if err != nil {
		t.Fatalf("CapabilitiesCatalog: %v", err)
	}
	byName := make(map[string]int, len(catalog.Tools))
	for i := range catalog.Tools {
		byName[catalog.Tools[i].Name] = i
	}
	webIdx, ok := byName["web_search"]
	if !ok {
		t.Fatal("missing web_search in catalog")
	}
	if !catalog.Tools[webIdx].Available || len(catalog.Tools[webIdx].MissingCapabilities) != 0 {
		t.Fatalf("web_search = %+v, want Available=true and empty MissingCapabilities", catalog.Tools[webIdx])
	}
	readIdx, ok := byName["read_file"]
	if !ok {
		t.Fatal("missing read_file in catalog")
	}
	if catalog.Tools[readIdx].Available || !slices.Contains(catalog.Tools[readIdx].MissingCapabilities, "workspace-read") {
		t.Fatalf("read_file = %+v, want Available=false missing workspace-read", catalog.Tools[readIdx])
	}
	opIdx, ok := byName[tools.OperationSearchToolName]
	if !ok || !catalog.Tools[opIdx].OwnerOnly || catalog.Tools[opIdx].AllowTrusted || catalog.Tools[opIdx].AllowPublic {
		t.Fatalf("operation search entry invalid: ok=%v", ok)
	}
	if len(catalog.MCPServers) != 1 || catalog.MCPServers[0].Entry != "mcp_context7" || catalog.MCPServers[0].Trusted {
		t.Fatalf("mcp_servers = %+v, want 1 untrusted context7 entry", catalog.MCPServers)
	}

	var nilProvider *appPersonaCapabilitiesCatalogProvider
	if _, err := nilProvider.CapabilitiesCatalog(context.Background()); err == nil {
		t.Fatal("nil provider must fail closed")
	}
}
