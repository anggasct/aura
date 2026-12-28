package schedule

import (
	"cmp"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	outcomeResult         = "result"
	outcomeOverloaded     = "overloaded"
	outcomeExpired        = "expired"
	outcomeCancelled      = "cancelled"
	outcomeSkippedOverlap = "skipped_overlap"
)

type turnOutcome struct {
	Kind                   string    `json:"kind"`
	TurnID                 string    `json:"turn_id,omitempty"`
	Text                   string    `json:"text,omitempty"`
	Succeeded              bool      `json:"succeeded,omitempty"`
	SafeErrorCode          string    `json:"safe_error_code,omitempty"`
	Destination            string    `json:"destination,omitempty"`
	Tainted                bool      `json:"tainted,omitempty"`
	CostMicros             int64     `json:"cost_micros,omitempty"`
	DurationMS             int64     `json:"duration_ms,omitempty"`
	ToolErrorCount         int       `json:"tool_error_count,omitempty"`
	ToolTimeoutCount       int       `json:"tool_timeout_count,omitempty"`
	ToolRefusalCount       int       `json:"tool_refusal_count,omitempty"`
	Truncated              bool      `json:"truncated,omitempty"`
	AutomationResultCalled bool      `json:"automation_result_called,omitempty"`
	AutomationResultTell   bool      `json:"automation_result_tell,omitempty"`
	AutomationResultText   string    `json:"automation_result_text,omitempty"`
	AutomationResultReason string    `json:"automation_result_reason,omitempty"`
	BudgetExhausted        bool      `json:"budget_exhausted,omitempty"`
	CostLimitReached       bool      `json:"cost_limit_reached,omitempty"`
	First                  time.Time `json:"first,omitzero"`
	Deadline               time.Time `json:"deadline,omitzero"`
}

func resultOutcome(result *TurnResult, destination string) turnOutcome {
	text := result.Text
	if result.AutomationResultCalled && strings.TrimSpace(result.AutomationResultText) != "" {
		text = result.AutomationResultText
	}
	safeErr := result.SafeErrorCode
	succeeded := result.Succeeded
	if result.CostLimitReached {
		succeeded = false
		safeErr = cmp.Or(safeErr, string(ErrorCodeCostLimitReached))
	}
	if result.BudgetExhausted {
		succeeded = false
		safeErr = cmp.Or(safeErr, "budget_exhausted")
	}
	return turnOutcome{
		Kind:                   outcomeResult,
		TurnID:                 result.TurnID,
		Text:                   text,
		Succeeded:              succeeded,
		SafeErrorCode:          safeErr,
		Destination:            destination,
		Tainted:                result.Tainted,
		CostMicros:             result.CostMicros,
		DurationMS:             result.DurationMS,
		ToolErrorCount:         result.ToolErrorCount,
		ToolTimeoutCount:       result.ToolTimeoutCount,
		ToolRefusalCount:       result.ToolRefusalCount,
		Truncated:              result.Truncated,
		AutomationResultCalled: result.AutomationResultCalled,
		AutomationResultTell:   result.AutomationResultTell,
		AutomationResultText:   result.AutomationResultText,
		AutomationResultReason: result.AutomationResultReason,
		BudgetExhausted:        result.BudgetExhausted,
		CostLimitReached:       result.CostLimitReached,
	}
}

func permanentTurnErrorCode(err error) (string, bool) {
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		switch code {
		case ErrorCodeTurnPermanent, ErrorCodeInvalidArgument, ErrorCodeCapabilityUnavailable,
			ErrorCodeJobNotFound, ErrorCodeJobStateInvalid, ErrorCodeCostLimitReached, ErrorCodeParkedLimitReached:
			return string(code), true
		default:
		}
	}
	if code, ok := fault.CodeOf[turn.ErrorCode](err); ok {
		switch code {
		case turn.ErrorCodeInvalidArgument, turn.ErrorCodePolicyDenied, turn.ErrorCodeModelCapabilityUnsupported,
			turn.ErrorCodePersonaNotFound, turn.ErrorCodePersonaMismatch, turn.ErrorCodeSkillUnavailable,
			turn.ErrorCodeWebOnlyUnavailable:
			return string(code), true
		default:
		}
	}
	if code, ok := fault.CodeString(err); ok {
		if code == "scope_budget_exhausted" {
			return string(ErrorCodeCostLimitReached), true
		}
		if code == "routine_needs_check" {
			return code, true
		}
	}
	return "", false
}

func isBudgetExhaustedError(err error) bool {
	if err == nil {
		return false
	}
	code, ok := fault.CodeString(err)
	if !ok {
		return false
	}
	return code == "budget_exhausted"
}

func permanentFailureOutcome(job *Job, code string) turnOutcome {
	return turnOutcome{
		Kind:          outcomeResult,
		Succeeded:     false,
		SafeErrorCode: code,
		Text:          FormatFailureReason(code),
		Destination:   job.OriginDestination,
		Tainted:       job.TaintSource != "" || job.Context == ContextWebOnly,
	}
}

func budgetExhaustedOutcome(job *Job) turnOutcome {
	return turnOutcome{
		Kind:            outcomeResult,
		Succeeded:       false,
		SafeErrorCode:   "budget_exhausted",
		Text:            "Daily spending limit used up.",
		Destination:     job.OriginDestination,
		Tainted:         job.TaintSource != "" || job.Context == ContextWebOnly,
		BudgetExhausted: true,
	}
}

type submission struct {
	occurrence       *Occurrence
	attempt          int
	first            time.Time
	triggerBlock     string
	inputTainted     bool
	inputTaintSource string
}

type admission struct {
	first    time.Time
	deadline time.Time
	expired  bool
}

func admissionOf(job *Job, sub *submission, now time.Time) admission {
	grace := graceOf(job)
	first := sub.first
	if sub.attempt == 1 {
		first = now
	}
	instant := sub.occurrence.ScheduledForUTC
	reference := instant
	if isManual(instant) {
		reference = first
	}
	deadline := reference.Add(grace)
	if sub.attempt > 1 {
		return admission{first: first, deadline: deadline, expired: !now.Before(deadline)}
	}
	stale := !isManual(instant) && now.Sub(sub.occurrence.CreatedAt) > grace
	return admission{first: first, deadline: deadline, expired: stale}
}
