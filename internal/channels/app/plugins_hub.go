package appchannel

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
)

const pluginOAuthCallbackMaxErrorBytes = 160

type PluginSecretRequirement struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Ref         string `json:"ref"`
	VaultName   string `json:"vault_name"`
	Configured  bool   `json:"configured"`
	Secret      bool   `json:"secret"`
	Placeholder string `json:"placeholder,omitempty"`
	HelpText    string `json:"help_text,omitempty"`
}

type PluginToolSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Tier        string `json:"tier"`
}

type InstalledPluginItem struct {
	ID                string                    `json:"id"`
	Name              string                    `json:"name"`
	Version           string                    `json:"version"`
	Description       string                    `json:"description"`
	State             string                    `json:"state"`
	Enabled           bool                      `json:"enabled"`
	PendingApproval   bool                      `json:"pending_approval"`
	Digest            string                    `json:"digest"`
	AuthKind          string                    `json:"auth_kind"`
	AuthStatus        string                    `json:"auth_status"`
	BuiltIn           bool                      `json:"built_in,omitempty"`
	ManualOverride    bool                      `json:"manual_override,omitempty"`
	AccountLabel      string                    `json:"account_label,omitempty"`
	GrantStatus       string                    `json:"grant_status,omitempty"`
	MissingScopes     []string                  `json:"missing_scopes,omitempty"`
	DisabledFunctions []string                  `json:"disabled_functions,omitempty"`
	RequiredSecrets   []PluginSecretRequirement `json:"required_secrets"`
	Egress            []string                  `json:"egress"`
	Tools             []PluginToolSummary       `json:"tools"`
	EnabledPersonas   []string                  `json:"enabled_personas"`
}

type InstalledMCPServerItem struct {
	Name            string   `json:"name"`
	Entry           string   `json:"entry"`
	Transport       string   `json:"transport"`
	TargetSummary   string   `json:"target_summary"`
	TrustState      string   `json:"trust_state"`
	Trusted         bool     `json:"trusted"`
	PinnedToolCount int      `json:"pinned_tool_count"`
	Tools           []string `json:"tools"`
	EnabledPersonas []string `json:"enabled_personas"`
}

type InstalledSkillItem struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Origin      string `json:"origin"`
	State       string `json:"state"`
	Enabled     bool   `json:"enabled"`
}

type InstalledPluginsBundle struct {
	Plugins    []InstalledPluginItem    `json:"plugins"`
	MCPServers []InstalledMCPServerItem `json:"mcp_servers"`
	Skills     []InstalledSkillItem     `json:"skills"`
}

type MCPPresetEnvPlaceholder struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	VaultName   string `json:"vault_name"`
	Placeholder string `json:"placeholder,omitempty"`
	Required    bool   `json:"required"`
}

type MCPPresetTemplate struct {
	Name                 string                    `json:"name"`
	Transport            string                    `json:"transport"`
	Command              string                    `json:"command,omitempty"`
	Args                 []string                  `json:"args,omitempty"`
	URL                  string                    `json:"url,omitempty"`
	RequiresLocalRuntime bool                      `json:"requires_local_runtime"`
	EnvPlaceholders      []MCPPresetEnvPlaceholder `json:"env_placeholders,omitempty"`
}

type DiscoverPluginItem struct {
	ID                string                    `json:"id"`
	Kind              string                    `json:"kind"`
	Category          string                    `json:"category"`
	CategoryLabel     string                    `json:"category_label"`
	Name              string                    `json:"name"`
	Description       string                    `json:"description"`
	IconKey           string                    `json:"icon_key"`
	AuthKind          string                    `json:"auth_kind"`
	InstallSource     string                    `json:"install_source"`
	RegistryRef       string                    `json:"registry_ref,omitempty"`
	Version           string                    `json:"version,omitempty"`
	Installed         bool                      `json:"installed"`
	Available         *bool                     `json:"available,omitempty"`
	UnavailableReason string                    `json:"unavailable_reason,omitempty"`
	BuiltIn           bool                      `json:"built_in,omitempty"`
	ManualOverride    bool                      `json:"manual_override,omitempty"`
	Unconfined        bool                      `json:"unconfined,omitempty"`
	UnconfinedWarning string                    `json:"unconfined_warning,omitempty"`
	HelperRuntimeMB   int                       `json:"helper_runtime_mb,omitempty"`
	MCPPreset         *MCPPresetTemplate        `json:"mcp_preset,omitempty"`
	RequiredSecrets   []PluginSecretRequirement `json:"required_secrets"`
	Egress            []string                  `json:"egress"`
	ToolsPreview      []string                  `json:"tools_preview"`
}

type PluginRegistryStatus struct {
	Enabled   bool   `json:"enabled"`
	Reachable bool   `json:"reachable"`
	ErrorHint string `json:"error_hint,omitempty"`
}

type PluginsCatalogResponse struct {
	Installed             InstalledPluginsBundle `json:"installed"`
	Discover              []DiscoverPluginItem   `json:"discover"`
	RegistryStatus        PluginRegistryStatus   `json:"registry_status"`
	GoogleOAuthConfigured bool                   `json:"google_oauth_configured"`
}

type PluginOAuthStartRequest struct {
	PreferPaste bool `json:"prefer_paste,omitempty"`
}

type PluginOAuthStartResponse struct {
	Status          string                    `json:"status"`
	AuthorizeURL    string                    `json:"authorize_url,omitempty"`
	State           string                    `json:"state,omitempty"`
	RedirectURI     string                    `json:"redirect_uri,omitempty"`
	Mode            string                    `json:"mode,omitempty"`
	ExpiresAt       string                    `json:"expires_at,omitempty"`
	RequiredSecrets []PluginSecretRequirement `json:"required_secrets,omitempty"`
}

type PluginOAuthCallbackParams struct {
	State         string
	Code          string
	Issuers       []string
	ProviderError bool
}

type PluginOAuthCompleteRequest struct {
	State       string `json:"state"`
	CallbackURL string `json:"callback_url"`
}

type PluginOAuthCompleteResponse struct {
	PluginID  string `json:"plugin_id"`
	Connected bool   `json:"connected"`
	Reloaded  bool   `json:"reloaded"`
}

type PluginsHubProvider interface {
	PluginsCatalog(ctx context.Context) (PluginsCatalogResponse, error)
	StartPluginOAuth(ctx context.Context, pluginID, callbackURL string) (PluginOAuthStartResponse, error)
	CompletePluginOAuthCallback(ctx context.Context, pluginID string, params PluginOAuthCallbackParams) (bool, error)
	CompletePluginOAuthPaste(ctx context.Context, pluginID, state, callbackURL string) (bool, error)
}

func isPublicPluginOAuthCallbackPath(path, method string) (string, bool) {
	if method != http.MethodGet || !strings.HasPrefix(path, "/v1/app/plugins/") || !strings.HasSuffix(path, "/oauth/callback") {
		return "", false
	}
	middle := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/app/plugins/"), "/oauth/callback")
	if middle == "" || strings.Contains(middle, "/") || !auraagent.ValidPluginID(middle) {
		return "", false
	}
	return middle, true
}

func (h *Handler) routePluginsHub(w http.ResponseWriter, r *http.Request, rest string) {
	if rest == "catalog" && r.Method == http.MethodGet {
		h.handlePluginsCatalog(w, r)
		return
	}
	if r.Method != http.MethodPost {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown plugins endpoint")
		return
	}
	if id, ok := strings.CutSuffix(rest, "/oauth/start"); ok && auraagent.ValidPluginID(id) {
		h.handlePluginOAuthStart(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(rest, "/oauth/complete"); ok && auraagent.ValidPluginID(id) {
		h.handlePluginOAuthComplete(w, r, id)
		return
	}
	writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown plugins endpoint")
}

func (h *Handler) handlePluginsCatalog(w http.ResponseWriter, r *http.Request) {
	if h.pluginsHub == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "plugins hub is unavailable")
		return
	}
	catalog, err := h.pluginsHub.PluginsCatalog(r.Context())
	if err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeOperationFailed, "failed to load plugins catalog")
		return
	}
	normalizePluginsCatalog(&catalog)
	writeJSON(w, http.StatusOK, catalog)
}

func (h *Handler) handlePluginOAuthStart(w http.ResponseWriter, r *http.Request, pluginID string) {
	if h.pluginsHub == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "plugins hub is unavailable")
		return
	}
	var req PluginOAuthStartRequest
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeJSONBody(w, r, &req) {
			return
		}
	}
	callbackURL := ""
	if !req.PreferPaste && h.cfg != nil && strings.TrimSpace(h.cfg.PublicBaseURL) != "" {
		base := strings.TrimRight(strings.TrimSpace(h.cfg.PublicBaseURL), "/")
		callbackURL = base + "/v1/app/plugins/" + pluginID + "/oauth/callback"
	}
	resp, err := h.pluginsHub.StartPluginOAuth(r.Context(), pluginID, callbackURL)
	if err != nil {
		writePluginsHubError(w, err)
		return
	}
	if resp.RequiredSecrets == nil && resp.Status == "credentials_missing" {
		resp.RequiredSecrets = []PluginSecretRequirement{}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handlePluginOAuthCallback(w http.ResponseWriter, r *http.Request, pluginID string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !h.publicLimiter.Allow("pluginoauth:" + remoteAddrIP(r.RemoteAddr)) {
		writePluginOAuthHTML(w, http.StatusTooManyRequests, pluginID, false, "Too many authorization attempts. Close this tab and try again shortly.")
		return
	}
	if h.pluginsHub == nil {
		writePluginOAuthHTML(w, http.StatusServiceUnavailable, pluginID, false, "Aura plugins service is unavailable.")
		return
	}
	query := r.URL.Query()
	params := PluginOAuthCallbackParams{
		State:         strings.TrimSpace(query.Get("state")),
		Code:          strings.TrimSpace(query.Get("code")),
		Issuers:       slices.Clone(query["iss"]),
		ProviderError: strings.TrimSpace(query.Get("error")) != "",
	}
	if params.State == "" {
		writePluginOAuthHTML(w, http.StatusBadRequest, pluginID, false, "Authorization callback is missing required state.")
		return
	}
	if _, err := h.pluginsHub.CompletePluginOAuthCallback(r.Context(), pluginID, params); err != nil {
		writePluginOAuthHTML(w, http.StatusBadRequest, pluginID, false, "Authorization could not be completed. Return to Aura and try connecting again.")
		return
	}
	writePluginOAuthHTML(w, http.StatusOK, pluginID, true, "Connected! You can close this window and return to Aura.")
}

func (h *Handler) handlePluginOAuthComplete(w http.ResponseWriter, r *http.Request, pluginID string) {
	if h.pluginsHub == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "plugins hub is unavailable")
		return
	}
	var req PluginOAuthCompleteRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.State) == "" || strings.TrimSpace(req.CallbackURL) == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "state and callback_url are required")
		return
	}
	reloaded, err := h.pluginsHub.CompletePluginOAuthPaste(r.Context(), pluginID, req.State, req.CallbackURL)
	if err != nil {
		writePluginsHubError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, PluginOAuthCompleteResponse{
		PluginID:  pluginID,
		Connected: true,
		Reloaded:  reloaded,
	})
}

func writePluginsHubError(w http.ResponseWriter, err error) {
	switch {
	case fault.HasCode(err, ErrorCodeNotFound):
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, err.Error())
	case fault.HasCode(err, ErrorCodeOAuthStateInvalid):
		writeAppError(w, http.StatusBadRequest, ErrorCodeOAuthStateInvalid, err.Error())
	case fault.HasCode(err, ErrorCodeOAuthStateExpired):
		writeAppError(w, http.StatusGone, ErrorCodeOAuthStateExpired, err.Error())
	case fault.HasCode(err, ErrorCodeOAuthAccountChanged):
		writeAppError(w, http.StatusForbidden, ErrorCodeOAuthAccountChanged, err.Error())
	case fault.HasCode(err, ErrorCodeOAuthIssuerChanged):
		writeAppError(w, http.StatusConflict, ErrorCodeOAuthIssuerChanged, err.Error())
	case fault.HasCode(err, ErrorCodeAppUnavailable):
		writeAppError(w, http.StatusUnprocessableEntity, ErrorCodeAppUnavailable, err.Error())
	case fault.HasCode(err, ErrorCodeAuraStopped):
		writeAppError(w, http.StatusLocked, ErrorCodeAuraStopped, err.Error())
	case fault.HasCode(err, ErrorCodeConnectionFailed):
		writeAppError(w, http.StatusBadGateway, ErrorCodeConnectionFailed, err.Error())
	case fault.HasCode(err, ErrorCodeInvalidArgument):
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
	case fault.HasCode(err, ErrorCodeConflict):
		writeAppError(w, http.StatusConflict, ErrorCodeConflict, err.Error())
	case fault.HasCode(err, ErrorCodeRateLimited):
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, err.Error())
	case fault.HasCode(err, ErrorCodeUnavailable):
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, err.Error())
	default:
		writeAppError(w, http.StatusBadRequest, ErrorCodeOperationFailed, safePluginOAuthMessage(err.Error()))
	}
}

func safePluginOAuthMessage(msg string) string {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return "plugin authorization failed"
	}
	if len(trimmed) > pluginOAuthCallbackMaxErrorBytes {
		return trimmed[:pluginOAuthCallbackMaxErrorBytes]
	}
	return trimmed
}

func writePluginOAuthHTML(w http.ResponseWriter, status int, pluginID string, ok bool, message string) {
	nonceBytes := make([]byte, 16)
	_, _ = rand.Read(nonceBytes)
	nonce := hex.EncodeToString(nonceBytes)
	payload, err := json.Marshal(map[string]any{
		"type":      "aura-plugin-oauth-complete",
		"plugin_id": pluginID,
		"ok":        ok,
	})
	if err != nil {
		payload = []byte(`{"type":"aura-plugin-oauth-complete","ok":false}`)
	}
	title := "Aura Plugin Connected"
	if !ok {
		title = "Aura Plugin Authorization Failed"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'nonce-"+nonce+"'")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>"+html.EscapeString(title)+"</title><style>body{font-family:system-ui,-apple-system,sans-serif;background:#111113;color:#f5f5f7;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;padding:24px}main{max-width:420px;background:#1c1c1f;border:1px solid #2e2e33;border-radius:14px;padding:24px;text-align:center}h1{font-size:18px;margin:0 0 8px}p{font-size:14px;color:#b4b4bc;margin:0}</style></head><body><main><h1>"+html.EscapeString(title)+"</h1><p>"+html.EscapeString(message)+"</p></main><script nonce=\""+nonce+"\">try{if(window.opener&&window.location.origin){window.opener.postMessage("+string(payload)+",window.location.origin);}}catch(_){}if("+boolJS(ok)+"){window.setTimeout(function(){window.close();},600);}</script></body></html>")
}

func boolJS(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func normalizePluginsCatalog(catalog *PluginsCatalogResponse) {
	if catalog == nil {
		return
	}
	if catalog.Installed.Plugins == nil {
		catalog.Installed.Plugins = []InstalledPluginItem{}
	}
	for i := range catalog.Installed.Plugins {
		item := &catalog.Installed.Plugins[i]
		if item.RequiredSecrets == nil {
			item.RequiredSecrets = []PluginSecretRequirement{}
		}
		if item.Egress == nil {
			item.Egress = []string{}
		}
		if item.Tools == nil {
			item.Tools = []PluginToolSummary{}
		}
		if item.EnabledPersonas == nil {
			item.EnabledPersonas = []string{}
		}
	}
	slices.SortFunc(catalog.Installed.Plugins, func(a, b InstalledPluginItem) int {
		return cmp.Or(
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			strings.Compare(a.ID, b.ID),
		)
	})
	if catalog.Installed.MCPServers == nil {
		catalog.Installed.MCPServers = []InstalledMCPServerItem{}
	}
	for i := range catalog.Installed.MCPServers {
		item := &catalog.Installed.MCPServers[i]
		if item.Tools == nil {
			item.Tools = []string{}
		}
		if item.EnabledPersonas == nil {
			item.EnabledPersonas = []string{}
		}
	}
	slices.SortFunc(catalog.Installed.MCPServers, func(a, b InstalledMCPServerItem) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	if catalog.Installed.Skills == nil {
		catalog.Installed.Skills = []InstalledSkillItem{}
	}
	slices.SortFunc(catalog.Installed.Skills, func(a, b InstalledSkillItem) int {
		return cmp.Or(
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			strings.Compare(a.ID, b.ID),
		)
	})
	if catalog.Discover == nil {
		catalog.Discover = []DiscoverPluginItem{}
	}
	for i := range catalog.Discover {
		item := &catalog.Discover[i]
		if item.RequiredSecrets == nil {
			item.RequiredSecrets = []PluginSecretRequirement{}
		}
		if item.Egress == nil {
			item.Egress = []string{}
		}
		if item.ToolsPreview == nil {
			item.ToolsPreview = []string{}
		}
	}
	slices.SortFunc(catalog.Discover, func(a, b DiscoverPluginItem) int {
		return cmp.Or(
			cmp.Compare(discoverCategoryRank(a.Category), discoverCategoryRank(b.Category)),
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			strings.Compare(a.ID, b.ID),
		)
	})
}

func discoverCategoryRank(category string) int {
	switch category {
	case "google_workspace":
		return 1
	case "developer_tools":
		return 2
	case "personal_standards":
		return 3
	case "curated_mcp":
		return 4
	case "skills":
		return 5
	default:
		return 9
	}
}

func FormatOAuthExpiry(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
