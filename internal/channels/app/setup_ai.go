package appchannel

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
)

type SetupProgressResponse struct {
	NeedsAI      bool     `json:"needs_ai"`
	OwnerName    string   `json:"owner_name"`
	TimeZone     string   `json:"time_zone"`
	ApprovalMode string   `json:"approval_mode"`
	ConfigFile   string   `json:"config_file"`
	Locked       []string `json:"locked"`
}

type AILocalModel struct {
	ID         string `json:"id"`
	SizeBytes  int64  `json:"size_bytes"`
	Tools      bool   `json:"tools"`
	Vision     bool   `json:"vision"`
	ContextMax int    `json:"context_max"`
}

type AILocalResponse struct {
	State       string         `json:"state"`
	Recommended string         `json:"recommended"`
	Models      []AILocalModel `json:"models"`
}

type AICheckRequest struct {
	Provider             string                     `json:"provider"`
	Protocol             string                     `json:"protocol,omitempty"`
	BaseURL              string                     `json:"base_url,omitempty"`
	APIKey               string                     `json:"api_key,omitempty"`
	Model                string                     `json:"model,omitempty"`
	GiveMoreRoom         bool                       `json:"give_more_room,omitempty"`
	AllowPrivateEndpoint bool                       `json:"allow_private_endpoint,omitempty"`
	UnlockProof          *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type AICheckModelItem struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name,omitempty"`
	Recommended bool   `json:"recommended"`
	PriceKnown  bool   `json:"price_known"`
}

type AICheckResponse struct {
	OK              bool               `json:"ok"`
	Problem         string             `json:"problem"`
	ProviderMessage string             `json:"provider_message"`
	Model           string             `json:"model"`
	Models          []AICheckModelItem `json:"models"`
	Reply           string             `json:"reply"`
	FirstReplyMS    int64              `json:"first_reply_ms"`
	ToolsOK         bool               `json:"tools_ok"`
	PriceKnown      bool               `json:"price_known"`
	ContextTokens   int                `json:"context_tokens"`
	ContextNeeded   int                `json:"context_needed,omitempty"`
	CanGiveMoreRoom *bool              `json:"can_give_more_room,omitempty"`
	Local           bool               `json:"local"`
}

type SetupFinishRequest struct {
	Provider             string                     `json:"provider"`
	Protocol             string                     `json:"protocol,omitempty"`
	BaseURL              string                     `json:"base_url,omitempty"`
	Model                string                     `json:"model"`
	APIKey               string                     `json:"api_key,omitempty"`
	AllowPrivateEndpoint bool                       `json:"allow_private_endpoint,omitempty"`
	DailyLimitMicros     *int64                     `json:"daily_limit_micros,omitempty"`
	OwnerName            string                     `json:"owner_name"`
	TimeZone             string                     `json:"time_zone"`
	ApprovalMode         string                     `json:"approval_mode"`
	BaseRevision         int64                      `json:"base_revision"`
	UnlockProof          *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type SetupFinishResponse struct {
	Revision   int64  `json:"revision"`
	Model      string `json:"model"`
	Restarting bool   `json:"restarting"`
}

func AICheckUnlockPayloadSHA256(provider, protocol, baseURL string, allowPrivate bool) (string, error) {
	return configcontrol.CanonicalSHA256(map[string]any{
		"action":                 "ai_check",
		"provider":               strings.ToLower(strings.TrimSpace(provider)),
		"protocol":               strings.ToLower(strings.TrimSpace(protocol)),
		"base_url":               strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		"allow_private_endpoint": allowPrivate,
	})
}

func SetupFinishUnlockPayloadSHA256(req *SetupFinishRequest) (string, error) {
	if req == nil {
		return "", invalidArg("setup finish request is required")
	}
	keyHash := ""
	if req.APIKey != "" {
		sum := sha256.Sum256([]byte(req.APIKey))
		keyHash = hex.EncodeToString(sum[:])
	}
	body := map[string]any{
		"action":         "setup_finish",
		"api_key_sha256": keyHash,
		"provider":       req.Provider,
		"model":          req.Model,
		"owner_name":     req.OwnerName,
		"time_zone":      req.TimeZone,
		"approval_mode":  req.ApprovalMode,
		"base_revision":  req.BaseRevision,
	}
	if req.Protocol != "" {
		body["protocol"] = req.Protocol
	}
	if req.BaseURL != "" {
		body["base_url"] = req.BaseURL
	}
	if req.AllowPrivateEndpoint {
		body["allow_private_endpoint"] = true
	}
	if req.DailyLimitMicros != nil {
		body["daily_limit_micros"] = *req.DailyLimitMicros
	}
	return configcontrol.CanonicalSHA256(body)
}

func writeSetupAIError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	var lockedErr *ConfigLockedError
	if errors.As(err, &lockedErr) {
		var env configLockedErrorEnvelope
		env.Error.Code = string(ErrorCodeConfigLocked)
		env.Error.Message = lockedErr.Error()
		env.File = lockedErr.File
		writeJSON(w, http.StatusConflict, env)
		return
	}
	switch {
	case fault.HasCode(err, configcontrol.ErrorCodeSetupAlreadyFinished):
		writeAppError(w, http.StatusConflict, ErrorCodeSetupAlreadyFinished, err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeSetupCheckRequired):
		writeAppError(w, http.StatusConflict, ErrorCodeSetupCheckRequired, err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeRevisionConflict):
		writeAppError(w, http.StatusConflict, ErrorCode(configcontrol.ErrorCodeRevisionConflict), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeCheckRunning):
		writeAppError(w, http.StatusConflict, ErrorCodeCheckRunning, err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeRateLimited), fault.HasCode(err, ErrorCodeRateLimited):
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired), fault.HasCode(err, ErrorCodeUnlockRequired):
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockRequired, err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeUnlockInvalid):
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument), fault.HasCode(err, ErrorCodeInvalidArgument):
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
	default:
		writeConfigControlError(w, err)
	}
}

func (h *Handler) handleSetupProgress(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !requireOwnerConfigAdmin(w, dev) {
		return
	}
	if h.configControl == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "config control plane is unavailable")
		return
	}
	res, err := h.configControl.SetupProgress(r.Context())
	if err != nil {
		writeSetupAIError(w, err)
		return
	}
	if res.Locked == nil {
		res.Locked = []string{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleAILocal(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !requireOwnerConfigAdmin(w, dev) {
		return
	}
	if h.configControl == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "config control plane is unavailable")
		return
	}
	res, err := h.configControl.AILocal(r.Context())
	if err != nil {
		writeSetupAIError(w, err)
		return
	}
	if res.Models == nil {
		res.Models = []AILocalModel{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleAICheck(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !requireOwnerConfigAdmin(w, dev) {
		return
	}
	if h.configControl == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "config control plane is unavailable")
		return
	}
	var req AICheckRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	res, err := h.configControl.AICheck(r.Context(), dev, &req)
	if err != nil {
		writeSetupAIError(w, err)
		return
	}
	if res.Models == nil {
		res.Models = []AICheckModelItem{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleSetupFinish(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !requireOwnerConfigAdmin(w, dev) {
		return
	}
	if h.configControl == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "config control plane is unavailable")
		return
	}
	var req SetupFinishRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	res, err := h.configControl.SetupFinish(r.Context(), dev, &req)
	if err != nil {
		writeSetupAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
