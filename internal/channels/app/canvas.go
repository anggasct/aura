package appchannel

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	canvasErrInvalidSpec         = "canvas_invalid_spec"
	canvasErrNotFound            = "canvas_not_found"
	canvasErrUnavailable         = "canvas_unavailable"
	canvasErrForbidden           = "canvas_forbidden"
	canvasErrVersionConflict     = "canvas_version_conflict"
	canvasErrIdempotencyConflict = "idempotency_conflict"
	canvasErrTaintedOpDenied     = "tainted_panel_operation_denied"
)

type CanvasInteractInput struct {
	PanelVersion   int64           `json:"panel_version"`
	ActionID       string          `json:"action_id"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	SessionID      string          `json:"session_id,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	BridgeNonce    string          `json:"bridge_nonce,omitempty"`
	OperationID    string          `json:"operation_id,omitempty"`
}

type CanvasInteractResponse struct {
	InteractionID   string          `json:"interaction_id"`
	Panel           json.RawMessage `json:"panel"`
	PanelVersion    int64           `json:"panel_version"`
	ActionID        string          `json:"action_id"`
	SubmittedTurn   bool            `json:"submitted_turn"`
	SessionID       string          `json:"session_id"`
	Tainted         bool            `json:"tainted"`
	TaintSource     string          `json:"taint_source,omitempty"`
	UnlockRequired  bool            `json:"unlock_required,omitempty"`
	OperationID     string          `json:"operation_id,omitempty"`
	OperationInput  json.RawMessage `json:"operation_input,omitempty"`
	OperationResult json.RawMessage `json:"operation_result,omitempty"`
	CreatedAt       string          `json:"created_at"`
}

type CanvasActionInput struct {
	ActionType  string `json:"action_type"`
	ChecklistID string `json:"checklist_id,omitempty"`
	ItemID      string `json:"item_id,omitempty"`
	Checked     bool   `json:"checked,omitempty"`
	ButtonID    string `json:"button_id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
}

type CanvasActionResponse struct {
	Panel         json.RawMessage `json:"panel"`
	SubmittedTurn bool            `json:"submitted_turn"`
	SessionID     string          `json:"session_id"`
}

type CanvasService interface {
	ListPanels(ctx context.Context, ownerID, sessionID string, includeDismissed bool) ([]json.RawMessage, error)
	HandleAction(ctx context.Context, ownerID, panelID string, req *CanvasActionInput) (CanvasActionResponse, error)
	InteractPanel(ctx context.Context, ownerID, panelID string, req *CanvasInteractInput) (CanvasInteractResponse, error)
	DismissPanel(ctx context.Context, ownerID, panelID string) (json.RawMessage, error)
}

func (h *Handler) handleListCanvasPanels(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.canvas == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCode(canvasErrUnavailable), "canvas is unavailable")
		return
	}
	q := r.URL.Query()
	sessionID := strings.TrimSpace(q.Get("session_id"))
	includeDismissed := false
	if raw := strings.TrimSpace(q.Get("include_dismissed")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "include_dismissed must be a boolean")
			return
		}
		includeDismissed = parsed
	}
	panels, err := h.canvas.ListPanels(r.Context(), dev.OwnerID, sessionID, includeDismissed)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if panels == nil {
		panels = []json.RawMessage{}
	}
	writeJSON(w, http.StatusOK, struct {
		Panels []json.RawMessage `json:"panels"`
	}{Panels: panels})
}

func (h *Handler) routeCanvasPanels(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	switch {
	case strings.HasSuffix(tail, "/action") && r.Method == http.MethodPost:
		panelID := strings.TrimSuffix(tail, "/action")
		if panelID == "" || strings.Contains(panelID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCode(canvasErrNotFound), "canvas panel not found")
			return
		}
		h.handleCanvasPanelAction(w, r, dev, panelID)
	case strings.HasSuffix(tail, "/interact") && r.Method == http.MethodPost:
		panelID := strings.TrimSuffix(tail, "/interact")
		if panelID == "" || strings.Contains(panelID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCode(canvasErrNotFound), "canvas panel not found")
			return
		}
		h.handleCanvasPanelInteract(w, r, dev, panelID)
	case tail != "" && !strings.Contains(tail, "/") && r.Method == http.MethodDelete:
		h.handleDismissCanvasPanel(w, r, dev, tail)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "canvas endpoint not found")
	}
}

func (h *Handler) handleCanvasPanelAction(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, panelID string) {
	if h.canvas == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCode(canvasErrUnavailable), "canvas is unavailable")
		return
	}
	var body CanvasActionInput
	if !decodeJSONBody(w, r, &body) {
		return
	}
	res, err := h.canvas.HandleAction(r.Context(), dev.OwnerID, panelID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleCanvasPanelInteract(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, panelID string) {
	if h.canvas == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCode(canvasErrUnavailable), "canvas is unavailable")
		return
	}
	var body CanvasInteractInput
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.IdempotencyKey) == "" {
		body.IdempotencyKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}
	res, err := h.canvas.InteractPanel(r.Context(), dev.OwnerID, panelID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleDismissCanvasPanel(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, panelID string) {
	if h.canvas == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCode(canvasErrUnavailable), "canvas is unavailable")
		return
	}
	panelRaw, err := h.canvas.DismissPanel(r.Context(), dev.OwnerID, panelID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Panel json.RawMessage `json:"panel"`
	}{Panel: panelRaw})
}

func (h *Handler) handleInboundWSCanvas(ctx context.Context, client *wsClient, dev *appdevice.Device, frame *turn.HubFrame) {
	switch frame.Type {
	case "canvas.action":
		var body struct {
			PanelID string `json:"panel_id"`
			CanvasActionInput
		}
		if err := json.Unmarshal(frame.Payload, &body); err != nil || strings.TrimSpace(body.PanelID) == "" {
			h.writeWSError(ctx, client, turn.HubStreamCanvas, canvasErrInvalidSpec, "invalid canvas.action payload")
			return
		}
		body.SessionID = cmp.Or(strings.TrimSpace(body.SessionID), strings.TrimSpace(frame.SessionID))
		if _, err := h.canvas.HandleAction(ctx, dev.OwnerID, strings.TrimSpace(body.PanelID), &body.CanvasActionInput); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamCanvas, wsErrorCode(err, "canvas_error"), err.Error())
		}
	case "canvas.interact":
		var body struct {
			PanelID string `json:"panel_id"`
			CanvasInteractInput
		}
		if err := json.Unmarshal(frame.Payload, &body); err != nil || strings.TrimSpace(body.PanelID) == "" {
			h.writeWSError(ctx, client, turn.HubStreamCanvas, canvasErrInvalidSpec, "invalid canvas.interact payload")
			return
		}
		body.SessionID = cmp.Or(strings.TrimSpace(body.SessionID), strings.TrimSpace(frame.SessionID))
		if _, err := h.canvas.InteractPanel(ctx, dev.OwnerID, strings.TrimSpace(body.PanelID), &body.CanvasInteractInput); err != nil {
			h.writeWSError(ctx, client, turn.HubStreamCanvas, wsErrorCode(err, "canvas_error"), err.Error())
		}
	default:
		h.writeWSError(ctx, client, turn.HubStreamCanvas, string(ErrorCodeInvalidArgument), "unsupported canvas frame type")
	}
}
