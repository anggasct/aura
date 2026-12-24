package appchannel_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
)

type stubPersonaCatalogProvider struct {
	catalog appchannel.PersonaCapabilitiesCatalog
	err     error
}

func (s stubPersonaCatalogProvider) CapabilitiesCatalog(context.Context) (appchannel.PersonaCapabilitiesCatalog, error) {
	if s.err != nil {
		return appchannel.PersonaCapabilitiesCatalog{}, s.err
	}
	return s.catalog, nil
}

func TestPersonaCapabilitiesCatalogAuthAndSorting(t *testing.T) {
	t.Parallel()

	t.Run("nil provider fails closed with 503", func(t *testing.T) {
		t.Parallel()
		rig := newTestRig(t)
		_, adminCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityConfigAdmin})
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/personas/capabilities-catalog", http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+adminCred)
		resp, err := rig.server.Client().Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", resp.StatusCode)
		}
	})

	t.Run("requires authentication and config_admin capability", func(t *testing.T) {
		t.Parallel()
		personas := stubPersonaLookup{
			defaultID: "main",
			personas: []appchannel.PersonaSummary{
				{
					ID:             "main",
					Name:           "Aura",
					IsDefault:      true,
					IsBuiltin:      true,
					Enabled:        true,
					ShowInChat:     true,
					ToolsInherited: true,
					Audience:       "owner",
					Tools:          []string{"read_file", "web_search"},
					Plugins:        []string{"gmail"},
					Knowledge:      []string{"notes"},
					PrincipalTools: []string{"web_search"},
					PublicTools:    []string{"web_search"},
				},
			},
		}
		rig := newTestRigWithOptions(t, personas, func(opts *appchannel.HandlerOptions) {
			opts.PersonaCatalog = stubPersonaCatalogProvider{
				catalog: appchannel.PersonaCapabilitiesCatalog{
					Tools: []appchannel.CatalogToolEntry{
						{Name: "web_search", Label: "Web Search", Category: "web", CategoryLabel: "Web & Research", Risk: "read", Available: true, AllowTrusted: true, AllowPublic: true},
						{Name: "read_file", Label: "Read Files", Category: "files", CategoryLabel: "Project Files", Risk: "read", Available: false, RequiredCapabilities: []string{"workspace-read"}, MissingCapabilities: []string{"workspace-read"}, AllowTrusted: true},
					},
					Plugins: []appchannel.CatalogPluginEntry{
						{ID: "gmail", Name: "Gmail", State: "active", Enabled: true, Tools: []string{"plugin_gmail_search"}},
					},
					MCPServers: []appchannel.CatalogMCPServerEntry{
						{Name: "context7", Entry: "mcp_context7", Transport: "streamable_http", Trusted: true},
					},
					KnowledgeCollections: []appchannel.CatalogKnowledgeCollectionEntry{
						{ID: "notes", Name: "notes", Trusted: true},
					},
				},
			}
		})
		client := rig.server.Client()

		unauthReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/personas/capabilities-catalog", http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest unauth: %v", err)
		}
		unauthResp, err := client.Do(unauthReq)
		if err != nil {
			t.Fatalf("Do unauth: %v", err)
		}
		_ = unauthResp.Body.Close()
		if unauthResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauth status = %d, want 401", unauthResp.StatusCode)
		}

		_, chatCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
		forbidReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/personas/capabilities-catalog", http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest forbid: %v", err)
		}
		forbidReq.Header.Set("Authorization", "Bearer "+chatCred)
		forbidResp, err := client.Do(forbidReq)
		if err != nil {
			t.Fatalf("Do forbid: %v", err)
		}
		_ = forbidResp.Body.Close()
		if forbidResp.StatusCode != http.StatusForbidden {
			t.Fatalf("chat-only status = %d, want 403", forbidResp.StatusCode)
		}

		chatPersonasReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/personas", http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest chat personas: %v", err)
		}
		chatPersonasReq.Header.Set("Authorization", "Bearer "+chatCred)
		chatPersonasResp, err := client.Do(chatPersonasReq)
		if err != nil {
			t.Fatalf("Do chat personas: %v", err)
		}
		defer func() { _ = chatPersonasResp.Body.Close() }()
		var chatPersonasBody struct {
			Personas []appchannel.PersonaSummary `json:"personas"`
		}
		if err := json.NewDecoder(chatPersonasResp.Body).Decode(&chatPersonasBody); err != nil {
			t.Fatalf("decode chat personas: %v", err)
		}
		if len(chatPersonasBody.Personas) != 1 || len(chatPersonasBody.Personas[0].Plugins) != 0 || len(chatPersonasBody.Personas[0].Knowledge) != 0 || len(chatPersonasBody.Personas[0].PrincipalTools) != 0 || len(chatPersonasBody.Personas[0].PublicTools) != 0 || chatPersonasBody.Personas[0].ToolsInherited {
			t.Fatalf("chat-only device must not see admin persona fields: %+v", chatPersonasBody.Personas)
		}

		_, adminCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})
		adminPersonasReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/personas", http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest admin personas: %v", err)
		}
		adminPersonasReq.Header.Set("Authorization", "Bearer "+adminCred)
		adminPersonasResp, err := client.Do(adminPersonasReq)
		if err != nil {
			t.Fatalf("Do admin personas: %v", err)
		}
		defer func() { _ = adminPersonasResp.Body.Close() }()
		var adminPersonasBody struct {
			Personas []appchannel.PersonaSummary `json:"personas"`
		}
		if err := json.NewDecoder(adminPersonasResp.Body).Decode(&adminPersonasBody); err != nil {
			t.Fatalf("decode admin personas: %v", err)
		}
		if len(adminPersonasBody.Personas) != 1 || !slices.Equal(adminPersonasBody.Personas[0].Plugins, []string{"gmail"}) || !slices.Equal(adminPersonasBody.Personas[0].Knowledge, []string{"notes"}) || !adminPersonasBody.Personas[0].ToolsInherited {
			t.Fatalf("admin device missing enriched persona fields: %+v", adminPersonasBody.Personas)
		}

		okReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/personas/capabilities-catalog", http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest ok: %v", err)
		}
		okReq.Header.Set("Authorization", "Bearer "+adminCred)
		okResp, err := client.Do(okReq)
		if err != nil {
			t.Fatalf("Do ok: %v", err)
		}
		defer func() { _ = okResp.Body.Close() }()
		if okResp.StatusCode != http.StatusOK {
			t.Fatalf("admin status = %d, want 200", okResp.StatusCode)
		}
		if cc := okResp.Header.Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", cc)
		}
		var out appchannel.PersonaCapabilitiesCatalog
		if err := json.NewDecoder(okResp.Body).Decode(&out); err != nil {
			t.Fatalf("decode catalog: %v", err)
		}
		if len(out.Tools) != 2 || out.Tools[0].Name != "read_file" || out.Tools[1].Name != "web_search" {
			t.Fatalf("tools = %+v, want sorted [read_file, web_search]", out.Tools)
		}
		if len(out.Plugins) != 1 || out.Plugins[0].ID != "gmail" {
			t.Fatalf("plugins = %+v, want [gmail]", out.Plugins)
		}
		if len(out.MCPServers) != 1 || out.MCPServers[0].Entry != "mcp_context7" || out.MCPServers[0].Tools == nil {
			t.Fatalf("mcp_servers = %+v, want [mcp_context7] with non-nil tools", out.MCPServers)
		}
		if len(out.KnowledgeCollections) != 1 || out.KnowledgeCollections[0].ID != "notes" {
			t.Fatalf("knowledge_collections = %+v, want [notes]", out.KnowledgeCollections)
		}
	})
}
