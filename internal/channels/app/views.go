package appchannel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/halt"
)

func (h *Handler) validateBrowserCookieSameOriginGET(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) bool {
	_, hasBearer := extractBearer(r)
	if !hasBearer || (dev != nil && dev.Platform == appdevice.PlatformWeb) || r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		return h.validateSameOriginGET(w, r)
	}
	return true
}

type ViewsListFilter struct {
	OwnerID   string
	ProjectID string
	Query     string
	Cursor    string
	Limit     int
}

type CreateSavedViewRequest struct {
	Title          string                     `json:"title"`
	Subtitle       string                     `json:"subtitle,omitempty"`
	PanelID        string                     `json:"panel_id,omitempty"`
	SessionID      string                     `json:"session_id,omitempty"`
	MessagePartID  string                     `json:"message_part_id,omitempty"`
	Markdown       string                     `json:"markdown,omitempty"`
	Blueprint      json.RawMessage            `json:"blueprint,omitempty"`
	ProjectID      string                     `json:"project_id,omitempty"`
	SourceLabel    string                     `json:"source_label,omitempty"`
	OriginRequest  string                     `json:"origin_request,omitempty"`
	PinnedTools    []string                   `json:"pinned_tools,omitempty"`
	WorkspacePaths []string                   `json:"workspace_paths,omitempty"`
	AppIDs         []string                   `json:"app_ids,omitempty"`
	Schedule       *ConfigureViewScheduleBody `json:"schedule,omitempty"`
	IdempotencyKey string                     `json:"-"`
}

type UpdateSavedViewRequest struct {
	Title                *string `json:"title,omitempty"`
	ProjectID            *string `json:"project_id,omitempty"`
	MaxMonthlyCostMicros *int64  `json:"max_monthly_cost_micros,omitempty"`
}

type ConfigureViewScheduleBody struct {
	Enabled              bool            `json:"enabled"`
	When                 json.RawMessage `json:"when,omitempty"`
	MaxMonthlyCostMicros *int64          `json:"max_monthly_cost_micros,omitempty"`
	ConfirmHighCost      bool            `json:"confirm_high_cost,omitempty"`
}

type SaveViewDraftRequest struct {
	FormActionID string          `json:"form_action_id"`
	BaseVersion  int64           `json:"base_version"`
	Values       json.RawMessage `json:"values"`
}

type SubmitViewActionRequest struct {
	Version        int64           `json:"version"`
	ActionID       string          `json:"action_id"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	BridgeNonce    string          `json:"bridge_nonce,omitempty"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
}

type ChangeViewRequest struct {
	Instruction string `json:"instruction"`
	SessionID   string `json:"session_id,omitempty"`
}

type AppConsentRequest struct {
	Accepted bool `json:"accepted"`
}

type ViewDroppedDraftField struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

type ViewNewerVersionError struct {
	CurrentVersion   int64                   `json:"current_version"`
	ReconciledValues map[string]any          `json:"reconciled_values"`
	DroppedFields    []ViewDroppedDraftField `json:"dropped_fields"`
}

func (e *ViewNewerVersionError) Error() string {
	return "saved view has a newer version"
}

type ViewExportResult struct {
	Data        []byte
	ContentType string
	Filename    string
}

type ViewsService interface {
	ListViews(ctx context.Context, filter ViewsListFilter) (views []json.RawMessage, nextCursor, etag string, err error)
	CreateView(ctx context.Context, ownerID string, req *CreateSavedViewRequest) (json.RawMessage, error)
	GetView(ctx context.Context, ownerID, viewID string) (json.RawMessage, error)
	UpdateView(ctx context.Context, ownerID, viewID string, req *UpdateSavedViewRequest) (json.RawMessage, error)
	DeleteView(ctx context.Context, ownerID, viewID string) error
	RenewView(ctx context.Context, ownerID, viewID string) (json.RawMessage, error)
	StopRenewal(ctx context.Context, ownerID, viewID string) (json.RawMessage, error)
	ConfigureSchedule(ctx context.Context, ownerID, viewID string, req *ConfigureViewScheduleBody) (json.RawMessage, error)
	ConfirmView(ctx context.Context, ownerID, viewID string) (json.RawMessage, error)
	AcceptProposal(ctx context.Context, ownerID, viewID string) (json.RawMessage, error)
	RejectProposal(ctx context.Context, ownerID, viewID string) (json.RawMessage, error)
	SaveDraft(ctx context.Context, ownerID, viewID string, req *SaveViewDraftRequest) (json.RawMessage, error)
	SubmitAction(ctx context.Context, ownerID, viewID string, req *SubmitViewActionRequest) (json.RawMessage, error)
	ChangeView(ctx context.Context, ownerID, viewID string, req *ChangeViewRequest) (json.RawMessage, error)
	ListVersions(ctx context.Context, ownerID, viewID string) ([]json.RawMessage, error)
	RestoreVersion(ctx context.Context, ownerID, viewID string, version int64) (json.RawMessage, error)
	AcceptMCPAppConsent(ctx context.Context, ownerID, viewID string) (string, error)
	ExportView(ctx context.Context, ownerID, viewID, format string) (ViewExportResult, error)
}

func etagMatchesHeader(ifNoneMatch, etag string) bool {
	if etag == "" || strings.TrimSpace(ifNoneMatch) == "" {
		return false
	}
	want := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, part := range strings.Split(ifNoneMatch, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" {
			return true
		}
		if strings.TrimPrefix(cand, "W/") == want {
			return true
		}
	}
	return false
}

func (h *Handler) handleListViews(w http.ResponseWriter, r *http.Request, ownerID string) {
	if h.views == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "saved views are unavailable")
		return
	}
	q := r.URL.Query()
	limit := 50
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 200 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be an integer between 1 and 200")
			return
		}
		limit = parsed
	}
	items, nextCursor, etag, err := h.views.ListViews(r.Context(), ViewsListFilter{
		OwnerID:   ownerID,
		ProjectID: strings.TrimSpace(q.Get("project_id")),
		Query:     strings.TrimSpace(q.Get("q")),
		Cursor:    strings.TrimSpace(q.Get("cursor")),
		Limit:     limit,
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if etag != "" {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, no-cache")
		if etagMatchesHeader(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	if items == nil {
		items = []json.RawMessage{}
	}
	writeJSON(w, http.StatusOK, struct {
		Views      []json.RawMessage `json:"views"`
		NextCursor string            `json:"next_cursor,omitempty"`
	}{
		Views:      items,
		NextCursor: nextCursor,
	})
}

func (h *Handler) handleCreateView(w http.ResponseWriter, r *http.Request, ownerID string) {
	if h.views == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "saved views are unavailable")
		return
	}
	var body CreateSavedViewRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	body.IdempotencyKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	detailRaw, err := h.views.CreateView(r.Context(), ownerID, &body)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		View json.RawMessage `json:"view"`
	}{View: detailRaw})
}

func (h *Handler) routeViews(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	ownerID := dev.OwnerID
	if h.views == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "saved views are unavailable")
		return
	}
	if tail == "" {
		writeAppError(w, http.StatusNotFound, ErrorCodeViewNotFound, "saved view not found")
		return
	}
	viewID, rest, hasRest := strings.Cut(tail, "/")
	if strings.TrimSpace(viewID) == "" {
		writeAppError(w, http.StatusNotFound, ErrorCodeViewNotFound, "saved view not found")
		return
	}
	if !hasRest {
		switch r.Method {
		case http.MethodGet:
			detailRaw, err := h.views.GetView(r.Context(), ownerID, viewID)
			if err != nil {
				writeFaultError(w, err)
				return
			}
			writeRawJSON(w, http.StatusOK, detailRaw)
		case http.MethodPatch:
			var body UpdateSavedViewRequest
			if !decodeJSONBody(w, r, &body) {
				return
			}
			summaryRaw, err := h.views.UpdateView(r.Context(), ownerID, viewID, &body)
			if err != nil {
				writeFaultError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, struct {
				View json.RawMessage `json:"view"`
			}{View: summaryRaw})
		case http.MethodDelete:
			if err := h.views.DeleteView(r.Context(), ownerID, viewID); err != nil {
				writeFaultError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, struct {
				Deleted bool   `json:"deleted"`
				ID      string `json:"id"`
			}{Deleted: true, ID: viewID})
		default:
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
		}
		return
	}

	if r.Method == http.MethodPost && (rest == "renew" || rest == "submit" || rest == "change") && h.haltGate != nil {
		if halted, err := h.haltGate.IsHalted(r.Context(), ownerID); err != nil || halted {
			writeAppError(w, http.StatusLocked, ErrorCodeAuraStopped, halt.OwnerStoppedReply)
			return
		}
	}

	switch {
	case rest == "renew" && r.Method == http.MethodPost:
		resRaw, err := h.views.RenewView(r.Context(), ownerID, viewID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeRawJSON(w, http.StatusAccepted, resRaw)

	case rest == "renew/stop" && r.Method == http.MethodPost:
		sumRaw, err := h.views.StopRenewal(r.Context(), ownerID, viewID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		var sum struct {
			State string `json:"state"`
		}
		_ = json.Unmarshal(sumRaw, &sum)
		state := sum.State
		if state == "" {
			state = "active"
		}
		writeJSON(w, http.StatusOK, struct {
			ViewID  string `json:"view_id"`
			Stopped bool   `json:"stopped"`
			State   string `json:"state"`
		}{ViewID: viewID, Stopped: true, State: state})

	case rest == "schedule" && r.Method == http.MethodPut:
		var body ConfigureViewScheduleBody
		if !decodeJSONBody(w, r, &body) {
			return
		}
		resRaw, err := h.views.ConfigureSchedule(r.Context(), ownerID, viewID, &body)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, resRaw)

	case rest == "confirm" && r.Method == http.MethodPost:
		sumRaw, err := h.views.ConfirmView(r.Context(), ownerID, viewID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			View json.RawMessage `json:"view"`
		}{View: sumRaw})

	case rest == "proposal/accept" && r.Method == http.MethodPost:
		detailRaw, err := h.views.AcceptProposal(r.Context(), ownerID, viewID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			View json.RawMessage `json:"view"`
		}{View: detailRaw})

	case rest == "proposal/reject" && r.Method == http.MethodPost:
		detailRaw, err := h.views.RejectProposal(r.Context(), ownerID, viewID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			View json.RawMessage `json:"view"`
		}{View: detailRaw})

	case rest == "draft" && r.Method == http.MethodPut:
		var body SaveViewDraftRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		draftRaw, err := h.views.SaveDraft(r.Context(), ownerID, viewID, &body)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Draft json.RawMessage `json:"draft"`
		}{Draft: draftRaw})

	case rest == "submit" && r.Method == http.MethodPost:
		var body SubmitViewActionRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.IdempotencyKey) == "" {
			body.IdempotencyKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		}
		resRaw, err := h.views.SubmitAction(r.Context(), ownerID, viewID, &body)
		if err != nil {
			var newerErr *ViewNewerVersionError
			if errors.As(err, &newerErr) {
				dropped := newerErr.DroppedFields
				if dropped == nil {
					dropped = []ViewDroppedDraftField{}
				}
				reconciled := newerErr.ReconciledValues
				if reconciled == nil {
					reconciled = map[string]any{}
				}
				writeJSON(w, http.StatusConflict, struct {
					Error struct {
						Code    string `json:"code"`
						Message string `json:"message"`
					} `json:"error"`
					CurrentVersion   int64                   `json:"current_version"`
					ReconciledValues map[string]any          `json:"reconciled_values"`
					DroppedFields    []ViewDroppedDraftField `json:"dropped_fields"`
				}{
					Error: struct {
						Code    string `json:"code"`
						Message string `json:"message"`
					}{
						Code:    string(ErrorCodeNewerVersion),
						Message: newerErr.Error(),
					},
					CurrentVersion:   newerErr.CurrentVersion,
					ReconciledValues: reconciled,
					DroppedFields:    dropped,
				})
				return
			}
			writeFaultError(w, err)
			return
		}
		writeRawJSON(w, http.StatusOK, resRaw)

	case rest == "change" && r.Method == http.MethodPost:
		var body ChangeViewRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		resRaw, err := h.views.ChangeView(r.Context(), ownerID, viewID, &body)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeRawJSON(w, http.StatusAccepted, resRaw)

	case rest == "versions" && r.Method == http.MethodGet:
		vers, err := h.views.ListVersions(r.Context(), ownerID, viewID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		if vers == nil {
			vers = []json.RawMessage{}
		}
		writeJSON(w, http.StatusOK, struct {
			Versions []json.RawMessage `json:"versions"`
		}{Versions: vers})

	case strings.HasPrefix(rest, "versions/") && strings.HasSuffix(rest, "/restore") && r.Method == http.MethodPost:
		verStr := strings.TrimSuffix(strings.TrimPrefix(rest, "versions/"), "/restore")
		verNum, err := strconv.ParseInt(verStr, 10, 64)
		if err != nil || verNum < 1 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "version must be a positive integer")
			return
		}
		detailRaw, err := h.views.RestoreVersion(r.Context(), ownerID, viewID, verNum)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			View json.RawMessage `json:"view"`
		}{View: detailRaw})

	case rest == "app-consent" && r.Method == http.MethodPost:
		var body AppConsentRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if !body.Accepted {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "accepted must be true")
			return
		}
		consentedAt, err := h.views.AcceptMCPAppConsent(r.Context(), ownerID, viewID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			MCPConsentedAt string `json:"mcp_consented_at"`
		}{MCPConsentedAt: consentedAt})

	case rest == "export" && r.Method == http.MethodGet:
		if !h.validateBrowserCookieSameOriginGET(w, r, dev) {
			return
		}
		format := strings.TrimSpace(r.URL.Query().Get("format"))
		exported, err := h.views.ExportView(r.Context(), ownerID, viewID, format)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		w.Header().Set("Content-Type", exported.ContentType)
		w.Header().Set("Content-Disposition", `attachment; filename="`+sanitizeFilename(exported.Filename)+`"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(exported.Data)

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "saved view endpoint not found")
	}
}
