package appchannel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
)

const grounderProbeMaxPerMinute = 10

type DesktopInputRelay struct {
	ActionKind   string `json:"action_kind"`
	NodeRefID    string `json:"node_ref_id,omitempty"`
	X            int    `json:"x,omitempty"`
	Y            int    `json:"y,omitempty"`
	Text         string `json:"text,omitempty"`
	KeyCombo     string `json:"key_combo,omitempty"`
	ScrollDeltaX int    `json:"scroll_delta_x,omitempty"`
	ScrollDeltaY int    `json:"scroll_delta_y,omitempty"`
}

type DesktopPolicyRequest struct {
	AllowedApps            []string `json:"allowed_apps"`
	SensitiveApps          []string `json:"sensitive_apps,omitempty"`
	BuiltinDenylistEnabled *bool    `json:"builtin_denylist_enabled,omitempty"`
	ManifestSHA256         string   `json:"manifest_sha256"`
	RequireScreenUnlocked  *bool    `json:"require_screen_unlocked,omitempty"`
	PanicHotkey            string   `json:"panic_hotkey,omitempty"`
}

type DesktopModeRequest struct {
	Mode string `json:"mode"`
}

type DesktopGrounderProbeRequest struct {
	EndpointURL       string `json:"endpoint_url"`
	AllowLANLocalHTTP bool   `json:"allow_lan_local_http"`
	APIKeyRef         string `json:"api_key_ref,omitempty"`
}

type DesktopCompileSkillRequest struct {
	SkillName   string `json:"skill_name"`
	Description string `json:"description,omitempty"`
	ForceNew    bool   `json:"force_new,omitempty"`
}

type DesktopService interface {
	AbortSession(ctx context.Context, dev *appdevice.Device, sessionID, source, reason string) (json.RawMessage, error)
	PauseSession(ctx context.Context, dev *appdevice.Device, sessionID string) (json.RawMessage, error)
	ResumeSession(ctx context.Context, dev *appdevice.Device, sessionID string) (json.RawMessage, error)
	TransitionSessionMode(ctx context.Context, dev *appdevice.Device, sessionID, mode string) (status int, raw json.RawMessage, err error)
	CompileSessionSkill(ctx context.Context, dev *appdevice.Device, sessionID string, req *DesktopCompileSkillRequest) (status int, raw json.RawMessage, err error)
	ResolveAstralProfile(ctx context.Context, dev *appdevice.Device) (json.RawMessage, error)
	ProbeLocalGrounder(ctx context.Context, dev *appdevice.Device, req *DesktopGrounderProbeRequest) (json.RawMessage, error)
	ListDesktopNodes(ctx context.Context, dev *appdevice.Device) (json.RawMessage, error)
	ListDesktopSessions(ctx context.Context, dev *appdevice.Device, limit int) (json.RawMessage, error)
	PanicAllSessions(ctx context.Context, dev *appdevice.Device, reason string) (json.RawMessage, error)
	RelayOwnerInput(ctx context.Context, dev *appdevice.Device, sessionID string, input *DesktopInputRelay) error
	ListAudit(ctx context.Context, dev *appdevice.Device, sessionID string, limit int) (json.RawMessage, error)
	RequestPolicyUpdate(ctx context.Context, dev *appdevice.Device, deviceID string, req *DesktopPolicyRequest) (json.RawMessage, error)
	RevokePolicy(ctx context.Context, dev *appdevice.Device, deviceID string) error
}

func hasDesktopControlCap(dev *appdevice.Device) bool {
	if dev == nil {
		return false
	}
	return dev.HasCapability(appdevice.CapabilityDesktopUse) || dev.HasCapability(appdevice.CapabilityApprovals)
}

func hasAstralProfileReadCap(dev *appdevice.Device) bool {
	if dev == nil {
		return false
	}
	return dev.HasCapability(appdevice.CapabilityChat) || hasDesktopControlCap(dev)
}

func hasAstralGrounderProbeCap(dev *appdevice.Device) bool {
	if dev == nil {
		return false
	}
	return dev.HasCapability(appdevice.CapabilityConfigAdmin) || dev.HasCapability(appdevice.CapabilityDesktopUse)
}

func (h *Handler) allowGrounderProbe(ownerID string) bool {
	key := strings.TrimSpace(ownerID)
	if key == "" {
		key = "default"
	}
	if h.grounderProbeLimiter == nil {
		return false
	}
	return h.grounderProbeLimiter.Allow(key)
}

func (h *Handler) routeDesktop(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	if h.desktop == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "desktop service is unavailable")
		return
	}

	if rest == "astral/profile" {
		if r.Method != http.MethodGet {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		if !hasAstralProfileReadCap(dev) {
			writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing chat, desktop-use, or approvals capability")
			return
		}
		raw, err := h.desktop.ResolveAstralProfile(r.Context(), dev)
		if err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
		return
	}

	if rest == "astral/grounder/probe" {
		if r.Method != http.MethodPost {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		if !hasAstralGrounderProbeCap(dev) {
			writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing config_admin or desktop-use capability")
			return
		}
		if !h.allowGrounderProbe(dev.OwnerID) {
			writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "too many local vision server checks; wait a minute and try again")
			return
		}
		var body DesktopGrounderProbeRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		raw, err := h.desktop.ProbeLocalGrounder(r.Context(), dev, &body)
		if err != nil {
			writeGrounderProbeError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
		return
	}

	if rest == "nodes" {
		if r.Method != http.MethodGet {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		if !hasAstralProfileReadCap(dev) {
			writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing chat, desktop-use, or approvals capability")
			return
		}
		raw, err := h.desktop.ListDesktopNodes(r.Context(), dev)
		if err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
		return
	}

	if rest == "sessions" {
		if r.Method != http.MethodGet {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		if !hasAstralProfileReadCap(dev) {
			writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing chat, desktop-use, or approvals capability")
			return
		}
		limit := 50
		if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
			parsed, pErr := strconv.Atoi(rawLim)
			if pErr != nil || parsed < 1 || parsed > 100 {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 100")
				return
			}
			limit = parsed
		}
		raw, err := h.desktop.ListDesktopSessions(r.Context(), dev, limit)
		if err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
		return
	}

	if !hasDesktopControlCap(dev) {
		writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing desktop-use or approvals capability")
		return
	}

	if rest == "panic" {
		if r.Method != http.MethodPost {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		var body struct {
			Reason string `json:"reason"`
		}
		if r.Body != nil {
			defer func() { _ = r.Body.Close() }()
			const maxPanicBodyBytes = 4096
			rawBody, readErr := io.ReadAll(io.LimitReader(r.Body, maxPanicBodyBytes+1))
			if readErr != nil {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read request body")
				return
			}
			if len(rawBody) > maxPanicBodyBytes {
				writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodeInvalidArgument, "request body too large")
				return
			}
			if trimmed := bytes.TrimSpace(rawBody); len(trimmed) > 0 {
				dec := json.NewDecoder(bytes.NewReader(trimmed))
				dec.DisallowUnknownFields()
				if err := dec.Decode(&body); err != nil {
					writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid json request body")
					return
				}
				var trailing any
				if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
					writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid json request body")
					return
				}
			}
		}
		raw, err := h.desktop.PanicAllSessions(r.Context(), dev, body.Reason)
		if err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
		return
	}

	switch {
	case strings.HasPrefix(rest, "sessions/"):
		tail := strings.TrimPrefix(rest, "sessions/")
		sessionID, action, ok := strings.Cut(tail, "/")
		if !ok || strings.Contains(action, "/") || strings.TrimSpace(sessionID) == "" {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "desktop session endpoint not found")
			return
		}
		h.routeDesktopSession(w, r, dev, sessionID, action)
	case strings.HasPrefix(rest, "nodes/"):
		tail := strings.TrimPrefix(rest, "nodes/")
		deviceID, action, ok := strings.Cut(tail, "/")
		if !ok || strings.Contains(action, "/") || strings.TrimSpace(deviceID) == "" {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "desktop node endpoint not found")
			return
		}
		h.routeDesktopNode(w, r, dev, deviceID, action)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "desktop endpoint not found")
	}
}

func (h *Handler) routeDesktopSession(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID, action string) {
	switch {
	case action == "abort" && r.Method == http.MethodPost:
		var body struct {
			Reason string `json:"reason"`
		}
		if r.ContentLength != 0 && !decodeJSONBody(w, r, &body) {
			return
		}
		reason := strings.TrimSpace(body.Reason)
		if reason == "" {
			reason = "owner_remote_panic"
		}
		raw, err := h.desktop.AbortSession(r.Context(), dev, sessionID, "app_api", reason)
		if err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
	case action == "pause" && r.Method == http.MethodPost:
		raw, err := h.desktop.PauseSession(r.Context(), dev, sessionID)
		if err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
	case action == "resume" && r.Method == http.MethodPost:
		raw, err := h.desktop.ResumeSession(r.Context(), dev, sessionID)
		if err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
	case action == "mode" && r.Method == http.MethodPost:
		var body DesktopModeRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		status, raw, err := h.desktop.TransitionSessionMode(r.Context(), dev, sessionID, body.Mode)
		if err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeRawJSON(w, status, raw)
	case action == "compile-skill" && r.Method == http.MethodPost:
		var body DesktopCompileSkillRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		status, raw, err := h.desktop.CompileSessionSkill(r.Context(), dev, sessionID, &body)
		if err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeRawJSON(w, status, raw)
	case action == "input" && r.Method == http.MethodPost:
		var body DesktopInputRelay
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if err := h.desktop.RelayOwnerInput(r.Context(), dev, sessionID, &body); err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			SessionID string `json:"session_id"`
			Accepted  bool   `json:"accepted"`
		}{SessionID: sessionID, Accepted: true})
	case action == "audit" && r.Method == http.MethodGet:
		limit := 100
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 1 || parsed > 500 {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 500")
				return
			}
			limit = parsed
		}
		entries, err := h.desktop.ListAudit(r.Context(), dev, sessionID, limit)
		if err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			SessionID string          `json:"session_id"`
			Entries   json.RawMessage `json:"entries"`
		}{SessionID: sessionID, Entries: entries})
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "desktop session action not found")
	}
}

func (h *Handler) routeDesktopNode(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, deviceID, action string) {
	switch {
	case action == "policy" && r.Method == http.MethodPost:
		var body DesktopPolicyRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		resp, err := h.desktop.RequestPolicyUpdate(r.Context(), dev, deviceID, &body)
		if err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeRawJSON(w, http.StatusAccepted, resp)
	case action == "revoke" && r.Method == http.MethodPost:
		if err := h.desktop.RevokePolicy(r.Context(), dev, deviceID); err != nil {
			writeDesktopServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			DeviceID string `json:"device_id"`
			Revoked  bool   `json:"revoked"`
		}{DeviceID: deviceID, Revoked: true})
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "desktop node action not found")
	}
}

func writeGrounderProbeError(w http.ResponseWriter, err error) {
	code, _ := fault.CodeString(err)
	switch code {
	case "egress_blocked":
		writeAppError(w, http.StatusBadRequest, ErrorCode(code), "This server address is not allowed for local grounding. Use this computer (127.0.0.1 / localhost), or enable home network / paired mesh access for a private LAN server.")
	case "astral_local_grounder_unavailable":
		writeAppError(w, http.StatusBadGateway, ErrorCode(code), "Could not reach your local vision server. Check that Ollama, MLX, or vLLM is running at that address, or switch to Cloud Live.")
	case "invalid_argument":
		writeAppError(w, http.StatusBadRequest, ErrorCode(code), "Check the server URL and Vault API key selection, then try again.")
	case "desktop_policy_denied":
		writeAppError(w, http.StatusForbidden, ErrorCode(code), "The selected Vault API key was not found. Pick another key or choose None.")
	case "desktop_capability_unavailable":
		writeAppError(w, http.StatusServiceUnavailable, ErrorCode(code), "Local vision server probing is temporarily unavailable.")
	default:
		writeDesktopServiceError(w, err)
	}
}

func writeDesktopServiceError(w http.ResponseWriter, err error) {
	code, _ := fault.CodeString(err)
	switch code {
	case "desktop_policy_denied", "desktop_app_not_allowed", "desktop_device_locked", "desktop_manifest_drift", "desktop_commit_step_required", "astral_local_egress_required":
		writeAppError(w, http.StatusForbidden, ErrorCode(code), err.Error())
	case "desktop_session_not_found":
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, err.Error())
	case "desktop_rate_limited", "desktop_resource_exhausted":
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, err.Error())
	case "storage_failed":
		writeAppError(w, http.StatusInternalServerError, ErrorCode(code), err.Error())
	case "desktop_secret_in_plaintext", "invalid_argument", "egress_blocked":
		writeAppError(w, http.StatusBadRequest, ErrorCode(code), err.Error())
	case "desktop_session_paused", "desktop_panic_aborted", "desktop_doom_loop_detected", "desktop_unexpected_dialog", "astral_grounding_low_confidence", "desktop_session_not_completed", "desktop_skill_already_compiled", "desktop_target_node_ambiguous", "desktop_node_busy":
		writeAppError(w, http.StatusConflict, ErrorCode(code), err.Error())
	case "astral_local_grounder_unavailable":
		writeAppError(w, http.StatusBadGateway, ErrorCode(code), err.Error())
	case "astral_privacy_mask_failed", "desktop_capability_unavailable":
		writeAppError(w, http.StatusServiceUnavailable, ErrorCode(code), err.Error())
	default:
		writeFaultError(w, err)
	}
}
