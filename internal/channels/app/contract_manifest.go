package appchannel

import (
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/diagnostics"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/selfupdate"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type RESTEndpointContract struct {
	Method         string   `json:"method"`
	Path           string   `json:"path"`
	Auth           string   `json:"auth"`
	RequestFields  []string `json:"request_fields,omitempty"`
	ResponseFields []string `json:"response_fields,omitempty"`
}

type WSFramesContract struct {
	Streams     []string `json:"streams"`
	ServerTypes []string `json:"server_types"`
	ClientTypes []string `json:"client_types"`
}

func jsonStructFields(t reflect.Type) []string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	seen := make(map[string]struct{}, t.NumField())
	collectJSONStructFields(t, seen)
	fields := make([]string, 0, len(seen))
	for name := range seen {
		fields = append(fields, name)
	}
	slices.Sort(fields)
	return fields
}

func collectJSONStructFields(t reflect.Type, seen map[string]struct{}) {
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				collectJSONStructFields(ft, seen)
			}
			continue
		}
		if name == "" {
			name = f.Name
		}
		seen[name] = struct{}{}
	}
}

func fieldsOf[T any]() []string {
	return jsonStructFields(reflect.TypeFor[T]())
}

func sortedFields(fields ...string) []string {
	out := slices.Clone(fields)
	slices.Sort(out)
	return out
}

func ContractRESTEndpoints() []RESTEndpointContract {
	endpoints := []RESTEndpointContract{
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/identity",
			Auth:           "public",
			ResponseFields: fieldsOf[appdevice.IdentityProof](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/pair/redeem",
			Auth:           "public",
			RequestFields:  fieldsOf[pairRedeemRequest](),
			ResponseFields: fieldsOf[pairRedeemResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/pair/status/:request_id",
			Auth:           "public",
			ResponseFields: fieldsOf[appdevice.PairingStatusResult](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/pair/:request_id/cancel",
			Auth:           "public",
			ResponseFields: fieldsOf[appdevice.PairingStatusResult](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/setup/status",
			Auth:           "public",
			ResponseFields: sortedFields("claimed", "setup_required"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/setup/claim",
			Auth:           "setup_token",
			RequestFields:  sortedFields("device_name", "platform", "pubkey_ed25519", "setup_token"),
			ResponseFields: sortedFields("capabilities", "csrf_token", "device_id", "device_token", "owner_id", "role"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/setup/progress",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[SetupProgressResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/setup/finish",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[SetupFinishRequest](),
			ResponseFields: fieldsOf[SetupFinishResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/ai/local",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[AILocalResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/ai/check",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[AICheckRequest](),
			ResponseFields: fieldsOf[AICheckResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/web/login-options",
			Auth:           "public",
			ResponseFields: fieldsOf[webLoginOptionsResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/auth/login/begin",
			Auth:           "public",
			RequestFields:  fieldsOf[webAuthLoginBeginRequest](),
			ResponseFields: fieldsOf[webAuthLoginBeginResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/auth/login/finish",
			Auth:           "public",
			RequestFields:  fieldsOf[webAuthLoginFinishRequest](),
			ResponseFields: fieldsOf[webSessionResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/qr-login/start",
			Auth:           "public",
			RequestFields:  fieldsOf[webQRLoginStartRequest](),
			ResponseFields: fieldsOf[webQRLoginStartResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/web/qr-login/:login_id/inspect",
			Auth:           "owner_approvals",
			ResponseFields: fieldsOf[webQRLoginInspectResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/qr-login/:login_id/approve",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[webQRLoginApproveRequest](),
			ResponseFields: fieldsOf[webQRLoginInspectResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/qr-login/:login_id/reject",
			Auth:           "owner_approvals",
			ResponseFields: fieldsOf[webQRLoginStateResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/qr-login/:login_id/cancel",
			Auth:           "poll_token",
			ResponseFields: fieldsOf[webQRLoginStateResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/web/qr-login/:login_id/status",
			Auth:           "poll_token",
			ResponseFields: fieldsOf[webQRLoginStatusResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/cli-login/redeem",
			Auth:           "public",
			RequestFields:  fieldsOf[webCLILoginRedeemRequest](),
			ResponseFields: fieldsOf[webCLILoginRedeemResponse](),
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/telephony/webhook",
			Auth:   "public",
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/telephony/media",
			Auth:   "public",
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/realtime",
			Auth:   "web_session",
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/pair/code",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[pairCodeRequest](),
			ResponseFields: fieldsOf[pairCodeResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/session",
			Auth:           "web_session",
			RequestFields:  fieldsOf[webSessionExchangeRequest](),
			ResponseFields: fieldsOf[webSessionResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/web/me",
			Auth:           "web_session",
			ResponseFields: fieldsOf[webMeResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/web/draft-key",
			Auth:           "web_session",
			ResponseFields: fieldsOf[webDraftKeyResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/logout",
			Auth:           "web_session",
			ResponseFields: fieldsOf[webLogoutResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/browser-login/challenge",
			Auth:           "web_session",
			ResponseFields: fieldsOf[webBrowserLoginChallengeResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/browser-login/start",
			Auth:           "web_session",
			RequestFields:  fieldsOf[webBrowserLoginStartRequest](),
			ResponseFields: fieldsOf[webBrowserLoginStartResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/browser-login/:login_id/approve",
			Auth:           "web_session",
			RequestFields:  fieldsOf[webBrowserLoginApproveRequest](),
			ResponseFields: fieldsOf[webQRLoginStateResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/web/browser-login/:login_id/reject",
			Auth:           "web_session",
			ResponseFields: fieldsOf[webQRLoginStateResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/web/sessions",
			Auth:           "web_session",
			ResponseFields: fieldsOf[webSessionsListResponse](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/web/sessions",
			Auth:           "web_session",
			ResponseFields: fieldsOf[webSessionsRevokeAllResponse](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/web/sessions/:session_id",
			Auth:           "web_session",
			ResponseFields: fieldsOf[webSessionRevokeResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/auth/rotate",
			Auth:           "web_session",
			ResponseFields: sortedFields("device_id", "device_token", "rotated_at"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/device/push/options",
			Auth:           "owner",
			ResponseFields: fieldsOf[pushOptionsResponse](),
		},
		{
			Method:         http.MethodPut,
			Path:           "/v1/app/device/push",
			Auth:           "owner_notifications",
			RequestFields:  fieldsOf[setDevicePushRequest](),
			ResponseFields: fieldsOf[setDevicePushResponse](),
		},
		{
			Method: http.MethodDelete,
			Path:   "/v1/app/device/push",
			Auth:   "owner_notifications",
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/device/push/ack",
			Auth:          "owner_notifications",
			RequestFields: fieldsOf[pushAckRequest](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/devices/:id/push/test",
			Auth:           "owner",
			ResponseFields: fieldsOf[pushTestResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/home-state",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[homeStateResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/home-things",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[homeThingsResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/home-things/:id",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[homeThingDetailResponse](),
		},
		{
			Method:         http.MethodPatch,
			Path:           "/v1/app/home-things/:id",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[homeThingPatchRequest](),
			ResponseFields: fieldsOf[HomeThingRecord](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/home-rooms/:room_id/choice",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[homeBulkRoomChoiceRequest](),
			ResponseFields: fieldsOf[HomeBulkRoomResult](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/home-things/:id/missing",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[homeThingForgetResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/home-things/:id/do",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[homeThingDoRequest](),
			ResponseFields: fieldsOf[HomeCommandAccepted](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/home-things/:id/check",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[HomeCheckResult](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/home-things/:id/override",
			Auth:           "owner_approvals",
			ResponseFields: fieldsOf[homeThingOverrideClearResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/home-connection/find",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[homeConnectionFindRequest](),
			ResponseFields: fieldsOf[homeConnectionFindResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/home-connection/test",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[homeConnectionTestRequest](),
			ResponseFields: fieldsOf[HomeConnectionTestResult](),
		},
		{
			Method:         http.MethodPut,
			Path:           "/v1/app/home-connection",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[homeConnectionPutRequest](),
			ResponseFields: fieldsOf[HomeConnectResult](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/home-connection",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[homeConnectionDeleteRequest](),
			ResponseFields: fieldsOf[HomeDisconnectResult](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/home-rules",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[homeRulesListResponse](),
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/home-rules",
			Auth:          "owner_config_admin",
			RequestFields: sortedFields("actions", "conditions", "cooldown_seconds", "debounce_seconds", "enabled", "name", "override_cooldown_seconds", "priority", "stop_on_match", "trigger_config", "trigger_kind", "urgent_night_ring"),
		},
		{
			Method:        http.MethodPut,
			Path:          "/v1/app/home-rules/:id",
			Auth:          "owner_config_admin",
			RequestFields: sortedFields("actions", "conditions", "cooldown_seconds", "debounce_seconds", "enabled", "name", "override_cooldown_seconds", "priority", "stop_on_match", "trigger_config", "trigger_kind", "urgent_night_ring"),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/home-rules/:id",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[homeRuleDeleteResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/home-rules/:id/try",
			Auth:           "owner_approvals",
			ResponseFields: fieldsOf[homeRuleTryResponse](),
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/home-rules/:id/resume",
			Auth:   "owner_config_admin",
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/home-rules/draft",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[homeRuleDraftRequest](),
			ResponseFields: fieldsOf[homeRuleDraftResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/home-alerts/:id/ack",
			Auth:           "owner_approvals",
			ResponseFields: fieldsOf[homeAlertAckResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/home-alerts/:id/call-me",
			Auth:           "owner_approvals",
			ResponseFields: fieldsOf[homeAlertCallMeResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/personas",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("default_agent_id", "personas"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/personas/capabilities-catalog",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[PersonaCapabilitiesCatalog](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/oauth/client-metadata.json",
			Auth:           "public",
			ResponseFields: fieldsOf[OAuthClientMetadataDocument](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/apps",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[AppsListResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/apps/:id",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[AppDetailResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/apps/connect",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[AppConnectRequest](),
			ResponseFields: fieldsOf[AppConnectResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/apps/:id/oauth/start",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[AppOAuthStartRequest](),
			ResponseFields: fieldsOf[AppOAuthStartResponse](),
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/apps/oauth/callback",
			Auth:   "public",
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/apps/:id/oauth/callback",
			Auth:   "public",
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/apps/:id/oauth/complete",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[AppOAuthCompleteRequest](),
			ResponseFields: fieldsOf[AppOAuthCompleteResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/apps/look",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[AppLookRequest](),
			ResponseFields: fieldsOf[AppLookResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/plugins/catalog",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[PluginsCatalogResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/plugins/:id/oauth/start",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[PluginOAuthStartRequest](),
			ResponseFields: fieldsOf[PluginOAuthStartResponse](),
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/plugins/:id/oauth/callback",
			Auth:   "public",
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/plugins/:id/oauth/complete",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[PluginOAuthCompleteRequest](),
			ResponseFields: fieldsOf[PluginOAuthCompleteResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/commands",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("commands"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/operations/:operation_id/preview",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[operationPreviewPayload](),
			ResponseFields: fieldsOf[operationPreviewView](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/operations/:operation_id/challenge",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[operationChallengePayload](),
			ResponseFields: fieldsOf[operationChallengeResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/operations/:operation_id",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[operationExecutePayload](),
			ResponseFields: fieldsOf[operationResultView](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/sessions",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("has_more", "next_cursor", "sessions"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/sessions",
			Auth:           "owner_chat",
			RequestFields:  sortedFields("agent_id", "project_id", "title"),
			ResponseFields: sortedFields("session"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/projects",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("general_session_count", "projects"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/projects",
			Auth:           "owner_approvals",
			RequestFields:  sortedFields("color", "default_approval_mode", "default_approval_ttl", "default_model_route", "default_persona_id", "default_sandbox_mode", "folders", "icon", "instructions", "name", "pinned", "preview_digest", "request_digest", "slug", "unlock_proof"),
			ResponseFields: sortedFields("project"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/projects/validate-path",
			Auth:           "owner_approvals",
			RequestFields:  sortedFields("project_id", "read_only", "root_path"),
			ResponseFields: sortedFields("canonical_path", "error_code", "is_git_repo", "preview_digest", "reason", "request_digest", "root_digest_sha256", "sandbox_posture", "suggested_alias", "suggested_name", "suggested_slug", "unlock_challenge", "valid"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/projects/station-grant-challenge",
			Auth:           "owner_approvals",
			RequestFields:  sortedFields("action", "default_approval_mode", "default_approval_ttl", "default_sandbox_mode", "folder_id", "folders", "project_id"),
			ResponseFields: sortedFields("preview_digest", "request_digest", "unlock_challenge"),
		},
		{
			Method:         http.MethodPatch,
			Path:           "/v1/app/projects/:project_id",
			Auth:           "owner_approvals",
			RequestFields:  sortedFields("color", "default_approval_mode", "default_approval_ttl", "default_model_route", "default_persona_id", "default_sandbox_mode", "icon", "instructions", "name", "pinned", "preview_digest", "request_digest", "slug", "unlock_proof"),
			ResponseFields: sortedFields("project"),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/projects/:project_id",
			Auth:           "owner_approvals",
			ResponseFields: sortedFields("deleted", "detached_sessions"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/projects/:project_id/archive",
			Auth:           "owner_approvals",
			RequestFields:  sortedFields("archived"),
			ResponseFields: sortedFields("project"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/projects/:project_id/folders",
			Auth:           "owner_approvals",
			RequestFields:  sortedFields("alias", "device_id", "is_primary", "location", "preview_digest", "read_only", "request_digest", "root_path", "unlock_proof", "workspace_alias"),
			ResponseFields: sortedFields("folder", "project"),
		},
		{
			Method:         http.MethodPatch,
			Path:           "/v1/app/projects/:project_id/folders/:folder_id",
			Auth:           "owner_approvals",
			RequestFields:  sortedFields("alias", "is_primary", "preview_digest", "read_only", "request_digest", "root_path", "sort_order", "unlock_proof"),
			ResponseFields: sortedFields("folder", "project"),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/projects/:project_id/folders/:folder_id",
			Auth:           "owner_approvals",
			ResponseFields: sortedFields("project"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/sessions/:session_id/events",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("events", "has_more_before", "latest_seq", "oldest_seq", "session_id"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/sessions/:session_id/continue",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("parent_session_id", "session_id"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/sessions/:session_id/messages",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[sendMessagePayload](),
			ResponseFields: sortedFields("kind", "session_id", "state", "steer_id", "steered", "turn_id"),
		},
		{
			Method:         http.MethodPatch,
			Path:           "/v1/app/sessions/:session_id/mode",
			Auth:           "owner_chat",
			RequestFields:  sortedFields("mode"),
			ResponseFields: sortedFields("default_mode", "effective_mode", "session_id", "session_override", "updated"),
		},
		{
			Method:         http.MethodPatch,
			Path:           "/v1/app/sessions/:session_id/title",
			Auth:           "owner_chat",
			RequestFields:  sortedFields("title"),
			ResponseFields: sortedFields("session_id", "title", "title_locked", "updated"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/sessions/:session_id/cancel",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("cancelled", "session_id"),
		},
		{
			Method:         http.MethodPatch,
			Path:           "/v1/app/sessions/:session_id",
			Auth:           "owner_chat",
			RequestFields:  sortedFields("approval_mode", "approval_ttl", "cleanup_learned", "learn", "model", "pace", "preview_digest", "project_id", "remove_learned_from_chat", "request_digest", "sandbox_mode", "sandbox_ttl", "skill", "unlock_proof"),
			ResponseFields: fieldsOf[sessionUpdatedPayload](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/sessions/:session_id/turns/:turn_id/used",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[TurnContextUsedResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/memory",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[MemoryPageResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/memory/:id",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[MemoryFactDetailResponse](),
		},
		{
			Method:         http.MethodPut,
			Path:           "/v1/app/memory/:id",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[MemoryChangeRequest](),
			ResponseFields: fieldsOf[MemoryFactItem](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/memory/:id",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[MemoryForgetResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/:id/restore",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[MemoryFactItem](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/:id/reject",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("id", "rejected"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/:id/remove-old-chats",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[MemoryRemoveOldChatsResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/keep/challenge",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[MemoryKeepChallengeRequest](),
			ResponseFields: fieldsOf[operationChallengeResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/keep",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[MemoryKeepRequest](),
			ResponseFields: fieldsOf[MemoryKeepResponse](),
		},
		{
			Method:         http.MethodPut,
			Path:           "/v1/app/memory/about",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[MemoryAboutUpdateRequest](),
			ResponseFields: fieldsOf[MemoryAboutView](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/recall-window",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[MemoryRecallWindowRequest](),
			ResponseFields: fieldsOf[MemoryRecallWindowResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/tidy",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[MemoryTidyResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/erase/challenge",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[MemoryEraseChallengeRequest](),
			ResponseFields: fieldsOf[operationChallengeResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/erase",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[MemoryEraseRequest](),
			ResponseFields: fieldsOf[MemoryEraseResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/memory/collections/:id",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[MemoryCollectionDetail](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/memory/collections/:id",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("collection_id", "deleted"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/collections/:id/files",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[MemoryUploadFilesRequest](),
			ResponseFields: fieldsOf[MemoryUploadFilesResponse](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/memory/collections/:id/files/:source_id",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("deleted", "source_id"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/collections/:id/folders/challenge",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[MemoryFolderChallengeRequest](),
			ResponseFields: fieldsOf[operationChallengeResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/collections/:id/folders",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[MemoryFolderAttachRequest](),
			ResponseFields: fieldsOf[MemoryFolderView](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/memory/collections/:id/folders/:folder_id",
			Auth:           "owner_config_admin",
			ResponseFields: sortedFields("deleted", "folder_id"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/collections/:id/trust/challenge",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[MemoryTrustChallengeRequest](),
			ResponseFields: fieldsOf[operationChallengeResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/collections/:id/trust",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[MemoryTrustRequest](),
			ResponseFields: fieldsOf[MemoryCollectionTrustResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/memory/collections/:id/embed",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[MemoryCollectionEmbedRequest](),
			ResponseFields: fieldsOf[MemoryCollectionEmbedResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/search",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[MemorySearchResponse](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/sessions/:session_id",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("deleted", "deleted_session_ids", "session_id"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/attachments",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("artifact_id", "digest", "filename", "media_type", "size_bytes"),
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/attachments/:artifact_id",
			Auth:   "owner_chat",
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/inbox",
			Auth:           "owner_approvals_or_chat",
			ResponseFields: fieldsOf[InboxListResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/inbox/:kind/:id",
			Auth:           "owner_approvals",
			ResponseFields: fieldsOf[InboxItemResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/inbox/effects/:id/challenge",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[inboxEffectChallengeRequest](),
			ResponseFields: fieldsOf[inboxEffectChallengeResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/inbox/effects/:id/mark",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[inboxEffectMarkRequest](),
			ResponseFields: fieldsOf[inboxEffectMarkResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/approvals",
			Auth:           "owner_approvals",
			ResponseFields: sortedFields("approvals"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/approvals/:token_id",
			Auth:           "owner_approvals",
			ResponseFields: fieldsOf[approvalCardView](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/approvals/:token_id/challenge",
			Auth:           "owner_approvals",
			RequestFields:  sortedFields("action"),
			ResponseFields: fieldsOf[approvalChallengeResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/approvals/:token_id/resolve",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[resolveApprovalPayload](),
			ResponseFields: sortedFields("decision", "degraded", "resolved_at", "token_id"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/clarifications",
			Auth:           "owner_approvals",
			ResponseFields: sortedFields("clarifications"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/clarifications/:token_id",
			Auth:           "owner_approvals",
			ResponseFields: fieldsOf[clarificationView](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/clarifications/:token_id/answer",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[answerClarificationPayload](),
			ResponseFields: sortedFields("resolved", "token_id"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/activity/runs",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("pending_staff_clarifications", "runs"),
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/activity/runs/:kind/:id/trace",
			Auth:   "owner_chat",
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/team/groups",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[TeamGroupsResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/team/groups/:group_id",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[TeamGroup](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/team/tasks/:child_id",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[TeamTaskDetailResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/canvas/panels",
			Auth:           "owner_canvas",
			ResponseFields: sortedFields("panels"),
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/canvas/panels/:panel_id/action",
			Auth:          "owner_canvas",
			RequestFields: fieldsOf[CanvasActionInput](),
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/canvas/panels/:panel_id/interact",
			Auth:          "owner_canvas",
			RequestFields: fieldsOf[CanvasInteractInput](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/canvas/panels/:panel_id",
			Auth:           "owner_canvas",
			ResponseFields: sortedFields("dismissed", "panel_id"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/images",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("images", "next_cursor"),
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/images/:image_id",
			Auth:   "owner_chat",
		},
		{
			Method: http.MethodDelete,
			Path:   "/v1/app/images/:image_id",
			Auth:   "owner_chat",
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/images/:image_id/edit",
			Auth:   "owner_chat",
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/images/:image_id/regenerate",
			Auth:   "owner_chat",
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/purchases",
			Auth:   "owner_approvals",
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/purchases/:order_id",
			Auth:   "owner_approvals",
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/purchases/:order_id/reconcile",
			Auth:   "owner_approvals",
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/reviewer/pause",
			Auth:   "owner_approvals",
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/reviewer/resume/challenge",
			Auth:   "owner_approvals",
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/reviewer/resume",
			Auth:   "owner_approvals",
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/reviewer/rules/:rule_id/undo",
			Auth:          "owner_approvals",
			RequestFields: sortedFields("reason"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/node/targets",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("targets"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/node/capabilities",
			Auth:           "web_session",
			ResponseFields: sortedFields("capabilities", "device_id"),
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/node/capabilities/:capability_id/enable",
			Auth:          "web_session",
			RequestFields: sortedFields("config", "device_id", "policy"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/node/capabilities/:capability_id/disable",
			Auth:           "web_session",
			RequestFields:  sortedFields("device_id"),
			ResponseFields: sortedFields("capability_id", "device_id", "owner_enabled"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/node/audit",
			Auth:           "web_session",
			ResponseFields: sortedFields("entries"),
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/node/artifacts",
			Auth:   "web_session",
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/node/events",
			Auth:           "web_session",
			RequestFields:  sortedFields("events"),
			ResponseFields: sortedFields("results"),
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/node/:device_id/panic",
			Auth:   "owner_approvals",
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/node/:device_id/resume",
			Auth:          "owner_approvals",
			RequestFields: sortedFields("preview_digest", "request_digest", "unlock_proof"),
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/node/:device_id/workspaces/:alias/approve",
			Auth:   "owner_approvals",
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/node/:device_id/workspaces/:alias/disable",
			Auth:   "owner_approvals",
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/meetings/capabilities",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("cloud_llm_provider_name", "cloud_llm_ready", "cloud_llm_retention_days", "cloud_stt_provider_name", "cloud_stt_ready", "cloud_stt_retention_days", "default_duration_seconds", "default_jurisdiction", "enabled", "listeners", "local_llm_model", "local_llm_ready", "local_stt_provider", "local_stt_ready", "max_session_cost_micros", "private_ready"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/meetings/disclosure",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("disclosure_hash", "disclosure_locale", "disclosure_text", "egress_providers", "jurisdiction_mode"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/meetings/upcoming",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("events", "highlight_event"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/meetings/ignore",
			Auth:           "owner_chat",
			RequestFields:  sortedFields("event_ref", "scope", "series_key"),
			ResponseFields: sortedFields("ignored"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/meetings",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("meetings"),
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/meetings",
			Auth:   "owner_chat",
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/meetings/:meeting_id",
			Auth:   "owner_chat",
		},
		{
			Method:        http.MethodPatch,
			Path:          "/v1/app/meetings/:meeting_id",
			Auth:          "owner_chat",
			RequestFields: sortedFields("extend_retention_days", "project_id", "title"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/meetings/:meeting_id/delete-preview",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("cloud_disclaimer", "cloud_providers_used", "draft_count", "linked_memory_items", "meeting_id", "note_item_count", "segment_count", "speaker_count", "title"),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/meetings/:meeting_id",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("cloud_disclaimer", "erased", "meeting_id"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/meetings/:meeting_id/audio-chunks",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("accepted", "chunk_seq", "cost_micros", "segment"),
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/meetings/:meeting_id/heartbeat",
			Auth:   "owner_chat",
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/meetings/:meeting_id/pause",
			Auth:           "owner_chat",
			RequestFields:  sortedFields("reason"),
			ResponseFields: sortedFields("disclosure", "meeting"),
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/meetings/:meeting_id/resume",
			Auth:          "owner_chat",
			RequestFields: sortedFields("disclosure_hash", "reconfirmed"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/meetings/:meeting_id/extend",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("cost_headroom_micros", "cost_micros", "deadline_at", "extension_count", "max_cost_micros", "max_extensions_remaining", "meeting_id"),
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/meetings/:meeting_id/stop",
			Auth:          "owner_chat",
			RequestFields: sortedFields("reason"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/meetings/:meeting_id/objection-disposition",
			Auth:           "owner_chat",
			RequestFields:  sortedFields("disposition"),
			ResponseFields: sortedFields("cloud_disclaimer", "disposition", "meeting_id"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/meetings/:meeting_id/transcript",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("segments"),
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/meetings/:meeting_id/notes/items",
			Auth:          "owner_chat",
			RequestFields: sortedFields("due_date", "kind", "owner_label", "segment_seq", "text", "timestamp_ms"),
		},
		{
			Method:        http.MethodPatch,
			Path:          "/v1/app/meetings/:meeting_id/notes/items/:item_id",
			Auth:          "owner_chat",
			RequestFields: sortedFields("due_date", "expected_revision", "owner_label", "text"),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/meetings/:meeting_id/notes/items/:item_id",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("deleted", "id"),
		},
		{
			Method:        http.MethodPatch,
			Path:          "/v1/app/meetings/:meeting_id/speakers/:label",
			Auth:          "owner_chat",
			RequestFields: sortedFields("display_name", "is_owner"),
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/meetings/:meeting_id/ask",
			Auth:          "owner_chat",
			RequestFields: sortedFields("question"),
		},
		{
			Method:        http.MethodPatch,
			Path:          "/v1/app/meetings/:meeting_id/drafts/:draft_id",
			Auth:          "owner_chat",
			RequestFields: sortedFields("body", "payload", "recipients", "subject", "title"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/meetings/:meeting_id/drafts/:draft_id/send",
			Auth:           "owner_approvals",
			ResponseFields: sortedFields("approval_token_id", "payload_sha256"),
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/meetings/:meeting_id/drafts/:draft_id/apply",
			Auth:   "owner_chat",
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/desktop/astral/profile",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("display_label", "remediation", "transport", "vision_mode", "voice_mode", "zero_gpu_ready"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/desktop/astral/grounder/probe",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[DesktopGrounderProbeRequest](),
			ResponseFields: sortedFields("discovered_models", "egress_zone", "latency_ms", "reachable"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/desktop/nodes",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("nodes"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/desktop/sessions",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("sessions"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/desktop/panic",
			Auth:           "owner_approvals",
			RequestFields:  sortedFields("reason"),
			ResponseFields: sortedFields("aborted_count", "aborted_session_ids"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/desktop/sessions/:session_id/mode",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[DesktopModeRequest](),
			ResponseFields: sortedFields("approval_token_id", "mode", "requested_mode", "session_id", "state"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/desktop/sessions/:session_id/compile-skill",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[DesktopCompileSkillRequest](),
			ResponseFields: sortedFields("already_compiled", "parameterized_inputs", "quarantine_status", "requires_commit_steps", "skill_id", "step_count"),
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/desktop/sessions/:session_id/abort",
			Auth:          "owner_approvals",
			RequestFields: sortedFields("reason"),
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/desktop/sessions/:session_id/pause",
			Auth:   "owner_approvals",
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/desktop/sessions/:session_id/resume",
			Auth:   "owner_approvals",
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/desktop/sessions/:session_id/input",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[DesktopInputRelay](),
			ResponseFields: sortedFields("accepted", "session_id"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/desktop/sessions/:session_id/audit",
			Auth:           "owner_approvals",
			ResponseFields: sortedFields("entries", "session_id"),
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/desktop/nodes/:device_id/policy",
			Auth:          "owner_approvals",
			RequestFields: fieldsOf[DesktopPolicyRequest](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/desktop/nodes/:device_id/revoke",
			Auth:           "owner_approvals",
			ResponseFields: sortedFields("device_id", "revoked"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/avatars/presets",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("presets"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/avatars/profiles",
			Auth:           "owner_chat",
			ResponseFields: sortedFields("profiles"),
		},
		{
			Method: http.MethodPut,
			Path:   "/v1/app/avatars/profiles/:agent_id",
			Auth:   "owner_config_admin",
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/avatars/profiles/:agent_id/stylize-image",
			Auth:   "owner_config_admin",
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/avatars/consents/challenge",
			Auth:   "owner_config_admin",
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/avatars/consents",
			Auth:   "owner_config_admin",
		},
		{
			Method: http.MethodDelete,
			Path:   "/v1/app/avatars/consents/:consent_id",
			Auth:   "owner_config_admin",
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/workspace/tree",
			Auth:   "owner_chat",
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/workspace/file",
			Auth:   "owner_chat",
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/workspace/diff",
			Auth:   "owner_chat",
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/workspace/checkpoints",
			Auth:   "owner_chat",
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/config",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[ConfigDocumentResponse](),
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/config/schema",
			Auth:   "owner_config_admin",
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/config/validate",
			Auth:          "owner_config_admin",
			RequestFields: fieldsOf[ConfigValidateRequest](),
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/config/challenge",
			Auth:          "owner_config_admin",
			RequestFields: fieldsOf[ConfigChallengeRequest](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/config/apply",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[ConfigApplyRequest](),
			ResponseFields: fieldsOf[ConfigApplyResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/config/revisions",
			Auth:           "owner_config_admin",
			ResponseFields: sortedFields("revisions"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/config/rollback",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[ConfigRollbackRequest](),
			ResponseFields: fieldsOf[ConfigApplyResponse](),
		},
		{
			Method: http.MethodGet,
			Path:   "/v1/app/config/export",
			Auth:   "owner_config_admin",
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/config/import",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[ConfigImportRequest](),
			ResponseFields: fieldsOf[ConfigApplyResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/config/test-connection",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[TestConnectionRequest](),
			ResponseFields: fieldsOf[TestConnectionResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/config/discover-models",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[DiscoverModelsRequest](),
			ResponseFields: fieldsOf[DiscoverModelsResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/secrets",
			Auth:           "owner_config_admin",
			ResponseFields: sortedFields("secrets"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/secrets",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[SecretWriteRequest](),
			ResponseFields: fieldsOf[configcontrol.SecretMeta](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/secrets/legacy",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[LegacySecretsResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/secrets/migrate",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[SecretMigrateRequest](),
			ResponseFields: fieldsOf[SecretMigrateResponse](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/secrets/:name",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[SecretDeleteRequest](),
			ResponseFields: sortedFields("deleted", "name"),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/diagnostics/client-errors",
			Auth:           "owner_chat",
			RequestFields:  fieldsOf[DiagnosticsIngestRequest](),
			ResponseFields: fieldsOf[DiagnosticsIngestResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/diagnostics/client-errors",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[DiagnosticsListResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/diagnostics/client-errors/:group_id",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[DiagnosticsDetailResponse](),
		},
		{
			Method:         http.MethodPatch,
			Path:           "/v1/app/diagnostics/client-errors/:group_id",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[DiagnosticsStatusRequest](),
			ResponseFields: fieldsOf[DiagnosticsStatusResponse](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/diagnostics/client-errors/:group_id",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[DiagnosticsDeleteResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/diagnostics/client-errors/:group_id/promote-limitation",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[DiagnosticsPromoteRequest](),
			ResponseFields: fieldsOf[DiagnosticsPromoteResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/system/capabilities",
			Auth:           "web_session",
			ResponseFields: fieldsOf[SystemCapabilitiesResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/system/restart",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[SystemRestartRequest](),
			ResponseFields: fieldsOf[SystemRestartResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/relay/status",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[RelayStatus](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/relay/check-address",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[relayCheckAddressRequest](),
			ResponseFields: fieldsOf[relayCheckAddressResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/relay/enable",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[relayEnableRequest](),
			ResponseFields: fieldsOf[RelayStatus](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/relay/disconnect",
			Auth:           "owner",
			ResponseFields: fieldsOf[RelayDisconnectResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/relay/reconnect",
			Auth:           "owner",
			ResponseFields: fieldsOf[RelayReconnectResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/system/update/check",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[SystemUpdateCheckResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/system/update/challenge",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[SystemUpdateChallengeRequest](),
			ResponseFields: fieldsOf[configcontrol.SystemUpdateChallenge](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/system/update/apply",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[SystemUpdateApplyRequest](),
			ResponseFields: fieldsOf[SystemUpdateJobAcceptedResponse](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/system/update/status",
			Auth:           "owner_config_admin",
			ResponseFields: fieldsOf[SystemUpdateStatusResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/system/update/rollback",
			Auth:           "owner_config_admin",
			RequestFields:  fieldsOf[SystemUpdateRollbackRequest](),
			ResponseFields: fieldsOf[SystemUpdateJobAcceptedResponse](),
		},
		{
			Method: http.MethodPost,
			Path:   "/v1/app/webauthn/register/begin",
			Auth:   "owner_config_admin",
		},
		{
			Method:        http.MethodPost,
			Path:          "/v1/app/webauthn/register/finish",
			Auth:          "owner_config_admin",
			RequestFields: fieldsOf[configcontrol.WebAuthnRegistrationFinishRequest](),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/safety",
			Auth:           "owner_chat",
			ResponseFields: fieldsOf[SafetyOverviewResponse](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/safety/stop",
			Auth:           "owner_chat",
			RequestFields:  sortedFields("reason"),
			ResponseFields: fieldsOf[halt.StopResult](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/safety/resume",
			Auth:           "owner_approvals",
			RequestFields:  sortedFields("preview_digest", "request_digest", "unlock_proof"),
			ResponseFields: fieldsOf[halt.ResumeResult](),
		},
		{
			Method:         http.MethodPost,
			Path:           "/v1/app/safety/exceptions",
			Auth:           "owner_approvals",
			RequestFields:  fieldsOf[AddSafetyExceptionRequest](),
			ResponseFields: fieldsOf[SafetyExceptionView](),
		},
		{
			Method:         http.MethodDelete,
			Path:           "/v1/app/safety/exceptions/:exception_id",
			Auth:           "owner_approvals",
			RequestFields:  sortedFields("preview_digest", "request_digest", "unlock_proof"),
			ResponseFields: sortedFields("deleted", "id"),
		},
		{
			Method:         http.MethodGet,
			Path:           "/v1/app/webauthn/credentials",
			Auth:           "owner_config_admin",
			ResponseFields: sortedFields("credentials"),
		},
	}

	slices.SortFunc(endpoints, func(a, b RESTEndpointContract) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Method, b.Method)
	})
	return endpoints
}

func ContractWSFrames() WSFramesContract {
	streams := []string{
		turn.HubStreamActivity,
		turn.HubStreamApproval,
		turn.HubStreamAudio,
		turn.HubStreamCanvas,
		turn.HubStreamChat,
		turn.HubStreamDesktop,
		turn.HubStreamHome,
		turn.HubStreamMeeting,
		turn.HubStreamNode,
		turn.HubStreamSystem,
	}
	slices.Sort(streams)

	serverTypes := []string{
		turn.HubTypeResumed,
		turn.HubTypeSyncRequired,
		TeamFrameGroupUpdated,
		wsTypeConfigRestartRequired,
		wsTypeConfigUpdated,
		wsTypeDevicePushChanged,
		wsTypeDiagnosticsClientError,
		wsTypeHomeChanged,
		wsTypeMemoryChanged,
		wsTypeProjectChanged,
		wsTypePushResult,
		wsTypeSystemUpdateCompleted,
		wsTypeSystemUpdateProgress,
		"error",
		"inbox.changed",
		"meeting.budget.warning",
		"meeting.gap",
		"meeting.notes.delta",
		"meeting.qa.answer",
		"meeting.segment",
		"meeting.state",
		"meeting.synthesis.ready",
		"message.accepted",
		"pong",
		"safety.changed",
		turn.EventKindSecurityModeExpired,
		"session.deleted",
		"session.revoked",
		"session.updated",
		"web.browser_login.pending",
	}
	slices.Sort(serverTypes)

	clientTypes := []string{
		wsTypeAppForeground,
		"approval.resolve",
		"clarification.answer",
		"desktop.control.abort",
		"desktop.control.pause",
		"desktop.control.resume",
		"meeting.objection",
		"meeting.qa.ask",
		"meeting.subscribe",
		"message.send",
		"ping",
		"turn.cancel",
	}
	slices.Sort(clientTypes)

	return WSFramesContract{
		Streams:     streams,
		ServerTypes: serverTypes,
		ClientTypes: clientTypes,
	}
}

func ContractApprovalResolveActions() []string {
	actions := []string{
		durable.ApprovalActionApprove,
		durable.ApprovalActionReject,
		durable.ApprovalActionAllowScoped,
		durable.ApprovalActionAllowStanding,
	}
	slices.Sort(actions)
	return actions
}

func ContractErrorCodes() []string {
	codes := []string{
		string(ErrorCodeInvalidArgument),
		string(ErrorCodeInvalidCursor),
		string(ErrorCodeUnauthorized),
		string(ErrorCodeForbidden),
		string(ErrorCodeCapabilityDenied),
		string(ErrorCodeNotFound),
		string(ErrorCodeRateLimited),
		string(ErrorCodePayloadTooLarge),
		string(ErrorCodeConflict),
		string(ErrorCodeUnavailable),
		string(ErrorCodeConnectionFailed),
		string(ErrorCodeSkillUnavailable),
		string(ErrorCodeOperationNotFound),
		string(ErrorCodeOperationNotExposed),
		string(ErrorCodePreviewStale),
		string(ErrorCodeRewindConflict),
		string(ErrorCodeUnlockProofRequired),
		string(ErrorCodeUnlockProofInvalid),
		string(ErrorCodeConfirmationRequired),
		string(ErrorCodeOperationFailed),
		string(ErrorCodeCSRFOrOriginRejected),
		string(ErrorCodeWorkspacePathDenied),
		string(ErrorCodeClientUpgradeRequired),
		string(ErrorCodeOriginUnknown),
		string(ErrorCodePhoneUnreachable),
		string(ErrorCodeRelayUnreachable),
		string(ErrorCodeConfigLocked),
		string(ErrorCodeUnlockRequired),
		string(ErrorCodeCheckRunning),
		string(ErrorCodeSetupCheckRequired),
		string(ErrorCodeSetupAlreadyFinished),
		string(ErrorCodePushNotAvailable),
		string(ErrorCodeOAuthStateInvalid),
		string(ErrorCodeOAuthStateExpired),
		string(ErrorCodeOAuthAccountChanged),
		string(ErrorCodeOAuthIssuerChanged),
		string(ErrorCodeAppUnavailable),
		string(ErrorCodeAuraStopped),
		string(ErrorCodeModelUnavailable),
		string(ErrorCodeSettingLocked),
		string(ErrorCodeUnlockProofStale),
		string(ErrorCodePrivateEndpointDisabled),
		string(ErrorCodeHazardFloorViolation),
		string(ErrorCodeReviewConfirmationRequired),
		string(ErrorCodeCameraLocked),
		string(ErrorCodeReadOnlyEntity),
		string(ErrorCodeBridgeOffline),
		string(ErrorCodeComfortLimitExceeded),
		string(ErrorCodeTelephonyUnconfigured),
		string(ErrorCodeConstitutionHalted),
		string(ErrorCodeInvalidEndpoint),
		string(ErrorCodeInvalidTLSCA),
		string(ErrorCodeHAAuthFailed),
		string(ErrorCodeHAUnreachable),
		string(ErrorCodeAIOffline),
		string(ErrorCodeGitOpsLocked),
		string(ErrorCodeLocalOnlyBlocked),
		string(appdevice.ErrorCodePairingInvalid),
		string(appdevice.ErrorCodePairingUsed),
		string(appdevice.ErrorCodePairingExpired),
		string(appdevice.ErrorCodePairingLocked),
		string(appdevice.ErrorCodeDeviceLimit),
		string(selfupdate.ErrorCodeBackupFailed),
		string(selfupdate.ErrorCodeDowngradeRejected),
		string(selfupdate.ErrorCodeInProgress),
		string(selfupdate.ErrorCodeModeUnsupported),
		string(selfupdate.ErrorCodeProfileMismatch),
		string(selfupdate.ErrorCodeRollbackUnavailable),
		string(selfupdate.ErrorCodeSignatureInvalid),
		string(selfupdate.ErrorCodeTargetChanged),
		string(appdevice.ErrorCodeQRLoginNotPending),
		string(appdevice.ErrorCodeQRLoginCodeMismatch),
		string(appdevice.ErrorCodeQRLoginAlreadyClaimed),
		string(appdevice.ErrorCodeQRLoginLocked),
		string(appdevice.ErrorCodeWrongChoice),
		string(appdevice.ErrorCodeBrowserLoginForbidden),
		string(appdevice.ErrorCodeCLILoginInvalid),
		string(appdevice.ErrorCodeCLILoginExpired),
		string(appdevice.ErrorCodeCLILoginLocked),
		string(appdevice.ErrorCodeWebSessionNotFound),
		string(configcontrol.ErrorCodeInvalidArgument),
		string(configcontrol.ErrorCodeRevisionConflict),
		string(configcontrol.ErrorCodeRevisionNotFound),
		string(configcontrol.ErrorCodeFieldLocked),
		string(configcontrol.ErrorCodeTier3Bootstrap),
		string(configcontrol.ErrorCodeUnlockRequired),
		string(configcontrol.ErrorCodeUnlockInvalid),
		string(configcontrol.ErrorCodeSecretNotFound),
		string(configcontrol.ErrorCodeSecretInUse),
		string(configcontrol.ErrorCodeFileSecretRefForbidden),
		string(configcontrol.ErrorCodeLegacySecretNotFound),
		string(configcontrol.ErrorCodeLegacySecretChanged),
		string(configcontrol.ErrorCodeLegacySecretStillReferenced),
		string(configcontrol.ErrorCodeMeshScopeViolation),
		string(configcontrol.ErrorCodeEnvelopeInvalid),
		string(configcontrol.ErrorCodeWebAuthnInvalid),
		string(configcontrol.ErrorCodeSetupAlreadyClaimed),
		string(configcontrol.ErrorCodeSetupTokenInvalid),
		string(configcontrol.ErrorCodeSetupTokenExpired),
		string(configcontrol.ErrorCodeUnavailable),
		string(configcontrol.ErrorCodePersonaToolsPolicyRequired),
		string(diagnostics.ErrorCodeDisabled),
		string(diagnostics.ErrorCodeDSNInvalid),
		string(diagnostics.ErrorCodeStorage),
		string(workspace.ErrorCodeProjectArchived),
		string(workspace.ErrorCodeProjectFolderAliasConflict),
		string(workspace.ErrorCodeProjectFolderDuplicate),
		string(workspace.ErrorCodeProjectFolderHostMismatch),
		string(workspace.ErrorCodeProjectFolderLimitExceeded),
		string(workspace.ErrorCodeProjectFolderNotFound),
		string(workspace.ErrorCodeProjectFolderOverlapping),
		string(workspace.ErrorCodeProjectInstructionsSecretRejected),
		string(workspace.ErrorCodeProjectLimitExceeded),
		string(workspace.ErrorCodeProjectNotFound),
		string(workspace.ErrorCodeProjectPathDenied),
		string(workspace.ErrorCodeProjectPathInvalid),
		string(workspace.ErrorCodeProjectPathNested),
		string(workspace.ErrorCodeProjectPathSymlinkDenied),
		string(workspace.ErrorCodeProjectRootUnavailable),
		string(workspace.ErrorCodeProjectSlugConflict),
		"meeting_approval_required",
		"meeting_bot_rejected",
		"meeting_bot_unsupported",
		"meeting_budget_exceeded",
		"meeting_confidential_local_only",
		"meeting_conflict",
		"meeting_consent_required",
		"meeting_device_not_permitted",
		"meeting_disabled",
		"meeting_disclosure_stale",
		"meeting_draft_payload_changed",
		"meeting_duration_exceeded",
		"meeting_listener_mismatch",
		"meeting_local_llm_missing",
		"meeting_local_stt_missing",
		"meeting_max_duration_reached",
		"meeting_not_capturing",
		"meeting_not_found",
		"meeting_owner_only",
		"meeting_retain_audio_disallowed",
		"meeting_stt_missing",
		"meeting_unavailable",
		"note_revision_conflict",
	}
	slices.Sort(codes)
	return slices.Compact(codes)
}
