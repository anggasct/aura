package goals

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "goals service must not be nil")
	}
	return &Operations{service: service}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationCreate, Handle: o.create},
		{ID: operationList, Handle: o.list},
		{ID: operationShow, Handle: o.show},
		{ID: operationPlan, Handle: o.plan},
		{ID: operationApprove, Handle: o.approve, Preview: o.previewApprove},
		{ID: operationEdit, Handle: o.edit},
		{ID: operationPause, Handle: o.pause},
		{ID: operationResume, Handle: o.resume},
		{ID: operationCancel, Handle: o.cancel, Preview: o.previewCancel},
		{ID: operationCheck, Handle: o.check},
		{ID: operationAnswer, Handle: o.answer},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func callerFromCall(call *operation.Call) *Caller {
	if call == nil {
		return &Caller{}
	}
	class := call.Caller.Class
	if class == "" && call.Caller.PrincipalID == principal.OwnerID {
		class = principal.ClassOwner
	}
	return &Caller{
		PrincipalID:    call.Caller.PrincipalID,
		PrincipalClass: class,
		AgentID:        call.Caller.AgentID,
		SessionID:      call.Caller.SessionID,
		Reply: ReplyTarget{
			Channel:   strings.TrimSpace(call.Caller.Channel),
			ChannelID: strings.TrimSpace(call.Caller.Origin),
		},
	}
}

func parseOptionalUSD(raw *string) (val float64, ok bool, err error) {
	if raw == nil {
		return 0, false, nil
	}
	trimmed := strings.TrimPrefix(strings.TrimSpace(*raw), "$")
	if trimmed == "" {
		return 0, false, nil
	}
	parsed, perr := strconv.ParseFloat(trimmed, 64)
	if perr != nil {
		return 0, false, wrapError(ErrorCodeBudgetInvalid, "budget_usd must be a decimal USD amount", perr)
	}
	return parsed, true, nil
}

func parseOptionalDuration(raw *string) (dur time.Duration, ok bool, err error) {
	if raw == nil {
		return 0, false, nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return 0, false, nil
	}
	d, perr := time.ParseDuration(trimmed)
	if perr != nil {
		return 0, false, wrapError(ErrorCodeGoalInvalid, "lead_time must be a valid duration", perr)
	}
	return d, true, nil
}

func decodeStrictJSON(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return wrapError(ErrorCodeInvalidArgument, "invalid JSON argument", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errorf(ErrorCodeInvalidArgument, "unexpected trailing tokens in JSON argument")
	}
	return nil
}

func (o *Operations) create(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Title        string   `json:"title"`
		Intent       string   `json:"intent"`
		Deadline     string   `json:"deadline"`
		BudgetUSD    *string  `json:"budget_usd"`
		Constraints  []string `json:"constraints"`
		ResourceKeys []string `json:"resource_keys"`
		Dependencies []string `json:"dependencies"`
		LeadTime     *string  `json:"lead_time"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var budgetUSD *float64
	if parsed, ok, err := parseOptionalUSD(in.BudgetUSD); err != nil {
		return operation.Result{}, moduleFailure(err)
	} else if ok {
		budgetUSD = &parsed
	}
	var leadTime time.Duration
	if parsed, ok, err := parseOptionalDuration(in.LeadTime); err != nil {
		return operation.Result{}, moduleFailure(err)
	} else if ok {
		leadTime = parsed
	}
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		goal, cerr := o.service.CreateGoal(txCtx, callerFromCall(call), &CreateGoalInput{
			Title:        in.Title,
			Intent:       in.Intent,
			Deadline:     in.Deadline,
			BudgetUSD:    budgetUSD,
			Constraints:  in.Constraints,
			ResourceKeys: in.ResourceKeys,
			Dependencies: in.Dependencies,
			LeadTime:     leadTime,
		})
		if cerr != nil {
			return operation.Result{}, cerr
		}
		return operation.JSONResult(map[string]any{
			"id":            goal.ID,
			"title":         goal.Title,
			"status":        goal.Status,
			"budget_micros": goal.BudgetMicros,
			"deadline_at":   formatOptionalTime(goal.DeadlineAt),
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Status string `json:"status"`
		Limit  int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	goals, err := o.service.ListGoals(ctx, callerFromCall(call), in.Status, in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(goals))
	for i := range goals {
		g := &goals[i]
		rows = append(rows, map[string]any{
			"id":                   g.ID,
			"title":                g.Title,
			"status":               g.Status,
			"budget_micros":        g.BudgetMicros,
			"active_plan_revision": g.ActivePlanRevision,
			"deadline_at":          formatOptionalTime(g.DeadlineAt),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) show(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	detail, err := o.service.GetGoal(ctx, callerFromCall(call), in.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	used := int64(0)
	if detail.Budget != nil {
		used = detail.Budget.UsedMicros()
	}
	pendingDigest := ""
	if detail.PendingPlan != nil {
		pendingDigest = detail.PendingPlan.PlanDigest
	}
	return operation.JSONResult(map[string]any{
		"id":                   detail.Goal.ID,
		"title":                detail.Goal.Title,
		"intent":               detail.Goal.Intent,
		"status":               detail.Goal.Status,
		"budget_micros":        detail.Goal.BudgetMicros,
		"budget_used_micros":   used,
		"active_plan_revision": detail.Goal.ActivePlanRevision,
		"pending_plan_digest":  pendingDigest,
		"deadline_at":          formatOptionalTime(detail.Goal.DeadlineAt),
		"pause_reason":         detail.Goal.PauseReason,
		"summary":              detail.Goal.Summary,
		"tainted_external":     detail.Goal.TaintedExternal,
		"active_envelope":      detail.ActiveEnvelope,
		"latest_plan":          detail.LatestPlan,
		"pending_plan":         detail.PendingPlan,
		"runs":                 detail.Runs,
		"triggers":             detail.Triggers,
		"events":               detail.Events,
	})
}

func (o *Operations) plan(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID                string          `json:"id"`
		Summary           string          `json:"summary"`
		Deadline          string          `json:"deadline"`
		Steps             json.RawMessage `json:"steps"`
		Workflows         json.RawMessage `json:"workflows"`
		Watchers          json.RawMessage `json:"watchers"`
		AllowedTools      []string        `json:"allowed_tools"`
		AllowedRecipients []string        `json:"allowed_recipients"`
		AllowedDomains    []string        `json:"allowed_domains"`
		MaxBudgetUSD      *string         `json:"max_budget_usd"`
		MaxRuns           int             `json:"max_runs"`
		MaxStepsPerRun    int             `json:"max_steps_per_run"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var steps []PlanStep
	if err := decodeStrictJSON(in.Steps, &steps); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var workflows []WorkflowSpecRef
	if err := decodeStrictJSON(in.Workflows, &workflows); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var watchers []WatcherSpec
	if err := decodeStrictJSON(in.Watchers, &watchers); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var maxBudgetUSD *float64
	if parsed, ok, err := parseOptionalUSD(in.MaxBudgetUSD); err != nil {
		return operation.Result{}, moduleFailure(err)
	} else if ok {
		maxBudgetUSD = &parsed
	}
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		res, perr := o.service.PlanGoal(txCtx, callerFromCall(call), &PlanGoalInput{
			GoalID:            in.ID,
			Summary:           in.Summary,
			Deadline:          in.Deadline,
			Steps:             steps,
			Workflows:         workflows,
			Watchers:          watchers,
			AllowedTools:      in.AllowedTools,
			AllowedRecipients: in.AllowedRecipients,
			AllowedDomains:    in.AllowedDomains,
			MaxBudgetUSD:      maxBudgetUSD,
			MaxRuns:           in.MaxRuns,
			MaxStepsPerRun:    in.MaxStepsPerRun,
			TaintedSource:     call.Caller.Tainted,
		})
		if perr != nil {
			return operation.Result{}, perr
		}
		return operation.JSONResult(map[string]any{
			"goal_id":           res.Goal.ID,
			"status":            res.Goal.Status,
			"revision":          res.Plan.Revision,
			"plan_digest":       res.Plan.PlanDigest,
			"auto_approved":     res.AutoApproved,
			"needs_approval":    res.NeedsApproval,
			"expansion_reasons": res.Plan.ExpansionReasons,
			"launched_runs":     res.LaunchedRuns,
			"armed_watchers":    res.ArmedWatchers,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) previewApprove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		ID       string `json:"id"`
		Revision int    `json:"revision"`
		Digest   string `json:"digest"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	prev, err := o.service.PreviewApprove(ctx, callerFromCall(call), in.ID, in.Revision, in.Digest)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{
		Lines:  prev.Lines,
		Digest: prev.Digest,
	}, nil
}

func (o *Operations) approve(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID       string `json:"id"`
		Revision int    `json:"revision"`
		Digest   string `json:"digest"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	caller := callerFromCall(call)
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		if call.PreviewDigest != "" {
			prev, perr := o.service.PreviewApprove(txCtx, caller, in.ID, in.Revision, in.Digest)
			if perr != nil {
				return operation.Result{}, perr
			}
			if prev.Digest != call.PreviewDigest {
				return operation.Result{}, operation.NotPerformed(
					operation.ErrorCodePreviewStale,
					operation.NewError(operation.ErrorCodePreviewStale, "goal plan changed since the preview"),
				)
			}
		}
		res, aerr := o.service.ApproveGoal(txCtx, caller, in.ID, in.Revision, in.Digest)
		if aerr != nil {
			return operation.Result{}, aerr
		}
		return operation.JSONResult(map[string]any{
			"goal_id":         res.GoalID,
			"status":          res.Status,
			"plan_revision":   res.PlanRevision,
			"envelope_id":     res.EnvelopeID,
			"envelope_digest": res.EnvelopeDigest,
			"launched_runs":   res.LaunchedRuns,
			"armed_watchers":  res.ArmedWatchers,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) edit(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID            string          `json:"id"`
		Title         *string         `json:"title"`
		Intent        *string         `json:"intent"`
		Deadline      *string         `json:"deadline"`
		ClearDeadline bool            `json:"clear_deadline"`
		BudgetUSD     *string         `json:"budget_usd"`
		Constraints   *[]string       `json:"constraints"`
		ResourceKeys  *[]string       `json:"resource_keys"`
		Dependencies  *[]string       `json:"dependencies"`
		LeadTime      *string         `json:"lead_time"`
		When          json.RawMessage `json:"when"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var budgetUSD *float64
	if parsed, ok, err := parseOptionalUSD(in.BudgetUSD); err != nil {
		return operation.Result{}, moduleFailure(err)
	} else if ok {
		budgetUSD = &parsed
	}
	var leadTime *time.Duration
	if parsed, ok, err := parseOptionalDuration(in.LeadTime); err != nil {
		return operation.Result{}, moduleFailure(err)
	} else if ok {
		leadTime = &parsed
	}
	editIn := &EditGoalInput{
		GoalID:        in.ID,
		Title:         in.Title,
		Intent:        in.Intent,
		Deadline:      in.Deadline,
		ClearDeadline: in.ClearDeadline,
		BudgetUSD:     budgetUSD,
		LeadTime:      leadTime,
	}
	if in.Constraints != nil {
		editIn.HasConstraints = true
		editIn.Constraints = *in.Constraints
	}
	if in.ResourceKeys != nil {
		editIn.HasResources = true
		editIn.ResourceKeys = *in.ResourceKeys
	}
	if in.Dependencies != nil {
		editIn.HasDeps = true
		editIn.Dependencies = *in.Dependencies
	}
	if len(bytes.TrimSpace(in.When)) > 0 && string(bytes.TrimSpace(in.When)) != "null" {
		editIn.HasWhen = true
		editIn.When = bytes.TrimSpace(in.When)
	}
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		res, eerr := o.service.EditGoal(txCtx, callerFromCall(call), editIn)
		if eerr != nil {
			return operation.Result{}, eerr
		}
		return operation.JSONResult(map[string]any{
			"id":              res.Goal.ID,
			"status":          res.Goal.Status,
			"budget_micros":   res.Goal.BudgetMicros,
			"budget_narrowed": res.BudgetNarrowed,
			"needs_approval":  res.NeedsApproval,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) pause(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		goal, perr := o.service.PauseGoal(txCtx, callerFromCall(call), in.ID, in.Reason)
		if perr != nil {
			return operation.Result{}, perr
		}
		return operation.JSONResult(map[string]any{
			"id":           goal.ID,
			"status":       goal.Status,
			"pause_reason": goal.PauseReason,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) resume(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		goal, rerr := o.service.ResumeGoal(txCtx, callerFromCall(call), in.ID)
		if rerr != nil {
			return operation.Result{}, rerr
		}
		return operation.JSONResult(map[string]any{
			"id":     goal.ID,
			"status": goal.Status,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) previewCancel(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	prev, err := o.service.PreviewCancel(ctx, callerFromCall(call), in.ID, in.Reason)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{
		Lines:  prev.Lines,
		Digest: prev.Digest,
	}, nil
}

func (o *Operations) cancel(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	caller := callerFromCall(call)
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		if call.PreviewDigest != "" {
			prev, perr := o.service.PreviewCancel(txCtx, caller, in.ID, in.Reason)
			if perr != nil {
				return operation.Result{}, perr
			}
			if prev.Digest != call.PreviewDigest {
				return operation.Result{}, operation.NotPerformed(
					operation.ErrorCodePreviewStale,
					operation.NewError(operation.ErrorCodePreviewStale, "goal state changed since the preview"),
				)
			}
		}
		goal, cerr := o.service.CancelGoal(txCtx, caller, in.ID, in.Reason)
		if cerr != nil {
			return operation.Result{}, cerr
		}
		return operation.JSONResult(map[string]any{
			"id":     goal.ID,
			"status": goal.Status,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) check(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID                string `json:"id"`
		DeterministicOnly bool   `json:"deterministic_only"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	outcome, err := o.service.CheckGoal(ctx, callerFromCall(call), in.ID, in.DeterministicOnly)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"checked_goals":       outcome.CheckedGoals,
		"evaluated_triggers":  outcome.EvaluatedTriggers,
		"processed_handoffs":  outcome.ProcessedHandoffs,
		"reconciled_runs":     outcome.ReconciledRuns,
		"replanned_goals":     outcome.ReplannedGoals,
		"transitions_applied": outcome.TransitionsApplied,
	})
}

func (o *Operations) answer(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		GoalID     string `json:"goal_id"`
		QuestionID string `json:"question_id"`
		Answer     string `json:"answer"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if call.Caller.Tainted {
		return operation.Result{}, moduleFailure(errorf(ErrorCodeGoalForbidden, "outside content cannot answer a goal question"))
	}
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		res, aerr := o.service.AnswerGoalQuestion(txCtx, callerFromCall(call), in.GoalID, in.QuestionID, in.Answer, call.Caller.Tainted)
		if aerr != nil {
			return operation.Result{}, aerr
		}
		return operation.JSONResult(map[string]any{
			"goal_id":     res.GoalID,
			"question_id": res.QuestionID,
			"status":      res.Status,
			"answered_at": formatTime(res.AnsweredAt),
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}
