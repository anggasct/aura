package appchannel

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
)

const wsTypeAgentsChanged = "agents.changed"

type AddAgentPeerRequest struct {
	Name            string `json:"name"`
	CardURL         string `json:"card_url"`
	PinnedPubKeyAlg string `json:"pinned_pubkey_alg,omitempty"`
	PinnedPubKeyB64 string `json:"pinned_pubkey_b64,omitempty"`
}

type CreateAgentRightsRequest struct {
	Scopes        []string                     `json:"scopes"`
	TTLHours      int                          `json:"ttl_hours"`
	RequestDigest string                       `json:"request_digest,omitempty"`
	PreviewDigest string                       `json:"preview_digest,omitempty"`
	UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type VerifyReceiptRequest struct {
	ReceiptID string          `json:"receipt_id,omitempty"`
	Receipt   json.RawMessage `json:"receipt,omitempty"`
}

type AgentsService interface {
	Overview(ctx context.Context, ownerID string) (json.RawMessage, error)
	AddPeer(ctx context.Context, ownerID string, req *AddAgentPeerRequest) (json.RawMessage, error)
	RevokePeer(ctx context.Context, ownerID, peerID, actor string) (json.RawMessage, error)
	CreatePeerGrant(ctx context.Context, ownerID, peerID string, req *CreateAgentRightsRequest) (json.RawMessage, error)
	RevokePeerGrant(ctx context.Context, ownerID, grantID, actor string) (json.RawMessage, error)
	ListReceipts(ctx context.Context, ownerID string, limit int) (json.RawMessage, error)
	VerifyReceipt(ctx context.Context, ownerID string, req *VerifyReceiptRequest) (json.RawMessage, error)
}

func (h *Handler) routeAgents(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.agents == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "external agents service is unavailable")
		return
	}
	if !requireOwnerDevice(w, dev) {
		return
	}
	switch {
	case rest == "" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleAgentsOverview(w, r, dev)
	case rest == "" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleAgentsAddPeer(w, r, dev)
	case strings.HasPrefix(rest, "rights/") && !strings.Contains(strings.TrimPrefix(rest, "rights/"), "/") && r.Method == http.MethodDelete:
		if !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		grantID := strings.TrimPrefix(rest, "rights/")
		if grantID == "" {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "agent right grant not found")
			return
		}
		h.handleAgentsRevokeGrant(w, r, dev, grantID)
	case strings.HasSuffix(rest, "/revoke") && r.Method == http.MethodPost:
		if !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		peerID := strings.TrimSuffix(rest, "/revoke")
		if peerID == "" || strings.Contains(peerID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "external agent not found")
			return
		}
		h.handleAgentsRevokePeer(w, r, dev, peerID)
	case strings.HasSuffix(rest, "/rights") && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		peerID := strings.TrimSuffix(rest, "/rights")
		if peerID == "" || strings.Contains(peerID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "external agent not found")
			return
		}
		h.handleAgentsCreateGrant(w, r, dev, peerID)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "agents endpoint not found")
	}
}

func (h *Handler) routeReceipts(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.agents == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "receipts service is unavailable")
		return
	}
	if !requireOwnerDevice(w, dev) || !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
		return
	}
	switch {
	case rest == "" && r.Method == http.MethodGet:
		limit := 50
		if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
			v, err := strconv.Atoi(rawLimit)
			if err != nil || v < 1 || v > 200 {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 200")
				return
			}
			limit = v
		}
		raw, err := h.agents.ListReceipts(r.Context(), dev.OwnerID, limit)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
	case rest == "verify" && r.Method == http.MethodPost:
		var body VerifyReceiptRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		raw, err := h.agents.VerifyReceipt(r.Context(), dev.OwnerID, &body)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, raw)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "receipts endpoint not found")
	}
}

func (h *Handler) handleAgentsOverview(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	raw, err := h.agents.Overview(r.Context(), dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleAgentsAddPeer(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var body AddAgentPeerRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	raw, err := h.agents.AddPeer(r.Context(), dev.OwnerID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeAgentsChanged, "peer_added")
	writeRawJSON(w, http.StatusCreated, raw)
}

func (h *Handler) handleAgentsRevokePeer(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, peerID string) {
	raw, err := h.agents.RevokePeer(r.Context(), dev.OwnerID, peerID, dev.ID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeAgentsChanged, "peer_revoked")
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleAgentsCreateGrant(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, peerID string) {
	var body CreateAgentRightsRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	normScopes := slices.Clone(body.Scopes)
	slices.Sort(normScopes)
	payloadSHA, shaErr := ComputeJSONActionPayloadSHA256(AgentsRightsGrantOp, dev.OwnerID, map[string]any{
		"peer_id":   strings.TrimSpace(peerID),
		"scopes":    normScopes,
		"ttl_hours": body.TTLHours,
	})
	if shaErr != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash agent grant payload")
		return
	}
	if status, code, msg := h.verifySafetyUnlockProof(r.Context(), dev, AgentsRightsGrantOp, payloadSHA, body.RequestDigest, body.PreviewDigest, body.UnlockProof); status != 0 {
		writeAppError(w, status, code, msg)
		return
	}
	raw, err := h.agents.CreatePeerGrant(r.Context(), dev.OwnerID, peerID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeAgentsChanged, "grant_created")
	writeRawJSON(w, http.StatusCreated, raw)
}

func (h *Handler) handleAgentsRevokeGrant(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, grantID string) {
	raw, err := h.agents.RevokePeerGrant(r.Context(), dev.OwnerID, grantID, dev.ID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeAgentsChanged, "grant_revoked")
	writeRawJSON(w, http.StatusOK, raw)
}
