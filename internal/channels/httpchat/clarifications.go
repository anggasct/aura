package httpchat

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	routeClarifications = "/v1/clarifications"
	maxClarifyListLimit = 100
	defaultClarifyLimit = 50
)

var (
	errClarificationPolicyDenied = errorSpec{
		status: http.StatusForbidden, kind: errorTypePermission, code: "policy_denied",
		message: "This endpoint requires owner permissions.",
	}
	errClarificationNotFound = errorSpec{
		status: http.StatusNotFound, kind: errorTypeInvalidRequest, code: "clarification_not_found",
		message: "Clarification was not found.",
	}
	errClarificationConsumed = errorSpec{
		status: http.StatusConflict, kind: errorTypeInvalidRequest, code: "clarification_consumed",
		message: "Clarification was already answered.",
	}
	errClarificationExpired = errorSpec{
		status: http.StatusConflict, kind: errorTypeInvalidRequest, code: "clarification_expired",
		message: "Clarification has expired.",
	}
	errClarificationRunTerminal = errorSpec{
		status: http.StatusConflict, kind: errorTypeInvalidRequest, code: "run_terminal",
		message: "Clarification run is no longer active.",
	}
)

type clarificationSummaryResponse struct {
	TokenID          string                          `json:"token_id"`
	ClarificationID  string                          `json:"clarification_id"`
	SessionID        string                          `json:"session_id"`
	TurnID           string                          `json:"turn_id"`
	Questions        []durable.ClarificationQuestion `json:"questions"`
	DraftAnswers     json.RawMessage                 `json:"draft_answers"`
	CurrentIndex     int                             `json:"current_index"`
	AwaitingFreeText bool                            `json:"awaiting_free_text"`
	State            string                          `json:"state"`
	ExpiresAt        string                          `json:"expires_at"`
}

type answerClarificationBody struct {
	Status   string                        `json:"status"`
	Answers  []durable.ClarificationAnswer `json:"answers,omitempty"`
	FreeText string                        `json:"free_text,omitempty"`
}

func (h *Handler) matchClarificationRoute(path string) (route, bool) {
	if h.clarificationStore == nil {
		return route{}, false
	}
	if path == routeClarifications {
		return route{
			method:    http.MethodGet,
			skipSlots: true,
			serve:     h.serveListClarifications,
		}, true
	}
	if !strings.HasPrefix(path, routeClarifications+"/") {
		return route{}, false
	}
	rest := strings.TrimPrefix(path, routeClarifications+"/")
	if rest == "" {
		return route{}, false
	}
	if tokenID, ok := strings.CutSuffix(rest, "/answer"); ok && tokenID != "" && !strings.Contains(tokenID, "/") {
		if h.clarificationResolver == nil {
			return route{}, false
		}
		return route{
			method:    http.MethodPost,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.serveAnswerClarification(w, r, caller, tokenID)
			},
		}, true
	}
	if !strings.Contains(rest, "/") {
		tokenID := rest
		return route{
			method:    http.MethodGet,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.serveGetClarification(w, r, caller, tokenID)
			},
		}, true
	}
	return route{}, false
}

func (h *Handler) serveListClarifications(w http.ResponseWriter, r *http.Request, caller *Principal) {
	if caller == nil || caller.Class != principal.ClassOwner {
		writeError(w, &errClarificationPolicyDenied)
		return
	}
	limit := defaultClarifyLimit
	if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > maxClarifyListLimit {
			writeError(w, &errorSpec{
				status:  http.StatusBadRequest,
				kind:    errorTypeInvalidRequest,
				code:    "invalid_request",
				message: "limit must be an integer between 1 and 100.",
				param:   "limit",
			})
			return
		}
		limit = parsed
	}
	sessionID := r.URL.Query().Get("session_id")
	items, err := h.clarificationStore.ListOpen(r.Context(), sessionID, limit)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "list clarifications failed", "component", "clarification", "error", err)
		writeError(w, &errorSpec{
			status:  http.StatusInternalServerError,
			kind:    errorTypeServer,
			code:    "internal_error",
			message: "Could not list clarifications.",
		})
		return
	}
	out := make([]clarificationSummaryResponse, 0, len(items))
	for i := range items {
		summary, err := h.toClarificationSummary(&items[i])
		if err != nil {
			h.logger.ErrorContext(r.Context(), "decode clarification questions failed", "component", "clarification", "token_id", items[i].TokenID, "error", err)
			writeError(w, &errorSpec{
				status:  http.StatusInternalServerError,
				kind:    errorTypeServer,
				code:    "internal_error",
				message: "Could not list clarifications.",
			})
			return
		}
		out = append(out, summary)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data":   out,
	})
}

func (h *Handler) serveGetClarification(w http.ResponseWriter, r *http.Request, caller *Principal, tokenID string) {
	if caller == nil || caller.Class != principal.ClassOwner {
		writeError(w, &errClarificationPolicyDenied)
		return
	}
	rec, found, err := h.clarificationStore.GetByToken(r.Context(), tokenID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "get clarification failed", "component", "clarification", "token_id", tokenID, "error", err)
		writeError(w, &errorSpec{
			status:  http.StatusInternalServerError,
			kind:    errorTypeServer,
			code:    "internal_error",
			message: "Could not read clarification.",
		})
		return
	}
	if !found || rec == nil {
		writeError(w, &errClarificationNotFound)
		return
	}
	summary, err := h.toClarificationSummary(rec)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "decode clarification questions failed", "component", "clarification", "token_id", tokenID, "error", err)
		writeError(w, &errorSpec{
			status:  http.StatusInternalServerError,
			kind:    errorTypeServer,
			code:    "internal_error",
			message: "Could not read clarification.",
		})
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (h *Handler) serveAnswerClarification(w http.ResponseWriter, r *http.Request, caller *Principal, tokenID string) {
	if caller == nil || caller.Class != principal.ClassOwner {
		writeError(w, &errClarificationPolicyDenied)
		return
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != contentTypeJSON {
		writeError(w, &errUnsupportedMediaType)
		return
	}
	if r.ContentLength > h.maxBodyBytes {
		writeError(w, &errRequestTooLarge)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.maxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, &errRequestTooLarge)
			return
		}
		writeError(w, &errInvalidRequest)
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var payload answerClarificationBody
	if err := decoder.Decode(&payload); err != nil {
		writeError(w, &errInvalidRequest)
		return
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		writeError(w, &errInvalidRequest)
		return
	}

	res, err := h.clarificationResolver.ResolveComplete(r.Context(), &durable.ResolveClarificationRequest{
		TokenID:    tokenID,
		Status:     payload.Status,
		Answers:    payload.Answers,
		FreeText:   payload.FreeText,
		ResolvedBy: caller.ID,
	})
	if err != nil {
		switch {
		case fault.HasCode(err, durablesqlite.ErrorCodeClarificationNotFound):
			writeError(w, &errClarificationNotFound)
		case fault.HasCode(err, durablesqlite.ErrorCodeClarificationConsumed):
			writeError(w, &errClarificationConsumed)
		case fault.HasCode(err, durablesqlite.ErrorCodeClarificationExpired):
			writeError(w, &errClarificationExpired)
		case fault.HasCode(err, durablesqlite.ErrorCodeRunTerminal):
			writeError(w, &errClarificationRunTerminal)
		case fault.HasCode(err, durablesqlite.ErrorCodeInvalidArgument):
			writeError(w, &errorSpec{
				status:  http.StatusBadRequest,
				kind:    errorTypeInvalidRequest,
				code:    "invalid_request",
				message: "Clarification answer payload is invalid.",
			})
		default:
			h.logger.ErrorContext(r.Context(), "resolve clarification failed", "component", "clarification", "token_id", tokenID, "error", err)
			writeError(w, &errorSpec{
				status:  http.StatusInternalServerError,
				kind:    errorTypeServer,
				code:    "internal_error",
				message: "Could not resolve clarification.",
			})
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token_id": res.Record.TokenID,
		"state":    res.Record.State,
		"status":   res.Resolution.Status,
	})
}

func (h *Handler) toClarificationSummary(rec *durable.PendingClarification) (clarificationSummaryResponse, error) {
	var qs []durable.ClarificationQuestion
	if err := json.Unmarshal([]byte(rec.QuestionsJSON), &qs); err != nil {
		return clarificationSummaryResponse{}, err
	}
	if qs == nil {
		qs = []durable.ClarificationQuestion{}
	}
	draft := json.RawMessage(rec.DraftAnswersJSON)
	if len(draft) == 0 {
		draft = json.RawMessage(`{}`)
	}
	return clarificationSummaryResponse{
		TokenID:          rec.TokenID,
		ClarificationID:  rec.ClarificationID,
		SessionID:        rec.SessionID,
		TurnID:           rec.TurnID,
		Questions:        qs,
		DraftAnswers:     draft,
		CurrentIndex:     rec.CurrentIndex,
		AwaitingFreeText: rec.AwaitingFreeText,
		State:            rec.State,
		ExpiresAt:        rec.ExpiresAt.UTC().Format(time.RFC3339Nano),
	}, nil
}
