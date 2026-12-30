package config

import (
	"slices"
	"strings"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/capability"
)

type SurfaceNamedItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

const (
	PlaceMenu     = "menu"
	PlaceFeatures = "features"
	PlaceFooter   = "footer"
)

// SurfaceDestination is one page both clients can open. Place names where it
// is listed, several places joined by a comma.
type SurfaceDestination struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Path        string   `json:"path"`
	Place       string   `json:"place"`
	RequiresAny []string `json:"requires_any"`
}

func surfaceDestinations() []SurfaceDestination {
	page := func(id, label, description, path, place string, requiresAny ...string) SurfaceDestination {
		return SurfaceDestination{ID: id, Label: label, Description: description, Path: path, Place: place, RequiresAny: append([]string{}, requiresAny...)}
	}
	return []SurfaceDestination{
		page("home", "Home", "", "/", PlaceMenu),
		page("inbox", "Inbox", "", "/inbox", PlaceMenu),
		page("team", "Team", "Who is working, and your personas", "/team", PlaceMenu+","+PlaceFeatures),
		page("features", "All features", "", "/features", PlaceMenu),
		page("automations", "Automations", "Things Aura does without being asked", "/automations", PlaceFeatures),
		page("goals", "Goals", "Things Aura works on until they are done", "/goals", PlaceFeatures),
		page("apps", "Apps", "Gmail, Calendar, GitHub, and more", "/apps", PlaceFeatures),
		page("memory", "Memory", "What Aura knows, and your documents", "/memory", PlaceFeatures),
		page("views", "Saved views", "Charts, tables, and forms Aura made", "/views", PlaceFeatures),
		page("devices", "Devices", "Where Aura can work", "/devices", PlaceFeatures),
		page("screen", "Screen control", "Aura clicks and types while you watch", "/screen-control", PlaceFeatures),
		page("health", "Health", "Problems, updates, and backups", "/health", PlaceFeatures),
		page("smart_home", "Smart home", "Lights, climate, and scenes", "/smart-home", PlaceFeatures, "smarthome", "ambient"),
		page("meetings", "Meetings", "Notes and summaries of your talks", "/meetings", PlaceFeatures, "meetings"),
		page("settings", "Settings", "", "/settings", PlaceFooter),
	}
}

type SurfaceSettingsGroup struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Scope string `json:"scope"`
}

type SurfaceSettingsDomain struct {
	ID             string   `json:"id"`
	Group          string   `json:"group"`
	Label          string   `json:"label"`
	ConfigSections []string `json:"config_sections"`
}

type SurfaceIA struct {
	Version           int                       `json:"version"`
	TopDestinations   []SurfaceNamedItem        `json:"top_destinations"`
	Destinations      []SurfaceDestination      `json:"destinations"`
	InboxTabs         []SurfaceNamedItem        `json:"inbox_tabs"`
	OperationsTabs    []SurfaceNamedItem        `json:"operations_tabs"`
	SettingsGroups    []SurfaceSettingsGroup    `json:"settings_groups"`
	SettingsDomains   []SurfaceSettingsDomain   `json:"settings_domains"`
	SettingsPages     []appchannel.SettingsPage `json:"settings_pages"`
	Palettes          []SurfaceNamedItem        `json:"palettes"`
	ThemeModes        []string                  `json:"theme_modes"`
	ReasoningEfforts  []SurfaceNamedItem        `json:"reasoning_efforts"`
	SessionRowActions []string                  `json:"session_row_actions"`
	TuneLabel         string                    `json:"tune_label"`
}

type HostCapabilityMeta struct {
	ID          string
	Label       string
	Description string
	Category    string
	Order       int
}

func SurfaceIAContract() SurfaceIA {
	return SurfaceIA{
		Version: 2,
		TopDestinations: []SurfaceNamedItem{
			{ID: "chat", Label: "Chat"},
			{ID: "inbox", Label: "Inbox"},
			{ID: "team", Label: "Team"},
			{ID: "canvas", Label: "Canvas"},
			{ID: "operations", Label: "Operations"},
			{ID: "settings", Label: "Settings"},
		},
		Destinations: surfaceDestinations(),
		InboxTabs: []SurfaceNamedItem{
			{ID: "needs_you", Label: "Needs you"},
			{ID: "updates", Label: "Updates"},
			{ID: "done", Label: "Done"},
		},
		OperationsTabs: []SurfaceNamedItem{
			{ID: "schedules", Label: "Schedules"},
			{ID: "workflows", Label: "Workflows"},
			{ID: "handoffs", Label: "Handoffs"},
			{ID: "goals", Label: "Goals"},
			{ID: "memory_vault", Label: "Memory & Vault"},
			{ID: "active_nodes", Label: "Active Nodes"},
			{ID: "health_evolution", Label: "Health & Evolution"},
		},
		SettingsGroups: []SurfaceSettingsGroup{
			{ID: "device", Label: "This Device", Scope: "local"},
			{ID: "workspace", Label: "Workspace", Scope: "server"},
			{ID: "connectivity", Label: "Connectivity", Scope: "server"},
			{ID: "governance", Label: "Governance & Safety", Scope: "server"},
			{ID: "fleet", Label: "Fleet & Devices", Scope: "server"},
			{ID: "system", Label: "System", Scope: "server"},
		},
		SettingsDomains: []SurfaceSettingsDomain{
			{ID: "projects", Group: "workspace", Label: "Projects", ConfigSections: []string{}},
			{ID: "models", Group: "workspace", Label: "Models & Budget", ConfigSections: []string{"models", "model_routes", "usage"}},
			{ID: "personas", Group: "workspace", Label: "Personas", ConfigSections: []string{"agents", "bindings", "staff", "children", "command_center"}},
			{ID: "memory", Group: "workspace", Label: "Memory & Knowledge", ConfigSections: []string{"owner", "memory", "profile", "context", "knowledge", "skills", "plan"}},
			{ID: "channels", Group: "connectivity", Label: "Channels", ConfigSections: []string{"channels"}},
			{ID: "voice_media", Group: "connectivity", Label: "Voice & Media", ConfigSections: []string{"speech", "talk", "vision", "image_generation", "meetings", "telephony"}},
			{ID: "tools_extensions", Group: "connectivity", Label: "Tools & Extensions", ConfigSections: []string{"tools", "workflows", "mcp", "mcp_server", "federation", "plugins", "registry", "interpreter", "browser", "desktop", "lsp", "code_mode"}},
			{ID: "proactive_broadcast", Group: "connectivity", Label: "Proactive & Broadcast", ConfigSections: []string{"broadcast", "proactive", "scheduler", "goals"}},
			{ID: "secrets", Group: "governance", Label: "Secrets Vault", ConfigSections: []string{}},
			{ID: "security_reviewer", Group: "governance", Label: "Security & Reviewer", ConfigSections: []string{"security", "reviewer", "access", "capabilities", "hooks", "purchases"}},
			{ID: "fiduciary_privacy", Group: "governance", Label: "Fiduciary & Privacy", ConfigSections: []string{"constitution", "delegation", "privacy"}},
			{ID: "self_improvement", Group: "governance", Label: "Self-Improvement", ConfigSections: []string{"self_improvement", "limitations"}},
			{ID: "sessions_devices", Group: "fleet", Label: "Active Sessions & Apps", ConfigSections: []string{}},
			{ID: "nodes", Group: "fleet", Label: "Nodes", ConfigSections: []string{"nodes", "ambient", "canvas", "smarthome"}},
			{ID: "mesh_sync", Group: "fleet", Label: "Mesh & Sync", ConfigSections: []string{"mesh", "archive", "sync"}},
			{ID: "operations_runtime", Group: "system", Label: "Operations & Runtime", ConfigSections: []string{"diagnostics", "logging", "resilience", "terminal", "health", "telemetry", "server", "webhook", "runtime", "replay", "storage"}},
			{ID: "all_settings", Group: "system", Label: "All Settings", ConfigSections: []string{}},
			{ID: "revisions", Group: "system", Label: "Revisions", ConfigSections: []string{}},
		},
		SettingsPages: SettingsPagesCatalog(),
		Palettes: []SurfaceNamedItem{
			{ID: "graphite", Label: "Graphite"},
			{ID: "stone", Label: "Stone"},
			{ID: "pine", Label: "Pine"},
		},
		ThemeModes: []string{"system", "dark", "light"},
		ReasoningEfforts: []SurfaceNamedItem{
			{ID: "auto", Label: "Auto"},
			{ID: "off", Label: "Off"},
			{ID: "low", Label: "Low"},
			{ID: "medium", Label: "Medium"},
			{ID: "high", Label: "High"},
			{ID: "max", Label: "Max"},
		},
		SessionRowActions: []string{"move_to_project", "rename", "fork", "save_as_file", "delete"},
		TuneLabel:         "Tune",
	}
}

func HostCapabilityCatalog() []HostCapabilityMeta {
	return []HostCapabilityMeta{
		{
			ID:          "provider-search",
			Label:       "Web Search",
			Description: "Search the web for current information (uses DuckDuckGo out of the box, no API key required).",
			Category:    "web",
			Order:       10,
		},
		{
			ID:          "public-web",
			Label:       "Web Reading",
			Description: "Open and read public web pages and documentation links.",
			Category:    "web",
			Order:       20,
		},
		{
			ID:          "workspace-read",
			Label:       "Read Project Files",
			Description: "Browse folders, search code, and read files inside attached project workspaces.",
			Category:    "workspace",
			Order:       30,
		},
		{
			ID:          "workspace-write",
			Label:       "Edit Project Files",
			Description: "Create, modify, move, or delete files inside attached project workspaces.",
			Category:    "workspace",
			Order:       40,
		},
		{
			ID:          "exec-linux",
			Label:       "Run Terminal Commands",
			Description: "Execute shell commands inside an isolated Linux sandbox.",
			Category:    "workspace",
			Order:       50,
		},
		{
			ID:          "code-interpreter",
			Label:       "Sandboxed Code Interpreter",
			Description: "Run Python, JavaScript, or Go snippets inside a dedicated sandbox runtime.",
			Category:    "advanced",
			Order:       60,
		},
		{
			ID:          "browser-linux",
			Label:       "Browser Automation",
			Description: "Navigate interactive websites using a sandboxed headless browser.",
			Category:    "advanced",
			Order:       70,
		},
		{
			ID:          "desktop-linux",
			Label:       "Desktop Control",
			Description: "View and interact with a sandboxed desktop environment.",
			Category:    "advanced",
			Order:       80,
		},
		{
			ID:          "voice-native",
			Label:       "Discord Voice Channel",
			Description: "Join allowlisted Discord voice channels for real-time spoken conversation. In-app Talk Mode works automatically without this.",
			Category:    "advanced",
			Order:       90,
		},
		{
			ID:          "matrix-native",
			Label:       "Matrix E2EE Channel",
			Description: "Enable native end-to-end encrypted Matrix messaging.",
			Category:    "advanced",
			Order:       100,
		},
	}
}

func builtinCapabilityNames() []string {
	reg, err := capability.BuiltinRegistry()
	if err != nil {
		return nil
	}
	defs := reg.Definitions()
	names := make([]string, 0, len(defs))
	for _, d := range defs {
		names = append(names, d.Name)
	}
	slices.Sort(names)
	return names
}

func hasCapabilitiesPendingRestart(fields []string) bool {
	for _, field := range fields {
		trimmed := strings.TrimPrefix(strings.TrimSpace(field), "/")
		if trimmed == "capabilities" || strings.HasPrefix(trimmed, "capabilities.") || strings.HasPrefix(trimmed, "capabilities/") {
			return true
		}
	}
	return false
}

func buildHostCapabilityStatuses(cfg *Config, runningCaps map[string]bool, pendingRestartFields []string) []appchannel.HostCapabilityStatus {
	reg, err := capability.BuiltinRegistry()
	if err != nil {
		return nil
	}
	defsByName := make(map[string]capability.Definition, len(reg.Definitions()))
	for _, d := range reg.Definitions() {
		defsByName[d.Name] = d
	}
	report, _, _ := ResolveCapabilities(cfg)
	metaByName := make(map[string]HostCapabilityMeta, len(HostCapabilityCatalog()))
	for _, m := range HostCapabilityCatalog() {
		metaByName[m.ID] = m
	}

	capsPending := hasCapabilitiesPendingRestart(pendingRestartFields)
	statuses := report.Statuses()
	out := make([]appchannel.HostCapabilityStatus, 0, len(statuses))
	for _, st := range statuses {
		meta, ok := metaByName[st.Name]
		if !ok {
			meta = HostCapabilityMeta{
				ID:          st.Name,
				Label:       st.Name,
				Description: "Host capability.",
				Category:    "advanced",
				Order:       500,
			}
		}
		def := defsByName[st.Name]
		active := st.Available && st.Enabled && !capsPending
		if runningCaps != nil {
			active = runningCaps[st.Name]
		}
		out = append(out, appchannel.HostCapabilityStatus{
			ID:                st.Name,
			Label:             meta.Label,
			Description:       meta.Description,
			Category:          meta.Category,
			Compiled:          st.Compiled,
			Available:         st.Available,
			Enabled:           st.Enabled,
			Active:            active,
			Effectful:         def.Effectful,
			MissingDependency: st.MissingDependency,
			UnavailableReason: st.UnavailableReason,
		})
	}
	slices.SortFunc(out, func(a, b appchannel.HostCapabilityStatus) int {
		oa := metaByName[a.ID].Order
		ob := metaByName[b.ID].Order
		if oa == 0 {
			oa = 500
		}
		if ob == 0 {
			ob = 500
		}
		if oa != ob {
			if oa < ob {
				return -1
			}
			return 1
		}
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return out
}
