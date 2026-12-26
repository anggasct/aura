package appchannel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	appsConnectOpID          = "apps.connect"
	appsLookStdioOpID        = "apps.look.stdio"
	appsOAuthAccountChangeOp = "apps.oauth.account_change"

	appsIdempotencyTTL       = 15 * time.Minute
	appsIdempotencyMaxKeys   = 512
	appsIdempotencyMaxKeyLen = 128
)

type OAuthClientMetadataDocument struct {
	ClientID                string   `json:"client_id"`
	ClientName              string   `json:"client_name"`
	ClientURI               string   `json:"client_uri,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

type AppHostPosture struct {
	OS                   string `json:"os"`
	Arch                 string `json:"arch"`
	LinuxSandbox         bool   `json:"linux_sandbox"`
	BrowserLinux         bool   `json:"browser_linux"`
	ManagedNodeSupported bool   `json:"managed_node_supported"`
}

type AppStateView struct {
	AppID               string   `json:"app_id"`
	State               string   `json:"state"`
	ReasonCode          string   `json:"reason_code,omitempty"`
	AccountLabel        string   `json:"account_label,omitempty"`
	GrantStatus         string   `json:"grant_status,omitempty"`
	GrantedScopes       []string `json:"granted_scopes"`
	MissingScopes       []string `json:"missing_scopes,omitempty"`
	DisabledFunctions   []string `json:"disabled_functions,omitempty"`
	TestModeSuspected   bool     `json:"test_mode_suspected,omitempty"`
	ConsecutiveFailures int      `json:"consecutive_failures,omitempty"`
	NextRetryAt         string   `json:"next_retry_at,omitempty"`
	LastErrorText       string   `json:"last_error_text,omitempty"`
	Since               string   `json:"since,omitempty"`
}

type AppSummaryView struct {
	ID                string                    `json:"id"`
	Kind              string                    `json:"kind"`
	Name              string                    `json:"name"`
	Description       string                    `json:"description"`
	Category          string                    `json:"category"`
	CategoryLabel     string                    `json:"category_label"`
	IconKey           string                    `json:"icon_key"`
	AuthKind          string                    `json:"auth_kind"`
	Installed         bool                      `json:"installed"`
	BuiltIn           bool                      `json:"built_in"`
	ManualOverride    bool                      `json:"manual_override"`
	Available         bool                      `json:"available"`
	UnavailableReason string                    `json:"unavailable_reason,omitempty"`
	State             string                    `json:"state"`
	AccountLabel      string                    `json:"account_label,omitempty"`
	EgressHosts       []string                  `json:"egress_hosts"`
	RequiredSecrets   []PluginSecretRequirement `json:"required_secrets"`
	EnabledPersonas   []string                  `json:"enabled_personas"`
	ToolsPreview      []string                  `json:"tools_preview"`
}

type AppPresetView struct {
	ID                  string                    `json:"id"`
	Name                string                    `json:"name"`
	Description         string                    `json:"description"`
	Category            string                    `json:"category"`
	CategoryLabel       string                    `json:"category_label"`
	IconKey             string                    `json:"icon_key"`
	Transport           string                    `json:"transport"`
	AuthKind            string                    `json:"auth_kind"`
	URL                 string                    `json:"url,omitempty"`
	Installed           bool                      `json:"installed"`
	Available           bool                      `json:"available"`
	UnavailableReason   string                    `json:"unavailable_reason,omitempty"`
	RequiresManagedNode bool                      `json:"requires_managed_node"`
	HelperRuntimeMB     int                       `json:"helper_runtime_mb,omitempty"`
	Unconfined          bool                      `json:"unconfined"`
	UnconfinedWarning   string                    `json:"unconfined_warning,omitempty"`
	EgressHosts         []string                  `json:"egress_hosts"`
	Secrets             []MCPPresetEnvPlaceholder `json:"secrets"`
	ToolsPreview        []string                  `json:"tools_preview"`
}

type AppRegistrySourceView struct {
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Reachable bool   `json:"reachable"`
	ErrorHint string `json:"error_hint,omitempty"`
}

type AppsListResponse struct {
	Apps            []AppSummaryView        `json:"apps"`
	Presets         []AppPresetView         `json:"presets"`
	RegistrySources []AppRegistrySourceView `json:"registry_sources"`
	Host            AppHostPosture          `json:"host"`
}

type AppFunctionView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Tier        string `json:"tier"`
	Enabled     bool   `json:"enabled"`
	DisabledBy  string `json:"disabled_by,omitempty"`
}

type AppPersonaAccessView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

type AppUseSummaryView struct {
	LastUsedAt     string   `json:"last_used_at,omitempty"`
	TotalUses30d   int      `json:"total_uses_30d"`
	UsedByPrograms []string `json:"used_by_programs"`
}

type AppTechnicalDetailsView struct {
	Version        string `json:"version,omitempty"`
	Digest         string `json:"digest,omitempty"`
	Transport      string `json:"transport,omitempty"`
	URL            string `json:"url,omitempty"`
	BuiltIn        bool   `json:"built_in"`
	ManualOverride bool   `json:"manual_override"`
	BaseURL        string `json:"base_url,omitempty"`
	PinnedHost     string `json:"pinned_egress_host,omitempty"`
	ProviderPreset string `json:"provider_preset,omitempty"`
}

type AppDetailResponse struct {
	App         AppSummaryView          `json:"app"`
	State       AppStateView            `json:"state"`
	Functions   []AppFunctionView       `json:"functions"`
	Personas    []AppPersonaAccessView  `json:"personas"`
	Usage       AppUseSummaryView       `json:"usage"`
	EgressHosts []string                `json:"egress_hosts"`
	Technical   AppTechnicalDetailsView `json:"technical"`
}

type AppDAVConfigInput struct {
	ProviderPreset string `json:"provider_preset,omitempty"`
	BaseURL        string `json:"base_url,omitempty"`
	PinnedHost     string `json:"pinned_egress_host,omitempty"`
	Username       string `json:"username,omitempty"`
	Password       string `json:"password,omitempty"`
}

type AppCustomMCPInput struct {
	Name              string            `json:"name"`
	Transport         string            `json:"transport"`
	URL               string            `json:"url,omitempty"`
	Command           string            `json:"command,omitempty"`
	Args              []string          `json:"args,omitempty"`
	WorkingDir        string            `json:"working_dir,omitempty"`
	Environment       map[string]string `json:"environment,omitempty"`
	Unconfined        bool              `json:"unconfined,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"`
	AllowRedirects    *bool             `json:"allow_redirects,omitempty"`
	AllowUI           bool              `json:"allow_ui,omitempty"`
	CompatibilityAck  bool              `json:"compatibility_ack,omitempty"`
	ClientMetadataURL string            `json:"client_metadata_url,omitempty"`
}

type AppConnectRequest struct {
	AppID           string                       `json:"app_id"`
	Kind            string                       `json:"kind"`
	PresetID        string                       `json:"preset_id,omitempty"`
	CustomMCP       *AppCustomMCPInput           `json:"custom_mcp,omitempty"`
	CalDAVConfig    *AppDAVConfigInput           `json:"caldav_config,omitempty"`
	Credentials     map[string]string            `json:"credentials,omitempty"`
	InitialRules    map[string]string            `json:"initial_rules,omitempty"`
	EnablePersonas  []string                     `json:"enable_personas,omitempty"`
	InstallRuntime  bool                         `json:"install_runtime,omitempty"`
	UseBuiltIn      bool                         `json:"use_builtin,omitempty"`
	UnlockProof     *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
	RequestedScopes []string                     `json:"requested_scopes,omitempty"`
}

type AppOAuthStartRequest struct {
	RequestedScopes []string `json:"requested_scopes,omitempty"`
	Mode            string   `json:"mode,omitempty"`
}

type AppOAuthStartResponse struct {
	Status          string                    `json:"status"`
	AuthorizeURL    string                    `json:"authorize_url,omitempty"`
	State           string                    `json:"state,omitempty"`
	ExpiresAt       string                    `json:"expires_at,omitempty"`
	RedirectURI     string                    `json:"redirect_uri,omitempty"`
	Mode            string                    `json:"mode,omitempty"`
	RequiredSecrets []PluginSecretRequirement `json:"required_secrets,omitempty"`
}

type AppOAuthCompleteRequest struct {
	State       string                       `json:"state"`
	CallbackURL string                       `json:"callback_url"`
	UnlockProof *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type AppOAuthCompleteResponse struct {
	State             AppStateView `json:"state"`
	AccountLabel      string       `json:"account_label,omitempty"`
	GrantStatus       string       `json:"grant_status"`
	GrantedScopes     []string     `json:"granted_scopes"`
	MissingScopes     []string     `json:"missing_scopes"`
	DisabledFunctions []string     `json:"disabled_functions"`
}

type AppConnectResponse struct {
	App        AppSummaryView         `json:"app"`
	OAuthStart *AppOAuthStartResponse `json:"oauth_start,omitempty"`
	State      AppStateView           `json:"state"`
}

type AppLookRequest struct {
	Transport   string                       `json:"transport"`
	URL         string                       `json:"url,omitempty"`
	Command     string                       `json:"command,omitempty"`
	Args        []string                     `json:"args,omitempty"`
	WorkingDir  string                       `json:"working_dir,omitempty"`
	Unconfined  bool                         `json:"unconfined,omitempty"`
	Headers     map[string]string            `json:"headers,omitempty"`
	UnlockProof *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type AppProbedFunction struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"read_only"`
}

type AppLookOAuthDiscovery struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint,omitempty"`
	ScopesSupported       []string `json:"scopes_supported,omitempty"`
}

type AppLookResponse struct {
	Reachable       bool                   `json:"reachable"`
	AuthKind        string                 `json:"auth_kind"`
	Functions       []AppProbedFunction    `json:"functions"`
	OAuthDiscovered *AppLookOAuthDiscovery `json:"oauth_discovered,omitempty"`
}

type AppsProvider interface {
	ListApps(ctx context.Context) (AppsListResponse, error)
	GetApp(ctx context.Context, appID string) (AppDetailResponse, error)
	ConnectApp(ctx context.Context, req *AppConnectRequest, callbackBaseURL string) (AppConnectResponse, error)
	IsAppConnected(ctx context.Context, appID string) bool
	StartAppOAuth(ctx context.Context, appID, callbackURL string, req *AppOAuthStartRequest) (AppOAuthStartResponse, error)
	ResolveOAuthCallbackApp(ctx context.Context, state string) (string, error)
	CompleteAppOAuthCallback(ctx context.Context, appID string, params PluginOAuthCallbackParams) (AppOAuthCompleteResponse, error)
	CompleteAppOAuthPaste(ctx context.Context, appID string, req *AppOAuthCompleteRequest, allowAccountChange bool) (AppOAuthCompleteResponse, error)
	LookApp(ctx context.Context, req *AppLookRequest) (AppLookResponse, error)
	ClientMetadata(ctx context.Context) (OAuthClientMetadataDocument, error)
}

type cachedIdempotentResp struct {
	requestDigest string
	status        int
	body          []byte
	expiresAt     time.Time
}

type appsIdempotencyCache struct {
	mu      sync.Mutex
	entries map[string]cachedIdempotentResp
}

func newAppsIdempotencyCache() *appsIdempotencyCache {
	return &appsIdempotencyCache{entries: make(map[string]cachedIdempotentResp)}
}

func validIdempotencyKeyHeader(raw string) bool {
	if raw == "" {
		return true
	}
	if len(raw) > appsIdempotencyMaxKeyLen {
		return false
	}
	for i := range len(raw) {
		b := raw[i]
		if b < 0x21 || b > 0x7e {
			return false
		}
	}
	return true
}

func (c *appsIdempotencyCache) lookup(key, digest string, now time.Time) (status int, body []byte, hit, conflict bool) {
	if c == nil || key == "" {
		return 0, nil, false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if !now.Before(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	entry, ok := c.entries[key]
	if !ok {
		return 0, nil, false, false
	}
	if entry.requestDigest != digest {
		return 0, nil, false, true
	}
	return entry.status, slices.Clone(entry.body), true, false
}

func (c *appsIdempotencyCache) store(key, digest string, status int, body []byte, now time.Time) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= appsIdempotencyMaxKeys {
		for k, e := range c.entries {
			if !now.Before(e.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= appsIdempotencyMaxKeys {
			for k := range c.entries {
				delete(c.entries, k)
				break
			}
		}
	}
	c.entries[key] = cachedIdempotentResp{
		requestDigest: digest,
		status:        status,
		body:          slices.Clone(body),
		expiresAt:     now.Add(appsIdempotencyTTL),
	}
}

func canonicalSHA256(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	var normalized any
	if err := json.Unmarshal(raw, &normalized); err == nil {
		if canon, mErr := json.Marshal(normalized); mErr == nil {
			raw = canon
		}
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func isPublicAppOAuthCallbackPath(path, method string) (string, bool) {
	if method != http.MethodGet || !strings.HasPrefix(path, "/v1/app/apps/") || !strings.HasSuffix(path, "/oauth/callback") {
		return "", false
	}
	middle := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/app/apps/"), "/oauth/callback")
	if middle == "" || strings.Contains(middle, "/") {
		return "", false
	}
	return middle, true
}

func (h *Handler) handleOAuthClientMetadata(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.apps == nil {
		base := ""
		if h.cfg != nil {
			base = strings.TrimRight(strings.TrimSpace(h.cfg.PublicBaseURL), "/")
		}
		doc := OAuthClientMetadataDocument{
			ClientID:                base + "/v1/app/oauth/client-metadata.json",
			ClientName:              "Aura",
			ClientURI:               base,
			RedirectURIs:            []string{"http://127.0.0.1/callback"},
			GrantTypes:              []string{"authorization_code", "refresh_token"},
			ResponseTypes:           []string{"code"},
			TokenEndpointAuthMethod: "none",
		}
		if base != "" {
			doc.RedirectURIs = append([]string{base + "/v1/app/apps/oauth/callback"}, doc.RedirectURIs...)
		}
		writeJSON(w, http.StatusOK, doc)
		return
	}
	doc, err := h.apps.ClientMetadata(r.Context())
	if err != nil {
		writePluginsHubError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (h *Handler) requireNotHalted(w http.ResponseWriter, r *http.Request) bool {
	if h.ownerHaltGate == nil {
		return true
	}
	halted, err := h.ownerHaltGate.IsHalted(r.Context(), principal.OwnerID)
	if err != nil || halted {
		writeAppError(w, http.StatusLocked, ErrorCodeAuraStopped, "Aura is stopped right now. Resume Aura before changing apps.")
		return false
	}
	return true
}

func (h *Handler) handleAppOAuthCallbackUnified(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !h.publicLimiter.Allow("appoauth:" + remoteAddrIP(r.RemoteAddr)) {
		writePluginOAuthHTML(w, http.StatusTooManyRequests, "", false, "Too many sign-in attempts. Close this tab and try again shortly.")
		return
	}
	if h.apps == nil {
		writePluginOAuthHTML(w, http.StatusServiceUnavailable, "", false, "Aura apps service is unavailable.")
		return
	}
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if state == "" {
		writePluginOAuthHTML(w, http.StatusBadRequest, "", false, "Sign-in callback is missing its state.")
		return
	}
	appID, err := h.apps.ResolveOAuthCallbackApp(r.Context(), state)
	if err != nil || strings.TrimSpace(appID) == "" {
		writePluginOAuthHTML(w, http.StatusBadRequest, "", false, "Sign-in state is invalid or expired. Return to Aura and start again.")
		return
	}
	h.handleAppOAuthCallback(w, r, appID)
}

func (h *Handler) handleAppOAuthCallback(w http.ResponseWriter, r *http.Request, appID string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !h.publicLimiter.Allow("appoauth:" + remoteAddrIP(r.RemoteAddr)) {
		writePluginOAuthHTML(w, http.StatusTooManyRequests, appID, false, "Too many sign-in attempts. Close this tab and try again shortly.")
		return
	}
	if h.apps == nil {
		writePluginOAuthHTML(w, http.StatusServiceUnavailable, appID, false, "Aura apps service is unavailable.")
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
		writePluginOAuthHTML(w, http.StatusBadRequest, appID, false, "Sign-in callback is missing its state.")
		return
	}
	if _, err := h.apps.CompleteAppOAuthCallback(r.Context(), appID, params); err != nil {
		writePluginOAuthHTML(w, http.StatusBadRequest, appID, false, "Sign-in could not be completed. Return to Aura and try connecting again.")
		return
	}
	writePluginOAuthHTML(w, http.StatusOK, appID, true, "Connected! You can close this window and return to Aura.")
}

func (h *Handler) routeApps(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	switch {
	case rest == "" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleAppsList(w, r)
	case rest == "connect" && r.Method == http.MethodPost:
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.handleAppsConnect(w, r, dev)
	case rest == "look" && r.Method == http.MethodPost:
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
		h.handleAppsLook(w, r, dev)
	case r.Method == http.MethodPost && strings.HasSuffix(rest, "/oauth/start"):
		id := strings.TrimSuffix(rest, "/oauth/start")
		if id == "" || strings.Contains(id, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown apps endpoint")
			return
		}
		h.handleAppOAuthStart(w, r, dev, id)
	case r.Method == http.MethodPost && strings.HasSuffix(rest, "/oauth/complete"):
		id := strings.TrimSuffix(rest, "/oauth/complete")
		if id == "" || strings.Contains(id, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown apps endpoint")
			return
		}
		h.handleAppOAuthComplete(w, r, dev, id)
	case r.Method == http.MethodGet && rest != "" && !strings.Contains(rest, "/"):
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleAppsGet(w, r, rest)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "unknown apps endpoint")
	}
}

func (h *Handler) handleAppsList(w http.ResponseWriter, r *http.Request) {
	if h.apps == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "apps service is unavailable")
		return
	}
	resp, err := h.apps.ListApps(r.Context())
	if err != nil {
		writePluginsHubError(w, err)
		return
	}
	if resp.Apps == nil {
		resp.Apps = []AppSummaryView{}
	}
	if resp.Presets == nil {
		resp.Presets = []AppPresetView{}
	}
	if resp.RegistrySources == nil {
		resp.RegistrySources = []AppRegistrySourceView{}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleAppsGet(w http.ResponseWriter, r *http.Request, appID string) {
	if h.apps == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "apps service is unavailable")
		return
	}
	resp, err := h.apps.GetApp(r.Context(), appID)
	if err != nil {
		writePluginsHubError(w, err)
		return
	}
	if resp.Functions == nil {
		resp.Functions = []AppFunctionView{}
	}
	if resp.Personas == nil {
		resp.Personas = []AppPersonaAccessView{}
	}
	if resp.EgressHosts == nil {
		resp.EgressHosts = []string{}
	}
	if resp.State.GrantedScopes == nil {
		resp.State.GrantedScopes = []string{}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) checkAppsIdempotency(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, digest string) (cacheKey string, done bool) {
	rawKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if rawKey == "" {
		return "", false
	}
	if !validIdempotencyKeyHeader(rawKey) {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "Idempotency-Key must be at most 128 printable ASCII characters")
		return "", true
	}
	cacheKey = dev.ID + "\x00" + r.Method + "\x00" + r.URL.Path + "\x00" + rawKey
	if status, body, hit, conflict := h.appsIdempotency.lookup(cacheKey, digest, h.nowUTC()); hit {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write(body)
		return cacheKey, true
	} else if conflict {
		writeAppError(w, http.StatusConflict, ErrorCodeConflict, "Idempotency-Key was already used with a different request")
		return cacheKey, true
	}
	return cacheKey, false
}

func (h *Handler) writeAppsIdempotentJSON(w http.ResponseWriter, cacheKey, digest string, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeOperationFailed, "failed to encode response")
		return
	}
	if cacheKey != "" {
		h.appsIdempotency.store(cacheKey, digest, http.StatusOK, encoded, h.nowUTC())
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(encoded)
}

func AppsConnectDigest(req *AppConnectRequest) string {
	copyReq := *req
	copyReq.UnlockProof = nil
	return canonicalSHA256(&copyReq)
}

func AppsLookStdioDigest(req *AppLookRequest) string {
	return canonicalSHA256(struct {
		Transport  string   `json:"transport"`
		Command    string   `json:"command"`
		Args       []string `json:"args"`
		WorkingDir string   `json:"working_dir"`
		Unconfined bool     `json:"unconfined"`
	}{
		Transport:  strings.TrimSpace(req.Transport),
		Command:    strings.TrimSpace(req.Command),
		Args:       slices.Clone(req.Args),
		WorkingDir: strings.TrimSpace(req.WorkingDir),
		Unconfined: req.Unconfined,
	})
}

func (h *Handler) handleAppsConnect(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !h.requireNotHalted(w, r) {
		return
	}
	if h.apps == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "apps service is unavailable")
		return
	}
	var req AppConnectRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.AppID) == "" && strings.TrimSpace(req.PresetID) == "" && req.CustomMCP == nil {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "app_id, preset_id, or custom_mcp is required")
		return
	}
	digest := AppsConnectDigest(&req)
	cacheKey, done := h.checkAppsIdempotency(w, r, dev, digest)
	if done {
		return
	}
	if req.UnlockProof == nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "connecting an app requires hardware confirmation")
		return
	}
	if !requireCap(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	if err := h.store.VerifyAndConsumeOperationUnlock(r.Context(), &appdevice.OperationUnlockRequest{
		OperationID:   appsConnectOpID,
		DeviceID:      dev.ID,
		RequestDigest: digest,
		PreviewDigest: digest,
		Proof:         req.UnlockProof,
	}); err != nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used")
		return
	}
	callbackBase := ""
	if h.cfg != nil && strings.TrimSpace(h.cfg.PublicBaseURL) != "" {
		callbackBase = strings.TrimRight(strings.TrimSpace(h.cfg.PublicBaseURL), "/")
	}
	resp, err := h.apps.ConnectApp(r.Context(), &req, callbackBase)
	if err != nil {
		writePluginsHubError(w, err)
		return
	}
	if resp.State.GrantedScopes == nil {
		resp.State.GrantedScopes = []string{}
	}
	h.writeAppsIdempotentJSON(w, cacheKey, digest, resp)
}

func (h *Handler) handleAppsLook(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !h.requireNotHalted(w, r) {
		return
	}
	if h.apps == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "apps service is unavailable")
		return
	}
	var req AppLookRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	transport := strings.TrimSpace(req.Transport)
	if transport == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "transport is required")
		return
	}
	digest := AppsLookStdioDigest(&req)
	if transport != "stdio" {
		copyReq := req
		copyReq.UnlockProof = nil
		digest = canonicalSHA256(&copyReq)
	}
	cacheKey, done := h.checkAppsIdempotency(w, r, dev, digest)
	if done {
		return
	}
	if transport == "stdio" {
		if strings.TrimSpace(req.Command) == "" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "command is required for stdio")
			return
		}
		if req.UnlockProof == nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "checking a local program requires hardware confirmation")
			return
		}
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		if h.store == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
			return
		}
		if err := h.store.VerifyAndConsumeOperationUnlock(r.Context(), &appdevice.OperationUnlockRequest{
			OperationID:   appsLookStdioOpID,
			DeviceID:      dev.ID,
			RequestDigest: digest,
			PreviewDigest: digest,
			Proof:         req.UnlockProof,
		}); err != nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used")
			return
		}
	}
	resp, err := h.apps.LookApp(r.Context(), &req)
	if err != nil {
		writePluginsHubError(w, err)
		return
	}
	if resp.Functions == nil {
		resp.Functions = []AppProbedFunction{}
	}
	h.writeAppsIdempotentJSON(w, cacheKey, digest, resp)
}

func (h *Handler) handleAppOAuthStart(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, appID string) {
	if !h.requireNotHalted(w, r) {
		return
	}
	if h.apps == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "apps service is unavailable")
		return
	}
	if h.apps.IsAppConnected(r.Context(), appID) {
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
	} else {
		if !requireOwnerConfigAdmin(w, dev) {
			return
		}
	}
	var req AppOAuthStartRequest
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeJSONBody(w, r, &req) {
			return
		}
	}
	digest := canonicalSHA256(struct {
		AppID string               `json:"app_id"`
		Req   AppOAuthStartRequest `json:"req"`
	}{AppID: appID, Req: req})
	cacheKey, done := h.checkAppsIdempotency(w, r, dev, digest)
	if done {
		return
	}
	callbackURL := ""
	if req.Mode != "paste" && h.cfg != nil && strings.TrimSpace(h.cfg.PublicBaseURL) != "" {
		base := strings.TrimRight(strings.TrimSpace(h.cfg.PublicBaseURL), "/")
		callbackURL = base + "/v1/app/apps/oauth/callback"
	}
	resp, err := h.apps.StartAppOAuth(r.Context(), appID, callbackURL, &req)
	if err != nil {
		writePluginsHubError(w, err)
		return
	}
	h.writeAppsIdempotentJSON(w, cacheKey, digest, resp)
}

func (h *Handler) handleAppOAuthComplete(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, appID string) {
	if !h.requireNotHalted(w, r) {
		return
	}
	if h.apps == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "apps service is unavailable")
		return
	}
	if !requireCap(w, dev, appdevice.CapabilityChat) {
		return
	}
	var req AppOAuthCompleteRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.State) == "" || strings.TrimSpace(req.CallbackURL) == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeOAuthStateInvalid, "state and callback_url are required")
		return
	}
	digest := canonicalSHA256(struct {
		AppID string `json:"app_id"`
		State string `json:"state"`
	}{AppID: appID, State: strings.TrimSpace(req.State)})
	cacheKey, done := h.checkAppsIdempotency(w, r, dev, digest)
	if done {
		return
	}
	allowAccountChange := false
	if req.UnlockProof != nil && dev.HasCapability(appdevice.CapabilityConfigAdmin) && dev.HasCapability(appdevice.CapabilityApprovals) && h.store != nil {
		if err := h.store.VerifyAndConsumeOperationUnlock(r.Context(), &appdevice.OperationUnlockRequest{
			OperationID:   appsOAuthAccountChangeOp,
			DeviceID:      dev.ID,
			RequestDigest: digest,
			PreviewDigest: digest,
			Proof:         req.UnlockProof,
		}); err != nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used")
			return
		}
		allowAccountChange = true
	}
	resp, err := h.apps.CompleteAppOAuthPaste(r.Context(), appID, &req, allowAccountChange)
	if err != nil {
		writePluginsHubError(w, err)
		return
	}
	if resp.GrantedScopes == nil {
		resp.GrantedScopes = []string{}
	}
	if resp.MissingScopes == nil {
		resp.MissingScopes = []string{}
	}
	if resp.DisabledFunctions == nil {
		resp.DisabledFunctions = []string{}
	}
	if resp.State.GrantedScopes == nil {
		resp.State.GrantedScopes = []string{}
	}
	h.writeAppsIdempotentJSON(w, cacheKey, digest, resp)
}

func isAppsDirectChallengeOp(opID string) bool {
	return opID == appsConnectOpID || opID == appsLookStdioOpID || opID == appsOAuthAccountChangeOp
}
