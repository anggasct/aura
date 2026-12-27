package appchannel

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
)

type GoalStepView struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Result string `json:"result,omitempty"`
}

type GoalQuestionAboutView struct {
	Kind    string `json:"kind"`
	RunID   string `json:"run_id"`
	Title   string `json:"title,omitempty"`
	Outside bool   `json:"outside,omitempty"`
}

type GoalQuestionView struct {
	ID      string                 `json:"id"`
	Text    string                 `json:"text"`
	Options []string               `json:"options"`
	Outside bool                   `json:"outside,omitempty"`
	About   *GoalQuestionAboutView `json:"about,omitempty"`
}

type GoalLimitsView struct {
	ByItself     []string `json:"by_itself"`
	AsksBefore   []string `json:"asks_before"`
	SpentMicros  int64    `json:"spent_micros"`
	BudgetMicros int64    `json:"budget_micros"`
}

type GoalCheckView struct {
	At      time.Time `json:"at"`
	Result  string    `json:"result"`
	Summary string    `json:"summary"`
}

type GoalPendingPlanView struct {
	Revision         int            `json:"revision"`
	Summary          string         `json:"summary"`
	PlanDigest       string         `json:"plan_digest"`
	Steps            []GoalStepView `json:"steps"`
	ExpansionReasons []string       `json:"expansion_reasons,omitempty"`
}

type GoalView struct {
	ID          string               `json:"id"`
	Title       string               `json:"title"`
	State       string               `json:"state"`
	Summary     string               `json:"summary,omitempty"`
	DeadlineAt  *time.Time           `json:"deadline_at,omitempty"`
	When        json.RawMessage      `json:"when,omitempty"`
	Steps       []GoalStepView       `json:"steps"`
	Question    *GoalQuestionView    `json:"question"`
	Limits      GoalLimitsView       `json:"limits"`
	NextCheckAt *time.Time           `json:"next_check_at,omitempty"`
	Checks      []GoalCheckView      `json:"checks"`
	PendingPlan *GoalPendingPlanView `json:"pending_plan,omitempty"`
	Actions     []string             `json:"actions"`
}

type GoalsListResponse struct {
	Items []GoalView `json:"items"`
}

type GoalsService interface {
	List(ctx context.Context, ownerID string) (*GoalsListResponse, error)
	Get(ctx context.Context, ownerID, id string) (*GoalView, error)
}

func (h *Handler) handleListGoals(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.goals == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "goals are unavailable")
		return
	}
	res, err := h.goals.List(r.Context(), dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if res == nil {
		res = &GoalsListResponse{Items: []GoalView{}}
	}
	if res.Items == nil {
		res.Items = []GoalView{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) routeGoals(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if h.goals == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "goals are unavailable")
		return
	}
	parts := strings.Split(strings.Trim(tail, "/"), "/")
	if len(parts) != 1 || strings.TrimSpace(parts[0]) == "" || r.Method != http.MethodGet {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "goal route not found")
		return
	}
	res, err := h.goals.Get(r.Context(), dev.OwnerID, strings.TrimSpace(parts[0]))
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
