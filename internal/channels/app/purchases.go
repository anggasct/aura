package appchannel

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
)

type PurchasesListRequest struct {
	OwnerID        string
	Status         string
	DeliveryStatus string
	GoalID         string
	Limit          int
	Offset         int
}

type PurchasesService interface {
	ListOrdersAndBudget(ctx context.Context, req *PurchasesListRequest) (json.RawMessage, error)
	GetOrderDetail(ctx context.Context, ownerID, orderID string) (json.RawMessage, error)
	ReconcileOrder(ctx context.Context, ownerID, orderID string) (json.RawMessage, error)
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
	if h.purchases == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "purchases are unavailable")
		return
	}
	switch {
	case strings.HasSuffix(tail, "/reconcile") && r.Method == http.MethodPost:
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
