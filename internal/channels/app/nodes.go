package appchannel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
)

type NodeLifecycleHandler interface {
	OnDeviceConnected(ctx context.Context, deviceID string)
	OnDeviceDisconnected(ctx context.Context, deviceID string)
}

type NodeService interface {
	ListCapabilities(ctx context.Context, dev *appdevice.Device, targetDeviceID string) (string, json.RawMessage, error)
	EnableCapability(ctx context.Context, dev *appdevice.Device, targetDeviceID, capabilityID, policy string, cfg json.RawMessage) (json.RawMessage, error)
	DisableCapability(ctx context.Context, dev *appdevice.Device, targetDeviceID, capabilityID string) (string, error)
	ListAudit(ctx context.Context, dev *appdevice.Device, deviceID, capabilityID string, limit int) (json.RawMessage, error)
	UploadCaptureArtifact(ctx context.Context, dev *appdevice.Device, intentID, commandID, mediaType string, body io.Reader) (json.RawMessage, error)
	IngestEventBatch(ctx context.Context, dev *appdevice.Device, rawEvents json.RawMessage) (json.RawMessage, error)
}

func (h *Handler) routeNodes(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	if h.nodes == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device nodes service is unavailable")
		return
	}
	switch {
	case rest == "capabilities" && r.Method == http.MethodGet:
		targetID := strings.TrimSpace(r.URL.Query().Get("device_id"))
		deviceID, capsRaw, err := h.nodes.ListCapabilities(r.Context(), dev, targetID)
		if err != nil {
			writeNodeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			DeviceID     string          `json:"device_id"`
			Capabilities json.RawMessage `json:"capabilities"`
		}{DeviceID: deviceID, Capabilities: capsRaw})
		return

	case strings.HasPrefix(rest, "capabilities/") && r.Method == http.MethodPost:
		tail := strings.TrimPrefix(rest, "capabilities/")
		capID, action, ok := strings.Cut(tail, "/")
		if !ok || strings.Contains(action, "/") || strings.TrimSpace(capID) == "" {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "node capability endpoint not found")
			return
		}
		switch action {
		case "enable":
			var body struct {
				DeviceID string          `json:"device_id"`
				Policy   string          `json:"policy"`
				Config   json.RawMessage `json:"config"`
			}
			if r.ContentLength != 0 && !decodeJSONBody(w, r, &body) {
				return
			}
			respRaw, err := h.nodes.EnableCapability(r.Context(), dev, body.DeviceID, capID, body.Policy, body.Config)
			if err != nil {
				writeNodeServiceError(w, err)
				return
			}
			writeRawJSON(w, http.StatusAccepted, respRaw)
			return
		case "disable":
			var body struct {
				DeviceID string `json:"device_id"`
			}
			if r.ContentLength != 0 && !decodeJSONBody(w, r, &body) {
				return
			}
			deviceID, err := h.nodes.DisableCapability(r.Context(), dev, body.DeviceID, capID)
			if err != nil {
				writeNodeServiceError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, struct {
				DeviceID     string `json:"device_id"`
				CapabilityID string `json:"capability_id"`
				OwnerEnabled bool   `json:"owner_enabled"`
			}{DeviceID: deviceID, CapabilityID: capID, OwnerEnabled: false})
			return
		default:
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "node capability action not found")
			return
		}

	case rest == "audit" && r.Method == http.MethodGet:
		deviceID := strings.TrimSpace(r.URL.Query().Get("device_id"))
		capID := strings.TrimSpace(r.URL.Query().Get("capability"))
		limit := 50
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 1 || parsed > 100 {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 100")
				return
			}
			limit = parsed
		}
		entriesRaw, err := h.nodes.ListAudit(r.Context(), dev, deviceID, capID, limit)
		if err != nil {
			writeNodeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Entries json.RawMessage `json:"entries"`
		}{Entries: entriesRaw})
		return

	case rest == "artifacts" && r.Method == http.MethodPost:
		intentID := strings.TrimSpace(r.Header.Get("X-Aura-Intent-ID"))
		commandID := strings.TrimSpace(r.Header.Get("X-Aura-Command-ID"))
		mediaType := strings.TrimSpace(r.Header.Get("Content-Type"))
		respRaw, err := h.nodes.UploadCaptureArtifact(r.Context(), dev, intentID, commandID, mediaType, r.Body)
		if err != nil {
			writeNodeServiceError(w, err)
			return
		}
		writeRawJSON(w, http.StatusCreated, respRaw)
		return

	case rest == "events" && r.Method == http.MethodPost:
		var body struct {
			Events json.RawMessage `json:"events"`
		}
		if !decodeJSONBody(w, r, &body) {
			return
		}
		resultsRaw, err := h.nodes.IngestEventBatch(r.Context(), dev, body.Events)
		if err != nil {
			writeNodeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Results json.RawMessage `json:"results"`
		}{Results: resultsRaw})
		return

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "node endpoint not found")
	}
}

func writeRawJSON(w http.ResponseWriter, status int, raw json.RawMessage) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func writeNodeServiceError(w http.ResponseWriter, err error) {
	code, _ := fault.CodeString(err)
	switch code {
	case "invalid_command_lease", "tool_tier_denied":
		writeAppError(w, http.StatusForbidden, ErrorCode(code), err.Error())
	case "not_found":
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, err.Error())
	case "rate_limited":
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, err.Error())
	case "node_capability_unsupported", "invalid_argument":
		writeAppError(w, http.StatusBadRequest, ErrorCode(code), err.Error())
	case "conflict":
		writeAppError(w, http.StatusConflict, ErrorCodeConflict, err.Error())
	default:
		writeFaultError(w, err)
	}
}
