package toolbroker

import (
	"context"
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/resilience"
)

const (
	defaultRetryMinBudget   = 100 * time.Millisecond
	maxToolRetryMaxAttempts = 5
)

type RetryRecorder interface {
	RecordToolRetry(ctx context.Context, toolName, reason, outcome string)
}

type RetryConfig struct {
	Enabled     bool
	MaxAttempts int
	InitialWait time.Duration
	MaxWait     time.Duration
	Multiplier  float64
	Jitter      float64
	MinBudget   time.Duration
}

func RetryConfigFromResilience(cfg resilience.ToolRetryConfig) RetryConfig {
	return RetryConfig{
		Enabled:     cfg.Enabled,
		MaxAttempts: cfg.MaxAttempts,
		InitialWait: time.Duration(cfg.InitialBackoff),
		MaxWait:     time.Duration(cfg.MaxBackoff),
		Multiplier:  cfg.Multiplier,
		Jitter:      cfg.Jitter,
		MinBudget:   defaultRetryMinBudget,
	}.normalized()
}

func (c RetryConfig) normalized() RetryConfig {
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 1
	}
	if c.MaxAttempts > maxToolRetryMaxAttempts {
		c.MaxAttempts = maxToolRetryMaxAttempts
	}
	if c.MinBudget <= 0 {
		c.MinBudget = defaultRetryMinBudget
	}
	return c
}

func (c RetryConfig) Backoff() resilience.BackoffConfig {
	return resilience.BackoffConfig{
		Initial:    c.InitialWait,
		Max:        c.MaxWait,
		Multiplier: c.Multiplier,
		Jitter:     c.Jitter,
	}
}

type ambiguousError interface {
	IsAmbiguous() bool
}

func isAmbiguousError(err error) bool {
	var ae ambiguousError
	return errors.As(err, &ae) && ae.IsAmbiguous()
}

func isNonRetryableResultClass(err error) bool {
	code, ok := fault.CodeOf[ResultClass](err)
	if !ok {
		return false
	}
	switch code {
	case ResultInvalidArgument,
		ResultPolicyDenied,
		ResultApprovalRequired,
		ResultCapabilityUnavailable,
		ResultToolTierDenied,
		ResultApprovalDisplayTooLarge,
		ResultUntrustedInputNoApprover,
		ResultUntrustedInputTrustGrant,
		ResultOwnerTurnRequired,
		ResultFreshApprovalRequired:
		return true
	default:
		return false
	}
}

func isRetryableDirectError(err error) (retryable bool, reason string) {
	if err == nil || isNonRetryableResultClass(err) {
		return false, ""
	}
	var np *NotPerformedError
	if errors.As(err, &np) && np != nil {
		if np.Code == string(resilience.ErrCircuitOpen) || np.Code == string(resilience.ErrQuarantined) {
			return false, ""
		}
	}
	return resilience.ClassifyTransient(err)
}

func (b *Broker) sleepWait(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	if b.sleep != nil {
		return b.sleep(ctx, delay)
	}
	timer := b.clock.Timer(delay)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer:
		return nil
	}
}

func (b *Broker) hasRetryBudget(deadline time.Time, delay time.Duration) bool {
	if deadline.IsZero() {
		return true
	}
	return !b.clock.Now().Add(delay).Add(b.RetryPolicy().MinBudget).After(deadline)
}

func (b *Broker) executeDirectWithRetry(ctx context.Context, call *journaledTool) (ToolResult, error) {
	retryCfg := b.RetryPolicy()
	if call.stateChanging || !retryCfg.Enabled || retryCfg.MaxAttempts <= 1 {
		return call.adapter(ctx, call.canonical, call.constraints)
	}
	maxAttempts := retryCfg.MaxAttempts
	var lastReason string
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		result, err := call.adapter(ctx, call.canonical, call.constraints)
		if err == nil {
			if result.Class != ResultExecutionFailed {
				if attempt > 1 {
					call.retryAttempts = attempt - 1
					call.retryReason = lastReason
					call.retryOutcome = "recovered"
				}
				return result, nil
			}
			reason := result.TransientReason
			if reason == "" {
				if ok, r := resilience.IsTransientHTTPStatus(result.TransientStatus); ok {
					reason = r
				}
			}
			if reason == "" {
				if attempt > 1 {
					call.retryAttempts = attempt - 1
					call.retryReason = lastReason
					call.retryOutcome = "aborted"
				}
				return result, nil
			}
			lastReason = reason
			if attempt == maxAttempts {
				call.retryAttempts = attempt - 1
				call.retryExhausted = true
				call.retryReason = lastReason
				call.retryOutcome = "exhausted"
				return result, nil
			}
			delay := retryCfg.Backoff().Delay(attempt, b.randFloat64)
			if !b.hasRetryBudget(call.canonical.Deadline, delay) {
				call.retryAttempts = attempt - 1
				call.retryExhausted = true
				call.retryReason = lastReason
				call.retryOutcome = "exhausted"
				return result, nil
			}
			if sleepErr := b.sleepWait(ctx, delay); sleepErr != nil {
				call.retryAttempts = attempt - 1
				call.retryReason = lastReason
				call.retryOutcome = "aborted"
				return ToolResult{}, sleepErr
			}
			continue
		}

		if ctx.Err() != nil {
			if attempt > 1 {
				call.retryAttempts = attempt - 1
				call.retryReason = lastReason
				call.retryOutcome = "aborted"
			}
			return ToolResult{}, err
		}
		transient, reason := isRetryableDirectError(err)
		if !transient {
			if attempt > 1 {
				call.retryAttempts = attempt - 1
				call.retryReason = lastReason
				call.retryOutcome = "aborted"
			}
			return ToolResult{}, err
		}
		lastReason = reason
		if attempt == maxAttempts {
			call.retryAttempts = attempt - 1
			call.retryExhausted = true
			call.retryReason = lastReason
			call.retryOutcome = "exhausted"
			return ToolResult{}, err
		}
		delay := retryCfg.Backoff().Delay(attempt, b.randFloat64)
		if !b.hasRetryBudget(call.canonical.Deadline, delay) {
			call.retryAttempts = attempt - 1
			call.retryExhausted = true
			call.retryReason = lastReason
			call.retryOutcome = "exhausted"
			return ToolResult{}, err
		}
		if sleepErr := b.sleepWait(ctx, delay); sleepErr != nil {
			call.retryAttempts = attempt - 1
			call.retryReason = lastReason
			call.retryOutcome = "aborted"
			return ToolResult{}, sleepErr
		}
	}
	return ToolResult{}, errorf(ResultExecutionFailed, "tool retry loop terminated unexpectedly")
}

func (b *Broker) emitRetryTelemetry(ctx context.Context, call *journaledTool) {
	if b.resilience == nil || call == nil || !call.liveExecuted || call.retryOutcome == "" {
		return
	}
	reason := call.retryReason
	if reason == "" {
		reason = "transient"
	}
	b.resilience.RecordToolRetry(ctx, call.canonical.ToolName, reason, call.retryOutcome)
}
