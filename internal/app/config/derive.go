package config

import (
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/search"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/vision"
)

func deriveDefaults(cfg *Config, doc *document) {
	deriveEmptyCollections(cfg)
	deriveModelRoutes(cfg)
	deriveDefaultSkillsRoot(cfg, doc)
	deriveWebSearchCredential(cfg.Tools)
	if doc != nil && doc.setByFileOrEnvironment("memory.recall_window") {
		if !doc.setByFileOrEnvironment("memory.event_ttl") {
			cfg.Memory.EventTTL = cfg.Memory.RecallWindow
		}
		if !doc.setByFileOrEnvironment("memory.summary_ttl") {
			cfg.Memory.SummaryTTL = cfg.Memory.RecallWindow
		}
	}
	if cfg.MCP != nil {
		for i := range cfg.MCP.Servers {
			s := &cfg.MCP.Servers[i]
			if s.Transport == mcp.TransportStreamableHTTP && s.ConnectTimeout == nil {
				ct := mcp.DefaultConnectTimeout
				s.ConnectTimeout = &ct
			}
		}
	}
}

func deriveDefaultSkillsRoot(cfg *Config, doc *document) {
	if cfg == nil || cfg.Skills == nil {
		return
	}
	if doc != nil && doc.setByFileOrEnvironment("skills.roots") {
		return
	}
	if !slices.Equal(cfg.Skills.Roots, []string{skills.DefaultRootPath}) {
		return
	}
	dataRoot, err := storage.ResolveDataRoot(&cfg.Storage)
	if err != nil || strings.TrimSpace(dataRoot) == "" {
		return
	}
	cfg.Skills.Roots = []string{skills.ResolveDefaultRoot(dataRoot)}
}

func deriveEmptyCollections(cfg *Config) {
	if cfg.Models.Providers == nil {
		cfg.Models.Providers = map[string]model.ProviderPreset{}
	}
	if cfg.Vision != nil && cfg.Vision.Providers == nil {
		cfg.Vision.Providers = map[string]vision.ProviderLimits{}
	}
	if cfg.Speech.Providers == nil {
		cfg.Speech.Providers = map[string]speech.ProviderConfig{}
	}
}

func deriveModelRoutes(cfg *Config) {
	if cfg.ModelRoutes == nil && len(cfg.Models.Definitions) > 0 {
		cfg.ModelRoutes = make(map[string]model.ModelRoute)
	}
	for _, name := range []string{"primary", "auxiliary"} {
		if _, defined := cfg.Models.Definitions[name]; !defined {
			continue
		}
		route, exists := cfg.ModelRoutes[name]
		if !exists {
			route = model.DefaultModelRoute()
		}
		if len(route.Candidates) == 0 {
			route.Candidates = []string{name}
		}
		cfg.ModelRoutes[name] = route
	}
}

func deriveWebSearchCredential(tools *Tools) {
	if tools == nil {
		return
	}
	if len(tools.WebSearch.Providers) > 0 {
		for i := range tools.WebSearch.Providers {
			entry := &tools.WebSearch.Providers[i]
			if entry.CredentialRef.IsZero() {
				entry.CredentialRef = search.DefaultCredentialRef(entry.Provider)
			}
		}
		return
	}
	if !tools.WebSearch.CredentialRef.IsZero() {
		return
	}
	tools.WebSearch.CredentialRef = search.DefaultCredentialRef(tools.WebSearch.Provider)
}
