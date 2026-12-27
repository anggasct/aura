package turn

import (
	"context"
	"slices"
	"strings"
	"sync"
)

type RunTelemetrySnapshot struct {
	ToolErrorCount         int      `json:"tool_error_count,omitempty"`
	ToolTimeoutCount       int      `json:"tool_timeout_count,omitempty"`
	ToolRefusalCount       int      `json:"tool_refusal_count,omitempty"`
	Truncated              bool     `json:"truncated,omitempty"`
	CostMicros             int64    `json:"cost_micros,omitempty"`
	AutomationResultCalled bool     `json:"automation_result_called,omitempty"`
	AutomationResultTell   bool     `json:"automation_result_tell,omitempty"`
	AutomationResultText   string   `json:"automation_result_text,omitempty"`
	AutomationResultReason string   `json:"automation_result_reason,omitempty"`
	WouldAsk               []string `json:"would_ask,omitempty"`
}

type RunTelemetry struct {
	mu   sync.Mutex
	snap RunTelemetrySnapshot
}

type runTelemetryContextKey struct{}

func NewRunTelemetry() *RunTelemetry {
	return &RunTelemetry{}
}

func WithRunTelemetry(ctx context.Context, tel *RunTelemetry) context.Context {
	if tel == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, runTelemetryContextKey{}, tel)
}

func RunTelemetryFrom(ctx context.Context) *RunTelemetry {
	if ctx == nil {
		return nil
	}
	tel, _ := ctx.Value(runTelemetryContextKey{}).(*RunTelemetry)
	return tel
}

func (t *RunTelemetry) RecordToolError() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.snap.ToolErrorCount++
	t.mu.Unlock()
}

func (t *RunTelemetry) RecordToolTimeout() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.snap.ToolTimeoutCount++
	t.mu.Unlock()
}

func (t *RunTelemetry) RecordToolRefusal() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.snap.ToolRefusalCount++
	t.mu.Unlock()
}

func (t *RunTelemetry) MarkTruncated() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.snap.Truncated = true
	t.mu.Unlock()
}

func (t *RunTelemetry) AddCostMicros(micros int64) {
	if t == nil || micros <= 0 {
		return
	}
	t.mu.Lock()
	t.snap.CostMicros += micros
	t.mu.Unlock()
}

func (t *RunTelemetry) RecordWouldAsk(toolName string) {
	if t == nil {
		return
	}
	name := strings.TrimSpace(toolName)
	if name == "" {
		return
	}
	t.mu.Lock()
	if !slices.Contains(t.snap.WouldAsk, name) {
		t.snap.WouldAsk = append(t.snap.WouldAsk, name)
	}
	t.mu.Unlock()
}

func (t *RunTelemetry) RecordAutomationResult(tell bool, text, reason string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.snap.AutomationResultCalled = true
	t.snap.AutomationResultTell = tell
	t.snap.AutomationResultText = strings.TrimSpace(text)
	t.snap.AutomationResultReason = strings.TrimSpace(reason)
	t.mu.Unlock()
}

func (s *RunTelemetrySnapshot) Merge(other *RunTelemetrySnapshot) {
	if s == nil || other == nil {
		return
	}
	s.ToolErrorCount += other.ToolErrorCount
	s.ToolTimeoutCount += other.ToolTimeoutCount
	s.ToolRefusalCount += other.ToolRefusalCount
	if other.Truncated {
		s.Truncated = true
	}
	s.CostMicros += other.CostMicros
	if other.AutomationResultCalled {
		s.AutomationResultCalled = true
		s.AutomationResultTell = other.AutomationResultTell
		s.AutomationResultText = other.AutomationResultText
		s.AutomationResultReason = other.AutomationResultReason
	}
	for _, name := range other.WouldAsk {
		if name != "" && !slices.Contains(s.WouldAsk, name) {
			s.WouldAsk = append(s.WouldAsk, name)
		}
	}
}

func (t *RunTelemetry) Snapshot() RunTelemetrySnapshot {
	if t == nil {
		return RunTelemetrySnapshot{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	copied := t.snap
	copied.WouldAsk = slices.Clone(t.snap.WouldAsk)
	return copied
}
