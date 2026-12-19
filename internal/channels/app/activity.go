package appchannel

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	defaultActivityRunsLimit  = 50
	maxActivityRunsLimit      = 100
	defaultActivityTraceLimit = 50
	maxActivityTraceLimit     = 200
)

type ActivityRunFilter struct {
	OwnerID         string
	SessionID       string
	Kind            string
	IncludeTerminal bool
	Limit           int
}

type ActivityRunItem struct {
	Kind            string                   `json:"kind"`
	ID              string                   `json:"id"`
	ChildSessionID  string                   `json:"child_session_id,omitempty"`
	ParentSessionID string                   `json:"parent_session_id,omitempty"`
	ParentTurnID    string                   `json:"parent_turn_id,omitempty"`
	ParentRunID     string                   `json:"parent_run_id,omitempty"`
	AgentID         string                   `json:"agent_id,omitempty"`
	Name            string                   `json:"name,omitempty"`
	Title           string                   `json:"title,omitempty"`
	TaskSummary     string                   `json:"task_summary,omitempty"`
	State           string                   `json:"state"`
	Focus           string                   `json:"focus,omitempty"`
	FocusTool       string                   `json:"focus_tool,omitempty"`
	Background      bool                     `json:"background"`
	TokensUsed      int64                    `json:"tokens_used"`
	BudgetTokens    int64                    `json:"budget_tokens,omitempty"`
	CostMicros      int64                    `json:"cost_micros"`
	Tainted         bool                     `json:"tainted"`
	ErrorCode       string                   `json:"error_code,omitempty"`
	ErrorMessage    string                   `json:"error_message,omitempty"`
	FailedTool      string                   `json:"failed_tool,omitempty"`
	Steps           []cc.RunStep             `json:"steps,omitempty"`
	Workers         []cc.WorkerSummary       `json:"workers,omitempty"`
	Verification    *cc.VerificationVerdict  `json:"verification,omitempty"`
	PendingAction   *cc.PendingAction        `json:"pending_action,omitempty"`
	WorktreeSummary *ActivityWorktreeSummary `json:"worktree_summary,omitempty"`
	CreatedAt       time.Time                `json:"created_at"`
	UpdatedAt       time.Time                `json:"updated_at"`
	CompletedAt     *time.Time               `json:"completed_at,omitempty"`
}

type ActivityTraceEvent struct {
	Sequence  uint64    `json:"sequence"`
	Kind      string    `json:"kind"`
	Phase     string    `json:"phase,omitempty"`
	ToolName  string    `json:"tool_name,omitempty"`
	IsError   bool      `json:"is_error,omitempty"`
	Summary   string    `json:"summary"`
	Untrusted bool      `json:"untrusted,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type ActivityTraceResponse struct {
	Kind            string                   `json:"kind"`
	ID              string                   `json:"id"`
	ChildSessionID  string                   `json:"child_session_id,omitempty"`
	ParentSessionID string                   `json:"parent_session_id,omitempty"`
	State           string                   `json:"state"`
	ErrorCode       string                   `json:"error_code,omitempty"`
	ErrorMessage    string                   `json:"error_message,omitempty"`
	FailedTool      string                   `json:"failed_tool,omitempty"`
	WorktreeSummary *ActivityWorktreeSummary `json:"worktree_summary,omitempty"`
	Events          []ActivityTraceEvent     `json:"events"`
	BoardMessages   []cc.BoardMessage        `json:"board_messages,omitempty"`
}

type StaffClarificationItem struct {
	TokenID         string    `json:"token_id"`
	ChildID         string    `json:"child_id"`
	ParentSessionID string    `json:"parent_session_id,omitempty"`
	SpecialistID    string    `json:"specialist_id"`
	SpecialistName  string    `json:"specialist_name"`
	OwnerID         string    `json:"-"`
	Question        string    `json:"question"`
	ContextSummary  string    `json:"context_summary,omitempty"`
	State           string    `json:"state"`
	CreatedAt       time.Time `json:"created_at"`
	ExpiresAt       time.Time `json:"expires_at"`
}

type ActivityRunsResponse struct {
	GeneratedAt                time.Time                `json:"generated_at"`
	Runs                       []ActivityRunItem        `json:"runs"`
	PendingStaffClarifications []StaffClarificationItem `json:"pending_staff_clarifications"`
}

type ActivityService interface {
	ListRuns(ctx context.Context, filter *ActivityRunFilter) ([]ActivityRunItem, error)
	GetTrace(ctx context.Context, ownerID, kind, id string, limit int) (ActivityTraceResponse, bool, error)
}

type StaffClarificationService interface {
	ListPendingForOwner(ctx context.Context, ownerID string, limit int) ([]StaffClarificationItem, error)
	GetByTokenForOwner(ctx context.Context, ownerID, tokenID string) (StaffClarificationItem, bool, error)
	AnswerForOwner(ctx context.Context, ownerID, tokenID, answer string) (StaffClarificationItem, error)
}

func (h *Handler) handleListActivityRuns(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.activity == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "activity service is unavailable")
		return
	}
	q := r.URL.Query()
	kind := strings.ToLower(strings.TrimSpace(q.Get("kind")))
	if kind == "" {
		kind = "all"
	}
	switch kind {
	case "all", "center", "staff", "child":
	default:
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "kind must be all, center, staff, or child")
		return
	}
	includeTerminal := true
	if raw := strings.TrimSpace(q.Get("include_terminal")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "include_terminal must be a boolean")
			return
		}
		includeTerminal = parsed
	}
	limit := defaultActivityRunsLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxActivityRunsLimit {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 100")
			return
		}
		limit = parsed
	}
	runs, err := h.activity.ListRuns(r.Context(), &ActivityRunFilter{
		OwnerID:         dev.OwnerID,
		SessionID:       strings.TrimSpace(q.Get("session_id")),
		Kind:            kind,
		IncludeTerminal: includeTerminal,
		Limit:           limit,
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if runs == nil {
		runs = []ActivityRunItem{}
	}
	pendingClarifications := []StaffClarificationItem{}
	if h.staffClarifications != nil {
		items, cErr := h.staffClarifications.ListPendingForOwner(r.Context(), dev.OwnerID, 100)
		if cErr == nil && len(items) > 0 {
			pendingClarifications = items
		}
	}
	writeJSON(w, http.StatusOK, ActivityRunsResponse{
		GeneratedAt:                h.clock().UTC(),
		Runs:                       runs,
		PendingStaffClarifications: pendingClarifications,
	})
}

func (h *Handler) routeActivity(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if r.Method != http.MethodGet {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "activity endpoint not found")
		return
	}
	if tail == "runs" {
		h.handleListActivityRuns(w, r, dev)
		return
	}
	if strings.HasPrefix(tail, "runs/") && strings.HasSuffix(tail, "/trace") {
		mid := strings.TrimSuffix(strings.TrimPrefix(tail, "runs/"), "/trace")
		parts := strings.Split(mid, "/")
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
			h.handleGetActivityTrace(w, r, dev, parts[0], parts[1])
			return
		}
	}
	writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "activity endpoint not found")
}

func (h *Handler) handleGetActivityTrace(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, kind, id string) {
	if h.activity == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "activity service is unavailable")
		return
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	switch kind {
	case "center", "staff", "child", "worker":
	default:
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "kind must be center, staff, child, or worker")
		return
	}
	limit := defaultActivityTraceLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxActivityTraceLimit {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 200")
			return
		}
		limit = parsed
	}
	trace, found, err := h.activity.GetTrace(r.Context(), dev.OwnerID, kind, strings.TrimSpace(id), limit)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if !found {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "activity run not found")
		return
	}
	if trace.Events == nil {
		trace.Events = []ActivityTraceEvent{}
	}
	writeJSON(w, http.StatusOK, trace)
}

func extractStaffAnswerText(body *answerClarificationPayload) string {
	if body == nil {
		return ""
	}
	if text := strings.TrimSpace(body.FreeText); text != "" {
		return text
	}
	for i := range body.Answers {
		if text := strings.TrimSpace(body.Answers[i].OtherText); text != "" {
			return text
		}
		if len(body.Answers[i].Selected) > 0 {
			if text := strings.TrimSpace(strings.Join(body.Answers[i].Selected, ", ")); text != "" {
				return text
			}
		}
	}
	return ""
}

func (h *Handler) tryAnswerStaffClarification(ctx context.Context, dev *appdevice.Device, tokenID string, body *answerClarificationPayload) (clarificationView, bool, error) {
	if h.staffClarifications == nil {
		return clarificationView{}, false, nil
	}
	_, found, err := h.staffClarifications.GetByTokenForOwner(ctx, dev.OwnerID, tokenID)
	if err != nil {
		return clarificationView{}, false, err
	}
	if !found {
		return clarificationView{}, false, nil
	}
	answerText := extractStaffAnswerText(body)
	if answerText == "" {
		return clarificationView{}, true, fault.New(ErrorCodeInvalidArgument, "clarification answer text is required")
	}
	resolved, err := h.staffClarifications.AnswerForOwner(ctx, dev.OwnerID, tokenID, answerText)
	if err != nil {
		return clarificationView{}, true, err
	}
	if h.activityEmitter != nil {
		h.activityEmitter.PublishStaffClarification(dev.OwnerID, &ActivityStaffClarificationPayload{
			TokenID:         resolved.TokenID,
			ChildID:         resolved.ChildID,
			ParentSessionID: resolved.ParentSessionID,
			SpecialistID:    resolved.SpecialistID,
			SpecialistName:  resolved.SpecialistName,
			Question:        resolved.Question,
			ContextSummary:  resolved.ContextSummary,
			ExpiresAt:       resolved.ExpiresAt,
			State:           "answered",
		})
	}
	return staffClarificationToView(&resolved), true, nil
}
