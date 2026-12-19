package model

import (
	"context"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type taskContextKey struct{}

func WithTask(ctx context.Context, task string) context.Context {
	return context.WithValue(ctx, taskContextKey{}, task)
}

type sessionContextKey struct{}

func WithSessionID(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, sessionID)
}

func SessionIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if sessionID, ok := ctx.Value(sessionContextKey{}).(string); ok {
		return sessionID
	}
	return ""
}

type modelTelemetry struct {
	logger   *slog.Logger
	protocol string
	model    string
	provider string
	started  time.Time
	retries  int
	logged   bool
}

func newModelTelemetry(logger *slog.Logger, protocol, model, provider string) *modelTelemetry {
	if logger == nil {
		logger = slog.Default()
	}
	return &modelTelemetry{logger: logger, protocol: protocol, model: model, provider: provider, started: time.Now()}
}

func (t *modelTelemetry) finish(ctx context.Context, response *llm.LLMResponse, err error) {
	if t.logged {
		return
	}
	t.logged = true
	status := "ok"
	if err != nil {
		status = "error"
		if code, ok := fault.CodeOf[ErrorCode](err); ok {
			status = string(code)
		} else if errors.Is(err, context.Canceled) {
			status = "canceled"
		} else if errors.Is(err, context.DeadlineExceeded) {
			status = "deadline_exceeded"
		}
	}
	var inputTokens, outputTokens, cachedTokens, cacheCreationTokens, reasoningTokens int32
	if response != nil && response.UsageMetadata != nil {
		inputTokens = response.UsageMetadata.PromptTokenCount
		outputTokens = response.UsageMetadata.CandidatesTokenCount
		cachedTokens = response.UsageMetadata.CachedContentTokenCount
		cacheCreationTokens = response.UsageMetadata.CacheCreationTokenCount
		reasoningTokens = response.UsageMetadata.ThoughtsTokenCount
	}
	task := "unknown"
	if value, ok := ctx.Value(taskContextKey{}).(string); ok && value != "" {
		task = value
	}
	attrs := []any{
		"protocol", t.protocol,
		"model", t.model,
		"provider", t.provider,
		"task", task,
		"latency_ms", time.Since(t.started).Milliseconds(),
		"status", status,
		"input_tokens", inputTokens,
		"output_tokens", outputTokens,
		"cached_tokens", cachedTokens,
		"cache_creation_tokens", cacheCreationTokens,
		"reasoning_tokens", reasoningTokens,
		"retry_count", t.retries,
	}
	effortLevel, effortReason := effortAttrsForLog(ctx, response)
	if effortLevel != "" {
		attrs = append(attrs, "effort_level", effortLevel)
	}
	if effortReason != "" {
		attrs = append(attrs, "effort_reason", effortReason)
	}
	t.logger.InfoContext(ctx, "model request", attrs...)
}

func effortAttrsForLog(ctx context.Context, response *llm.LLMResponse) (level, reason string) {
	if decision, ok := EffortDecisionFromContext(ctx); ok {
		return string(decision.Level), decision.Reason
	}
	if response != nil && response.CustomMetadata != nil {
		level, _ = response.CustomMetadata["effort_level"].(string)
		reason, _ = response.CustomMetadata["effort_reason"].(string)
	}
	return level, reason
}

func (t *modelTelemetry) finishIfNeeded(ctx context.Context) {
	t.finish(ctx, nil, nil)
}
