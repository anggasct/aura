package appchannel

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	wsTypeAutomationsChanged = "automations.changed"
	wsTypeReminderRang       = "reminder.rang"
	wsTypeReminderAnswered   = "reminder.answered"
)

type AutomationStartView struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	When      json.RawMessage `json:"when,omitempty"`
	TriggerID string          `json:"trigger_id,omitempty"`
	Text      string          `json:"text"`
	State     string          `json:"state,omitempty"`
	Reason    string          `json:"reason,omitempty"`
}

type AutomationWaitingRunView struct {
	RunID         string     `json:"run_id,omitempty"`
	ApprovalID    string     `json:"approval_id,omitempty"`
	OccurrenceID  string     `json:"occurrence_id,omitempty"`
	Summary       string     `json:"summary,omitempty"`
	WaitUntil     *time.Time `json:"wait_until,omitempty"`
	SessionID     string     `json:"session_id,omitempty"`
	Step          string     `json:"step,omitempty"`
	Question      string     `json:"question,omitempty"`
	WaitingReason string     `json:"waiting_reason,omitempty"`
}

type AutomationLastRunView struct {
	At         time.Time `json:"at"`
	Told       bool      `json:"told"`
	Summary    string    `json:"summary,omitempty"`
	Tainted    bool      `json:"tainted,omitempty"`
	CostMicros int64     `json:"cost_micros,omitempty"`
	DurationMS int64     `json:"duration_ms,omitempty"`
	SessionID  string    `json:"session_id,omitempty"`
	State      string    `json:"state,omitempty"`
}

type AutomationStepView struct {
	Title string `json:"title"`
	Who   string `json:"who,omitempty"`
	Does  string `json:"does,omitempty"`
	Stops bool   `json:"stops,omitempty"`
}

type AutomationItemView struct {
	ID            string                    `json:"id"`
	Source        string                    `json:"source"`
	Title         string                    `json:"title"`
	Mode          string                    `json:"mode"`
	Once          bool                      `json:"once"`
	Ring          bool                      `json:"ring"`
	Private       bool                      `json:"private,omitempty"`
	Prompt        string                    `json:"prompt,omitempty"`
	Starts        []AutomationStartView     `json:"starts"`
	StepsCount    int                       `json:"steps_count"`
	WaitingRun    *AutomationWaitingRunView `json:"waiting_run,omitempty"`
	Tell          string                    `json:"tell,omitempty"`
	Places        []string                  `json:"places,omitempty"`
	Access        string                    `json:"access,omitempty"`
	Context       string                    `json:"context,omitempty"`
	MaxCostMicros int64                     `json:"max_cost_micros,omitempty"`
	Tainted       bool                      `json:"tainted,omitempty"`
	State         string                    `json:"state"`
	StateText     string                    `json:"state_text"`
	Reason        string                    `json:"reason,omitempty"`
	NextAt        *time.Time                `json:"next_at,omitempty"`
	Last          *AutomationLastRunView    `json:"last,omitempty"`
	Version       int64                     `json:"version"`
	Actions       []string                  `json:"actions"`
}

type AutomationsTodayView struct {
	Runs       int   `json:"runs"`
	CostMicros int64 `json:"cost_micros"`
}

type AutomationsListResponse struct {
	Items            []AutomationItemView `json:"items"`
	Today            AutomationsTodayView `json:"today"`
	ActiveGoalsCount int                  `json:"active_goals_count"`
	TimezoneText     string               `json:"timezone_text"`
}

type AutomationDetailResponse struct {
	AutomationItemView
	Steps []AutomationStepView `json:"steps,omitempty"`
}

type AutomationRunView struct {
	ID           string     `json:"id"`
	JobID        string     `json:"job_id,omitempty"`
	ScheduledFor time.Time  `json:"scheduled_for"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	State        string     `json:"state"`
	StateText    string     `json:"state_text"`
	Told         bool       `json:"told"`
	Summary      string     `json:"summary,omitempty"`
	Tainted      bool       `json:"tainted,omitempty"`
	CostMicros   int64      `json:"cost_micros,omitempty"`
	DurationMS   int64      `json:"duration_ms,omitempty"`
	Error        string     `json:"error,omitempty"`
	ErrorText    string     `json:"error_text,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	SessionID    string     `json:"session_id,omitempty"`
	TurnID       string     `json:"turn_id,omitempty"`
	SnoozeCount  int        `json:"snooze_count,omitempty"`
	SnoozeUntil  *time.Time `json:"snooze_until,omitempty"`
	Answer       string     `json:"answer,omitempty"`
	AnsweredAt   *time.Time `json:"answered_at,omitempty"`
}

type AutomationRunsResponse struct {
	Items      []AutomationRunView `json:"items"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

type AutomationStopView struct {
	Step     string     `json:"step,omitempty"`
	Question string     `json:"question,omitempty"`
	Files    []string   `json:"files,omitempty"`
	Texts    []string   `json:"texts,omitempty"`
	CanRedo  bool       `json:"can_redo"`
	Until    *time.Time `json:"until,omitempty"`
}

type AutomationRunDetailResponse struct {
	AutomationRunView
	Stop *AutomationStopView `json:"stop,omitempty"`
}

type ReminderAnswerRequest struct {
	OccurrenceID string `json:"occurrence_id"`
	Answer       string `json:"answer"`
}

type ReminderAnswerResponse struct {
	ID           string     `json:"id"`
	OccurrenceID string     `json:"occurrence_id"`
	Answer       string     `json:"answer"`
	AnsweredAt   time.Time  `json:"answered_at"`
	SnoozeUntil  *time.Time `json:"snooze_until,omitempty"`
	SnoozeCount  int        `json:"snooze_count"`
	MaxSnoozes   int        `json:"max_snoozes"`
	CanSnooze    bool       `json:"can_snooze"`
}

type AutomationsChangedPayload struct {
	Page string `json:"page"`
	ID   string `json:"id,omitempty"`
}

type ReminderRangPayload struct {
	ID           string    `json:"id"`
	OccurrenceID string    `json:"occurrence_id"`
	Text         string    `json:"text"`
	RangAt       time.Time `json:"rang_at"`
	LateMinutes  int       `json:"late_minutes,omitempty"`
	SnoozeCount  int       `json:"snooze_count"`
	MaxSnoozes   int       `json:"max_snoozes"`
	CanSnooze    bool      `json:"can_snooze"`
}

type ReminderAnsweredPayload struct {
	ID           string     `json:"id"`
	OccurrenceID string     `json:"occurrence_id"`
	Answer       string     `json:"answer"`
	AnsweredAt   time.Time  `json:"answered_at"`
	SnoozeUntil  *time.Time `json:"snooze_until,omitempty"`
}

type AutomationsService interface {
	List(ctx context.Context, ownerID string) (*AutomationsListResponse, error)
	Get(ctx context.Context, ownerID, id string) (*AutomationDetailResponse, error)
	Runs(ctx context.Context, ownerID, id, cursor string, limit int) (*AutomationRunsResponse, error)
	RunDetail(ctx context.Context, ownerID, id, runID string) (*AutomationRunDetailResponse, error)
	AnswerReminder(ctx context.Context, ownerID, id string, req *ReminderAnswerRequest) (*ReminderAnswerResponse, error)
}

func (h *Handler) handleListAutomations(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.automations == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "automations are unavailable")
		return
	}
	res, err := h.automations.List(r.Context(), dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if res == nil {
		res = &AutomationsListResponse{Items: []AutomationItemView{}}
	}
	if res.Items == nil {
		res.Items = []AutomationItemView{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) routeAutomations(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if h.automations == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "automations are unavailable")
		return
	}
	parts := strings.Split(strings.Trim(tail, "/"), "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "automation not found")
		return
	}
	id := parts[0]
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		res, err := h.automations.Get(r.Context(), dev.OwnerID, id)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case len(parts) == 2 && parts[1] == "runs" && r.Method == http.MethodGet:
		cursor := strings.TrimSpace(r.URL.Query().Get("cursor"))
		limit := 30
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 || n > 100 {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 100")
				return
			}
			limit = n
		}
		res, err := h.automations.Runs(r.Context(), dev.OwnerID, id, cursor, limit)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		if res == nil {
			res = &AutomationRunsResponse{Items: []AutomationRunView{}}
		}
		if res.Items == nil {
			res.Items = []AutomationRunView{}
		}
		writeJSON(w, http.StatusOK, res)
	case len(parts) == 3 && parts[1] == "runs" && strings.TrimSpace(parts[2]) != "" && r.Method == http.MethodGet:
		res, err := h.automations.RunDetail(r.Context(), dev.OwnerID, id, parts[2])
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case len(parts) == 2 && parts[1] == "answer" && r.Method == http.MethodPost:
		var body ReminderAnswerRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		body.OccurrenceID = strings.TrimSpace(body.OccurrenceID)
		body.Answer = strings.TrimSpace(body.Answer)
		if body.OccurrenceID == "" || (body.Answer != "done" && body.Answer != "later") {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "occurrence_id and answer (done or later) are required")
			return
		}
		res, err := h.automations.AnswerReminder(r.Context(), dev.OwnerID, id, &body)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "automation route not found")
	}
}

func (h *Handler) BroadcastAutomationsChanged(_ context.Context, ownerID, page, id string) {
	if h == nil || h.hub == nil || strings.TrimSpace(ownerID) == "" {
		return
	}
	if strings.TrimSpace(page) == "" {
		page = "automations"
	}
	raw, err := json.Marshal(AutomationsChangedPayload{Page: page, ID: id})
	if err != nil {
		return
	}
	_ = h.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamActivity,
		Type:    wsTypeAutomationsChanged,
		Payload: raw,
	})
}

func (h *Handler) BroadcastReminderRang(_ context.Context, ownerID string, payload *ReminderRangPayload) {
	if h == nil || h.hub == nil || strings.TrimSpace(ownerID) == "" || payload == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_ = h.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    wsTypeReminderRang,
		Payload: raw,
	})
}

func (h *Handler) BroadcastReminderAnswered(_ context.Context, ownerID string, payload *ReminderAnsweredPayload) {
	if h == nil || h.hub == nil || strings.TrimSpace(ownerID) == "" || payload == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_ = h.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    wsTypeReminderAnswered,
		Payload: raw,
	})
}

func filterSystemFrame(dev *appdevice.Device, frame *turn.HubFrame) (turn.HubFrame, bool) {
	if frame == nil {
		return turn.HubFrame{}, false
	}
	if frame.Stream == turn.HubStreamSystem && (frame.Type == wsTypeReminderRang || frame.Type == wsTypeReminderAnswered) {
		if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) || !dev.HasCapability(appdevice.CapabilityChat) {
			return turn.HubFrame{}, false
		}
		return *frame, true
	}
	return filterInboxChangedFrame(dev, frame)
}
