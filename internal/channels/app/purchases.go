package appchannel

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
)

const wsTypePurchasesChanged = "purchases.changed"

type PurchasesListRequest struct {
	OwnerID        string
	Status         string
	DeliveryStatus string
	GoalID         string
	Limit          int
	Offset         int
}

type PurchasesLimitsUpdateRequest struct {
	BaseCurrency          string                       `json:"base_currency,omitempty"`
	PerPurchaseLimitMinor *int64                       `json:"per_purchase_limit_minor,omitempty"`
	DailyLimitMinor       *int64                       `json:"daily_limit_minor,omitempty"`
	MonthlyLimitMinor     *int64                       `json:"monthly_limit_minor,omitempty"`
	DefaultToleranceBps   *int                         `json:"default_tolerance_bps,omitempty"`
	AllowedCurrencies     []string                     `json:"allowed_currencies,omitempty"`
	BlockedMerchants      []string                     `json:"blocked_merchants,omitempty"`
	BlockedMCCs           []string                     `json:"blocked_mccs,omitempty"`
	Timezone              string                       `json:"timezone,omitempty"`
	RequestDigest         string                       `json:"request_digest,omitempty"`
	PreviewDigest         string                       `json:"preview_digest,omitempty"`
	UnlockProof           *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type PurchasesService interface {
	ListOrdersAndBudget(ctx context.Context, req *PurchasesListRequest) (json.RawMessage, error)
	GetOrderDetail(ctx context.Context, ownerID, orderID string) (json.RawMessage, error)
	ReconcileOrder(ctx context.Context, ownerID, orderID string) (json.RawMessage, error)
}

type PurchasesExtendedService interface {
	GetPolicyLimits(ctx context.Context, ownerID string) (json.RawMessage, error)
	IsPolicyUpdateLoosening(ctx context.Context, ownerID string, req *PurchasesLimitsUpdateRequest) (bool, error)
	SetPolicyLimits(ctx context.Context, ownerID string, req *PurchasesLimitsUpdateRequest) (json.RawMessage, error)
	AcknowledgeAnomaly(ctx context.Context, ownerID, orderID string) (json.RawMessage, error)
}

func (h *Handler) handleListPurchases(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.purchases == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "purchases are unavailable")
		return
	}
	q := r.URL.Query()
	req := PurchasesListRequest{
		OwnerID:        dev.OwnerID,
		Status:         strings.TrimSpace(q.Get("status")),
		DeliveryStatus: strings.TrimSpace(q.Get("delivery_status")),
		GoalID:         strings.TrimSpace(q.Get("goal_id")),
	}
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		v, err := strconv.Atoi(rawLimit)
		if err != nil || v < 0 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be a non-negative integer")
			return
		}
		req.Limit = v
	}
	if rawOffset := strings.TrimSpace(q.Get("offset")); rawOffset != "" {
		v, err := strconv.Atoi(rawOffset)
		if err != nil || v < 0 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "offset must be a non-negative integer")
			return
		}
		req.Offset = v
	}
	raw, err := h.purchases.ListOrdersAndBudget(r.Context(), &req)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) routePurchases(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.purchases == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "purchases are unavailable")
		return
	}
	switch {
	case tail == "limits" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handlePurchasesLimitsGet(w, r, dev)
	case tail == "limits" && r.Method == http.MethodPut:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handlePurchasesLimitsPut(w, r, dev)
	case strings.HasSuffix(tail, "/anomaly/ack") && r.Method == http.MethodPost:
		if !requireOwnerDevice(w, dev) || !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		orderID := strings.TrimSuffix(tail, "/anomaly/ack")
		if orderID == "" || strings.Contains(orderID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "purchase endpoint not found")
			return
		}
		h.handlePurchasesAnomalyAck(w, r, dev, orderID)
	case strings.HasSuffix(tail, "/reconcile") && r.Method == http.MethodPost:
		if !requireOwnerDevice(w, dev) || !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		orderID := strings.TrimSuffix(tail, "/reconcile")
		if orderID == "" || strings.Contains(orderID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "purchase endpoint not found")
			return
		}
		raw, err := h.purchases.ReconcileOrder(r.Context(), dev.OwnerID, orderID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
	case !strings.Contains(tail, "/") && tail != "" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		raw, err := h.purchases.GetOrderDetail(r.Context(), dev.OwnerID, tail)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "purchase endpoint not found")
	}
}

func (h *Handler) handlePurchasesLimitsGet(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	ext, ok := h.purchases.(PurchasesExtendedService)
	if !ok {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "purchase limits management is unavailable")
		return
	}
	raw, err := ext.GetPolicyLimits(r.Context(), dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handlePurchasesLimitsPut(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	ext, ok := h.purchases.(PurchasesExtendedService)
	if !ok {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "purchase limits management is unavailable")
		return
	}
	var body PurchasesLimitsUpdateRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	loosening, err := ext.IsPolicyUpdateLoosening(r.Context(), dev.OwnerID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if loosening {
		payloadSHA, shaErr := ComputeJSONActionPayloadSHA256(PurchasesLimitsSetOp, dev.OwnerID, map[string]any{
			"base_currency":            strings.ToUpper(strings.TrimSpace(body.BaseCurrency)),
			"per_purchase_limit_minor": body.PerPurchaseLimitMinor,
			"daily_limit_minor":        body.DailyLimitMinor,
			"monthly_limit_minor":      body.MonthlyLimitMinor,
			"default_tolerance_bps":    body.DefaultToleranceBps,
			"allowed_currencies":       body.AllowedCurrencies,
			"blocked_merchants":        body.BlockedMerchants,
			"blocked_mccs":             body.BlockedMCCs,
			"timezone":                 strings.TrimSpace(body.Timezone),
		})
		if shaErr != nil {
			writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash purchase limits payload")
			return
		}
		if status, code, msg := h.verifySafetyUnlockProof(r.Context(), dev, PurchasesLimitsSetOp, payloadSHA, body.RequestDigest, body.PreviewDigest, body.UnlockProof); status != 0 {
			writeAppError(w, status, code, msg)
			return
		}
	}
	raw, err := ext.SetPolicyLimits(r.Context(), dev.OwnerID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypePurchasesChanged, "limits_updated")
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handlePurchasesAnomalyAck(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, orderID string) {
	ext, ok := h.purchases.(PurchasesExtendedService)
	if !ok {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "purchase anomaly acknowledgment is unavailable")
		return
	}
	raw, err := ext.AcknowledgeAnomaly(r.Context(), dev.OwnerID, orderID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypePurchasesChanged, "anomaly_acknowledged")
	writeRawJSON(w, http.StatusOK, raw)
}
