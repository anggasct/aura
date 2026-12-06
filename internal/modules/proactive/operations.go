package proactive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "proactive service must not be nil")
	}
	return &Operations{service: service}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationStatus, Handle: o.status},
		{ID: operationConfigure, Handle: o.configure},
		{ID: operationBudget, Handle: o.budget},
		{ID: operationTriggerAdd, Handle: o.triggerAdd},
		{ID: operationTriggerList, Handle: o.triggerList},
		{ID: operationTriggerUpdate, Handle: o.triggerUpdate},
		{ID: operationSuppress, Handle: o.suppress},
		{ID: operationRuns, Handle: o.runs},
		{ID: operationRun, Handle: o.runNow},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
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

func (o *Operations) status(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	snap, err := o.service.Status(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	out := map[string]any{
		"enabled":            snap.State.Enabled,
		"interval_seconds":   snap.State.IntervalSeconds,
		"timezone":           snap.State.Timezone,
		"destination_alias":  snap.State.DestinationAlias,
		"morning_brief_time": snap.State.MorningBriefTime,
		"evening_brief_time": snap.State.EveningBriefTime,
		"brief_topics":       snap.State.BriefTopics,
		"enabled_sources":    snap.State.EnabledSources,
		"registered_sources": snap.RegisteredSrc,
		"active_triggers":    snap.ActiveTriggers,
		"suppressions":       snap.Suppressions,
		"recent_check":       snap.RecentCheck,
	}
	if snap.Budget != nil {
		out["budget_day_used_micros"] = snap.Budget.DayUsedMicros()
		out["budget_daily_cap_micros"] = snap.Budget.DailyCapMicros
		out["budget_day_remaining_micros"] = snap.Budget.DayRemainingMicros()
		out["budget_month_used_micros"] = snap.Budget.MonthUsedMicros()
		out["budget_monthly_cap_micros"] = snap.Budget.MonthlyCapMicros
		out["budget_month_remaining_micros"] = snap.Budget.MonthRemainingMicros()
	} else {
		out["budget_day_used_micros"] = int64(0)
		out["budget_daily_cap_micros"] = int64(0)
		out["budget_month_used_micros"] = int64(0)
		out["budget_monthly_cap_micros"] = int64(0)
	}
	return operation.JSONResult(out)
}

func (o *Operations) configure(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Enabled         *bool           `json:"enabled"`
		IntervalSeconds *int64          `json:"interval_seconds"`
		Timezone        *string         `json:"timezone"`
		Destination     *string         `json:"destination"`
		MorningBrief    *string         `json:"morning_brief"`
		EveningBrief    *string         `json:"evening_brief"`
		BriefTopics     json.RawMessage `json:"brief_topics"`
		Sources         json.RawMessage `json:"sources"`
		UrgentRules     json.RawMessage `json:"urgent_rules"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	cfgIn := ConfigureInput{
		Enabled:          in.Enabled,
		IntervalSeconds:  in.IntervalSeconds,
		Timezone:         in.Timezone,
		DestinationAlias: in.Destination,
		MorningBriefTime: in.MorningBrief,
		EveningBriefTime: in.EveningBrief,
	}
	if len(bytes.TrimSpace(in.BriefTopics)) > 0 {
		var topics []string
		if err := decodeStrictJSON(in.BriefTopics, &topics); err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		cfgIn.BriefTopics = &topics
	}
	if len(bytes.TrimSpace(in.Sources)) > 0 {
		var sources []string
		if err := decodeStrictJSON(in.Sources, &sources); err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		cfgIn.EnabledSources = &sources
	}
	if len(bytes.TrimSpace(in.UrgentRules)) > 0 {
		var rules []UrgentRule
		if err := decodeStrictJSON(in.UrgentRules, &rules); err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		cfgIn.UrgentRules = &rules
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		st, err := o.service.Configure(ctx, &cfgIn)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"enabled":            st.Enabled,
			"interval_seconds":   st.IntervalSeconds,
			"timezone":           st.Timezone,
			"destination_alias":  st.DestinationAlias,
			"morning_brief_time": st.MorningBriefTime,
			"evening_brief_time": st.EveningBriefTime,
			"enabled_sources":    st.EnabledSources,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) budget(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		DailyMicros   int64 `json:"daily_micros"`
		MonthlyMicros int64 `json:"monthly_micros"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		st, err := o.service.SetBudget(ctx, in.DailyMicros, in.MonthlyMicros)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"daily_cap_micros":       st.DailyCapMicros,
			"monthly_cap_micros":     st.MonthlyCapMicros,
			"day_used_micros":        st.DayUsedMicros(),
			"month_used_micros":      st.MonthUsedMicros(),
			"day_remaining_micros":   st.DayRemainingMicros(),
			"month_remaining_micros": st.MonthRemainingMicros(),
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) triggerAdd(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Name            string          `json:"name"`
		Kind            string          `json:"kind"`
		Source          string          `json:"source"`
		Condition       json.RawMessage `json:"condition"`
		Priority        string          `json:"priority"`
		ScheduleExpr    string          `json:"schedule_expr"`
		FireAt          string          `json:"fire_at"`
		ExpiresAt       string          `json:"expires_at"`
		CooldownSeconds int64           `json:"cooldown_seconds"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var cond Condition
	if err := decodeStrictJSON(in.Condition, &cond); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		tr, err := o.service.AddTrigger(ctx, &AddTriggerInput{
			Name:            in.Name,
			Kind:            in.Kind,
			Source:          in.Source,
			Condition:       cond,
			Priority:        in.Priority,
			ScheduleExpr:    in.ScheduleExpr,
			FireAt:          in.FireAt,
			ExpiresAt:       in.ExpiresAt,
			CooldownSeconds: in.CooldownSeconds,
		})
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"id":    tr.ID,
			"name":  tr.Name,
			"kind":  tr.Kind,
			"state": tr.State,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) triggerList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		State string `json:"state"`
		Limit int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	triggers, err := o.service.ListTriggers(ctx, in.State, in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(triggers))
	for i := range triggers {
		tr := &triggers[i]
		rows = append(rows, map[string]any{
			"id":         tr.ID,
			"name":       tr.Name,
			"kind":       tr.Kind,
			"source":     tr.Source,
			"state":      tr.State,
			"priority":   tr.Priority,
			"fire_count": tr.FireCount,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) triggerUpdate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID              string          `json:"id"`
		Action          string          `json:"action"`
		Name            *string         `json:"name"`
		Priority        *string         `json:"priority"`
		Condition       json.RawMessage `json:"condition"`
		ScheduleExpr    *string         `json:"schedule_expr"`
		ExpiresAt       *string         `json:"expires_at"`
		CooldownSeconds *int64          `json:"cooldown_seconds"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	upd := UpdateTriggerInput{
		ID:              in.ID,
		Action:          in.Action,
		Name:            in.Name,
		Priority:        in.Priority,
		ScheduleExpr:    in.ScheduleExpr,
		ExpiresAt:       in.ExpiresAt,
		CooldownSeconds: in.CooldownSeconds,
	}
	if len(bytes.TrimSpace(in.Condition)) > 0 {
		var cond Condition
		if err := decodeStrictJSON(in.Condition, &cond); err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		upd.Condition = &cond
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		tr, err := o.service.UpdateTrigger(ctx, &upd)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"id":    tr.ID,
			"state": tr.State,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) suppress(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Action    string `json:"action"`
		ID        string `json:"id"`
		Pattern   string `json:"pattern"`
		Source    string `json:"source"`
		Category  string `json:"category"`
		MatchType string `json:"match_type"`
		Reason    string `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	action := in.Action
	if action == "" {
		action = "add"
	}
	switch action {
	case "list":
		committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
			rules, err := o.service.ListSuppressions(ctx, 200)
			if err != nil {
				return operation.Result{}, err
			}
			return operation.JSONResult(map[string]any{
				"action": "list",
				"id":     "",
				"count":  len(rules),
				"rules":  rules,
			})
		})
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return committed, nil
	case "delete":
		committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
			if err := o.service.DeleteSuppression(ctx, in.ID); err != nil {
				return operation.Result{}, err
			}
			return operation.JSONResult(map[string]any{
				"action": "delete",
				"id":     in.ID,
				"count":  1,
			})
		})
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return committed, nil
	default:
		committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
			rule, err := o.service.AddSuppression(ctx, in.Source, in.Category, in.Pattern, in.MatchType, in.Reason)
			if err != nil {
				return operation.Result{}, err
			}
			return operation.JSONResult(map[string]any{
				"action": "add",
				"id":     rule.ID,
				"count":  1,
			})
		})
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return committed, nil
	}
}

func (o *Operations) runs(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Limit int `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	logs, err := o.service.ListCheckLogs(ctx, in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(logs))
	for i := range logs {
		entry := &logs[i]
		rows = append(rows, map[string]any{
			"id":             entry.ID,
			"kind":           entry.Kind,
			"started_at":     entry.StartedAt.UTC().Format(time.RFC3339Nano),
			"outcome":        entry.Outcome,
			"findings_count": entry.FindingsCount,
			"notified_count": entry.NotifiedCount,
			"reason":         entry.Reason,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) runNow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Kind string `json:"kind"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	entry, err := o.service.RunNow(ctx, in.Kind)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":             entry.ID,
		"kind":           entry.Kind,
		"outcome":        entry.Outcome,
		"findings_count": entry.FindingsCount,
		"notified_count": entry.NotifiedCount,
		"reason":         entry.Reason,
	})
}
