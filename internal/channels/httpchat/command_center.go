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

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	routeCommandCenterRuns        = "/v1/command-center/runs"
	routeCommandCenterRunsPrefix  = "/v1/command-center/runs/"
	maxCommandCenterListLimit     = 50
	defaultCommandCenterListLimit = 20
	commandCenterReplayPageSize   = 100
	maxCommandCenterReplayTotal   = 512
	maxSSEStreamsPerKey           = 4
	defaultCommandCenterKeepalive = 15 * time.Second
	commandCenterEventQueueSize   = 64
)

var (
	errCommandCenterForbidden = errorSpec{
		status: http.StatusForbidden, kind: errorTypePermission, code: "forbidden",
		message: "Command Center endpoints require an owner API key.",
	}
	errCommandCenterNotFound = errorSpec{
		status: http.StatusNotFound, kind: errorTypeInvalidRequest, code: "run_not_found",
		message: "The requested Command Center run was not found.",
	}
	errCommandCenterConflict = errorSpec{
		status: http.StatusConflict, kind: errorTypeInvalidRequest, code: "run_conflict",
		message: "The Command Center run cannot accept this action in its current state.",
	}
	errCommandCenterTooManyStreams = errorSpec{
		status: http.StatusTooManyRequests, kind: errorTypeRateLimit, code: "too_many_streams",
		message: "Too many active Command Center event streams for this API key.",
	}
)

func (h *Handler) matchCommandCenterRoute(path string) (route, bool) {
	if path == routeCommandCenterRuns {
		return route{
			method:    http.MethodGet,
			skipSlots: true,
			serve:     h.serveCommandCenterListRuns,
		}, true
	}
	if !strings.HasPrefix(path, routeCommandCenterRunsPrefix) {
		return route{}, false
	}
	rest := strings.TrimPrefix(path, routeCommandCenterRunsPrefix)
	if rest == "" {
		return route{}, false
	}
	runID, action, hasSlash := strings.Cut(rest, "/")
	if runID == "" || strings.Contains(action, "/") {
		return route{}, false
	}
	if !hasSlash {
		return route{
			method:    http.MethodGet,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.serveCommandCenterGetRun(w, r, caller, runID)
			},
		}, true
	}
	switch action {
	case "events":
		return route{
			method:    http.MethodGet,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.serveCommandCenterEvents(w, r, caller, runID)
			},
		}, true
	case "steer":
		return route{
			method:    http.MethodPost,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.serveCommandCenterSteer(w, r, caller, runID)
			},
		}, true
	case "cancel":
		return route{
			method:    http.MethodPost,
			skipSlots: true,
			serve: func(w http.ResponseWriter, r *http.Request, caller *Principal) {
				h.serveCommandCenterCancel(w, r, caller, runID)
			},
		}, true
	default:
		return route{}, false
	}
}

func (h *Handler) requireCommandCenterOwner(ctx context.Context, w http.ResponseWriter, caller *Principal) bool {
	if caller == nil || caller.Class != principal.ClassOwner {
		h.reject(ctx, w, &errCommandCenterForbidden, "owner_required")
		return false
	}
	return true
}

func (h *Handler) writeCommandCenterError(ctx context.Context, w http.ResponseWriter, err error) {
	code, _ := fault.InnerCodeString(err)
	switch code {
	case "cc_run_not_found":
		h.reject(ctx, w, &errCommandCenterNotFound, "run_not_found")
	case "cc_run_terminal", "cc_message_limit_exceeded", "cc_budget_exceeded":
		h.reject(ctx, w, &errCommandCenterConflict, code)
	case "cc_invalid_argument":
		h.reject(ctx, w, &errInvalidRequest, code)
	case "cc_permission_denied":
		h.reject(ctx, w, &errCommandCenterForbidden, code)
	default:
		h.logger.ErrorContext(ctx, "command center http request failed", "component", "http", "error", err)
		h.reject(ctx, w, &errInternal, "command_center_error")
	}
}

func isValidCommandCenterState(state cc.RunState) bool {
	switch state {
	case cc.RunStateRunning,
		cc.RunStateAwaitingClarification,
		cc.RunStateAwaitingApproval,
		cc.RunStateVerifying,
		cc.RunStateSucceeded,
		cc.RunStateFailed,
		cc.RunStateCancelled,
		cc.RunStateInterrupted:
		return true
	default:
		return false
	}
}

func (h *Handler) serveCommandCenterListRuns(w http.ResponseWriter, r *http.Request, caller *Principal) {
	ctx := r.Context()
	if !h.requireCommandCenterOwner(ctx, w, caller) {
		return
	}
	stateFilter := cc.RunState(strings.TrimSpace(r.URL.Query().Get("state")))
	if stateFilter != "" && !isValidCommandCenterState(stateFilter) {
		h.reject(ctx, w, &errInvalidRequest, "invalid_state")
		return
	}
	limit := defaultCommandCenterListLimit
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 {
			h.reject(ctx, w, &errInvalidRequest, "invalid_limit")
			return
		}
		limit = min(parsed, maxCommandCenterListLimit)
	}
	runs, err := h.commandCenter.ListRuns(ctx, stateFilter, limit)
	if err != nil {
		h.writeCommandCenterError(ctx, w, err)
		return
	}
	if runs == nil {
		runs = []cc.CommandCenterSnapshot{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (h *Handler) serveCommandCenterGetRun(w http.ResponseWriter, r *http.Request, caller *Principal, runID string) {
	ctx := r.Context()
	if !h.requireCommandCenterOwner(ctx, w, caller) {
		return
	}
	includePanel := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_panel")), "true")
	snap, err := h.commandCenter.GetSnapshot(ctx, runID, includePanel)
	if err != nil {
		h.writeCommandCenterError(ctx, w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (h *Handler) serveCommandCenterSteer(w http.ResponseWriter, r *http.Request, caller *Principal, runID string) {
	ctx := r.Context()
	if !h.requireCommandCenterOwner(ctx, w, caller) {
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
		Message string `json:"message"`
		Target  string `json:"target"`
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
	seq, err := h.commandCenter.SteerRun(ctx, runID, msg, strings.TrimSpace(payload.Target))
	if err != nil {
		h.writeCommandCenterError(ctx, w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"run_id": runID,
		"seq":    seq,
	})
}

func (h *Handler) serveCommandCenterCancel(w http.ResponseWriter, r *http.Request, caller *Principal, runID string) {
	ctx := r.Context()
	if !h.requireCommandCenterOwner(ctx, w, caller) {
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
	state, err := h.commandCenter.CancelRun(ctx, runID)
	if err != nil {
		h.writeCommandCenterError(ctx, w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"run_id": runID,
		"state":  state,
	})
}

type sseEventItem struct {
	event string
	id    string
	data  any
	done  bool
}

type channelHubObserver struct {
	ch chan sseEventItem
}

func (o *channelHubObserver) OnSnapshot(_ context.Context, snap *cc.CommandCenterSnapshot) {
	if snap == nil {
		return
	}
	cp := *snap
	item := sseEventItem{
		event: "snapshot",
		data:  &cp,
		done:  cp.State.IsTerminal(),
	}
	select {
	case o.ch <- item:
	default:
		if item.done {
			select {
			case <-o.ch:
			default:
			}
			select {
			case o.ch <- item:
			default:
			}
		}
	}
}

func (o *channelHubObserver) OnBoardMessage(_ context.Context, msg *cc.BoardMessage) {
	if msg == nil {
		return
	}
	cp := *msg
	item := sseEventItem{
		event: "board_message",
		id:    strconv.FormatInt(cp.Seq, 10),
		data:  &cp,
	}
	select {
	case o.ch <- item:
	default:
	}
}

func parseSinceCursor(r *http.Request) (int64, error) {
	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			return 0, errors.New("invalid Last-Event-ID")
		}
		return v, nil
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			return 0, errors.New("invalid since")
		}
		return v, nil
	}
	return 0, nil
}

func (h *Handler) serveCommandCenterEvents(w http.ResponseWriter, r *http.Request, caller *Principal, runID string) {
	ctx := r.Context()
	if !h.requireCommandCenterOwner(ctx, w, caller) {
		return
	}
	since, err := parseSinceCursor(r)
	if err != nil {
		h.reject(ctx, w, &errInvalidRequest, "invalid_since")
		return
	}
	if !h.sseSlots.acquire(caller.KeyID) {
		w.Header().Set("Retry-After", overloadRetryAfter)
		h.reject(ctx, w, &errCommandCenterTooManyStreams, "sse_stream_limit")
		return
	}
	defer h.sseSlots.release(caller.KeyID)

	obs := &channelHubObserver{ch: make(chan sseEventItem, commandCenterEventQueueSize)}
	unsub := h.commandCenter.Subscribe(runID, obs)
	defer unsub()

	snap, err := h.commandCenter.GetSnapshot(ctx, runID, true)
	if err != nil {
		h.writeCommandCenterError(ctx, w, err)
		return
	}
	var missed []cc.BoardMessage
	cursor := since
	for len(missed) < maxCommandCenterReplayTotal {
		pageSize := min(commandCenterReplayPageSize, maxCommandCenterReplayTotal-len(missed))
		batch, lErr := h.commandCenter.ListMessages(ctx, runID, cursor, pageSize)
		if lErr != nil {
			h.writeCommandCenterError(ctx, w, lErr)
			return
		}
		if len(batch) == 0 {
			break
		}
		missed = append(missed, batch...)
		cursor = batch[len(batch)-1].Seq
		if len(batch) < pageSize {
			break
		}
	}

	rc := http.NewResponseController(w)
	if dErr := rc.SetWriteDeadline(time.Time{}); dErr != nil && !errors.Is(dErr, http.ErrNotSupported) {
		h.logger.ErrorContext(ctx, "command center sse deadline clear failed", "component", "http", "error", dErr)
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
	writeEvent := func(eventName, eventID string, payload any) error {
		encoded, mErr := json.Marshal(payload)
		if mErr != nil {
			return mErr
		}
		var b strings.Builder
		if eventID != "" {
			b.WriteString("id: ")
			b.WriteString(eventID)
			b.WriteByte('\n')
		}
		b.WriteString("event: ")
		b.WriteString(eventName)
		b.WriteByte('\n')
		b.WriteString("data: ")
		b.Write(encoded)
		b.WriteString(frameEnd)
		return writeFrame(b.String())
	}

	if err := writeEvent("snapshot", "", snap); err != nil {
		return
	}
	lastEmittedSeq := since
	for i := range missed {
		msg := &missed[i]
		if err := writeEvent("board_message", strconv.FormatInt(msg.Seq, 10), msg); err != nil {
			return
		}
		if msg.Seq > lastEmittedSeq {
			lastEmittedSeq = msg.Seq
		}
	}
	if snap.State.IsTerminal() {
		_ = writeEvent("done", "", map[string]any{"run_id": snap.RunID, "state": snap.State})
		return
	}

	ticker := time.NewTicker(h.commandCenterKeepalive)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := writeFrame(frameKeepalive); err != nil {
				return
			}
		case item := <-obs.ch:
			if item.event == "board_message" {
				if msg, ok := item.data.(*cc.BoardMessage); ok && msg.Seq <= lastEmittedSeq {
					continue
				} else if ok {
					lastEmittedSeq = msg.Seq
				}
			}
			if err := writeEvent(item.event, item.id, item.data); err != nil {
				return
			}
			if item.done {
				if s, ok := item.data.(*cc.CommandCenterSnapshot); ok {
					_ = writeEvent("done", "", map[string]any{"run_id": s.RunID, "state": s.State})
				}
				return
			}
		}
	}
}
