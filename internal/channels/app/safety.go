package appchannel

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type SafetyLevelView struct {
	Mode      string `json:"mode"`
	Text      string `json:"text"`
	Source    string `json:"source"`
	ExpiresAt string `json:"expires_at,omitempty"`
	LockedBy  string `json:"locked_by,omitempty"`
}

type SafetyExceptionView struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	Effect     string `json:"effect"`
	Group      string `json:"group,omitempty"`
	Target     string `json:"target,omitempty"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	ExpiresAt  string `json:"expires_at,omitempty"`
	NeedsProof bool   `json:"needs_proof"`
}

type SafetyFullAccessView struct {
	On        bool   `json:"on"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

type SafetyStoppedView struct {
	On             bool            `json:"on"`
	ConstitutionOn bool            `json:"constitution_on,omitempty"`
	At             string          `json:"at,omitempty"`
	Ended          []halt.StopItem `json:"ended"`
}

type SafetyOverviewResponse struct {
	Level      SafetyLevelView       `json:"level"`
	Exceptions []SafetyExceptionView `json:"exceptions"`
	FullAccess SafetyFullAccessView  `json:"full_access"`
	Stopped    SafetyStoppedView     `json:"stopped"`
}

type AddSafetyExceptionRequest struct {
	Effect    string `json:"effect"`
	Group     string `json:"group"`
	Target    string `json:"target,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

type SafetyService interface {
	Overview(ctx context.Context, ownerID string) (SafetyOverviewResponse, error)
	Stop(ctx context.Context, ownerID, haltedOn, reason string) (halt.StopResult, error)
	Resume(ctx context.Context, ownerID string) (halt.ResumeResult, error)
	AddException(ctx context.Context, ownerID, createdOn string, req *AddSafetyExceptionRequest) (SafetyExceptionView, error)
	RemoveException(ctx context.Context, ownerID, exceptionID string) error
}

func isReminderAnswerPath(path string) bool {
	if !strings.HasPrefix(path, "/v1/app/automations/") || !strings.HasSuffix(path, "/answer") {
		return false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/app/automations/"), "/answer")
	return id != "" && !strings.Contains(id, "/")
}

func isHaltExemptPath(path string) bool {
	switch {
	case path == "/v1/app/safety/stop",
		path == "/v1/app/safety/resume",
		path == "/v1/app/operations/"+SafetyResumeOp+"/challenge",
		path == "/v1/app/reviewer/pause",
		// Coming back is how the owner ends a stop for being away.
		path == "/v1/app/estate/resume",
		path == "/v1/app/estate/checkin",
		path == "/v1/app/operations/"+EstateResumeOp+"/challenge",
		strings.HasPrefix(path, "/v1/app/limits/pending/") && strings.HasSuffix(path, "/cancel"),
		strings.HasPrefix(path, "/v1/app/agents/") && strings.HasSuffix(path, "/revoke"),
		strings.HasPrefix(path, "/v1/app/agents/rights/"),
		path == "/v1/app/auth/rotate",
		path == "/v1/app/relay/reconnect",
		isReminderAnswerPath(path),
		strings.HasPrefix(path, "/v1/app/web/"),
		strings.HasPrefix(path, "/v1/app/pair/"),
		strings.HasPrefix(path, "/v1/app/updates/"):
		return true
	default:
		return false
	}
}

func isSessionMessagesPath(path string) bool {
	return strings.HasPrefix(path, "/v1/app/sessions/") && strings.HasSuffix(path, "/messages")
}

type haltedEventAppender interface {
	AppendSequenced(ctx context.Context, sessionID string, e *turn.Event) (uint64, error)
}

func (h *Handler) recordHaltedOwnerMessage(ctx context.Context, dev *appdevice.Device, sessionID, text string) {
	if h == nil || h.sessions == nil || dev == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	appender, ok := h.sessions.(haltedEventAppender)
	if !ok {
		return
	}
	if _, err := h.sessions.Get(ctx, sessionID); err != nil {
		return
	}
	now := time.Now().UTC()
	turnID := "halt-" + rand.Text()
	userPayload, uErr := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: strings.TrimSpace(text)})
	if uErr == nil {
		userEv := turn.Event{
			ID:            "ev-" + rand.Text(),
			SessionID:     sessionID,
			TurnID:        turnID,
			Author:        dev.OwnerID,
			Kind:          turnstore.EventKindMessage,
			SchemaVersion: 1,
			Payload:       userPayload,
			CreatedAt:     now,
		}
		if seq, err := appender.AppendSequenced(ctx, sessionID, &userEv); err == nil {
			userEv.Sequence = seq
			if h.hub != nil {
				h.hub.Publish(dev.OwnerID, &turn.HubFrame{
					Stream:     turn.HubStreamChat,
					Type:       userEv.Kind,
					SessionID:  sessionID,
					TurnID:     turnID,
					SessionSeq: seq,
					Payload:    userPayload,
				})
			}
		}
	}
	replyPayload, rErr := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: halt.OwnerStoppedReply})
	if rErr == nil {
		replyEv := turn.Event{
			ID:            "ev-" + rand.Text(),
			SessionID:     sessionID,
			TurnID:        turnID,
			Author:        turn.AuthorSystem,
			Kind:          turn.EventKindMessageCompleted,
			SchemaVersion: 1,
			Payload:       replyPayload,
			CreatedAt:     now.Add(time.Millisecond),
		}
		if seq, err := appender.AppendSequenced(ctx, sessionID, &replyEv); err == nil {
			replyEv.Sequence = seq
			if h.hub != nil {
				h.hub.Publish(dev.OwnerID, &turn.HubFrame{
					Stream:     turn.HubStreamChat,
					Type:       replyEv.Kind,
					SessionID:  sessionID,
					TurnID:     turnID,
					SessionSeq: seq,
					Payload:    replyPayload,
				})
			}
		}
	}
}

func (h *Handler) checkHaltedMutation(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, path string) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return false
	}
	if isHaltExemptPath(path) {
		return false
	}
	if r.Method == http.MethodPost && isSessionMessagesPath(path) {
		return false
	}
	if h.haltGate == nil {
		return false
	}
	ownerID := principal.OwnerID
	if dev != nil && strings.TrimSpace(dev.OwnerID) != "" {
		ownerID = dev.OwnerID
	}
	halted, err := h.haltGate.IsHalted(r.Context(), ownerID)
	if err != nil || halted {
		writeAppError(w, http.StatusLocked, ErrorCodeAuraStopped, halt.OwnerStoppedReply)
		return true
	}
	return false
}

func (h *Handler) routeSafety(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "owner device is required for safety settings")
		return
	}
	switch {
	case tail == "" && r.Method == http.MethodGet:
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleSafetyOverview(w, r, dev)
	case tail == "stop" && r.Method == http.MethodPost:
		if !dev.HasCapability(appdevice.CapabilityChat) && !dev.HasCapability(appdevice.CapabilityApprovals) {
			writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing required capability: chat or approvals")
			return
		}
		h.handleSafetyStop(w, r, dev)
	case tail == "resume" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		h.handleSafetyResume(w, r, dev)
	case tail == "exceptions" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		h.handleSafetyAddException(w, r, dev)
	case strings.HasPrefix(tail, "exceptions/") && r.Method == http.MethodDelete:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		exceptionID := strings.TrimPrefix(tail, "exceptions/")
		if exceptionID == "" || strings.Contains(exceptionID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "safety exception not found")
			return
		}
		h.handleSafetyDeleteException(w, r, dev, exceptionID)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "safety endpoint not found")
	}
}

func (h *Handler) handleSafetyOverview(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.safety == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "safety service is unavailable")
		return
	}
	overview, err := h.safety.Overview(r.Context(), dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if overview.Exceptions == nil {
		overview.Exceptions = []SafetyExceptionView{}
	}
	if overview.Stopped.Ended == nil {
		overview.Stopped.Ended = []halt.StopItem{}
	}
	writeJSON(w, http.StatusOK, overview)
}

func (h *Handler) handleSafetyStop(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.safety == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "safety service is unavailable")
		return
	}
	var body struct {
		Reason string `json:"reason,omitempty"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)).Decode(&body)
	}
	reason := strings.TrimSpace(body.Reason)
	if reason == "" {
		reason = "owner_stop"
	}
	res, err := h.safety.Stop(r.Context(), dev.OwnerID, dev.ID, reason)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if res.Ended == nil {
		res.Ended = []halt.StopItem{}
	}
	if res.Failed == nil {
		res.Failed = []halt.StopFailure{}
	}
	h.broadcastSafetyChanged(dev.OwnerID, "stopped")
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) ownerLocation() *time.Location {
	if h != nil && h.ownerLoc != nil {
		if loc := h.ownerLoc(); loc != nil {
			return loc
		}
	}
	return time.UTC
}

func (h *Handler) handleSafetyResume(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.safety == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "safety service is unavailable")
		return
	}
	if ov, ovErr := h.safety.Overview(r.Context(), dev.OwnerID); ovErr == nil && ov.Stopped.ConstitutionOn {
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
	}
	var body struct {
		RequestDigest string                       `json:"request_digest,omitempty"`
		PreviewDigest string                       `json:"preview_digest,omitempty"`
		UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	payloadSHA, shaErr := ComputeSafetyResumePayloadSHA256(dev.OwnerID)
	if shaErr != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash resume payload")
		return
	}
	if status, code, msg := h.verifySafetyUnlockProof(
		r.Context(),
		dev,
		SafetyResumeOp,
		payloadSHA,
		body.RequestDigest,
		body.PreviewDigest,
		body.UnlockProof,
	); status != 0 {
		writeAppError(w, status, code, msg)
		return
	}
	res, err := h.safety.Resume(r.Context(), dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if res.Waiting == nil {
		res.Waiting = []halt.WaitingItem{}
	}
	h.broadcastSafetyChanged(dev.OwnerID, "resumed")
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleSafetyAddException(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.safety == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "safety service is unavailable")
		return
	}
	var body AddSafetyExceptionRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	created, err := h.safety.AddException(r.Context(), dev.OwnerID, dev.ID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.broadcastSafetyChanged(dev.OwnerID, "exception_added")
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) handleSafetyDeleteException(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, exceptionID string) {
	if h.safety == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "safety service is unavailable")
		return
	}
	var body struct {
		RequestDigest string                       `json:"request_digest,omitempty"`
		PreviewDigest string                       `json:"preview_digest,omitempty"`
		UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeJSONBody(w, r, &body) {
			return
		}
	}
	payloadSHA, shaErr := ComputeSafetyExceptionDeletePayloadSHA256(dev.OwnerID, exceptionID)
	if shaErr != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash exception delete payload")
		return
	}
	if status, code, msg := h.verifySafetyUnlockProof(
		r.Context(),
		dev,
		SafetyExceptionDeleteOp,
		payloadSHA,
		body.RequestDigest,
		body.PreviewDigest,
		body.UnlockProof,
	); status != 0 {
		writeAppError(w, status, code, msg)
		return
	}
	if err := h.safety.RemoveException(r.Context(), dev.OwnerID, exceptionID); err != nil {
		writeFaultError(w, err)
		return
	}
	h.broadcastSafetyChanged(dev.OwnerID, "exception_removed")
	writeJSON(w, http.StatusOK, struct {
		Deleted bool   `json:"deleted"`
		ID      string `json:"id"`
	}{
		Deleted: true,
		ID:      exceptionID,
	})
}

func (h *Handler) broadcastSafetyChanged(ownerID, action string) {
	h.PublishSystemEvent(ownerID, "safety.changed", action)
}

func (h *Handler) PublishSystemEvent(ownerID, frameType, action string) {
	if h == nil || h.hub == nil || strings.TrimSpace(ownerID) == "" || strings.TrimSpace(frameType) == "" {
		return
	}
	raw, err := json.Marshal(struct {
		Action string `json:"action"`
	}{Action: action})
	if err != nil {
		return
	}
	h.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    frameType,
		Payload: raw,
	})
}
