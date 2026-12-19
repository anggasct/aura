package benchmark

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"github.com/anggasct/aura/internal/platform/approval"
)

const ErrorCodeToolUnrecorded = "benchmark_tool_unrecorded"

type ToolReplayRequest struct {
	ToolName  string
	Arguments json.RawMessage
}

type ToolReplayFallback func(ctx context.Context, req *ToolReplayRequest) (json.RawMessage, error)

type RecordedToolExecutor struct {
	mu               sync.Mutex
	policy           string
	records          []RecordedToolCall
	consumed         []bool
	toolNames        []string
	unrecordedCalls  int
	replayedCalls    int
	fallbackReadOnly ToolReplayFallback
}

func NewRecordedToolExecutor(records []RecordedToolCall, policy string, extraToolNames []string) *RecordedToolExecutor {
	if policy == "" {
		policy = ToolReplayPolicyStrictDeny
	}
	seen := make(map[string]bool)
	names := make([]string, 0, len(records)+len(extraToolNames))
	for i := range records {
		name := strings.TrimSpace(records[i].ToolName)
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, name := range extraToolNames {
		name = strings.TrimSpace(name)
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	slices.Sort(names)

	return &RecordedToolExecutor{
		policy:    policy,
		records:   slices.Clone(records),
		consumed:  make([]bool, len(records)),
		toolNames: names,
	}
}

func NewRecordedToolExecutorWithReadOnlyFallback(records []RecordedToolCall, policy string, extraToolNames []string, fallback ToolReplayFallback) *RecordedToolExecutor {
	exec := NewRecordedToolExecutor(records, policy, extraToolNames)
	if policy == ToolReplayPolicyReadOnlySandbox {
		exec.fallbackReadOnly = fallback
	}
	return exec
}

func (e *RecordedToolExecutor) ToolNames() []string {
	return slices.Clone(e.toolNames)
}

func (e *RecordedToolExecutor) Evaluate(_ context.Context, _ *approval.ToolRequest) (approval.PolicyDecision, error) {
	return approval.PolicyDecision{Outcome: approval.OutcomeAllow, ReasonCode: "replay_recorded"}, nil
}

func (e *RecordedToolExecutor) Execute(ctx context.Context, req *ToolReplayRequest) (json.RawMessage, error) {
	if req == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "tool request must not be nil")
	}
	var argsMap map[string]any
	if len(req.Arguments) > 0 {
		if err := json.Unmarshal(req.Arguments, &argsMap); err != nil {
			argsMap = map[string]any{}
		}
	}
	_, digest, err := CanonicalArgsDigest(argsMap)
	if err != nil {
		return nil, err
	}

	e.mu.Lock()
	for i := range e.records {
		if e.consumed[i] {
			continue
		}
		if e.records[i].ToolName == req.ToolName && e.records[i].ArgsDigest == digest {
			e.consumed[i] = true
			e.replayedCalls++
			out := slices.Clone(e.records[i].ResultJSON)
			e.mu.Unlock()
			return out, nil
		}
	}
	e.unrecordedCalls++
	policy := e.policy
	fallback := e.fallbackReadOnly
	e.mu.Unlock()

	if policy == ToolReplayPolicyReadOnlySandbox && fallback != nil {
		return fallback(ctx, req)
	}

	unrecordedPayload, err := json.Marshal(map[string]any{
		"error_code": ErrorCodeToolUnrecorded,
		"message":    "tool call not present in replay fixture",
	})
	if err != nil {
		return nil, wrapError(ErrorCodeRunFailed, "marshal unrecorded tool error", err)
	}
	return unrecordedPayload, nil
}

func (e *RecordedToolExecutor) Stats() (replayed, unrecorded int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.replayedCalls, e.unrecordedCalls
}
