package appchannel

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	defaultTeamGroupsLimit = 50
	maxTeamGroupsLimit     = 100
	defaultTeamTasksLimit  = 50
	maxTeamTasksLimit      = 200
)

type TeamGroupCounts struct {
	Total  int `json:"total"`
	Done   int `json:"done"`
	Failed int `json:"failed"`
}

type TeamPersonaRef struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsBuiltin bool   `json:"is_builtin"`
}

type TeamTaskError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

type TeamTaskChanges struct {
	State  string `json:"state"`
	Branch string `json:"branch"`
	Files  int    `json:"files"`
}

type TeamTaskQuestion struct {
	TokenID   string    `json:"token_id"`
	Text      string    `json:"text"`
	ExpiresAt time.Time `json:"expires_at"`
}

type TeamTaskApproval struct {
	TokenID string `json:"token_id"`
	Summary string `json:"summary"`
}

type TeamTask struct {
	Position    int               `json:"position"`
	Title       string            `json:"title"`
	State       string            `json:"state"`
	Attempt     int               `json:"attempt"`
	After       []int             `json:"after"`
	Persona     TeamPersonaRef    `json:"persona"`
	ChildID     string            `json:"child_id"`
	FocusTool   string            `json:"focus_tool"`
	StartedAt   *time.Time        `json:"started_at"`
	CompletedAt *time.Time        `json:"completed_at"`
	CostMicros  int64             `json:"cost_micros"`
	Private     bool              `json:"private"`
	StaleInput  bool              `json:"stale_input"`
	Preview     string            `json:"preview"`
	Error       *TeamTaskError    `json:"error"`
	Changes     TeamTaskChanges   `json:"changes"`
	Question    *TeamTaskQuestion `json:"question"`
	Approval    *TeamTaskApproval `json:"approval"`
}

// teamGroupWorking reports whether a worker or the check of the group runs.
func teamGroupWorking(group *TeamGroup) bool {
	return group.State == "working" || group.State == "checking"
}

type TeamCheckFinding struct {
	Severity   string `json:"severity"`
	Location   string `json:"location"`
	Issue      string `json:"issue"`
	Suggestion string `json:"suggestion"`
}

type TeamCheck struct {
	State    string             `json:"state"`
	Summary  string             `json:"summary"`
	Findings []TeamCheckFinding `json:"findings"`
}

type TeamGroup struct {
	ID            string          `json:"id"`
	SessionID     string          `json:"session_id"`
	SessionTitle  string          `json:"session_title"`
	Title         string          `json:"title"`
	State         string          `json:"state"`
	Round         int             `json:"round"`
	Queued        bool            `json:"queued"`
	NeedsYou      bool            `json:"needs_you"`
	Tainted       bool            `json:"tainted"`
	Counts        TeamGroupCounts `json:"counts"`
	SpentMicros   int64           `json:"spent_micros"`
	MaxCostMicros int64           `json:"max_cost_micros"`
	CostKnown     bool            `json:"cost_known"`
	Tasks         []TeamTask      `json:"tasks"`
	Check         TeamCheck       `json:"check"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	CompletedAt   *time.Time      `json:"completed_at"`
}

type TeamGroupsResponse struct {
	GeneratedAt time.Time   `json:"generated_at"`
	Groups      []TeamGroup `json:"groups"`
}

type TeamTaskDetailResponse struct {
	GroupID string               `json:"group_id"`
	Task    TeamTask             `json:"task"`
	Asked   string               `json:"asked"`
	Output  string               `json:"output"`
	Events  []ActivityTraceEvent `json:"events"`
}

type SessionTeamCounts struct {
	Working  int `json:"working"`
	NeedsYou int `json:"needs_you"`
}

type TeamGroupFilter struct {
	OwnerID   string
	SessionID string
	View      string
	Limit     int
}

type TeamService interface {
	ListGroups(ctx context.Context, filter *TeamGroupFilter) ([]TeamGroup, error)
	GetGroup(ctx context.Context, ownerID, groupID string) (TeamGroup, bool, error)
	GetTaskDetail(ctx context.Context, ownerID, childID string, limit int) (TeamTaskDetailResponse, bool, error)
	SessionCounts(ctx context.Context, ownerID string, sessionIDs []string) (map[string]SessionTeamCounts, error)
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

type StaffClarificationService interface {
	ListPendingForOwner(ctx context.Context, ownerID string, limit int) ([]StaffClarificationItem, error)
	GetByTokenForOwner(ctx context.Context, ownerID, tokenID string) (StaffClarificationItem, bool, error)
	AnswerForOwner(ctx context.Context, ownerID, tokenID, answer string) (StaffClarificationItem, error)
}

func (h *Handler) routeTeam(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if r.Method != http.MethodGet {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "team endpoint not found")
		return
	}
	if tail == "groups" {
		h.handleListTeamGroups(w, r, dev)
		return
	}
	if strings.HasPrefix(tail, "groups/") {
		groupID := strings.TrimPrefix(tail, "groups/")
		if groupID != "" && !strings.Contains(groupID, "/") {
			h.handleGetTeamGroup(w, r, dev, groupID)
			return
		}
	}
	if strings.HasPrefix(tail, "tasks/") {
		childID := strings.TrimPrefix(tail, "tasks/")
		if childID != "" && !strings.Contains(childID, "/") {
			h.handleGetTeamTask(w, r, dev, childID)
			return
		}
	}
	writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "team endpoint not found")
}

func (h *Handler) handleListTeamGroups(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.team == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "team service is unavailable")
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
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "view must be active, recent, or all")
		return
	}
	limit := defaultTeamGroupsLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxTeamGroupsLimit {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 100")
			return
		}
		limit = parsed
	}
	groups, err := h.team.ListGroups(r.Context(), &TeamGroupFilter{
		OwnerID:   dev.OwnerID,
		SessionID: strings.TrimSpace(q.Get("session_id")),
		View:      view,
		Limit:     limit,
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if groups == nil {
		groups = []TeamGroup{}
	}
	writeJSON(w, http.StatusOK, TeamGroupsResponse{
		GeneratedAt: h.clock().UTC(),
		Groups:      groups,
	})
}

func (h *Handler) handleGetTeamGroup(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, groupID string) {
	if h.team == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "team service is unavailable")
		return
	}
	group, found, err := h.team.GetGroup(r.Context(), dev.OwnerID, strings.TrimSpace(groupID))
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if !found {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "team group not found")
		return
	}
	writeJSON(w, http.StatusOK, group)
}

func (h *Handler) handleGetTeamTask(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, childID string) {
	if h.team == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "team service is unavailable")
		return
	}
	limit := defaultTeamTasksLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxTeamTasksLimit {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 200")
			return
		}
		limit = parsed
	}
	detail, found, err := h.team.GetTaskDetail(r.Context(), dev.OwnerID, strings.TrimSpace(childID), limit)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if !found {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "team task not found")
		return
	}
	if detail.Events == nil {
		detail.Events = []ActivityTraceEvent{}
	}
	writeJSON(w, http.StatusOK, detail)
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
		if h.team != nil && strings.TrimSpace(resolved.ChildID) != "" {
			if detail, ok, tErr := h.team.GetTaskDetail(ctx, dev.OwnerID, resolved.ChildID, 1); tErr == nil && ok {
				if group, gOK, gErr := h.team.GetGroup(ctx, dev.OwnerID, detail.GroupID); gErr == nil && gOK {
					h.activityEmitter.PublishTeamGroupUpdated(dev.OwnerID, &group, true)
				}
			}
		}
	}
	if h.onInboxChanged != nil {
		h.onInboxChanged(ctx, dev.OwnerID)
	}
	return staffClarificationToView(&resolved), true, nil
}
