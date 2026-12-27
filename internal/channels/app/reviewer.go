package appchannel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
)

const (
	reviewerResumeDomain    = "aura-reviewer-resume-v1"
	reviewerResumeNonceTTL  = 5 * time.Minute
	maxReviewerResumeNonces = 1024

	wsTypeReviewerChanged = "reviewer.changed"
)

type ReviewerRuleUndoResult struct {
	RuleID    string `json:"rule_id"`
	Enabled   bool   `json:"enabled"`
	RevokedAt string `json:"revoked_at"`
}

type ReviewerPauseResult struct {
	Paused   bool   `json:"paused"`
	PausedAt string `json:"paused_at,omitempty"`
}

type ReviewerRuleWriteRequest struct {
	Name          string                       `json:"name"`
	Description   string                       `json:"description"`
	Effect        string                       `json:"effect"`
	Enabled       *bool                        `json:"enabled,omitempty"`
	Scope         json.RawMessage              `json:"scope"`
	Limits        json.RawMessage              `json:"limits"`
	ExpiresAt     string                       `json:"expires_at,omitempty"`
	RequestDigest string                       `json:"request_digest,omitempty"`
	PreviewDigest string                       `json:"preview_digest,omitempty"`
	UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type ReviewerSuggestionAcceptRequest struct {
	Name          string                       `json:"name,omitempty"`
	Description   string                       `json:"description,omitempty"`
	Effect        string                       `json:"effect,omitempty"`
	Scope         json.RawMessage              `json:"scope,omitempty"`
	Limits        json.RawMessage              `json:"limits,omitempty"`
	ExpiresAt     string                       `json:"expires_at,omitempty"`
	RequestDigest string                       `json:"request_digest,omitempty"`
	PreviewDigest string                       `json:"preview_digest,omitempty"`
	UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type ReviewerControl interface {
	UndoRule(ctx context.Context, ruleID, reason, actor string) (ReviewerRuleUndoResult, error)
	Pause(ctx context.Context, actor string) (ReviewerPauseResult, error)
	Resume(ctx context.Context, actor string) (ReviewerPauseResult, error)
}

type ReviewerManagementControl interface {
	Overview(ctx context.Context) (json.RawMessage, error)
	CreateRule(ctx context.Context, actor string, req *ReviewerRuleWriteRequest) (json.RawMessage, error)
	IsRuleUpdateLoosening(ctx context.Context, ruleID string, req *ReviewerRuleWriteRequest) (bool, error)
	UpdateRule(ctx context.Context, ruleID, actor string, req *ReviewerRuleWriteRequest) (json.RawMessage, error)
	DeleteRule(ctx context.Context, ruleID, actor string) (json.RawMessage, error)
	AcceptSuggestion(ctx context.Context, suggestionID, actor string, req *ReviewerSuggestionAcceptRequest) (json.RawMessage, error)
	DismissSuggestion(ctx context.Context, suggestionID string) error
}

type reviewerResumeChallenge struct {
	deviceID  string
	expiresAt time.Time
}

type reviewerResumeNonceStore struct {
	mu      sync.Mutex
	clock   func() time.Time
	entries map[string]reviewerResumeChallenge
}

func newReviewerResumeNonceStore(clock func() time.Time) *reviewerResumeNonceStore {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &reviewerResumeNonceStore{
		clock:   clock,
		entries: map[string]reviewerResumeChallenge{},
	}
}

func (s *reviewerResumeNonceStore) Issue(deviceID string) (string, time.Time, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", time.Time{}, err
	}
	nonce := hex.EncodeToString(raw[:])
	now := s.clock().UTC()
	exp := now.Add(reviewerResumeNonceTTL)

	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.entries {
		if now.After(v.expiresAt) {
			delete(s.entries, k)
		}
	}
	if len(s.entries) >= maxReviewerResumeNonces {
		clear(s.entries)
	}
	s.entries[nonce] = reviewerResumeChallenge{deviceID: deviceID, expiresAt: exp}
	return nonce, exp, nil
}

func (s *reviewerResumeNonceStore) Consume(deviceID, nonce string) bool {
	if deviceID == "" || nonce == "" {
		return false
	}
	now := s.clock().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.entries[nonce]
	if !ok {
		return false
	}
	delete(s.entries, nonce)
	return ch.deviceID == deviceID && !now.After(ch.expiresAt)
}

func (h *Handler) routeReviewer(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.reviewer == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "action reviewer is unavailable")
		return
	}
	switch {
	case rest == "" && r.Method == http.MethodGet:
		if !requireOwnerDevice(w, dev) || !requireAnyCap(w, dev, appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleReviewerOverview(w, r)
	case rest == "pause" && r.Method == http.MethodPost:
		if !requireOwnerDevice(w, dev) || !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleReviewerPause(w, r, dev)
	case rest == "resume/challenge" && r.Method == http.MethodPost:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleReviewerResumeChallenge(w, dev)
	case rest == "resume" && r.Method == http.MethodPost:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleReviewerResume(w, r, dev)
	case rest == "rules" && r.Method == http.MethodPost:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleReviewerRuleCreate(w, r, dev)
	case strings.HasPrefix(rest, "rules/") && strings.HasSuffix(rest, "/undo") && r.Method == http.MethodPost:
		if !requireOwnerDevice(w, dev) || !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		ruleID := strings.TrimSuffix(strings.TrimPrefix(rest, "rules/"), "/undo")
		if ruleID == "" || strings.Contains(ruleID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "reviewer rule not found")
			return
		}
		h.handleReviewerRuleUndo(w, r, dev, ruleID)
	case strings.HasPrefix(rest, "rules/") && !strings.Contains(strings.TrimPrefix(rest, "rules/"), "/") && r.Method == http.MethodPatch:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		ruleID := strings.TrimPrefix(rest, "rules/")
		if ruleID == "" {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "reviewer rule not found")
			return
		}
		h.handleReviewerRuleUpdate(w, r, dev, ruleID)
	case strings.HasPrefix(rest, "rules/") && !strings.Contains(strings.TrimPrefix(rest, "rules/"), "/") && r.Method == http.MethodDelete:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		ruleID := strings.TrimPrefix(rest, "rules/")
		if ruleID == "" {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "reviewer rule not found")
			return
		}
		h.handleReviewerRuleDelete(w, r, dev, ruleID)
	case strings.HasPrefix(rest, "suggestions/") && strings.HasSuffix(rest, "/accept") && r.Method == http.MethodPost:
		if !requireOwnerDevice(w, dev) || !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		sugID := strings.TrimSuffix(strings.TrimPrefix(rest, "suggestions/"), "/accept")
		if sugID == "" || strings.Contains(sugID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "reviewer suggestion not found")
			return
		}
		h.handleReviewerSuggestionAccept(w, r, dev, sugID)
	case strings.HasPrefix(rest, "suggestions/") && strings.HasSuffix(rest, "/dismiss") && r.Method == http.MethodPost:
		if !requireOwnerDevice(w, dev) || !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		sugID := strings.TrimSuffix(strings.TrimPrefix(rest, "suggestions/"), "/dismiss")
		if sugID == "" || strings.Contains(sugID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "reviewer suggestion not found")
			return
		}
		h.handleReviewerSuggestionDismiss(w, r, dev, sugID)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "endpoint not found")
	}
}

func (h *Handler) reviewerManager() (ReviewerManagementControl, bool) {
	mgr, ok := h.reviewer.(ReviewerManagementControl)
	return mgr, ok
}

func (h *Handler) handleReviewerOverview(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.reviewerManager()
	if !ok {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "action reviewer overview is unavailable")
		return
	}
	raw, err := mgr.Overview(r.Context())
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleReviewerRuleCreate(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	mgr, ok := h.reviewerManager()
	if !ok {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "action reviewer rule management is unavailable")
		return
	}
	var body ReviewerRuleWriteRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	payloadSHA, shaErr := ComputeJSONActionPayloadSHA256(ReviewerRuleCreateOp, dev.OwnerID, map[string]any{
		"name":        strings.TrimSpace(body.Name),
		"description": strings.TrimSpace(body.Description),
		"effect":      strings.TrimSpace(body.Effect),
		"scope":       jsonRawOrEmptyObj(body.Scope),
		"limits":      jsonRawOrEmptyObj(body.Limits),
		"expires_at":  strings.TrimSpace(body.ExpiresAt),
	})
	if shaErr != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash rule payload")
		return
	}
	if status, code, msg := h.verifySafetyUnlockProof(r.Context(), dev, ReviewerRuleCreateOp, payloadSHA, body.RequestDigest, body.PreviewDigest, body.UnlockProof); status != 0 {
		writeAppError(w, status, code, msg)
		return
	}
	raw, err := mgr.CreateRule(r.Context(), dev.OwnerID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeReviewerChanged, "rule_created")
	writeRawJSON(w, http.StatusCreated, raw)
}

func (h *Handler) handleReviewerRuleUpdate(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, ruleID string) {
	mgr, ok := h.reviewerManager()
	if !ok {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "action reviewer rule management is unavailable")
		return
	}
	var body ReviewerRuleWriteRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	loosening, err := mgr.IsRuleUpdateLoosening(r.Context(), ruleID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if loosening {
		payloadSHA, shaErr := ComputeJSONActionPayloadSHA256(ReviewerRuleUpdateOp, dev.OwnerID, map[string]any{
			"rule_id":     ruleID,
			"name":        strings.TrimSpace(body.Name),
			"description": strings.TrimSpace(body.Description),
			"effect":      strings.TrimSpace(body.Effect),
			"enabled":     body.Enabled,
			"scope":       jsonRawOrEmptyObj(body.Scope),
			"limits":      jsonRawOrEmptyObj(body.Limits),
			"expires_at":  strings.TrimSpace(body.ExpiresAt),
		})
		if shaErr != nil {
			writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash rule update payload")
			return
		}
		if status, code, msg := h.verifySafetyUnlockProof(r.Context(), dev, ReviewerRuleUpdateOp, payloadSHA, body.RequestDigest, body.PreviewDigest, body.UnlockProof); status != 0 {
			writeAppError(w, status, code, msg)
			return
		}
	}
	raw, err := mgr.UpdateRule(r.Context(), ruleID, dev.OwnerID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeReviewerChanged, "rule_updated")
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleReviewerRuleDelete(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, ruleID string) {
	mgr, ok := h.reviewerManager()
	if !ok {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "action reviewer rule management is unavailable")
		return
	}
	raw, err := mgr.DeleteRule(r.Context(), ruleID, dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeReviewerChanged, "rule_deleted")
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleReviewerSuggestionAccept(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sugID string) {
	mgr, ok := h.reviewerManager()
	if !ok {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "action reviewer suggestion management is unavailable")
		return
	}
	var body ReviewerSuggestionAcceptRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	payloadSHA, shaErr := ComputeJSONActionPayloadSHA256(ReviewerSuggestionAcceptOp, dev.OwnerID, map[string]any{
		"suggestion_id": sugID,
		"name":          strings.TrimSpace(body.Name),
		"description":   strings.TrimSpace(body.Description),
		"effect":        strings.TrimSpace(body.Effect),
		"scope":         jsonRawOrEmptyObj(body.Scope),
		"limits":        jsonRawOrEmptyObj(body.Limits),
		"expires_at":    strings.TrimSpace(body.ExpiresAt),
	})
	if shaErr != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash suggestion accept payload")
		return
	}
	if status, code, msg := h.verifySafetyUnlockProof(r.Context(), dev, ReviewerSuggestionAcceptOp, payloadSHA, body.RequestDigest, body.PreviewDigest, body.UnlockProof); status != 0 {
		writeAppError(w, status, code, msg)
		return
	}
	raw, err := mgr.AcceptSuggestion(r.Context(), sugID, dev.OwnerID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeReviewerChanged, "suggestion_accepted")
	writeRawJSON(w, http.StatusCreated, raw)
}

func (h *Handler) handleReviewerSuggestionDismiss(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sugID string) {
	mgr, ok := h.reviewerManager()
	if !ok {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "action reviewer suggestion management is unavailable")
		return
	}
	if err := mgr.DismissSuggestion(r.Context(), sugID); err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeReviewerChanged, "suggestion_dismissed")
	writeJSON(w, http.StatusOK, struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}{
		ID:     sugID,
		Status: "dismissed",
	})
}

func (h *Handler) handleReviewerRuleUndo(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, ruleID string) {
	var body struct {
		Reason string `json:"reason"`
	}
	if r.Body != nil {
		limited := io.LimitReader(r.Body, 4096)
		raw, err := io.ReadAll(limited)
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read request body")
			return
		}
		if strings.TrimSpace(string(raw)) != "" {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid JSON request body")
				return
			}
		}
	}
	res, err := h.reviewer.UndoRule(r.Context(), ruleID, strings.TrimSpace(body.Reason), dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeReviewerChanged, "rule_undone")
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleReviewerPause(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	res, err := h.reviewer.Pause(r.Context(), dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeReviewerChanged, "paused")
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleReviewerResumeChallenge(w http.ResponseWriter, dev *appdevice.Device) {
	nonce, exp, err := h.reviewerResumeNonces.Issue(dev.ID)
	if err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to issue resume challenge")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		DeviceID  string    `json:"device_id"`
		Nonce     string    `json:"nonce"`
		ExpiresAt time.Time `json:"expires_at"`
	}{
		DeviceID:  dev.ID,
		Nonce:     nonce,
		ExpiresAt: exp,
	})
}

func (h *Handler) handleReviewerResume(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var body struct {
		UnlockProof *durable.ApprovalUnlockProof `json:"unlock_proof"`
	}
	if r.Body == nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "biometric unlock_proof is required to resume reviewer")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16384))
	if err != nil {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read request body")
		return
	}
	if strings.TrimSpace(string(raw)) != "" {
		if err := json.Unmarshal(raw, &body); err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid JSON request body")
			return
		}
	}
	if body.UnlockProof == nil || strings.TrimSpace(body.UnlockProof.Nonce) == "" || strings.TrimSpace(body.UnlockProof.SignatureB64) == "" {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "biometric unlock_proof is required to resume reviewer")
		return
	}
	if !h.reviewerResumeNonces.Consume(dev.ID, body.UnlockProof.Nonce) {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock_proof challenge nonce is invalid or expired")
		return
	}
	msg := []byte(reviewerResumeDomain + "\x00" + dev.ID + "\x00" + body.UnlockProof.Nonce)
	if err := appdevice.VerifyDeviceUnlockSignature(dev.PublicKeyAlg, dev.PublicKeyB64, msg, body.UnlockProof.SigFormat, body.UnlockProof.SignatureB64); err != nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock_proof signature verification failed")
		return
	}
	res, err := h.reviewer.Resume(r.Context(), dev.OwnerID)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			writeAppError(w, http.StatusRequestTimeout, ErrorCodeUnavailable, "request canceled")
			return
		}
		writeFaultError(w, err)
		return
	}
	h.PublishSystemEvent(dev.OwnerID, wsTypeReviewerChanged, "resumed")
	writeJSON(w, http.StatusOK, res)
}

func jsonRawOrEmptyObj(raw json.RawMessage) any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	return v
}
