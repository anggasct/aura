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

type ReviewerControl interface {
	UndoRule(ctx context.Context, ruleID, reason, actor string) (ReviewerRuleUndoResult, error)
	Pause(ctx context.Context, actor string) (ReviewerPauseResult, error)
	Resume(ctx context.Context, actor string) (ReviewerPauseResult, error)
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
	case rest == "pause" && r.Method == http.MethodPost:
		h.handleReviewerPause(w, r, dev)
	case rest == "resume/challenge" && r.Method == http.MethodPost:
		h.handleReviewerResumeChallenge(w, dev)
	case rest == "resume" && r.Method == http.MethodPost:
		h.handleReviewerResume(w, r, dev)
	case strings.HasPrefix(rest, "rules/") && strings.HasSuffix(rest, "/undo") && r.Method == http.MethodPost:
		ruleID := strings.TrimSuffix(strings.TrimPrefix(rest, "rules/"), "/undo")
		if ruleID == "" || strings.Contains(ruleID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "reviewer rule not found")
			return
		}
		h.handleReviewerRuleUndo(w, r, dev, ruleID)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "endpoint not found")
	}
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
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleReviewerPause(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	res, err := h.reviewer.Pause(r.Context(), dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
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
		writeAppError(w, http.StatusForbidden, ErrorCode("unlock_proof_required"), "biometric unlock_proof is required to resume reviewer")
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
		writeAppError(w, http.StatusForbidden, ErrorCode("unlock_proof_required"), "biometric unlock_proof is required to resume reviewer")
		return
	}
	if !h.reviewerResumeNonces.Consume(dev.ID, body.UnlockProof.Nonce) {
		writeAppError(w, http.StatusForbidden, ErrorCode("unlock_proof_invalid"), "unlock_proof challenge nonce is invalid or expired")
		return
	}
	msg := []byte(reviewerResumeDomain + "\x00" + dev.ID + "\x00" + body.UnlockProof.Nonce)
	if err := appdevice.VerifyDeviceUnlockSignature(dev.PublicKeyAlg, dev.PublicKeyB64, msg, body.UnlockProof.SigFormat, body.UnlockProof.SignatureB64); err != nil {
		writeAppError(w, http.StatusForbidden, ErrorCode("unlock_proof_invalid"), "unlock_proof signature verification failed")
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
	writeJSON(w, http.StatusOK, res)
}
