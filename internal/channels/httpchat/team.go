package httpchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	routeTeamGroups       = "/v1/team/groups"
	routeTeamGroupsPrefix = "/v1/team/groups/"
	maxTeamListLimit      = 50
	defaultTeamListLimit  = 20
	teamEventQueueSize    = 64
	defaultTeamKeepalive  = 15 * time.Second
	maxSSEStreamsPerKey   = 4
)

type TeamGroupFilter struct {
	OwnerID   string
	SessionID string
	View      string
	Limit     int
}

type TeamMessageRequest struct {
	OwnerID   string
	GroupID   string
	ChildID   string
	Message   string
	Interrupt bool
}

type TeamMessageResult struct {
	GroupID       string `json:"group_id"`
	Round         int    `json:"round"`
	ChildID       string `json:"child_id"`
	State         string `json:"state"`
	DeliveredMode string `json:"delivered_mode"`
}

type TeamCancelResult struct {
	GroupID      string   `json:"group_id"`
	CancelledIDs []string `json:"cancelled_ids"`
	State        string   `json:"state"`
}

type TeamService interface {
	ListGroups(ctx context.Context, filter *TeamGroupFilter) ([]json.RawMessage, error)
	GetGroup(ctx context.Context, ownerID, groupID string) (json.RawMessage, bool, error)
	SubscribeGroup(groupID string, fn func(payload json.RawMessage, settled bool)) (unsubscribe func())
	MessageTask(ctx context.Context, req *TeamMessageRequest) (TeamMessageResult, error)
	CancelGroup(ctx context.Context, ownerID, groupID string) (TeamCancelResult, error)
}

var (
	errTeamForbidden = errorSpec{
		status: http.StatusForbidden, kind: errorTypePermission, code: "forbidden",
		message: "Team endpoints require an owner API key.",
	}
	errTeamNotFound = errorSpec{
		status: http.StatusNotFound, kind: errorTypeInvalidRequest, code: "not_found",
		message: "The requested team group was not found.",
	}
	errTeamConflict = errorSpec{
		status: http.StatusConflict, kind: errorTypeInvalidRequest, code: "conflict",
		message: "The team group cannot accept this action in its current state.",
	}
	errTeamTooManyStreams = errorSpec{
		status: http.StatusTooManyRequests, kind: errorTypeRateLimit, code: "too_many_streams",
		message: "Too many active team event streams for this API key.",
	}
	errTeamUnavailable = errorSpec{
		status: http.StatusServiceUnavailable, kind: errorTypeServer, code: "unavailable",
		message: "Team service is unavailable.",
	}
)

func (h *Handler) matchTeamRoute(path string) (route, bool) {
	if path == routeTeamGroups {
		return route{
			method:    http.MethodGet,
			skipSlots: true,
			serve:     h.serveTeamListGroups,
		}, true
	}
	if !strings.HasPrefix(path, routeTeamGroupsPrefix) {
		return route{}, false
	}
	rest := strings.TrimPrefix(path, routeTeamGroupsPrefix)
	if rest == "" {
		return route{}, false
	}
	groupID, action, hasSlash := strings.Cut(rest, "/")
	if groupID == "" || strings.Contains(action, "/") {
		return route{}, false
	}
	if !hasSlash {
		return route{
			method:    http.MethodGet,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.serveTeamGetGroup(w, r, caller, groupID)
			},
		}, true
	}
	switch action {
	case "events":
		return route{
			method:    http.MethodGet,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.serveTeamGroupEvents(w, r, caller, groupID)
			},
		}, true
	case "message":
		return route{
			method:    http.MethodPost,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.serveTeamGroupMessage(w, r, caller, groupID)
			},
		}, true
	case "cancel":
		return route{
			method:    http.MethodPost,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.serveTeamGroupCancel(w, r, caller, groupID)
			},
		}, true
	default:
		return route{}, false
	}
}

func (h *Handler) requireTeamOwner(ctx context.Context, w http.ResponseWriter, caller *Principal) bool {
	if caller == nil || caller.Class != principal.ClassOwner {
		h.reject(ctx, w, &errTeamForbidden, "owner_required")
		return false
	}
	return true
}

func (h *Handler) writeTeamError(ctx context.Context, w http.ResponseWriter, err error) {
	code, _ := fault.InnerCodeString(err)
	switch code {
	case "staff_group_not_found", "not_found", "child_not_found":
		h.reject(ctx, w, &errTeamNotFound, code)
	case "staff_group_paused", "staff_group_closed", "staff_task_not_messageable", "conflict":
		h.reject(ctx, w, &errTeamConflict, code)
	case "invalid_argument", "staff_invalid_argument":
		h.reject(ctx, w, &errInvalidRequest, code)
	case "staff_permission_denied", "permission_denied", "forbidden":
		h.reject(ctx, w, &errTeamForbidden, code)
	case "unavailable", "staff_unavailable":
		h.reject(ctx, w, &errTeamUnavailable, code)
	default:
		h.logger.ErrorContext(ctx, "team http request failed", "component", "http", "error", err)
		h.reject(ctx, w, &errInternal, "team_error")
	}
}

func (h *Handler) serveTeamListGroups(w http.ResponseWriter, r *http.Request, caller *Principal) {
	ctx := r.Context()
	if !h.requireTeamOwner(ctx, w, caller) {
		return
	}
	q := r.URL.Query()
	view := strings.ToLower(strings.TrimSpace(q.Get("view")))
	if view == "" {
		view = "active"
	}
	switch view {
	case "active", "recent", "all":
	default:
		h.reject(ctx, w, &errInvalidRequest, "invalid_view")
		return
	}
	limit := defaultTeamListLimit
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > maxTeamListLimit {
			h.reject(ctx, w, &errInvalidRequest, "invalid_limit")
			return
		}
		limit = parsed
	}
	groups, err := h.team.ListGroups(ctx, &TeamGroupFilter{
		OwnerID:   caller.ID,
		SessionID: strings.TrimSpace(q.Get("session_id")),
		View:      view,
		Limit:     limit,
	})
	if err != nil {
		h.writeTeamError(ctx, w, err)
		return
	}
	if groups == nil {
		groups = []json.RawMessage{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at": time.Now().UTC().Format(time.RFC3339Nano),
		"groups":       groups,
	})
}

func (h *Handler) serveTeamGetGroup(w http.ResponseWriter, r *http.Request, caller *Principal, groupID string) {
	ctx := r.Context()
	if !h.requireTeamOwner(ctx, w, caller) {
		return
	}
	raw, found, err := h.team.GetGroup(ctx, caller.ID, strings.TrimSpace(groupID))
	if err != nil {
		h.writeTeamError(ctx, w, err)
		return
	}
	if !found || len(raw) == 0 {
		h.reject(ctx, w, &errTeamNotFound, "not_found")
		return
	}
	writeJSON(w, http.StatusOK, raw)
}

func (h *Handler) serveTeamGroupMessage(w http.ResponseWriter, r *http.Request, caller *Principal, groupID string) {
	ctx := r.Context()
	if !h.requireTeamOwner(ctx, w, caller) {
		return
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != contentTypeJSON {
		h.reject(ctx, w, &errUnsupportedMediaType, "content_type")
		return
	}
	if r.ContentLength > h.maxBodyBytes {
		h.reject(ctx, w, &errRequestTooLarge, "body_too_large")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.maxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			h.reject(ctx, w, &errRequestTooLarge, "body_too_large")
			return
		}
		h.reject(ctx, w, &errInvalidRequest, "body_unreadable")
		return
	}
	var payload struct {
		ChildID   string `json:"child_id"`
		Message   string `json:"message"`
		Interrupt bool   `json:"interrupt"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		h.reject(ctx, w, &errBodyNotJSON, "invalid_json")
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		h.reject(ctx, w, &errBodyNotJSON, "trailing_json")
		return
	}
	msg := strings.TrimSpace(payload.Message)
	if msg == "" {
		h.reject(ctx, w, &errInvalidRequest, "missing_message")
		return
	}
	childID := strings.TrimSpace(payload.ChildID)
	if childID == "" {
		if after, ok := strings.CutPrefix(strings.TrimSpace(groupID), "child:"); ok {
			childID = strings.TrimSpace(after)
		}
	}
	if childID == "" {
		h.reject(ctx, w, &errInvalidRequest, "missing_child_id")
		return
	}
	res, err := h.team.MessageTask(ctx, &TeamMessageRequest{
		OwnerID:   caller.ID,
		GroupID:   strings.TrimSpace(groupID),
		ChildID:   childID,
		Message:   msg,
		Interrupt: payload.Interrupt,
	})
	if err != nil {
		h.writeTeamError(ctx, w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (h *Handler) serveTeamGroupCancel(w http.ResponseWriter, r *http.Request, caller *Principal, groupID string) {
	ctx := r.Context()
	if !h.requireTeamOwner(ctx, w, caller) {
		return
	}
	if r.ContentLength > h.maxBodyBytes {
		h.reject(ctx, w, &errRequestTooLarge, "body_too_large")
		return
	}
	if r.Body != nil {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.maxBodyBytes))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				h.reject(ctx, w, &errRequestTooLarge, "body_too_large")
				return
			}
			h.reject(ctx, w, &errInvalidRequest, "body_unreadable")
			return
		}
		if len(bytes.TrimSpace(body)) > 0 {
			if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != contentTypeJSON {
				h.reject(ctx, w, &errUnsupportedMediaType, "content_type")
				return
			}
			var payload struct{}
			dec := json.NewDecoder(bytes.NewReader(body))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&payload); err != nil {
				h.reject(ctx, w, &errBodyNotJSON, "invalid_json")
				return
			}
			if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
				h.reject(ctx, w, &errBodyNotJSON, "trailing_json")
				return
			}
		}
	}
	res, err := h.team.CancelGroup(ctx, caller.ID, strings.TrimSpace(groupID))
	if err != nil {
		h.writeTeamError(ctx, w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type teamSSEItem struct {
	payload json.RawMessage
	settled bool
}

func isTeamGroupJSONSettled(raw json.RawMessage) bool {
	var st struct {
		State string `json:"state"`
	}
	if json.Unmarshal(raw, &st) != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(st.State)) {
	case "done", "partial", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func (h *Handler) serveTeamGroupEvents(w http.ResponseWriter, r *http.Request, caller *Principal, groupID string) {
	ctx := r.Context()
	if !h.requireTeamOwner(ctx, w, caller) {
		return
	}
	if !h.sseSlots.acquire(caller.KeyID) {
		w.Header().Set("Retry-After", overloadRetryAfter)
		h.reject(ctx, w, &errTeamTooManyStreams, "sse_stream_limit")
		return
	}
	defer h.sseSlots.release(caller.KeyID)

	ch := make(chan teamSSEItem, teamEventQueueSize)
	unsub := h.team.SubscribeGroup(strings.TrimSpace(groupID), func(payload json.RawMessage, settled bool) {
		item := teamSSEItem{payload: payload, settled: settled}
		select {
		case ch <- item:
		default:
			if settled {
				select {
				case <-ch:
				default:
				}
				select {
				case ch <- item:
				default:
				}
			}
		}
	})
	if unsub != nil {
		defer unsub()
	}

	initial, found, err := h.team.GetGroup(ctx, caller.ID, strings.TrimSpace(groupID))
	if err != nil {
		h.writeTeamError(ctx, w, err)
		return
	}
	if !found || len(initial) == 0 {
		h.reject(ctx, w, &errTeamNotFound, "not_found")
		return
	}

	rc := http.NewResponseController(w)
	if dErr := rc.SetWriteDeadline(time.Time{}); dErr != nil && !errors.Is(dErr, http.ErrNotSupported) {
		h.logger.ErrorContext(ctx, "team sse deadline clear failed", "component", "http", "error", dErr)
		h.reject(ctx, w, &errInternal, "sse_deadline")
		return
	}
	header := w.Header()
	header.Set("Content-Type", contentTypeEventStream)
	header.Set("Cache-Control", "no-cache")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if fErr := rc.Flush(); fErr != nil {
		return
	}

	writeFrame := func(raw string) error {
		if dErr := rc.SetWriteDeadline(time.Now().Add(writeDeadline)); dErr != nil && !errors.Is(dErr, http.ErrNotSupported) {
			return dErr
		}
		if _, wErr := w.Write([]byte(raw)); wErr != nil {
			return wErr
		}
		if fErr := rc.Flush(); fErr != nil {
			return fErr
		}
		if dErr := rc.SetWriteDeadline(time.Time{}); dErr != nil && !errors.Is(dErr, http.ErrNotSupported) {
			return dErr
		}
		return nil
	}
	writeGroup := func(payload json.RawMessage) error {
		var b strings.Builder
		b.WriteString("event: group\ndata: ")
		b.Write(payload)
		b.WriteString("\n\n")
		return writeFrame(b.String())
	}

	if err := writeGroup(initial); err != nil {
		return
	}
	if isTeamGroupJSONSettled(initial) {
		return
	}

	keepalive := h.teamKeepalive
	if keepalive <= 0 {
		keepalive = defaultTeamKeepalive
	}
	ticker := time.NewTicker(keepalive)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := writeFrame(": keepalive\n\n"); err != nil {
				return
			}
		case item := <-ch:
			if err := writeGroup(item.payload); err != nil {
				return
			}
			if item.settled {
				return
			}
		}
	}
}
