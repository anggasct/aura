package child

import (
	stdcontext "context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	aurausage "github.com/anggasct/aura/internal/platform/usage"
)

const (
	maxErrorCodeBytes    = 64
	maxErrorMessageBytes = 2048
	maxFailedToolBytes   = 128

	FailureCodeBudgetExceeded      = "budget_exceeded"
	FailureCodeCostBudgetExceeded  = "cost_budget_exceeded"
	FailureCodeGroupBudgetExceeded = "group_budget_exceeded"
	FailureCodeToolBudgetExceeded  = "tool_budget_exceeded"
	FailureCodeDeadlineExceeded    = "deadline_exceeded"
	FailureCodeProviderRateLimited = "provider_rate_limited"
	FailureCodeProviderError       = "provider_error"
	FailureCodeModelUnavailable    = "model_unavailable"
	FailureCodeToolDenied          = "tool_denied"
	FailureCodeApprovalDenied      = "approval_denied"
	FailureCodeCancelled           = "cancelled"
	FailureCodeInterrupted         = "interrupted"
	FailureCodeExecutionFailed     = "child_execution_failed"
)

func isLimitFailure(state, errorCode string) bool {
	if state == StatusDeadline {
		return true
	}
	switch strings.TrimSpace(errorCode) {
	case FailureCodeDeadlineExceeded, FailureCodeBudgetExceeded, FailureCodeCostBudgetExceeded, FailureCodeToolBudgetExceeded, FailureCodeGroupBudgetExceeded:
		return true
	default:
		return false
	}
}

func ClassifyFailure(state string, res *Result, execErr error, vault *secret.Vault) (errorCode, errorMessage, failedTool string) {
	if res != nil && strings.TrimSpace(res.ErrorCode) != "" {
		errorCode = truncateUTF8Bytes(strings.TrimSpace(res.ErrorCode), maxErrorCodeBytes)
	} else {
		errorCode = classifyErrorCode(state, execErr)
	}

	rawFailedTool := ""
	if res != nil {
		rawFailedTool = strings.TrimSpace(res.FailedTool)
	}
	switch errorCode {
	case FailureCodeBudgetExceeded, FailureCodeCostBudgetExceeded, FailureCodeGroupBudgetExceeded, FailureCodeToolBudgetExceeded, FailureCodeDeadlineExceeded, FailureCodeCancelled, FailureCodeInterrupted:
		failedTool = ""
	default:
		failedTool = SanitizeFailedTool(rawFailedTool)
	}

	cause := humanFailureCause(errorCode)
	var detail string
	if execErr != nil {
		detail = strings.TrimSpace(execErr.Error())
	} else if res != nil && strings.TrimSpace(res.ErrorMessage) != "" {
		detail = strings.TrimSpace(res.ErrorMessage)
	}
	if detail != "" {
		if strings.EqualFold(detail, cause) {
			errorMessage = SanitizeErrorMessage(cause, vault)
		} else {
			errorMessage = SanitizeErrorMessage(cause+": "+detail, vault)
		}
	} else {
		errorMessage = SanitizeErrorMessage(cause, vault)
	}
	return errorCode, errorMessage, failedTool
}

func classifyErrorCode(state string, execErr error) string {
	if execErr != nil {
		switch {
		case fault.HasCode(execErr, ErrorCodeGroupBudgetExceeded),
			fault.HasCode(execErr, turn.ErrorCodeGroupBudgetExhausted),
			fault.HasCode(execErr, aurausage.ErrorCodeGroupBudgetExceeded):
			return FailureCodeGroupBudgetExceeded
		case fault.HasCode(execErr, ErrorCodeBudgetExceeded) && strings.Contains(strings.ToLower(execErr.Error()), "cost budget"):
			return FailureCodeCostBudgetExceeded
		case fault.HasCode(execErr, ErrorCodeBudgetExceeded),
			fault.HasCode(execErr, turn.ErrorCodeBudgetExhausted),
			fault.HasCode(execErr, turn.ErrorCodeScopeBudgetExhausted),
			fault.HasCode(execErr, turn.ErrorCodeContextBudgetExceeded),
			fault.HasCode(execErr, aurausage.ErrorCodeBudgetExceeded),
			fault.HasCode(execErr, aurausage.ErrorCodePoolBudgetExceeded),
			fault.HasCode(execErr, aurausage.ErrorCodeScopeBudgetExceeded),
			errors.Is(execErr, aurausage.ErrBudgetExceeded):
			return FailureCodeBudgetExceeded
		case fault.HasCode(execErr, turn.ErrorCodeToolBudgetExhausted):
			return FailureCodeToolBudgetExceeded
		case errors.Is(execErr, stdcontext.DeadlineExceeded),
			fault.HasCode(execErr, ErrorCodeTurnDeadlineExceeded),
			fault.HasCode(execErr, turn.ErrorCodeTurnDeadlineExceeded):
			return FailureCodeDeadlineExceeded
		case errors.Is(execErr, stdcontext.Canceled),
			fault.HasCode(execErr, ErrorCodeTurnCancelled),
			fault.HasCode(execErr, turn.ErrorCodeTurnCancelled):
			return FailureCodeCancelled
		case errors.Is(execErr, ErrNonResumable):
			return FailureCodeInterrupted
		case fault.HasCode(execErr, toolbroker.ResultApprovalRequired),
			fault.HasCode(execErr, toolbroker.ResultFreshApprovalRequired):
			return FailureCodeApprovalDenied
		case fault.HasCode(execErr, toolbroker.ResultPolicyDenied):
			lower := strings.ToLower(execErr.Error())
			if strings.Contains(lower, "approval") {
				return FailureCodeApprovalDenied
			}
			return FailureCodeToolDenied
		case fault.HasCode(execErr, turn.ErrorCodePolicyDenied),
			fault.HasCode(execErr, ErrorCodeChildForbidden),
			fault.HasCode(execErr, ErrorCodeChildSpawnDenied):
			return FailureCodeToolDenied
		case fault.HasCode(execErr, turn.ErrorCodeModelCapabilityUnsupported):
			return FailureCodeModelUnavailable
		}

		lower := strings.ToLower(execErr.Error())
		switch {
		case strings.Contains(lower, "tool_budget") || strings.Contains(lower, "tool budget"):
			return FailureCodeToolBudgetExceeded
		case strings.Contains(lower, "group_budget_exceeded") || strings.Contains(lower, "group_budget_exhausted"):
			return FailureCodeGroupBudgetExceeded
		case strings.Contains(lower, "cost_budget_exceeded") || strings.Contains(lower, "cost budget"):
			return FailureCodeCostBudgetExceeded
		case strings.Contains(lower, "budget_exceeded") || strings.Contains(lower, "budget exceeded") || strings.Contains(lower, "budget_exhausted"):
			return FailureCodeBudgetExceeded
		case strings.Contains(lower, "rate limit") || strings.Contains(lower, "rate_limit") || strings.Contains(lower, "429") || strings.Contains(lower, "too many requests"):
			return FailureCodeProviderRateLimited
		case strings.Contains(lower, "model_unavailable") || strings.Contains(lower, "model unavailable") || strings.Contains(lower, "no model"):
			return FailureCodeModelUnavailable
		case strings.Contains(lower, "approval_denied") || strings.Contains(lower, "approval denied"):
			return FailureCodeApprovalDenied
		case strings.Contains(lower, "policy_denied") || strings.Contains(lower, "tool_denied") || strings.Contains(lower, "permission denied"):
			return FailureCodeToolDenied
		case strings.Contains(lower, "provider") || strings.Contains(lower, "upstream") || strings.Contains(lower, "status 502") || strings.Contains(lower, "status 503") || strings.Contains(lower, "status 504"):
			return FailureCodeProviderError
		}
	}

	switch state {
	case StatusDeadline:
		return FailureCodeDeadlineExceeded
	case StatusCancelled:
		return FailureCodeCancelled
	case StatusInterrupted:
		return FailureCodeInterrupted
	default:
		return FailureCodeExecutionFailed
	}
}

func humanFailureCause(code string) string {
	switch code {
	case FailureCodeBudgetExceeded:
		return "child token or cost budget exceeded"
	case FailureCodeCostBudgetExceeded:
		return "child cost budget exceeded"
	case FailureCodeGroupBudgetExceeded:
		return "team group cost limit reached"
	case FailureCodeToolBudgetExceeded:
		return "child tool call budget exceeded"
	case FailureCodeDeadlineExceeded:
		return "child deadline exceeded"
	case FailureCodeProviderRateLimited:
		return "model provider rate limited"
	case FailureCodeProviderError:
		return "model provider error"
	case FailureCodeModelUnavailable:
		return "configured model is unavailable"
	case FailureCodeToolDenied:
		return "tool call denied by policy"
	case FailureCodeApprovalDenied:
		return "tool call approval denied"
	case FailureCodeCancelled:
		return "child run cancelled"
	case FailureCodeInterrupted:
		return "child run interrupted"
	default:
		return "child execution failed"
	}
}

func SanitizeErrorMessage(raw string, vault *secret.Vault) string {
	collapsed := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if collapsed == "" {
		return ""
	}
	redacted := secret.RedactSensitive(collapsed, vault)
	var screen secret.Screen
	if vault != nil {
		screen = vault
	}
	if _, matched := secret.MatchSensitive(redacted, screen); matched {
		redacted = "[REDACTED]"
	}
	return truncateUTF8Bytes(redacted, maxErrorMessageBytes)
}

func SanitizeFailedTool(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	return truncateUTF8Bytes(trimmed, maxFailedToolBytes)
}

func FormatFailureOutboxSummary(state, errorCode, errorMessage, failedTool string) string {
	code := strings.TrimSpace(errorCode)
	msg := strings.TrimSpace(errorMessage)
	tool := strings.TrimSpace(failedTool)
	if code == "" && msg == "" {
		return state
	}
	var b strings.Builder
	if code != "" {
		b.WriteString(code)
	} else {
		b.WriteString(state)
	}
	if tool != "" {
		fmt.Fprintf(&b, " (tool=%s)", tool)
	}
	if msg != "" {
		fmt.Fprintf(&b, ": %s", msg)
	}
	out := b.String()
	if utf8.RuneCountInString(out) > 1024 {
		return truncateRunes(out, 1024)
	}
	return out
}

func extractToolActivity(payload []byte) (calledTool, failedTool string) {
	if len(payload) == 0 {
		return "", ""
	}
	var decoded struct {
		Content *struct {
			Parts []struct {
				FunctionCall *struct {
					Name string `json:"name"`
				} `json:"functionCall"`
				FunctionResponse *struct {
					Name     string         `json:"name"`
					Response map[string]any `json:"response"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"content"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil || decoded.Content == nil {
		return "", ""
	}
	for _, part := range decoded.Content.Parts {
		if part.FunctionCall != nil {
			if name := strings.TrimSpace(part.FunctionCall.Name); name != "" {
				calledTool = name
			}
		}
		if part.FunctionResponse != nil {
			name := strings.TrimSpace(part.FunctionResponse.Name)
			if name != "" && toolResponseIndicatesError(part.FunctionResponse.Response) {
				failedTool = name
			}
		}
	}
	return calledTool, failedTool
}

func toolResponseIndicatesError(resp map[string]any) bool {
	if len(resp) == 0 {
		return false
	}
	if v, ok := resp["is_error"].(bool); ok && v {
		return true
	}
	if v, ok := resp["ok"].(bool); ok && !v {
		return true
	}
	if errVal, ok := resp["error"]; ok && errVal != nil {
		if s, ok := errVal.(string); !ok || strings.TrimSpace(s) != "" {
			return true
		}
	}
	if status, ok := resp["status"].(string); ok {
		switch strings.ToLower(strings.TrimSpace(status)) {
		case "error", "failed", "denied", "policy_denied", "approval_denied", "timeout", "timed_out":
			return true
		}
	}
	return false
}

type ActivityEvent struct {
	ChildID    string
	State      string
	FocusTool  string
	TokensUsed int64
	CostMicros int64
	Progress   bool
}

type ActivityBus struct {
	mu     sync.RWMutex
	nextID uint64
	subs   map[uint64]func(ActivityEvent)
}

func NewActivityBus() *ActivityBus {
	return &ActivityBus{subs: map[uint64]func(ActivityEvent){}}
}

func (b *ActivityBus) Subscribe(fn func(ActivityEvent)) func() {
	if b == nil || fn == nil {
		return func() {}
	}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	if b.subs == nil {
		b.subs = map[uint64]func(ActivityEvent){}
	}
	b.subs[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
}

func (b *ActivityBus) Publish(ev ActivityEvent) {
	if b == nil || strings.TrimSpace(ev.ChildID) == "" {
		return
	}
	b.mu.RLock()
	listeners := make([]func(ActivityEvent), 0, len(b.subs))
	for _, fn := range b.subs {
		listeners = append(listeners, fn)
	}
	b.mu.RUnlock()
	for _, fn := range listeners {
		fn(ev)
	}
}
