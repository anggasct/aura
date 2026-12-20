package appchannel

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/diagnostics"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	wsTypeDiagnosticsClientError    = "diagnostics.client_error"
	maxDiagnosticsBodyBytes         = 32 << 10
	diagnosticsRatePerMin           = 30.0
	diagnosticsBurst                = 10.0
	diagnosticsBroadcastWindow      = 60 * time.Second
	diagnosticsLimiterMaxKeys       = 4096
	diagnosticsThrottleMaxKeys      = 4096
	diagnosticsPromoteNoteMaxBytes  = 512
	diagnosticsPromoteMaxBodyBytes  = 4 << 10
	diagnosticsPatchStatusBodyBytes = 1 << 10
)

type DiagnosticsIngestRequest struct {
	Events []diagnostics.Report `json:"events"`
}

type DiagnosticsIngestResponse struct {
	Accepted     int      `json:"accepted"`
	Deduplicated int      `json:"deduplicated"`
	GroupIDs     []string `json:"group_ids"`
}

type DiagnosticsIngestResult struct {
	Accepted        int
	Deduplicated    int
	GroupIDs        []string
	Outcomes        []diagnostics.IngestOutcome
	OpenGroupsCount int
}

type DiagnosticsListResponse struct {
	Summary        diagnostics.Summary      `json:"summary"`
	HealthFindings []health.Finding         `json:"health_findings"`
	Groups         []diagnostics.ErrorGroup `json:"groups"`
	NextCursor     string                   `json:"next_cursor,omitempty"`
}

type DiagnosticsDetailResponse struct {
	Group  diagnostics.ErrorGroup   `json:"group"`
	Events []diagnostics.ErrorEvent `json:"events"`
}

type DiagnosticsStatusRequest struct {
	Status string `json:"status"`
}

type DiagnosticsStatusResponse struct {
	Group diagnostics.ErrorGroup `json:"group"`
}

type DiagnosticsPromoteRequest struct {
	Note string `json:"note,omitempty"`
}

type DiagnosticsPromoteResponse struct {
	Group             diagnostics.ErrorGroup `json:"group"`
	LimitationEntryID string                 `json:"limitation_entry_id"`
}

type DiagnosticsDeleteResponse struct {
	Deleted bool   `json:"deleted"`
	ID      string `json:"id"`
}

type DiagnosticsService interface {
	Ingest(ctx context.Context, deviceID string, events []diagnostics.Report) (*DiagnosticsIngestResult, error)
	List(ctx context.Context, filter diagnostics.ListFilter) (*DiagnosticsListResponse, error)
	Get(ctx context.Context, groupID string) (*DiagnosticsDetailResponse, error)
	SetStatus(ctx context.Context, groupID, status string) (diagnostics.ErrorGroup, int, error)
	PromoteLimitation(ctx context.Context, groupID, note string) (diagnostics.ErrorGroup, string, error)
	Delete(ctx context.Context, groupID string) (int, error)
}

type tokenBucketState struct {
	tokens float64
	last   time.Time
}

type tokenBucketLimiter struct {
	mu         sync.Mutex
	ratePerSec float64
	burst      float64
	clock      func() time.Time
	buckets    map[string]tokenBucketState
}

func newTokenBucketLimiter(perMinute, burst float64, clock func() time.Time) *tokenBucketLimiter {
	if perMinute <= 0 {
		perMinute = diagnosticsRatePerMin
	}
	if burst <= 0 {
		burst = diagnosticsBurst
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &tokenBucketLimiter{
		ratePerSec: perMinute / 60.0,
		burst:      burst,
		clock:      clock,
		buckets:    map[string]tokenBucketState{},
	}
}

func (l *tokenBucketLimiter) refillLocked(key string, now time.Time) tokenBucketState {
	b, ok := l.buckets[key]
	if !ok {
		return tokenBucketState{tokens: l.burst, last: now}
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens = min(l.burst, b.tokens+elapsed*l.ratePerSec)
		b.last = now
	}
	return b
}

func (l *tokenBucketLimiter) evictIfFullLocked(key string, now time.Time) {
	if len(l.buckets) < diagnosticsLimiterMaxKeys {
		return
	}
	if _, exists := l.buckets[key]; exists {
		return
	}
	fullRefillWindow := time.Duration(l.burst/l.ratePerSec) * time.Second
	for k, b := range l.buckets {
		if now.Sub(b.last) >= fullRefillWindow {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) < diagnosticsLimiterMaxKeys {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	for k, b := range l.buckets {
		if oldestKey == "" || b.last.Before(oldestTime) {
			oldestKey = k
			oldestTime = b.last
		}
	}
	if oldestKey != "" {
		delete(l.buckets, oldestKey)
	}
}

func (l *tokenBucketLimiter) CanSpend(key string, cost int) bool {
	if l == nil || cost <= 0 {
		return false
	}
	now := l.clock().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.refillLocked(key, now)
	return b.tokens >= float64(cost)
}

func (l *tokenBucketLimiter) AllowN(key string, cost int) bool {
	if l == nil || cost <= 0 {
		return false
	}
	now := l.clock().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.evictIfFullLocked(key, now)
	b := l.refillLocked(key, now)
	need := float64(cost)
	if b.tokens < need {
		l.buckets[key] = b
		return false
	}
	b.tokens -= need
	l.buckets[key] = b
	return true
}

type diagnosticsBroadcastThrottle struct {
	mu       sync.Mutex
	window   time.Duration
	clock    func() time.Time
	lastSent map[string]time.Time
}

func newDiagnosticsBroadcastThrottle(window time.Duration, clock func() time.Time) *diagnosticsBroadcastThrottle {
	if window <= 0 {
		window = diagnosticsBroadcastWindow
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &diagnosticsBroadcastThrottle{
		window:   window,
		clock:    clock,
		lastSent: map[string]time.Time{},
	}
}

func (t *diagnosticsBroadcastThrottle) Allow(groupID string, force bool) bool {
	if t == nil {
		return false
	}
	now := t.clock().UTC()
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.lastSent) >= diagnosticsThrottleMaxKeys {
		for k, ts := range t.lastSent {
			if now.Sub(ts) >= t.window {
				delete(t.lastSent, k)
			}
		}
		if _, exists := t.lastSent[groupID]; !exists && len(t.lastSent) >= diagnosticsThrottleMaxKeys {
			var oldestKey string
			var oldestTime time.Time
			for k, ts := range t.lastSent {
				if oldestKey == "" || ts.Before(oldestTime) {
					oldestKey = k
					oldestTime = ts
				}
			}
			if oldestKey != "" {
				delete(t.lastSent, oldestKey)
			}
		}
	}
	if !force {
		if prev, ok := t.lastSent[groupID]; ok && now.Sub(prev) < t.window {
			return false
		}
	}
	t.lastSent[groupID] = now
	return true
}

func requireOwnerDiagnosticsIngest(w http.ResponseWriter, dev *appdevice.Device) bool {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "owner device is required for client diagnostics")
		return false
	}
	if !dev.HasCapability(appdevice.CapabilityChat) && !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing required capability: chat or config_admin")
		return false
	}
	return true
}

func decodeCappedJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, allowEmpty bool, dst any) bool {
	defer func() { _ = r.Body.Close() }()
	limited := http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if allowEmpty && errors.Is(err, io.EOF) {
			return true
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "diagnostics payload exceeds size limit")
			return false
		}
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid json request body")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "diagnostics payload exceeds size limit")
			return false
		}
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "unexpected trailing data in json body")
		return false
	}
	return true
}

func writeDiagnosticsError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	switch {
	case fault.HasCode(err, diagnostics.ErrorCodeInvalidArgument):
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
	case fault.HasCode(err, diagnostics.ErrorCodeNotFound):
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, err.Error())
	case fault.HasCode(err, diagnostics.ErrorCodeDisabled):
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, err.Error())
	default:
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "diagnostics operation failed")
	}
}

func (h *Handler) broadcastDiagnosticsEvent(ownerID, action string, group *diagnostics.ErrorGroup, openGroupsCount int, force bool) {
	if h == nil || h.hub == nil || group == nil || strings.TrimSpace(ownerID) == "" {
		return
	}
	if !h.diagnosticsThrottle.Allow(group.ID, force) {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"action":            action,
		"group_id":          group.ID,
		"client_platform":   group.ClientPlatform,
		"kind":              group.Kind,
		"severity":          group.Severity,
		"status":            group.Status,
		"title":             group.Title,
		"occurrence_count":  group.OccurrenceCount,
		"open_groups_count": openGroupsCount,
	})
	if err != nil {
		return
	}
	h.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    wsTypeDiagnosticsClientError,
		Payload: payload,
	})
}

func (h *Handler) handleDiagnosticsIngest(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !requireOwnerDiagnosticsIngest(w, dev) {
		return
	}
	if h.diagnostics == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "diagnostics service is unavailable")
		return
	}
	if !h.diagnosticsLimiter.CanSpend(dev.ID, 1) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "diagnostics rate limit exceeded")
		return
	}
	var req DiagnosticsIngestRequest
	if !decodeCappedJSONBody(w, r, maxDiagnosticsBodyBytes, false, &req) {
		return
	}
	if len(req.Events) == 0 || len(req.Events) > diagnostics.MaxBatchEvents {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "events batch must contain between 1 and 10 items")
		return
	}
	if !h.diagnosticsLimiter.AllowN(dev.ID, len(req.Events)) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "diagnostics rate limit exceeded")
		return
	}

	res, err := h.diagnostics.Ingest(r.Context(), dev.ID, req.Events)
	if err != nil {
		writeDiagnosticsError(w, err)
		return
	}
	for i := range res.Outcomes {
		oc := &res.Outcomes[i]
		if oc.Ignored {
			continue
		}
		action := "recorded"
		force := false
		if oc.Reopened {
			action = "reopened"
			force = true
		}
		h.broadcastDiagnosticsEvent(cmp.Or(dev.OwnerID, dev.PrincipalID), action, &oc.Group, res.OpenGroupsCount, force)
	}
	groupIDs := res.GroupIDs
	if groupIDs == nil {
		groupIDs = []string{}
	}
	writeJSON(w, http.StatusAccepted, DiagnosticsIngestResponse{
		Accepted:     res.Accepted,
		Deduplicated: res.Deduplicated,
		GroupIDs:     groupIDs,
	})
}

func (h *Handler) routeDiagnostics(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !requireOwnerConfigAdmin(w, dev) {
		return
	}
	if h.diagnostics == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "diagnostics service is unavailable")
		return
	}

	switch {
	case rest == "client-errors" && r.Method == http.MethodGet:
		h.handleDiagnosticsList(w, r)
		return
	case strings.HasPrefix(rest, "client-errors/"):
		tail := strings.TrimPrefix(rest, "client-errors/")
		if tail == "" {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "diagnostics group not found")
			return
		}
		if groupID, ok := strings.CutSuffix(tail, "/promote-limitation"); ok {
			if r.Method != http.MethodPost {
				writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
				return
			}
			if groupID == "" || strings.Contains(groupID, "/") {
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "diagnostics group not found")
				return
			}
			h.handleDiagnosticsPromoteLimitation(w, r, groupID)
			return
		}
		if strings.Contains(tail, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "diagnostics endpoint not found")
			return
		}
		switch r.Method {
		case http.MethodGet:
			h.handleDiagnosticsGet(w, r, tail)
		case http.MethodPatch:
			h.handleDiagnosticsPatchStatus(w, r, dev, tail)
		case http.MethodDelete:
			h.handleDiagnosticsDelete(w, r, dev, tail)
		default:
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
		}
		return
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "diagnostics endpoint not found")
	}
}

func (h *Handler) handleDiagnosticsList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var limit int
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 0 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be a non-negative integer")
			return
		}
		limit = parsed
	}
	res, err := h.diagnostics.List(r.Context(), diagnostics.ListFilter{
		Status:   q.Get("status"),
		Platform: q.Get("platform"),
		Severity: q.Get("severity"),
		Limit:    limit,
		Cursor:   q.Get("cursor"),
	})
	if err != nil {
		writeDiagnosticsError(w, err)
		return
	}
	if res.HealthFindings == nil {
		res.HealthFindings = []health.Finding{}
	}
	if res.Groups == nil {
		res.Groups = []diagnostics.ErrorGroup{}
	}
	if res.Summary.ByPlatform == nil {
		res.Summary.ByPlatform = map[string]int{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleDiagnosticsGet(w http.ResponseWriter, r *http.Request, groupID string) {
	res, err := h.diagnostics.Get(r.Context(), groupID)
	if err != nil {
		writeDiagnosticsError(w, err)
		return
	}
	if res.Events == nil {
		res.Events = []diagnostics.ErrorEvent{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleDiagnosticsPatchStatus(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, groupID string) {
	var req DiagnosticsStatusRequest
	if !decodeCappedJSONBody(w, r, diagnosticsPatchStatusBodyBytes, false, &req) {
		return
	}
	group, openCount, err := h.diagnostics.SetStatus(r.Context(), groupID, req.Status)
	if err != nil {
		writeDiagnosticsError(w, err)
		return
	}
	h.broadcastDiagnosticsEvent(cmp.Or(dev.OwnerID, dev.PrincipalID), "status_changed", &group, openCount, true)
	writeJSON(w, http.StatusOK, DiagnosticsStatusResponse{Group: group})
}

func (h *Handler) handleDiagnosticsPromoteLimitation(w http.ResponseWriter, r *http.Request, groupID string) {
	var req DiagnosticsPromoteRequest
	if !decodeCappedJSONBody(w, r, diagnosticsPromoteMaxBodyBytes, true, &req) {
		return
	}
	if len(req.Note) > diagnosticsPromoteNoteMaxBytes {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "note exceeds maximum length")
		return
	}
	group, entryID, err := h.diagnostics.PromoteLimitation(r.Context(), groupID, req.Note)
	if err != nil {
		writeDiagnosticsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, DiagnosticsPromoteResponse{
		Group:             group,
		LimitationEntryID: entryID,
	})
}

func (h *Handler) handleDiagnosticsDelete(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, groupID string) {
	openCount, err := h.diagnostics.Delete(r.Context(), groupID)
	if err != nil {
		writeDiagnosticsError(w, err)
		return
	}
	h.broadcastDiagnosticsEvent(cmp.Or(dev.OwnerID, dev.PrincipalID), "deleted", &diagnostics.ErrorGroup{ID: groupID}, openCount, true)
	writeJSON(w, http.StatusOK, DiagnosticsDeleteResponse{
		Deleted: true,
		ID:      groupID,
	})
}
