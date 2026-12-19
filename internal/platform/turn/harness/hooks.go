package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/hooks"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/turn"
)

type turnHookStateKey struct{}

type pendingHookEvent struct {
	sortKey string
	ordinal int
	event   turn.Event
}

type turnHookState struct {
	req           *turn.TurnRequest
	now           func() time.Time
	mu            sync.Mutex
	mutatedTools  map[string]struct{}
	changedPaths  map[string]struct{}
	skippedCalls  map[string]struct{}
	pendingEvents []pendingHookEvent
	seq           atomic.Uint64
}

func newTurnHookState(req *turn.TurnRequest, now func() time.Time) *turnHookState {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &turnHookState{
		req:          req,
		now:          now,
		mutatedTools: make(map[string]struct{}),
		changedPaths: make(map[string]struct{}),
		skippedCalls: make(map[string]struct{}),
	}
}

func withTurnHookState(ctx context.Context, state *turnHookState) context.Context {
	return context.WithValue(ctx, turnHookStateKey{}, state)
}

func turnHookStateFromContext(ctx context.Context) *turnHookState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(turnHookStateKey{}).(*turnHookState)
	return state
}

func (s *turnHookState) markToolSkipped(callKey string) {
	if s == nil || callKey == "" {
		return
	}
	s.mu.Lock()
	s.skippedCalls[callKey] = struct{}{}
	s.mu.Unlock()
}

func (s *turnHookState) consumeToolSkipped(callKey string) bool {
	if s == nil || callKey == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.skippedCalls[callKey]; !ok {
		return false
	}
	delete(s.skippedCalls, callKey)
	return true
}

func (s *turnHookState) recordMutation(toolName string, args map[string]any, workspaceRoot string) {
	if s == nil {
		return
	}
	paths := hooks.ExtractArgumentPathsInWorkspace(args, workspaceRoot)
	s.mu.Lock()
	defer s.mu.Unlock()
	if toolName != "" {
		s.mutatedTools[toolName] = struct{}{}
	}
	for _, p := range paths {
		s.changedPaths[p] = struct{}{}
	}
}

func (s *turnHookState) mutationSnapshot() (mutated bool, toolNames, paths []string) {
	if s == nil {
		return false, nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.mutatedTools) == 0 && len(s.changedPaths) == 0 {
		return false, nil, nil
	}
	toolNames = make([]string, 0, len(s.mutatedTools))
	for name := range s.mutatedTools {
		toolNames = append(toolNames, name)
	}
	slices.Sort(toolNames)
	paths = make([]string, 0, len(s.changedPaths))
	for p := range s.changedPaths {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	return true, toolNames, paths
}

func (s *turnHookState) appendRecords(ctx context.Context, sortKey string, records []hooks.EvaluationRecord) {
	if s == nil || len(records) == 0 || s.req == nil {
		return
	}
	var createdAt time.Time
	if _, durableActive := durable.TurnScopeFrom(ctx); !durableActive {
		createdAt = s.now()
	}
	events := make([]pendingHookEvent, 0, len(records))
	for i := range records {
		payload, err := json.Marshal(records[i])
		if err != nil {
			continue
		}
		events = append(events, pendingHookEvent{
			sortKey: sortKey,
			ordinal: i,
			event: turn.Event{
				SessionID:     s.req.SessionID,
				TurnID:        s.req.TurnID,
				InvocationID:  s.req.TurnID,
				Author:        turn.AuthorSystem,
				Kind:          turn.EventKindHookEvaluated,
				SchemaVersion: 1,
				Payload:       payload,
				CreatedAt:     createdAt,
			},
		})
	}
	if len(events) == 0 {
		return
	}
	s.mu.Lock()
	s.pendingEvents = append(s.pendingEvents, events...)
	s.mu.Unlock()
}

func (s *turnHookState) drainEvents() []turn.Event {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if len(s.pendingEvents) == 0 {
		s.mu.Unlock()
		return nil
	}
	pending := s.pendingEvents
	s.pendingEvents = nil
	s.mu.Unlock()

	slices.SortStableFunc(pending, func(a, b pendingHookEvent) int {
		return cmp.Or(cmp.Compare(a.sortKey, b.sortKey), cmp.Compare(a.ordinal, b.ordinal))
	})
	out := make([]turn.Event, len(pending))
	for i := range pending {
		ev := pending[i].event
		ev.ID = fmt.Sprintf("%s:hook:%d", s.req.TurnID, s.seq.Add(1))
		out[i] = ev
	}
	return out
}

func hookCallKey(ctx context.Context, meta *CallMeta) string {
	if slot, ok := toolcall.From(ctx); ok && slot != nil && slot.Key() != "" {
		return slot.Key()
	}
	if meta != nil {
		return cmp.Or(meta.FunctionCallID, meta.InvocationID)
	}
	return ""
}

type preToolJournalRecord struct {
	Decision hooks.PreToolDecision    `json:"decision"`
	Records  []hooks.EvaluationRecord `json:"records,omitempty"`
}

type postToolJournalRecord struct {
	Decision hooks.PostToolDecision   `json:"decision"`
	Records  []hooks.EvaluationRecord `json:"records,omitempty"`
}

type stopJournalRecord struct {
	Decision hooks.StopDecision       `json:"decision"`
	Records  []hooks.EvaluationRecord `json:"records,omitempty"`
}

func runPreToolHook(ctx context.Context, eval hooks.Evaluator, input *hooks.PreToolInput, actionKey string) (hooks.PreToolDecision, []hooks.EvaluationRecord, error) {
	if eval == nil || !eval.HasMatchingPreTool(input) {
		return hooks.PreToolDecision{Decision: hooks.DecisionAllow}, nil, nil
	}
	if scope, ok := durable.TurnScopeFrom(ctx); ok && scope.Invocation() != nil {
		key := scope.Prefix() + "hook-pre-" + actionKey
		raw, err := scope.Invocation().RunAction(ctx, key, func(actionCtx context.Context) ([]byte, error) {
			dec, recs, evalErr := eval.EvaluatePreTool(actionCtx, input)
			if evalErr != nil {
				return nil, evalErr
			}
			return json.Marshal(preToolJournalRecord{Decision: dec, Records: recs})
		})
		if err != nil {
			return hooks.PreToolDecision{}, nil, err
		}
		var rec preToolJournalRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return hooks.PreToolDecision{}, nil, fmt.Errorf("decode journaled pre-tool hook: %w", err)
		}
		return rec.Decision, rec.Records, nil
	}
	return eval.EvaluatePreTool(ctx, input)
}

func runPostToolHook(ctx context.Context, eval hooks.Evaluator, input *hooks.PostToolInput, actionKey string) (hooks.PostToolDecision, []hooks.EvaluationRecord, error) {
	if eval == nil || !eval.HasMatchingPostTool(input) {
		return hooks.PostToolDecision{}, nil, nil
	}
	if scope, ok := durable.TurnScopeFrom(ctx); ok && scope.Invocation() != nil {
		key := scope.Prefix() + "hook-post-" + actionKey
		raw, err := scope.Invocation().RunAction(ctx, key, func(actionCtx context.Context) ([]byte, error) {
			dec, recs, evalErr := eval.EvaluatePostTool(actionCtx, input)
			if evalErr != nil {
				return nil, evalErr
			}
			return json.Marshal(postToolJournalRecord{Decision: dec, Records: recs})
		})
		if err != nil {
			return hooks.PostToolDecision{}, nil, err
		}
		var rec postToolJournalRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return hooks.PostToolDecision{}, nil, fmt.Errorf("decode journaled post-tool hook: %w", err)
		}
		return rec.Decision, rec.Records, nil
	}
	return eval.EvaluatePostTool(ctx, input)
}

func runStopHook(ctx context.Context, eval hooks.Evaluator, input *hooks.StopInput, step int) (hooks.StopDecision, []hooks.EvaluationRecord, bool, error) {
	if eval == nil || !eval.HasMatchingStop(input) {
		return hooks.StopDecision{Decision: hooks.DecisionAllow}, nil, false, nil
	}
	if scope, ok := durable.TurnScopeFrom(ctx); ok && scope.Invocation() != nil {
		key := scope.Prefix() + "hook-stop-" + strconv.Itoa(step)
		raw, err := scope.Invocation().RunAction(ctx, key, func(actionCtx context.Context) ([]byte, error) {
			dec, recs, evalErr := eval.EvaluateStop(actionCtx, input)
			if evalErr != nil {
				return nil, evalErr
			}
			return json.Marshal(stopJournalRecord{Decision: dec, Records: recs})
		})
		if err != nil {
			return hooks.StopDecision{}, nil, true, err
		}
		var rec stopJournalRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return hooks.StopDecision{}, nil, true, fmt.Errorf("decode journaled stop hook: %w", err)
		}
		return rec.Decision, rec.Records, true, nil
	}
	dec, recs, err := eval.EvaluateStop(ctx, input)
	return dec, recs, true, err
}

func formatStopVerifierFeedback(dec *hooks.StopDecision, attempt, maxRetries int) string {
	hookID := turn.NeutralizeUntrustedMarkers(strings.TrimSpace(dec.HookID))
	if hookID == "" {
		hookID = "stop"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[hook_verifier_feedback hook=%s attempt=%d/%d]\n", hookID, attempt, maxRetries)
	if reason := strings.TrimSpace(dec.Reason); reason != "" {
		b.WriteString("reason: ")
		b.WriteString(turn.NeutralizeUntrustedMarkers(reason))
		b.WriteByte('\n')
	}
	if fb := strings.TrimSpace(dec.Feedback); fb != "" {
		b.WriteString(turn.NeutralizeUntrustedMarkers(fb))
		b.WriteByte('\n')
	}
	for _, d := range dec.Diagnostics {
		b.WriteString("- ")
		if d.Path != "" {
			b.WriteString(turn.NeutralizeUntrustedMarkers(d.Path))
			if d.Line > 0 {
				fmt.Fprintf(&b, ":%d", d.Line)
			}
			b.WriteString(": ")
		}
		b.WriteString(turn.NeutralizeUntrustedMarkers(d.Message))
		b.WriteByte('\n')
	}
	b.WriteString("[/hook_verifier_feedback]")
	return b.String()
}

func effectiveHookWorkspaceRoot(ctx context.Context) string {
	access := turnAccessFromContext(ctx)
	if access.delegation != nil && strings.TrimSpace(access.delegation.WorkspaceRoot) != "" {
		return access.delegation.WorkspaceRoot
	}
	return ""
}

func isKnownMutatingToolName(name string) bool {
	switch name {
	case "write_file", "edit_file", "multi_edit", "delete_file", "move_file", "apply_patch", "exec", "shell":
		return true
	default:
		return false
	}
}

func extractTextContent(c *llm.Content) string {
	if c == nil || len(c.Parts) == 0 {
		return ""
	}
	var b strings.Builder
	for _, p := range c.Parts {
		if p == nil || p.Thought || p.Text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(p.Text)
	}
	return b.String()
}
