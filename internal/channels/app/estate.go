package appchannel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	wsTypeEstateChanged = "estate.changed"

	estateOpenPath        = "/v1/estate/open"
	estateOpenAttempts    = 5
	estateOpenWindow      = 15 * time.Minute
	estateOpenWriteWindow = 30 * time.Minute

	codeEstateNotOpenable = "estate_not_openable"
	codeEstateQuorum      = "estate_quorum_failed"
)

type EstateSetupInput struct {
	People              []EstatePersonInput `json:"people"`
	ThresholdK          int                 `json:"threshold_k"`
	DeadManWindowDays   int                 `json:"dead_man_window_days,omitempty"`
	Keep                []EstateKeepInput   `json:"keep"`
	KeepHomeSafetyRules *bool               `json:"keep_home_safety_rules,omitempty"`
	NoticeText          string              `json:"owner_notice_text,omitempty"`
	DestroyConfirmation string              `json:"destroy_confirmation,omitempty"`
}

type EstatePersonInput struct {
	Name         string `json:"display_name"`
	DeliveryKind string `json:"delivery_kind"`
	Email        string `json:"delivery_target,omitempty"`
}

type EstateKeepInput struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type estateSetupRequest struct {
	EstateSetupInput
	RequestDigest string                       `json:"request_digest,omitempty"`
	PreviewDigest string                       `json:"preview_digest,omitempty"`
	UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type estateConfirmRequest struct {
	ConfirmCode string `json:"confirm_code"`
}

type estateSharesRequest struct {
	// Shares holds each part as printed on its page.
	Shares []string `json:"shares"`
}

type estateCheckinRequest struct {
	ChallengeNonce string `json:"challenge_nonce,omitempty"`
}

type estateAwayRequest struct {
	AwayUntil     string                       `json:"away_until"`
	RequestDigest string                       `json:"request_digest,omitempty"`
	PreviewDigest string                       `json:"preview_digest,omitempty"`
	UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type estateResumeRequest struct {
	RequestDigest string                       `json:"request_digest,omitempty"`
	PreviewDigest string                       `json:"preview_digest,omitempty"`
	UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type EstateService interface {
	// Status is what every owner device may see; Overview adds the people and
	// the choices.
	Status(ctx context.Context, ownerID string) (json.RawMessage, error)
	Overview(ctx context.Context, ownerID string) (json.RawMessage, error)
	Setup(ctx context.Context, ownerID string, req *EstateSetupInput) (json.RawMessage, error)
	Confirm(ctx context.Context, ownerID, personID, code string) error
	Remind(ctx context.Context, ownerID, personID string) error
	TestNotice(ctx context.Context, ownerID string) (int, error)
	VerifyShares(ctx context.Context, ownerID string, shares []string) error
	Checkin(ctx context.Context, ownerID, nonce string) (json.RawMessage, error)
	SetAway(ctx context.Context, ownerID string, until time.Time) error
	Resume(ctx context.Context, ownerID string) error
	Open(ctx context.Context, ownerID string, shares []string, deliver func(r io.Reader, size int64) error) error
	// Activity counts the owner using Aura as a sign of life.
	Activity(ctx context.Context, ownerID string)
}

// recordOwnerActivity counts only things the owner does. Reads and the calls an
// app makes by itself would keep the countdown from ever starting.
func (h *Handler) recordOwnerActivity(r *http.Request, dev *appdevice.Device) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return
	}
	for _, background := range []string{"/push", "/heartbeat", "/diagnostics/", "/location", "/node/events", "/node/artifacts"} {
		if strings.Contains(r.URL.Path, background) {
			return
		}
	}
	h.ownerActed(r.Context(), dev)
}

func (h *Handler) ownerActed(ctx context.Context, dev *appdevice.Device) {
	if h.estate == nil || dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		return
	}
	h.estate.Activity(ctx, dev.OwnerID)
}

func (h *Handler) routeEstate(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	if h.estate == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "this is not available on this server")
		return
	}
	if !requireOwnerDevice(w, dev) {
		return
	}
	anyCap := []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin}
	switch {
	case rest == "" && r.Method == http.MethodGet:
		if !requireAnyCap(w, dev, anyCap...) {
			return
		}
		h.handleEstateGet(w, r, dev)
	case rest == "checkin" && r.Method == http.MethodPost:
		if !requireAnyCap(w, dev, anyCap...) {
			return
		}
		h.handleEstateCheckin(w, r, dev)
	case rest == "resume" && r.Method == http.MethodPost:
		if !requireAnyCap(w, dev, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.handleEstateResume(w, r, dev)
	default:
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		h.routeEstateAdmin(w, r, dev, rest)
	}
}

func (h *Handler) routeEstateAdmin(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	post := r.Method == http.MethodPost
	person, action, _ := strings.Cut(strings.TrimPrefix(rest, "people/"), "/")
	isPerson := strings.HasPrefix(rest, "people/") && person != ""
	switch {
	case (rest == "setup" || rest == "rotate") && post:
		h.handleEstateSetup(w, r, dev)
	case rest == "away" && r.Method == http.MethodPut:
		h.handleEstateAway(w, r, dev)
	case rest == "verify-shares" && post:
		var body estateSharesRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if err := h.estate.VerifyShares(r.Context(), dev.OwnerID, body.Shares); err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"opens": true})
	case rest == "test-notice" && post:
		sent, err := h.estate.TestNotice(r.Context(), dev.OwnerID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"sent": sent})
	case isPerson && action == "confirm" && post:
		var body estateConfirmRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if err := h.estate.Confirm(r.Context(), dev.OwnerID, person, body.ConfirmCode); err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"confirmed": true})
	case isPerson && action == "remind" && post:
		if err := h.estate.Remind(r.Context(), dev.OwnerID, person); err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"sent": true})
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "estate endpoint not found")
	}
}

func (h *Handler) handleEstateGet(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	read := h.estate.Status
	if dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		read = h.estate.Overview
	}
	raw, err := read(r.Context(), dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeRawJSON(w, http.StatusOK, raw)
}

// estateProof checks the unlock proof bound to the exact request payload.
func (h *Handler) estateProof(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, op string, payload any, reqDigest, prevDigest string, proof *durable.ApprovalUnlockProof) bool {
	sha, err := ComputeJSONActionPayloadSHA256(op, dev.OwnerID, payload)
	if err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash the request")
		return false
	}
	if status, code, msg := h.verifySafetyUnlockProof(r.Context(), dev, op, sha, reqDigest, prevDigest, proof); status != 0 {
		writeAppError(w, status, code, msg)
		return false
	}
	return true
}

func (h *Handler) handleEstateSetup(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var body estateSetupRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if !h.estateProof(w, r, dev, EstateSetupOp, body.EstateSetupInput, body.RequestDigest, body.PreviewDigest, body.UnlockProof) {
		return
	}
	raw, err := h.estate.Setup(r.Context(), dev.OwnerID, &body.EstateSetupInput)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	// The response carries the parts, which exist nowhere else.
	defer clear(raw)
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleEstateAway(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var body estateAwayRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	var until time.Time
	if value := strings.TrimSpace(body.AwayUntil); value != "" {
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "away_until must be an RFC 3339 time")
			return
		}
		until = parsed
		if !h.estateProof(w, r, dev, EstateAwayOp, map[string]any{"away_until": body.AwayUntil}, body.RequestDigest, body.PreviewDigest, body.UnlockProof) {
			return
		}
	}
	if err := h.estate.SetAway(r.Context(), dev.OwnerID, until); err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"away_until": body.AwayUntil})
}

func (h *Handler) handleEstateCheckin(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var body estateCheckinRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	raw, err := h.estate.Checkin(r.Context(), dev.OwnerID, body.ChallengeNonce)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeRawJSON(w, http.StatusOK, raw)
}

func (h *Handler) handleEstateResume(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var body estateResumeRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if !h.estateProof(w, r, dev, EstateResumeOp, map[string]any{}, body.RequestDigest, body.PreviewDigest, body.UnlockProof) {
		return
	}
	if err := h.estate.Resume(r.Context(), dev.OwnerID); err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"resumed": true})
}

func retryAfterSeconds(d time.Duration) string {
	return strconv.Itoa(max(1, int((d+time.Second-1)/time.Second)))
}

// handleEstateOpen serves the people the owner chose. They have no account, so
// the parts are the only credential and every answer stays minimal.
func (h *Handler) handleEstateOpen(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	for _, key := range []string{"ip:" + remoteAddrIP(r.RemoteAddr), "global"} {
		if !h.estateOpenLimiter.Allow(key) {
			w.Header().Set("Retry-After", retryAfterSeconds(h.estateOpenLimiter.retryAfter(key)))
			writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "too many attempts, wait and try again")
			return
		}
	}
	refuse := func() {
		writeAppError(w, http.StatusForbidden, codeEstateNotOpenable, "this cannot be opened")
	}
	if h.estate == nil {
		refuse()
		return
	}
	var body estateSharesRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	started := false
	err := h.estate.Open(r.Context(), principal.OwnerID, body.Shares, func(data io.Reader, size int64) error {
		control := http.NewResponseController(w)
		// Large exports outlast the usual write deadline.
		if err := control.SetWriteDeadline(time.Now().Add(estateOpenWriteWindow)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return err
		}
		w.Header().Set("Content-Type", "application/x-tar")
		w.Header().Set("Content-Disposition", `attachment; filename="aura-estate.tar"`)
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		started = true
		w.WriteHeader(http.StatusOK)
		if _, err := io.Copy(w, data); err != nil {
			return err
		}
		if err := control.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return err
		}
		return nil
	})
	switch {
	case err == nil:
		h.PublishSystemEvent(principal.OwnerID, wsTypeEstateChanged, "open_pending_shred")
	case started:
		h.logger.WarnContext(r.Context(), "estate download did not finish", "component", "app", "err", err)
	case fault.HasCode(err, codeEstateQuorum):
		writeAppError(w, http.StatusForbidden, codeEstateQuorum, "these parts do not open it")
	case fault.HasCode(err, codeEstateNotOpenable):
		refuse()
	default:
		h.logger.WarnContext(r.Context(), "estate open failed", "component", "app", "err", err)
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "it could not be opened, try again later")
	}
}
