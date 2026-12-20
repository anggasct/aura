package appchannel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type NodeLifecycleHandler interface {
	OnDeviceConnected(ctx context.Context, deviceID string)
	OnDeviceDisconnected(ctx context.Context, deviceID string)
}

type NodePreflightResult struct {
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Reason     string `json:"reason,omitempty"`
}

type NodeService interface {
	ListCapabilities(ctx context.Context, dev *appdevice.Device, targetDeviceID string) (string, json.RawMessage, error)
	EnableCapability(ctx context.Context, dev *appdevice.Device, targetDeviceID, capabilityID, policy string, cfg json.RawMessage) (json.RawMessage, error)
	DisableCapability(ctx context.Context, dev *appdevice.Device, targetDeviceID, capabilityID string) (string, error)
	ListAudit(ctx context.Context, dev *appdevice.Device, deviceID, capabilityID string, limit int) (json.RawMessage, error)
	UploadCaptureArtifact(ctx context.Context, dev *appdevice.Device, intentID, commandID, mediaType string, body io.Reader) (json.RawMessage, error)
	IngestEventBatch(ctx context.Context, dev *appdevice.Device, rawEvents json.RawMessage) (json.RawMessage, error)
	ListTargets(ctx context.Context, dev *appdevice.Device) (json.RawMessage, error)
	ApproveWorkspace(ctx context.Context, dev *appdevice.Device, targetDeviceID, alias string) (json.RawMessage, error)
	DisableWorkspace(ctx context.Context, dev *appdevice.Device, targetDeviceID, alias string) (json.RawMessage, error)
	PanicNode(ctx context.Context, dev *appdevice.Device, targetDeviceID string) (json.RawMessage, error)
	ResumeNode(ctx context.Context, dev *appdevice.Device, targetDeviceID string) (json.RawMessage, error)
	PreflightTarget(ctx context.Context, dev *appdevice.Device, deviceID, workspaceAlias string) (*NodePreflightResult, error)
}

func (h *Handler) routeNodes(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	if h.nodes == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device nodes service is unavailable")
		return
	}
	switch {
	case rest == "targets" && r.Method == http.MethodGet:
		if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) || !requireCap(w, dev, appdevice.CapabilityChat) {
			if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
				writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "listing node targets is owner-only")
			}
			return
		}
		targetsRaw, err := h.nodes.ListTargets(r.Context(), dev)
		if err != nil {
			writeNodeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Targets json.RawMessage `json:"targets"`
		}{Targets: targetsRaw})
		return

	case rest == "capabilities" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityNodes) {
			return
		}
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
		if !requireCap(w, dev, appdevice.CapabilityNodes) {
			return
		}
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
		if !requireCap(w, dev, appdevice.CapabilityNodes) {
			return
		}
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
		if !requireCap(w, dev, appdevice.CapabilityNodes) {
			return
		}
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
		if !requireCap(w, dev, appdevice.CapabilityNodes) {
			return
		}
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
		if h.routeNodeTargetActions(w, r, dev, rest) {
			return
		}
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "node endpoint not found")
	}
}

func (h *Handler) routeNodeTargetActions(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) bool {
	if r.Method != http.MethodPost {
		return false
	}
	targetDeviceID, tail, ok := strings.Cut(rest, "/")
	targetDeviceID = strings.TrimSpace(targetDeviceID)
	if !ok || targetDeviceID == "" {
		return false
	}
	if tail == "panic" || tail == "resume" || strings.HasPrefix(tail, "workspaces/") {
		if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
			writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "node control is owner-only")
			return true
		}
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return true
		}
	}
	switch {
	case tail == "panic":
		respRaw, err := h.nodes.PanicNode(r.Context(), dev, targetDeviceID)
		if err != nil {
			writeNodeServiceError(w, err)
			return true
		}
		h.BroadcastNodePresenceProjects(r.Context(), dev.OwnerID, targetDeviceID)
		writeRawJSON(w, http.StatusOK, respRaw)
		return true

	case tail == "resume":
		var body struct {
			RequestDigest string                       `json:"request_digest"`
			PreviewDigest string                       `json:"preview_digest"`
			UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof"`
		}
		if !decodeJSONBody(w, r, &body) {
			return true
		}
		if body.UnlockProof == nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "resuming a halted node requires a fresh hardware unlock proof")
			return true
		}
		if h.store == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
			return true
		}
		canonicalInput, mErr := json.Marshal(struct {
			DeviceID string `json:"device_id"`
		}{DeviceID: targetDeviceID})
		if mErr != nil {
			writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to encode resume request")
			return true
		}
		expectedRequestDigest := operation.Digest(canonicalInput)
		if supplied := strings.TrimSpace(body.RequestDigest); supplied != "" && supplied != expectedRequestDigest {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "request_digest does not match target device")
			return true
		}
		previewDigest := strings.TrimSpace(body.PreviewDigest)
		if h.operations != nil {
			caller, cErr := h.operationCallerFor(r.Context(), dev, "")
			if cErr != nil {
				writeFaultError(w, cErr)
				return true
			}
			confirmed, confErr := h.operations.Confirm(r.Context(), caller, "nodes.resume", canonicalInput, previewDigest)
			if confErr != nil {
				writeOperationError(w, confErr)
				return true
			}
			expectedRequestDigest = confirmed.RequestDigest
			previewDigest = confirmed.PreviewDigest
		}
		if err := h.store.VerifyAndConsumeOperationUnlock(r.Context(), &appdevice.OperationUnlockRequest{
			OperationID:   "nodes.resume",
			DeviceID:      dev.ID,
			RequestDigest: expectedRequestDigest,
			PreviewDigest: previewDigest,
			Proof:         body.UnlockProof,
		}); err != nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used")
			return true
		}
		respRaw, err := h.nodes.ResumeNode(r.Context(), dev, targetDeviceID)
		if err != nil {
			writeNodeServiceError(w, err)
			return true
		}
		h.BroadcastNodePresenceProjects(r.Context(), dev.OwnerID, targetDeviceID)
		writeRawJSON(w, http.StatusOK, respRaw)
		return true

	case strings.HasPrefix(tail, "workspaces/"):
		wsTail := strings.TrimPrefix(tail, "workspaces/")
		alias, action, hasAction := strings.Cut(wsTail, "/")
		alias = strings.TrimSpace(alias)
		if !hasAction || alias == "" || strings.Contains(action, "/") {
			return false
		}
		switch action {
		case "approve":
			respRaw, err := h.nodes.ApproveWorkspace(r.Context(), dev, targetDeviceID, alias)
			if err != nil {
				writeNodeServiceError(w, err)
				return true
			}
			h.BroadcastNodePresenceProjects(r.Context(), dev.OwnerID, targetDeviceID)
			writeRawJSON(w, http.StatusAccepted, respRaw)
			return true
		case "disable":
			respRaw, err := h.nodes.DisableWorkspace(r.Context(), dev, targetDeviceID, alias)
			if err != nil {
				writeNodeServiceError(w, err)
				return true
			}
			h.BroadcastNodePresenceProjects(r.Context(), dev.OwnerID, targetDeviceID)
			writeRawJSON(w, http.StatusOK, respRaw)
			return true
		default:
			return false
		}
	default:
		return false
	}
}

func writeRawJSON(w http.ResponseWriter, status int, raw json.RawMessage) {
	writeJSON(w, status, raw)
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
