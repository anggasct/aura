package appchannel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
)

const wsTypeLimitsChanged = "limits.changed"

type LimitsUnderstandRequest struct {
	Text     string `json:"text"`
	Timezone string `json:"timezone,omitempty"`
	Currency string `json:"currency,omitempty"`
}

type LimitsApplyRequest struct {
	Document      json.RawMessage              `json:"document"`
	RequestDigest string                       `json:"request_digest,omitempty"`
	PreviewDigest string                       `json:"preview_digest,omitempty"`
	UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type LimitsApplyOutcome struct {
	Status  string
	RawJSON json.RawMessage
}

type LimitsTrustPromoteRequest struct {
	TargetLevel   string                       `json:"target_level"`
	ReplayPassed  bool                         `json:"replay_passed"`
	RequestDigest string                       `json:"request_digest,omitempty"`
	PreviewDigest string                       `json:"preview_digest,omitempty"`
	UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type LimitsService interface {
	Overview(ctx context.Context, ownerID string) (json.RawMessage, error)
	Understand(ctx context.Context, ownerID string, req *LimitsUnderstandRequest) (json.RawMessage, error)
	Apply(ctx context.Context, ownerID string, document json.RawMessage) (LimitsApplyOutcome, error)
	CancelPending(ctx context.Context, ownerID, pendingID, actor string) (json.RawMessage, error)
	PromoteTrust(ctx context.Context, ownerID, opClass, targetLevel string, replayPassed bool) (json.RawMessage, error)
	DemoteTrust(ctx context.Context, ownerID, opClass, actor string) (json.RawMessage, error)
}

func (h *Handler) routeLimits(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.limits == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "limits service is unavailable")
		return
	}
	if !requireOwnerDevice(w, dev) {
		return
	}
	switch {
	case rest == "" && r.Method == http.MethodGet:
		if !requireAnyCap(w, dev, appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleLimitsOverview(w, r, dev)
	case rest == "" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleLimitsApply(w, r, dev)
	case rest == "understand" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleLimitsUnderstand(w, r, dev)
	case strings.HasPrefix(rest, "pending/") && strings.HasSuffix(rest, "/cancel") && r.Method == http.MethodPost:
		if !requireAnyCap(w, dev, appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		pendingID := strings.TrimSuffix(strings.TrimPrefix(rest, "pending/"), "/cancel")
		if pendingID == "" || strings.Contains(pendingID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "pending limit change not found")
			return
		}
		h.handleLimitsPendingCancel(w, r, dev, pendingID)
	case strings.HasPrefix(rest, "trust/") && strings.HasSuffix(rest, "/promote") && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		rawClass := strings.TrimSuffix(strings.TrimPrefix(rest, "trust/"), "/promote")
		opClass, err := url.PathUnescape(rawClass)
		if err != nil || strings.TrimSpace(opClass) == "" || strings.Contains(opClass, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "trust operation class not found")
			return
		}
		h.handleLimitsTrustPromote(w, r, dev, opClass)
	case strings.HasPrefix(rest, "trust/") && strings.HasSuffix(rest, "/demote") && r.Method == http.MethodPost:
		if !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		rawClass := strings.TrimSuffix(strings.TrimPrefix(rest, "trust/"), "/demote")
		opClass, err := url.PathUnescape(rawClass)
		if err != nil || strings.TrimSpace(opClass) == "" || strings.Contains(opClass, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "trust operation class not found")
			return
		}
		h.handleLimitsTrustDemote(w, r, dev, opClass)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "limits endpoint not found")
	}
}

func (h *Handler) handleLimitsOverview(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	raw, err := h.limits.Overview(r.Context(), dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleLimitsUnderstand(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var body LimitsUnderstandRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	raw, err := h.limits.Understand(r.Context(), dev.OwnerID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleLimitsApply(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var body LimitsApplyRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if len(body.Document) == 0 {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "document is required")
		return
	}
	payloadSHA, shaErr := ComputeJSONActionPayloadSHA256(LimitsApplyOp, dev.OwnerID, jsonRawOrEmptyObj(body.Document))
	if shaErr != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash limits document")
		return
	}
	if status, code, msg := h.verifySafetyUnlockProof(r.Context(), dev, LimitsApplyOp, payloadSHA, body.RequestDigest, body.PreviewDigest, body.UnlockProof); status != 0 {
		writeAppError(w, status, code, msg)
		return
	}
	outcome, err := h.limits.Apply(r.Context(), dev.OwnerID, body.Document)
	if err != nil {
		if outcome.Status == "mixed" && len(outcome.RawJSON) > 0 {
			writeRawJSON(w, http.StatusConflict, outcome.RawJSON)
			return
		}
		writeFaultError(w, err)
		return
	}
	statusCode := http.StatusOK
	action := "applied"
	if outcome.Status == "pending" {
		statusCode = http.StatusAccepted
		action = "pending_queued"
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeLimitsChanged, action)
	writeRawJSON(w, statusCode, outcome.RawJSON)
}

func (h *Handler) handleLimitsPendingCancel(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, pendingID string) {
	raw, err := h.limits.CancelPending(r.Context(), dev.OwnerID, pendingID, dev.ID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeLimitsChanged, "pending_cancelled")
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleLimitsTrustPromote(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, opClass string) {
	var body LimitsTrustPromoteRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	payloadSHA, shaErr := ComputeJSONActionPayloadSHA256(LimitsTrustPromoteOp, dev.OwnerID, map[string]any{
		"operation_class": strings.TrimSpace(opClass),
		"target_level":    strings.TrimSpace(body.TargetLevel),
		"replay_passed":   body.ReplayPassed,
	})
	if shaErr != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash trust promotion payload")
		return
	}
	if status, code, msg := h.verifySafetyUnlockProof(r.Context(), dev, LimitsTrustPromoteOp, payloadSHA, body.RequestDigest, body.PreviewDigest, body.UnlockProof); status != 0 {
		writeAppError(w, status, code, msg)
		return
	}
	raw, err := h.limits.PromoteTrust(r.Context(), dev.OwnerID, opClass, strings.TrimSpace(body.TargetLevel), body.ReplayPassed)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeLimitsChanged, "trust_promoted")
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleLimitsTrustDemote(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, opClass string) {
	raw, err := h.limits.DemoteTrust(r.Context(), dev.OwnerID, opClass, dev.ID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeLimitsChanged, "trust_demoted")
	writeRawJSON(w, http.StatusOK, raw)
}
