package appchannel

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
)

type CatalogToolEntry struct {
	Name                 string   `json:"name"`
	Label                string   `json:"label"`
	Description          string   `json:"description"`
	Category             string   `json:"category"`
	CategoryLabel        string   `json:"category_label"`
	Risk                 string   `json:"risk"`
	OptIn                bool     `json:"opt_in"`
	OwnerOnly            bool     `json:"owner_only"`
	RequiredCapabilities []string `json:"required_capabilities"`
	MissingCapabilities  []string `json:"missing_capabilities"`
	Available            bool     `json:"available"`
	AllowTrusted         bool     `json:"allow_trusted"`
	AllowPublic          bool     `json:"allow_public"`
}

type CatalogPluginEntry struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	State       string   `json:"state"`
	Enabled     bool     `json:"enabled"`
	Tools       []string `json:"tools"`
}

type CatalogMCPServerEntry struct {
	Name      string   `json:"name"`
	Entry     string   `json:"entry"`
	Transport string   `json:"transport"`
	Trusted   bool     `json:"trusted"`
	Tools     []string `json:"tools"`
}

type CatalogKnowledgeCollectionEntry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Trusted bool   `json:"trusted"`
}

type PersonaCapabilitiesCatalog struct {
	Tools                []CatalogToolEntry                `json:"tools"`
	Plugins              []CatalogPluginEntry              `json:"plugins"`
	MCPServers           []CatalogMCPServerEntry           `json:"mcp_servers"`
	KnowledgeCollections []CatalogKnowledgeCollectionEntry `json:"knowledge_collections"`
}

type PersonaCapabilitiesCatalogProvider interface {
	CapabilitiesCatalog(ctx context.Context) (PersonaCapabilitiesCatalog, error)
}

func (h *Handler) handlePersonaCapabilitiesCatalog(w http.ResponseWriter, r *http.Request) {
	if h.personaCatalog == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "persona capabilities catalog is unavailable")
		return
	}
	catalog, err := h.personaCatalog.CapabilitiesCatalog(r.Context())
	if err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeOperationFailed, "failed to load persona capabilities catalog")
		return
	}
	normalizePersonaCapabilitiesCatalog(&catalog)
	writeJSON(w, http.StatusOK, catalog)
}

func normalizePersonaCapabilitiesCatalog(catalog *PersonaCapabilitiesCatalog) {
	if catalog == nil {
		return
	}
	if catalog.Tools == nil {
		catalog.Tools = []CatalogToolEntry{}
	}
	for i := range catalog.Tools {
		if catalog.Tools[i].RequiredCapabilities == nil {
			catalog.Tools[i].RequiredCapabilities = []string{}
		}
		if catalog.Tools[i].MissingCapabilities == nil {
			catalog.Tools[i].MissingCapabilities = []string{}
		}
	}
	slices.SortFunc(catalog.Tools, func(a, b CatalogToolEntry) int {
		return cmp.Or(
			strings.Compare(a.Category, b.Category),
			strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)),
			strings.Compare(a.Name, b.Name),
		)
	})

	if catalog.Plugins == nil {
		catalog.Plugins = []CatalogPluginEntry{}
	}
	for i := range catalog.Plugins {
		if catalog.Plugins[i].Tools == nil {
			catalog.Plugins[i].Tools = []string{}
		}
	}
	slices.SortFunc(catalog.Plugins, func(a, b CatalogPluginEntry) int {
		return cmp.Or(
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			strings.Compare(a.ID, b.ID),
		)
	})

	if catalog.MCPServers == nil {
		catalog.MCPServers = []CatalogMCPServerEntry{}
	}
	for i := range catalog.MCPServers {
		if catalog.MCPServers[i].Tools == nil {
			catalog.MCPServers[i].Tools = []string{}
		}
	}
	slices.SortFunc(catalog.MCPServers, func(a, b CatalogMCPServerEntry) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})

	if catalog.KnowledgeCollections == nil {
		catalog.KnowledgeCollections = []CatalogKnowledgeCollectionEntry{}
	}
	slices.SortFunc(catalog.KnowledgeCollections, func(a, b CatalogKnowledgeCollectionEntry) int {
		return cmp.Or(
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			strings.Compare(a.ID, b.ID),
		)
	})
}
