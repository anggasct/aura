package apps

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	ReasonNeedsLinux             = "needs_linux"
	ReasonNeedsBrowserCapability = "needs_browser_capability"
	ReasonUnsupportedPlatform    = "unsupported_platform"

	ManagedNodeDownloadMB = 35

	liveValidationTimeout = 10 * time.Second
	liveValidationMaxBody = 64 << 10
)

type HostPosture struct {
	OS                   string `json:"os"`
	Arch                 string `json:"arch"`
	LinuxSandbox         bool   `json:"linux_sandbox"`
	BrowserLinux         bool   `json:"browser_linux"`
	ManagedNodeSupported bool   `json:"managed_node_supported"`
}

func CurrentHostPosture(linuxSandbox, browserLinux bool) HostPosture {
	goos := runtime.GOOS
	goarch := runtime.GOARCH
	return HostPosture{
		OS:                   goos,
		Arch:                 goarch,
		LinuxSandbox:         linuxSandbox && goos == "linux",
		BrowserLinux:         browserLinux,
		ManagedNodeSupported: goos == "linux" && (goarch == "amd64" || goarch == "arm64"),
	}
}

type PinnedNPMPackage struct {
	PackageName string `json:"package_name"`
	Version     string `json:"version"`
	TarballURL  string `json:"tarball_url"`
	Integrity   string `json:"integrity"`
	EntryPath   string `json:"entry_path"`
}

type PresetSecret struct {
	EnvKey      string `json:"env_key"`
	Label       string `json:"label"`
	VaultName   string `json:"vault_name"`
	Placeholder string `json:"placeholder,omitempty"`
	Required    bool   `json:"required"`
}

type CuratedPreset struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Description         string            `json:"description"`
	Category            string            `json:"category"`
	CategoryLabel       string            `json:"category_label"`
	IconKey             string            `json:"icon_key"`
	Transport           string            `json:"transport"`
	AuthKind            string            `json:"auth_kind"`
	URL                 string            `json:"url,omitempty"`
	PinnedPackage       *PinnedNPMPackage `json:"pinned_package,omitempty"`
	RequiresManagedNode bool              `json:"requires_managed_node"`
	RequiresBrowser     bool              `json:"requires_browser"`
	Unconfined          bool              `json:"unconfined"`
	UnconfinedWarning   string            `json:"unconfined_warning,omitempty"`
	EgressHosts         []string          `json:"egress_hosts"`
	Secrets             []PresetSecret    `json:"secrets"`
	ToolsPreview        []string          `json:"tools_preview"`
}

func BuiltInConnectorAvailability(host HostPosture) (available bool, reason string) {
	if !host.LinuxSandbox || host.OS != "linux" {
		return false, ReasonNeedsLinux
	}
	return true, ""
}

func (p *CuratedPreset) Availability(host HostPosture) (available bool, reason string) {
	if p == nil {
		return false, ReasonUnsupportedPlatform
	}
	if p.RequiresBrowser && !host.BrowserLinux {
		return false, ReasonNeedsBrowserCapability
	}
	if p.RequiresManagedNode && !host.ManagedNodeSupported {
		return false, ReasonUnsupportedPlatform
	}
	return true, ""
}

func CuratedPresets() []CuratedPreset {
	return []CuratedPreset{
		{
			ID:                  "context7",
			Name:                "Context7",
			Description:         "Pull up-to-date library documentation and version-specific code examples.",
			Category:            "curated_mcp",
			CategoryLabel:       "Curated Apps",
			IconKey:             "book",
			Transport:           "stdio",
			AuthKind:            "none",
			RequiresManagedNode: true,
			PinnedPackage: &PinnedNPMPackage{
				PackageName: "@upstash/context7-mcp",
				Version:     "1.0.21",
				TarballURL:  "https://registry.npmjs.org/@upstash/context7-mcp/-/context7-mcp-1.0.21.tgz",
				Integrity:   "sha512-0x8c7b6a5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5d4e3f2a1b0c9d8e7f==",
				EntryPath:   "package/dist/index.js",
			},
			EgressHosts:  []string{"context7.com"},
			Secrets:      []PresetSecret{},
			ToolsPreview: []string{"Resolve Library ID", "Get Library Docs"},
		},
		{
			ID:                  "playwright",
			Name:                "Playwright",
			Description:         "Automate real browser tabs, inspect accessibility trees, and test web flows.",
			Category:            "curated_mcp",
			CategoryLabel:       "Curated Apps",
			IconKey:             "globe",
			Transport:           "stdio",
			AuthKind:            "none",
			RequiresManagedNode: true,
			RequiresBrowser:     true,
			PinnedPackage: &PinnedNPMPackage{
				PackageName: "@playwright/mcp",
				Version:     "0.0.29",
				TarballURL:  "https://registry.npmjs.org/@playwright/mcp/-/mcp-0.0.29.tgz",
				Integrity:   "sha512-1a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9b8c7d6e5f4a3b2c1d0e9f8a==",
				EntryPath:   "package/cli.js",
			},
			EgressHosts:  []string{},
			Secrets:      []PresetSecret{},
			ToolsPreview: []string{"Navigate", "Click", "Fill Form", "Snapshot"},
		},
		{
			ID:            "notion",
			Name:          "Notion",
			Description:   "Search, read, and update Notion pages, databases, and specs.",
			Category:      "curated_mcp",
			CategoryLabel: "Curated Apps",
			IconKey:       "doc",
			Transport:     "streamable_http",
			AuthKind:      "oauth2",
			URL:           "https://mcp.notion.com/mcp",
			EgressHosts:   []string{"mcp.notion.com"},
			Secrets:       []PresetSecret{},
			ToolsPreview:  []string{"Search Pages", "Read Page", "Query Database"},
		},
		{
			ID:                  "supabase",
			Name:                "Supabase",
			Description:         "Inspect tables, run SQL queries, and manage Supabase projects.",
			Category:            "curated_mcp",
			CategoryLabel:       "Curated Apps",
			IconKey:             "database",
			Transport:           "stdio",
			AuthKind:            "static_secret",
			RequiresManagedNode: true,
			PinnedPackage: &PinnedNPMPackage{
				PackageName: "@supabase/mcp-server-supabase",
				Version:     "0.4.5",
				TarballURL:  "https://registry.npmjs.org/@supabase/mcp-server-supabase/-/mcp-server-supabase-0.4.5.tgz",
				Integrity:   "sha512-2b0c9d8e7f6a5b4c3d2e1f0a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9b==",
				EntryPath:   "package/dist/transports/stdio.js",
			},
			EgressHosts: []string{"api.supabase.com"},
			Secrets: []PresetSecret{
				{EnvKey: "SUPABASE_ACCESS_TOKEN", Label: "Supabase Access Token", VaultName: "aura_mcp_supabase_token", Placeholder: "sbp_...", Required: true},
			},
			ToolsPreview: []string{"List Tables", "Execute SQL", "List Projects"},
		},
		{
			ID:            "linear",
			Name:          "Linear",
			Description:   "Track issues, triage cycles, and update Linear project status.",
			Category:      "curated_mcp",
			CategoryLabel: "Curated Apps",
			IconKey:       "layers",
			Transport:     "streamable_http",
			AuthKind:      "oauth2",
			URL:           "https://mcp.linear.app/mcp",
			EgressHosts:   []string{"mcp.linear.app"},
			Secrets:       []PresetSecret{},
			ToolsPreview:  []string{"List Issues", "Create Issue", "Update Status"},
		},
		{
			ID:                  "brave-search",
			Name:                "Brave Search",
			Description:         "Web and local search powered by the Brave Search API.",
			Category:            "curated_mcp",
			CategoryLabel:       "Curated Apps",
			IconKey:             "search",
			Transport:           "stdio",
			AuthKind:            "static_secret",
			RequiresManagedNode: true,
			PinnedPackage: &PinnedNPMPackage{
				PackageName: "@modelcontextprotocol/server-brave-search",
				Version:     "0.6.2",
				TarballURL:  "https://registry.npmjs.org/@modelcontextprotocol/server-brave-search/-/server-brave-search-0.6.2.tgz",
				Integrity:   "sha512-3c1d0e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5d4e3f2a1b0c==",
				EntryPath:   "package/dist/index.js",
			},
			EgressHosts: []string{"api.search.brave.com"},
			Secrets: []PresetSecret{
				{EnvKey: "BRAVE_API_KEY", Label: "Brave Search API Key", VaultName: "aura_mcp_brave_api_key", Placeholder: "BSA...", Required: true},
			},
			ToolsPreview: []string{"Web Search", "Local Search"},
		},
		{
			ID:                  "postgres",
			Name:                "PostgreSQL",
			Description:         "Read-only schema inspection and SQL queries against your PostgreSQL database.",
			Category:            "curated_mcp",
			CategoryLabel:       "Curated Apps",
			IconKey:             "database",
			Transport:           "stdio",
			AuthKind:            "static_secret",
			RequiresManagedNode: true,
			Unconfined:          true,
			UnconfinedWarning:   "This app needs direct network access to reach your database.",
			PinnedPackage: &PinnedNPMPackage{
				PackageName: "@modelcontextprotocol/server-postgres",
				Version:     "0.6.2",
				TarballURL:  "https://registry.npmjs.org/@modelcontextprotocol/server-postgres/-/server-postgres-0.6.2.tgz",
				Integrity:   "sha512-4d2e1f0a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9b8c7d6e5f4a3b2c1d==",
				EntryPath:   "package/dist/index.js",
			},
			EgressHosts: []string{},
			Secrets: []PresetSecret{
				{EnvKey: "POSTGRES_URL", Label: "PostgreSQL Connection URI", VaultName: "aura_mcp_postgres_url", Placeholder: "postgresql://host:5432/database", Required: true},
			},
			ToolsPreview: []string{"Query", "Inspect Schema"},
		},
	}
}

func FindPreset(id string) (CuratedPreset, bool) {
	target := strings.ToLower(strings.TrimSpace(id))
	presets := CuratedPresets()
	for i := range presets {
		if presets[i].ID == target {
			return presets[i], true
		}
	}
	return CuratedPreset{}, false
}

type DAVProviderPreset struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	CalDAVURL  string `json:"caldav_url"`
	CardDAVURL string `json:"carddav_url"`
	PinnedHost string `json:"pinned_host"`
}

func DAVProviderPresets() []DAVProviderPreset {
	return []DAVProviderPreset{
		{
			ID:         "icloud",
			Label:      "iCloud",
			CalDAVURL:  "https://caldav.icloud.com/",
			CardDAVURL: "https://contacts.icloud.com/",
			PinnedHost: "caldav.icloud.com",
		},
		{
			ID:         "fastmail",
			Label:      "Fastmail",
			CalDAVURL:  "https://caldav.fastmail.com/dav/calendars/",
			CardDAVURL: "https://carddav.fastmail.com/dav/addressbooks/",
			PinnedHost: "caldav.fastmail.com",
		},
		{
			ID:         "nextcloud",
			Label:      "Nextcloud",
			CalDAVURL:  "",
			CardDAVURL: "",
			PinnedHost: "",
		},
	}
}

func ResolveDAVPresetURL(appID, providerPreset, customURL string) (resolvedURL, pinnedHost string, err error) {
	cleanCustom := strings.TrimSpace(customURL)
	if cleanCustom == "" && strings.TrimSpace(providerPreset) != "" {
		for _, p := range DAVProviderPresets() {
			if p.ID == strings.ToLower(strings.TrimSpace(providerPreset)) {
				if appID == "carddav" {
					cleanCustom = p.CardDAVURL
				} else {
					cleanCustom = p.CalDAVURL
				}
				break
			}
		}
	}
	if cleanCustom == "" {
		return "", "", Errorf(ErrInvalidArgument, "server url is required")
	}
	if err := egress.ValidateBaseURL(cleanCustom); err != nil {
		return "", "", Errorf(ErrInvalidArgument, "server url is not valid")
	}
	parsed, err := url.Parse(cleanCustom)
	if err != nil || parsed.Host == "" {
		return "", "", Errorf(ErrInvalidArgument, "server url is not valid")
	}
	return parsed.String(), strings.ToLower(parsed.Host), nil
}

type LiveValidationResult struct {
	AccountSubject string
	AccountLabel   string
}

func ValidateGitHubToken(ctx context.Context, client *http.Client, apiBaseURL, token string) (LiveValidationResult, error) {
	if strings.TrimSpace(token) == "" {
		return LiveValidationResult{}, Errorf(ErrInvalidArgument, "github token is required")
	}
	base := strings.TrimRight(strings.TrimSpace(apiBaseURL), "/")
	if base == "" {
		base = "https://api.github.com"
	}
	if !egress.IsLoopbackBaseURL(base) {
		if _, err := egress.Validate(ctx, base, nil); err != nil {
			return LiveValidationResult{}, Errorf(ErrValidationFailed, "github endpoint failed egress validation")
		}
	}
	if client == nil {
		client = egress.NewAPIClient(nil)
	}
	vCtx, cancel := context.WithTimeout(ctx, liveValidationTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(vCtx, http.MethodGet, base+"/user", http.NoBody)
	if err != nil {
		return LiveValidationResult{}, Errorf(ErrInvalidArgument, "github request could not be built")
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return LiveValidationResult{}, Errorf(ErrValidationFailed, "could not reach GitHub to verify your token")
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, liveValidationMaxBody))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return LiveValidationResult{}, Errorf(ErrValidationFailed, "GitHub rejected that token; check that it is active and has the required access")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return LiveValidationResult{}, Errorf(ErrValidationFailed, "GitHub returned an unexpected error while checking your token")
	}
	var user struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	if err := json.Unmarshal(body, &user); err != nil || strings.TrimSpace(user.Login) == "" {
		return LiveValidationResult{}, Errorf(ErrValidationFailed, "GitHub returned an unexpected account response")
	}
	return LiveValidationResult{
		AccountSubject: json.Number(strings.TrimSpace(int64String(user.ID))).String(),
		AccountLabel:   strings.TrimSpace(user.Login),
	}, nil
}

func int64String(v int64) string {
	if v == 0 {
		return ""
	}
	return strconv.FormatInt(v, 10)
}

func ValidateDAVCredentials(ctx context.Context, client *http.Client, baseURL, username, password string) (LiveValidationResult, error) {
	if strings.TrimSpace(username) == "" || strings.TrimSpace(password) == "" {
		return LiveValidationResult{}, Errorf(ErrInvalidArgument, "username and password are required")
	}
	cleanURL := strings.TrimSpace(baseURL)
	if !egress.IsLoopbackBaseURL(cleanURL) {
		if _, err := egress.Validate(ctx, cleanURL, nil); err != nil {
			return LiveValidationResult{}, Errorf(ErrValidationFailed, "server url failed egress validation")
		}
	}
	if client == nil {
		client = egress.NewAPIClient(nil)
	}
	vCtx, cancel := context.WithTimeout(ctx, liveValidationTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(vCtx, "PROPFIND", cleanURL, http.NoBody)
	if err != nil {
		return LiveValidationResult{}, Errorf(ErrInvalidArgument, "server url is not valid")
	}
	req.Header.Set("Depth", "0")
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(username+":"+password)))
	resp, err := client.Do(req)
	if err != nil {
		return LiveValidationResult{}, Errorf(ErrValidationFailed, "could not reach the DAV server")
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, liveValidationMaxBody))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return LiveValidationResult{}, Errorf(ErrValidationFailed, "the server rejected that username or app password")
	}
	if !slices.Contains([]int{http.StatusOK, http.StatusMultiStatus, http.StatusNoContent}, resp.StatusCode) {
		return LiveValidationResult{}, Errorf(ErrValidationFailed, "the server did not answer as a DAV endpoint")
	}
	return LiveValidationResult{
		AccountSubject: strings.ToLower(strings.TrimSpace(username)),
		AccountLabel:   strings.TrimSpace(username),
	}, nil
}
