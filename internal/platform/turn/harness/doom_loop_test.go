package harness

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type scriptedCall struct {
	id   string
	name string
	args map[string]any
}

type scriptedLoopStep struct {
	calls []scriptedCall
	text  string
}

type scriptedLoopModel struct {
	steps   []scriptedLoopStep
	mu      sync.Mutex
	seen    []requestParts
	callIdx int
}

func (m *scriptedLoopModel) Name() string { return "scripted-loop-model" }

func (m *scriptedLoopModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		parts := capturedParts(req)
		m.mu.Lock()
		idx := m.callIdx
		m.callIdx++
		m.seen = append(m.seen, parts)
		m.mu.Unlock()
		var reply []*llm.Part
		if idx < len(m.steps) {
			step := m.steps[idx]
			for _, call := range step.calls {
				reply = append(reply, &llm.Part{
					FunctionCall: &llm.FunctionCall{
						ID:   call.id,
						Name: call.name,
						Args: call.args,
					},
				})
			}
			if step.text != "" {
				reply = append(reply, &llm.Part{Text: step.text})
			}
		}
		if len(reply) == 0 {
			reply = []*llm.Part{{Text: "done"}}
		}
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: llm.RoleModel, Parts: reply},
			TurnComplete: true,
		}, nil)
	}
}

func (m *scriptedLoopModel) requests() []requestParts {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]requestParts(nil), m.seen...)
}

type doomLoopMetricEvent struct {
	stage string
	kind  string
}

type doomLoopEventCapture struct {
	mu     sync.Mutex
	events []doomLoopMetricEvent
}

func (c *doomLoopEventCapture) observe(_ context.Context, stage, kind string) {
	c.mu.Lock()
	c.events = append(c.events, doomLoopMetricEvent{stage: stage, kind: kind})
	c.mu.Unlock()
}

func (c *doomLoopEventCapture) snapshot() []doomLoopMetricEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]doomLoopMetricEvent(nil), c.events...)
}

func findNudgeParts(parts requestParts) []requestPart {
	var out []requestPart
	for _, part := range parts {
		if strings.HasPrefix(part.text, "[runtime_loop_nudge ") {
			out = append(out, part)
		}
	}
	return out
}

func TestCanonicalCallAndResultFingerprinting(t *testing.T) {
	t.Run("nil and empty args match", func(t *testing.T) {
		if canonicalCallSignature("read_file", nil) != canonicalCallSignature("read_file", map[string]any{}) {
			t.Fatal("nil args and empty args produced different signatures")
		}
	})

	t.Run("key ordering normalizes identically", func(t *testing.T) {
		a := canonicalCallSignature("search", map[string]any{
			"query": "alpha",
			"nested": map[string]any{
				"b": 2,
				"a": 1,
			},
		})
		b := canonicalCallSignature("search", map[string]any{
			"nested": map[string]any{
				"a": 1,
				"b": 2,
			},
			"query": "alpha",
		})
		if a != b {
			t.Fatalf("differently ordered maps produced different signatures: %s vs %s", a, b)
		}
	})

	t.Run("volatile response fields are stripped", func(t *testing.T) {
		a := canonicalResultFingerprint(map[string]any{
			"ok":          true,
			"items":       []any{"x"},
			"duration_ms": 12,
			"elapsed_ms":  14,
			"timestamp":   "2026-01-01T00:00:00Z",
			"request_id":  "req-1",
			"checked_at":  "2026-01-01T00:00:01Z",
		})
		b := canonicalResultFingerprint(map[string]any{
			"ok":          true,
			"items":       []any{"x"},
			"duration_ms": 999,
			"elapsed_ms":  888,
			"timestamp":   "2026-12-31T23:59:59Z",
			"request_id":  "req-2",
			"checked_at":  "2026-12-31T23:59:59Z",
		})
		if a != b {
			t.Fatalf("volatile fields altered result fingerprint: %s vs %s", a, b)
		}
	})

	t.Run("non-volatile response difference changes fingerprint", func(t *testing.T) {
		a := canonicalResultFingerprint(map[string]any{"status": "pending"})
		b := canonicalResultFingerprint(map[string]any{"status": "done"})
		if a == b {
			t.Fatal("distinct payloads produced identical fingerprints")
		}
	})
}

func TestSemanticDoomLoopRepeatNudgeAndRecovery(t *testing.T) {
	var runs atomic.Int64
	broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	registerBudgetTestTool(t, broker, "search_docs", nil, func(_ context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		n := runs.Add(1)
		var args map[string]any
		if err := json.Unmarshal(req.Arguments, &args); err != nil {
			return toolbroker.ToolResult{}, err
		}
		if args["query"] == "different" {
			return toolbroker.ToolResult{Output: json.RawMessage(`{"ok":true,"hits":["found"]}`)}, nil
		}
		payload, err := json.Marshal(map[string]any{
			"ok":          true,
			"hits":        []any{},
			"duration_ms": n * 10,
			"timestamp":   time.Unix(n, 0).UTC().Format(time.RFC3339),
			"request_id":  "req-" + strconv.FormatInt(n, 10),
		})
		if err != nil {
			return toolbroker.ToolResult{}, err
		}
		return toolbroker.ToolResult{Output: payload}, nil
	})

	model := &scriptedLoopModel{steps: []scriptedLoopStep{
		{calls: []scriptedCall{{id: "c1", name: "search_docs", args: map[string]any{"query": "same", "limit": 5}}}},
		{calls: []scriptedCall{{id: "c2", name: "search_docs", args: map[string]any{"limit": 5, "query": "same"}}}},
		{calls: []scriptedCall{{id: "c3", name: "search_docs", args: map[string]any{"query": "same", "limit": 5}}}},
		{calls: []scriptedCall{{id: "c4", name: "search_docs", args: map[string]any{"query": "different", "limit": 5}}}},
		{text: "pivoted and found the document"},
	}}

	logs := &logCaptureHandler{}
	metrics := &doomLoopEventCapture{}
	cfg := runtimeengine.Default()
	events, db := runDurableBudgetTurn(
		t,
		model,
		broker,
		cfg,
		slog.New(logs),
		[]ExecutorOption{WithDoomLoopObserver(metrics.observe)},
		nil,
		ownerTurn("turn-repeat-recover"),
	)

	if last := events[len(events)-1].Kind; last != turn.EventKindTurnCompleted {
		t.Fatalf("terminal kind = %q, want %q", last, turn.EventKindTurnCompleted)
	}
	if got := runs.Load(); got != 4 {
		t.Fatalf("search_docs runs = %d, want 4", got)
	}
	reqs := model.requests()
	if len(reqs) != 5 {
		t.Fatalf("model calls = %d, want 5", len(reqs))
	}
	nudgesOnStep3 := findNudgeParts(reqs[3])
	if len(nudgesOnStep3) != 1 {
		t.Fatalf("nudges on step 3 = %+v, want 1", nudgesOnStep3)
	}
	if nudgesOnStep3[0].role != llm.RoleUser {
		t.Errorf("nudge role = %q, want %q", nudgesOnStep3[0].role, llm.RoleUser)
	}
	if !strings.Contains(nudgesOnStep3[0].text, "[runtime_loop_nudge kind=repeat tool=search_docs occurrences=3]") {
		t.Errorf("nudge text = %q, want repeat header for search_docs", nudgesOnStep3[0].text)
	}
	if nudgesOnStep4 := findNudgeParts(reqs[4]); len(nudgesOnStep4) != 0 {
		t.Errorf("nudges on step 4 = %+v, want 0 (ephemeral one-shot)", nudgesOnStep4)
	}

	storedEvents, err := turnstore.NewDedupeStore(db).ListTurnEvents(t.Context(), "session-1", "turn-repeat-recover")
	if err != nil {
		t.Fatalf("ListTurnEvents: %v", err)
	}
	for _, ev := range storedEvents {
		if strings.Contains(string(ev.Payload), "runtime_loop_nudge") {
			t.Fatalf("ephemeral nudge leaked into persisted event %s: %s", ev.ID, string(ev.Payload))
		}
	}

	nudgeLogs := logs.matching("semantic doom loop nudge injected")
	if len(nudgeLogs) != 1 || nudgeLogs[0].attrs["kind"] != loopKindRepeat || nudgeLogs[0].attrs["tool"] != "search_docs" {
		t.Errorf("nudge logs = %+v, want one repeat nudge log for search_docs", nudgeLogs)
	}
	gotMetrics := metrics.snapshot()
	if len(gotMetrics) != 1 || gotMetrics[0] != (doomLoopMetricEvent{stage: loopStageNudge, kind: loopKindRepeat}) {
		t.Errorf("doom loop metrics = %+v, want [{nudge repeat}]", gotMetrics)
	}
}

func TestSemanticDoomLoopOscillationNudgeAndRecovery(t *testing.T) {
	cases := []struct {
		name     string
		tools    []string
		steps    []scriptedLoopStep
		nudgeIdx int
		wantTool string
	}{
		{
			name:  "period 2 A-B-A-B",
			tools: []string{"list_dir", "read_file", "search_docs"},
			steps: []scriptedLoopStep{
				{calls: []scriptedCall{{id: "c1", name: "list_dir", args: map[string]any{"path": "."}}}},
				{calls: []scriptedCall{{id: "c2", name: "read_file", args: map[string]any{"path": "a.go"}}}},
				{calls: []scriptedCall{{id: "c3", name: "list_dir", args: map[string]any{"path": "."}}}},
				{calls: []scriptedCall{{id: "c4", name: "read_file", args: map[string]any{"path": "a.go"}}}},
				{calls: []scriptedCall{{id: "c5", name: "search_docs", args: map[string]any{"query": "new"}}}},
				{text: "recovered from period-2 oscillation"},
			},
			nudgeIdx: 4,
			wantTool: "read_file",
		},
		{
			name:  "period 3 A-B-C-A-B-C",
			tools: []string{"list_dir", "read_file", "check_status", "search_docs"},
			steps: []scriptedLoopStep{
				{calls: []scriptedCall{{id: "c1", name: "list_dir", args: map[string]any{"path": "."}}}},
				{calls: []scriptedCall{{id: "c2", name: "read_file", args: map[string]any{"path": "a.go"}}}},
				{calls: []scriptedCall{{id: "c3", name: "check_status", args: map[string]any{"id": "1"}}}},
				{calls: []scriptedCall{{id: "c4", name: "list_dir", args: map[string]any{"path": "."}}}},
				{calls: []scriptedCall{{id: "c5", name: "read_file", args: map[string]any{"path": "a.go"}}}},
				{calls: []scriptedCall{{id: "c6", name: "check_status", args: map[string]any{"id": "1"}}}},
				{calls: []scriptedCall{{id: "c7", name: "search_docs", args: map[string]any{"query": "new"}}}},
				{text: "recovered from period-3 oscillation"},
			},
			nudgeIdx: 6,
			wantTool: "check_status",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
			if err != nil {
				t.Fatalf("toolbroker.New: %v", err)
			}
			for _, name := range tc.tools {
				toolName := name
				registerBudgetTestTool(t, broker, toolName, nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
					return toolbroker.ToolResult{Output: json.RawMessage(`{"ok":true,"tool":"` + toolName + `"}`)}, nil
				})
			}
			model := &scriptedLoopModel{steps: tc.steps}
			metrics := &doomLoopEventCapture{}
			events, _ := runDurableBudgetTurn(
				t,
				model,
				broker,
				runtimeengine.Default(),
				nil,
				[]ExecutorOption{WithDoomLoopObserver(metrics.observe)},
				nil,
				ownerTurn("turn-osc-"+strings.ReplaceAll(tc.name, " ", "-")),
			)
			if last := events[len(events)-1].Kind; last != turn.EventKindTurnCompleted {
				t.Fatalf("terminal kind = %q, want %q", last, turn.EventKindTurnCompleted)
			}
			reqs := model.requests()
			nudges := findNudgeParts(reqs[tc.nudgeIdx])
			if len(nudges) != 1 {
				t.Fatalf("nudges at step %d = %+v, want 1", tc.nudgeIdx, nudges)
			}
			wantHeader := "[runtime_loop_nudge kind=oscillation tool=" + tc.wantTool + " occurrences=2]"
			if !strings.Contains(nudges[0].text, wantHeader) {
				t.Errorf("nudge text = %q, want %q", nudges[0].text, wantHeader)
			}
			if later := findNudgeParts(reqs[tc.nudgeIdx+1]); len(later) != 0 {
				t.Errorf("later step still had nudge: %+v", later)
			}
			gotMetrics := metrics.snapshot()
			if len(gotMetrics) != 1 || gotMetrics[0] != (doomLoopMetricEvent{stage: loopStageNudge, kind: loopKindOscillation}) {
				t.Errorf("doom loop metrics = %+v, want [{nudge oscillation}]", gotMetrics)
			}
		})
	}
}

func TestSemanticDoomLoopNoFalsePositives(t *testing.T) {
	t.Run("polling with changing results never triggers", func(t *testing.T) {
		var runs atomic.Int64
		broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		registerBudgetTestTool(t, broker, "poll_job", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			n := runs.Add(1)
			payload, err := json.Marshal(map[string]any{"progress": n * 20})
			if err != nil {
				return toolbroker.ToolResult{}, err
			}
			return toolbroker.ToolResult{Output: payload}, nil
		})
		model := &scriptedLoopModel{steps: []scriptedLoopStep{
			{calls: []scriptedCall{{id: "c1", name: "poll_job", args: map[string]any{"job": "1"}}}},
			{calls: []scriptedCall{{id: "c2", name: "poll_job", args: map[string]any{"job": "1"}}}},
			{calls: []scriptedCall{{id: "c3", name: "poll_job", args: map[string]any{"job": "1"}}}},
			{calls: []scriptedCall{{id: "c4", name: "poll_job", args: map[string]any{"job": "1"}}}},
			{text: "job finished"},
		}}
		metrics := &doomLoopEventCapture{}
		events, _ := runDurableBudgetTurn(t, model, broker, runtimeengine.Default(), nil, []ExecutorOption{WithDoomLoopObserver(metrics.observe)}, nil, ownerTurn("turn-poll-progress"))
		if last := events[len(events)-1].Kind; last != turn.EventKindTurnCompleted {
			t.Fatalf("terminal kind = %q, want %q", last, turn.EventKindTurnCompleted)
		}
		if got := runs.Load(); got != 4 {
			t.Errorf("poll_job runs = %d, want 4", got)
		}
		if len(metrics.snapshot()) != 0 {
			t.Errorf("unexpected doom loop metrics = %+v", metrics.snapshot())
		}
		for i, req := range model.requests() {
			if nudges := findNudgeParts(req); len(nudges) != 0 {
				t.Errorf("step %d had unexpected nudge: %+v", i, nudges)
			}
		}
	})

	t.Run("paginated reads with different arguments never trigger", func(t *testing.T) {
		var runs atomic.Int64
		broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		registerBudgetTestTool(t, broker, "list_items", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			runs.Add(1)
			return toolbroker.ToolResult{Output: json.RawMessage(`{"items":["same"]}`)}, nil
		})
		model := &scriptedLoopModel{steps: []scriptedLoopStep{
			{calls: []scriptedCall{{id: "c1", name: "list_items", args: map[string]any{"page": 1}}}},
			{calls: []scriptedCall{{id: "c2", name: "list_items", args: map[string]any{"page": 2}}}},
			{calls: []scriptedCall{{id: "c3", name: "list_items", args: map[string]any{"page": 3}}}},
			{calls: []scriptedCall{{id: "c4", name: "list_items", args: map[string]any{"page": 4}}}},
			{text: "all pages read"},
		}}
		metrics := &doomLoopEventCapture{}
		events, _ := runDurableBudgetTurn(t, model, broker, runtimeengine.Default(), nil, []ExecutorOption{WithDoomLoopObserver(metrics.observe)}, nil, ownerTurn("turn-paginate"))
		if last := events[len(events)-1].Kind; last != turn.EventKindTurnCompleted {
			t.Fatalf("terminal kind = %q, want %q", last, turn.EventKindTurnCompleted)
		}
		if got := runs.Load(); got != 4 {
			t.Errorf("list_items runs = %d, want 4", got)
		}
		if len(metrics.snapshot()) != 0 {
			t.Errorf("unexpected doom loop metrics = %+v", metrics.snapshot())
		}
	})

	t.Run("budget-exempt handoff tool is never counted or blocked", func(t *testing.T) {
		b := newTurnToolBudget(t.Context(), ToolBudget{
			MaxRepeatedToolCalls:  3,
			LoopOscillationCycles: 2,
			MaxLoopNudges:         1,
		}, "turn-handoff", time.Now, slog.New(slog.DiscardHandler))
		for i := range 5 {
			id := "h-" + strconv.Itoa(i)
			callEv := &llm.Event{
				LLMResponse: llm.LLMResponse{
					Content: &llm.Content{
						Role:  llm.RoleModel,
						Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: id, Name: auratools.HandoffToolName, Args: map[string]any{"target": "a"}}}},
					},
				},
			}
			if err := b.observeEvent(t.Context(), callEv, turn.Origin("chat")); err != nil {
				t.Fatalf("observeEvent call: %v", err)
			}
			respEv := &llm.Event{
				LLMResponse: llm.LLMResponse{
					Content: &llm.Content{
						Role:  llm.RoleUser,
						Parts: []*llm.Part{{FunctionResponse: &llm.FunctionResponse{ID: id, Name: auratools.HandoffToolName, Response: map[string]any{"ok": true}}}},
					},
				},
			}
			if err := b.observeEvent(t.Context(), respEv, turn.Origin("chat")); err != nil {
				t.Fatalf("observeEvent resp: %v", err)
			}
			dec, err := b.check(t.Context(), nil, auratools.HandoffToolName, id, map[string]any{"target": "a"})
			if err != nil || !dec.allowed {
				t.Fatalf("handoff check %d = %+v err=%v, want allowed", i, dec, err)
			}
		}
		if b.Nudged() {
			t.Fatal("budget-exempt handoff triggered nudge")
		}
	})
}

func TestSemanticDoomLoopStage2HardKill(t *testing.T) {
	t.Run("post-nudge repeat blocked pre-execution and allows final text answer", func(t *testing.T) {
		var runs atomic.Int64
		broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		registerBudgetTestTool(t, broker, "read_status", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			runs.Add(1)
			return toolbroker.ToolResult{Output: json.RawMessage(`{"status":"unchanged"}`)}, nil
		})
		model := &scriptedLoopModel{steps: []scriptedLoopStep{
			{calls: []scriptedCall{{id: "c1", name: "read_status", args: map[string]any{"id": "1"}}}},
			{calls: []scriptedCall{{id: "c2", name: "read_status", args: map[string]any{"id": "1"}}}},
			{calls: []scriptedCall{{id: "c3", name: "read_status", args: map[string]any{"id": "1"}}}},
			{calls: []scriptedCall{{id: "c4", name: "read_status", args: map[string]any{"id": "1"}}}},
			{text: "I repeated read_status without progress and stopped."},
		}}
		metrics := &doomLoopEventCapture{}
		events, db := runDurableBudgetTurn(
			t,
			model,
			broker,
			runtimeengine.Default(),
			nil,
			[]ExecutorOption{WithDoomLoopObserver(metrics.observe)},
			nil,
			ownerTurn("turn-repeat-kill"),
		)
		if last := events[len(events)-1].Kind; last != turn.EventKindTurnCompleted {
			t.Fatalf("terminal kind = %q, want %q", last, turn.EventKindTurnCompleted)
		}
		if got := runs.Load(); got != 3 {
			t.Fatalf("read_status runs = %d, want 3 (4th blocked pre-execution)", got)
		}
		if raw := dbActionResult(t, db, "turn-repeat-kill", "call-4-0/budget"); raw != `{"allowed":false,"reason":"loop_repeat"}` {
			t.Errorf("call-4-0/budget = %s, want loop_repeat refusal", raw)
		}
		wantRefusal := "tool_budget_exhausted: the tool read_status repeated the same call without new results. Do not call any more tools in this turn. Reply to the user now, in their language: what you tried, why it did not succeed, and what they can do next."
		reqs := model.requests()
		if out, ok := lastFunctionResponseOutput(reqs[4], "read_status"); !ok || !strings.Contains(out, wantRefusal) {
			t.Errorf("4th response = %s, want %q", out, wantRefusal)
		}
		gotMetrics := metrics.snapshot()
		wantMetrics := []doomLoopMetricEvent{
			{stage: loopStageNudge, kind: loopKindRepeat},
			{stage: loopStageKill, kind: loopKindRepeat},
		}
		if len(gotMetrics) != len(wantMetrics) || gotMetrics[0] != wantMetrics[0] || gotMetrics[1] != wantMetrics[1] {
			t.Errorf("doom loop metrics = %+v, want %+v", gotMetrics, wantMetrics)
		}
	})

	t.Run("calling another tool after Stage 2 refusal fails turn with ToolBudgetExhausted", func(t *testing.T) {
		var runs atomic.Int64
		broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		registerBudgetTestTool(t, broker, "read_status", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			runs.Add(1)
			return toolbroker.ToolResult{Output: json.RawMessage(`{"status":"unchanged"}`)}, nil
		})
		model := &scriptedLoopModel{steps: []scriptedLoopStep{
			{calls: []scriptedCall{{id: "c1", name: "read_status", args: map[string]any{"id": "1"}}}},
			{calls: []scriptedCall{{id: "c2", name: "read_status", args: map[string]any{"id": "1"}}}},
			{calls: []scriptedCall{{id: "c3", name: "read_status", args: map[string]any{"id": "1"}}}},
			{calls: []scriptedCall{{id: "c4", name: "read_status", args: map[string]any{"id": "1"}}}},
			{calls: []scriptedCall{{id: "c5", name: "read_status", args: map[string]any{"id": "2"}}}},
		}}
		events, _ := runDurableBudgetTurn(t, model, broker, runtimeengine.Default(), nil, nil, nil, ownerTurn("turn-repeat-escalate"))
		code, detail := decodeTerminalFailure(t, events)
		if code != turn.ErrorCodeToolBudgetExhausted {
			t.Fatalf("failure code = %q, want %q", code, turn.ErrorCodeToolBudgetExhausted)
		}
		if !strings.Contains(detail, "the tool read_status repeated the same call without new results") {
			t.Errorf("failure detail = %q", detail)
		}
		if got := runs.Load(); got != 3 {
			t.Errorf("read_status runs = %d, want 3", got)
		}
	})

	t.Run("OriginWorkflow fails fast on Stage 2 oscillation refusal", func(t *testing.T) {
		var aRuns, bRuns atomic.Int64
		broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		registerBudgetTestTool(t, broker, "tool_a", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			aRuns.Add(1)
			return toolbroker.ToolResult{Output: json.RawMessage(`{"v":"a"}`)}, nil
		})
		registerBudgetTestTool(t, broker, "tool_b", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			bRuns.Add(1)
			return toolbroker.ToolResult{Output: json.RawMessage(`{"v":"b"}`)}, nil
		})
		model := &scriptedLoopModel{steps: []scriptedLoopStep{
			{calls: []scriptedCall{{id: "c1", name: "tool_a", args: map[string]any{"k": 1}}}},
			{calls: []scriptedCall{{id: "c2", name: "tool_b", args: map[string]any{"k": 2}}}},
			{calls: []scriptedCall{{id: "c3", name: "tool_a", args: map[string]any{"k": 1}}}},
			{calls: []scriptedCall{{id: "c4", name: "tool_b", args: map[string]any{"k": 2}}}},
			{calls: []scriptedCall{{id: "c5", name: "tool_a", args: map[string]any{"k": 1}}}},
		}}
		req := ownerTurn("turn-workflow-osc")
		req.Origin = turn.OriginWorkflow
		events, db := runDurableBudgetTurn(t, model, broker, runtimeengine.Default(), nil, nil, nil, req)
		code, detail := decodeTerminalFailure(t, events)
		if code != turn.ErrorCodeToolBudgetExhausted {
			t.Fatalf("failure code = %q, want %q", code, turn.ErrorCodeToolBudgetExhausted)
		}
		if !strings.Contains(detail, "tool calls repeated the same oscillation cycle without new results") {
			t.Errorf("failure detail = %q", detail)
		}
		if aRuns.Load() != 2 || bRuns.Load() != 2 {
			t.Errorf("runs a=%d b=%d, want 2 and 2", aRuns.Load(), bRuns.Load())
		}
		if raw := dbActionResult(t, db, "turn-workflow-osc", "call-5-0/budget"); raw != `{"allowed":false,"reason":"loop_oscillation"}` {
			t.Errorf("call-5-0/budget = %s, want loop_oscillation refusal", raw)
		}
	})

	t.Run("MaxLoopNudges zero skips straight to Stage 2 hard refusal", func(t *testing.T) {
		var runs atomic.Int64
		broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		registerBudgetTestTool(t, broker, "read_status", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			runs.Add(1)
			return toolbroker.ToolResult{Output: json.RawMessage(`{"status":"unchanged"}`)}, nil
		})
		model := &scriptedLoopModel{steps: []scriptedLoopStep{
			{calls: []scriptedCall{{id: "c1", name: "read_status", args: map[string]any{"id": "1"}}}},
			{calls: []scriptedCall{{id: "c2", name: "read_status", args: map[string]any{"id": "1"}}}},
			{calls: []scriptedCall{{id: "c3", name: "read_status", args: map[string]any{"id": "1"}}}},
			{calls: []scriptedCall{{id: "c4", name: "read_status", args: map[string]any{"id": "2"}}}},
			{text: "stopped without nudge"},
		}}
		cfg := runtimeengine.Default()
		cfg.MaxLoopNudges = 0
		metrics := &doomLoopEventCapture{}
		events, db := runDurableBudgetTurn(
			t,
			model,
			broker,
			cfg,
			nil,
			[]ExecutorOption{WithDoomLoopObserver(metrics.observe)},
			nil,
			ownerTurn("turn-zero-nudges"),
		)
		if last := events[len(events)-1].Kind; last != turn.EventKindTurnCompleted {
			t.Fatalf("terminal kind = %q, want %q", last, turn.EventKindTurnCompleted)
		}
		if got := runs.Load(); got != 3 {
			t.Fatalf("read_status runs = %d, want 3", got)
		}
		if raw := dbActionResult(t, db, "turn-zero-nudges", "call-4-0/budget"); raw != `{"allowed":false,"reason":"loop_repeat"}` {
			t.Errorf("call-4-0/budget = %s, want loop_repeat refusal", raw)
		}
		for i, req := range model.requests() {
			if nudges := findNudgeParts(req); len(nudges) != 0 {
				t.Errorf("step %d had unexpected nudge when MaxLoopNudges=0: %+v", i, nudges)
			}
		}
		gotMetrics := metrics.snapshot()
		if len(gotMetrics) != 1 || gotMetrics[0] != (doomLoopMetricEvent{stage: loopStageKill, kind: loopKindRepeat}) {
			t.Errorf("doom loop metrics = %+v, want [{kill repeat}]", gotMetrics)
		}
	})

	t.Run("second loop detection after pivot triggers Stage 2 kill naming looped tool", func(t *testing.T) {
		var aRuns, bRuns, cRuns atomic.Int64
		broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		registerBudgetTestTool(t, broker, "tool_a", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			aRuns.Add(1)
			return toolbroker.ToolResult{Output: json.RawMessage(`{"v":"a"}`)}, nil
		})
		registerBudgetTestTool(t, broker, "tool_b", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			bRuns.Add(1)
			return toolbroker.ToolResult{Output: json.RawMessage(`{"v":"b"}`)}, nil
		})
		registerBudgetTestTool(t, broker, "tool_c", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			cRuns.Add(1)
			return toolbroker.ToolResult{Output: json.RawMessage(`{"v":"c"}`)}, nil
		})
		model := &scriptedLoopModel{steps: []scriptedLoopStep{
			{calls: []scriptedCall{{id: "c1", name: "tool_a", args: map[string]any{"k": 1}}}},
			{calls: []scriptedCall{{id: "c2", name: "tool_a", args: map[string]any{"k": 1}}}},
			{calls: []scriptedCall{{id: "c3", name: "tool_a", args: map[string]any{"k": 1}}}},
			{calls: []scriptedCall{{id: "c4", name: "tool_b", args: map[string]any{"k": 2}}}},
			{calls: []scriptedCall{{id: "c5", name: "tool_b", args: map[string]any{"k": 2}}}},
			{calls: []scriptedCall{{id: "c6", name: "tool_b", args: map[string]any{"k": 2}}}},
			{calls: []scriptedCall{{id: "c7", name: "tool_c", args: map[string]any{"k": 3}}}},
			{text: "stopped after second loop"},
		}}
		metrics := &doomLoopEventCapture{}
		events, db := runDurableBudgetTurn(
			t,
			model,
			broker,
			runtimeengine.Default(),
			nil,
			[]ExecutorOption{WithDoomLoopObserver(metrics.observe)},
			nil,
			ownerTurn("turn-second-loop-kill"),
		)
		if last := events[len(events)-1].Kind; last != turn.EventKindTurnCompleted {
			t.Fatalf("terminal kind = %q, want %q", last, turn.EventKindTurnCompleted)
		}
		if aRuns.Load() != 3 || bRuns.Load() != 3 || cRuns.Load() != 0 {
			t.Fatalf("runs a=%d b=%d c=%d, want 3, 3, 0", aRuns.Load(), bRuns.Load(), cRuns.Load())
		}
		if raw := dbActionResult(t, db, "turn-second-loop-kill", "call-7-0/budget"); raw != `{"allowed":false,"reason":"loop_repeat"}` {
			t.Errorf("call-7-0/budget = %s, want loop_repeat refusal", raw)
		}
		reqs := model.requests()
		if out, ok := lastFunctionResponseOutput(reqs[7], "tool_c"); !ok || !strings.Contains(out, "the tool tool_b repeated the same call without new results") {
			t.Errorf("7th response = %s, want refusal naming tool_b", out)
		}
		gotMetrics := metrics.snapshot()
		wantMetrics := []doomLoopMetricEvent{
			{stage: loopStageNudge, kind: loopKindRepeat},
			{stage: loopStageKill, kind: loopKindRepeat},
		}
		if len(gotMetrics) != len(wantMetrics) || gotMetrics[0] != wantMetrics[0] || gotMetrics[1] != wantMetrics[1] {
			t.Errorf("doom loop metrics = %+v, want %+v", gotMetrics, wantMetrics)
		}
	})
}

func TestSemanticDoomLoopWindowPatterns(t *testing.T) {
	t.Run("intervening progress resets repeat count", func(t *testing.T) {
		b := newSemanticLoopBreaker(ToolBudget{
			MaxRepeatedToolCalls:  3,
			LoopOscillationCycles: 2,
			MaxLoopNudges:         1,
		})
		seq := []struct {
			id   string
			resp map[string]any
		}{
			{"c1", map[string]any{"state": "r1"}},
			{"c2", map[string]any{"state": "r1"}},
			{"c3", map[string]any{"state": "r2"}},
			{"c4", map[string]any{"state": "r1"}},
			{"c5", map[string]any{"state": "r1"}},
		}
		for _, item := range seq {
			b.recordCalls([]*llm.FunctionCall{{ID: item.id, Name: "tool_a", Args: map[string]any{"k": 1}}})
			trip := b.recordResponse(&llm.FunctionResponse{ID: item.id, Name: "tool_a", Response: item.resp})
			if trip.tripped {
				t.Fatalf("unexpected trip on %s: %+v", item.id, trip)
			}
		}
		if b.Nudged() {
			t.Fatal("intervening progress should not trigger nudge")
		}
	})

	t.Run("stray unrelated read still trips repeat detector", func(t *testing.T) {
		b := newSemanticLoopBreaker(ToolBudget{
			MaxRepeatedToolCalls:  3,
			LoopOscillationCycles: 2,
			MaxLoopNudges:         1,
		})
		seq := []struct {
			id   string
			name string
			resp map[string]any
		}{
			{"c1", "tool_a", map[string]any{"state": "r1"}},
			{"c2", "tool_b", map[string]any{"state": "r2"}},
			{"c3", "tool_a", map[string]any{"state": "r1"}},
			{"c4", "tool_a", map[string]any{"state": "r1"}},
		}
		var lastTrip loopTrip
		for _, item := range seq {
			b.recordCalls([]*llm.FunctionCall{{ID: item.id, Name: item.name, Args: map[string]any{"k": 1}}})
			lastTrip = b.recordResponse(&llm.FunctionResponse{ID: item.id, Name: item.name, Response: item.resp})
		}
		if !lastTrip.tripped || lastTrip.stage != loopStageNudge || lastTrip.kind != loopKindRepeat || lastTrip.toolName != "tool_a" || lastTrip.occurrences != 3 {
			t.Fatalf("lastTrip = %+v, want nudge repeat on tool_a with occurrences=3", lastTrip)
		}
	})
}

func TestSemanticDoomLoopHardLimitPrecedence(t *testing.T) {
	t.Run("three consecutive identical errors hit streak with zero doom-loop nudges or metrics", func(t *testing.T) {
		var runs atomic.Int64
		broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		registerBudgetTestTool(t, broker, "tool_err", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			runs.Add(1)
			return toolbroker.ToolResult{}, errors.New("boom")
		})
		model := &scriptedLoopModel{steps: []scriptedLoopStep{
			{calls: []scriptedCall{{id: "c1", name: "tool_err", args: map[string]any{"k": 1}}}},
			{calls: []scriptedCall{{id: "c2", name: "tool_err", args: map[string]any{"k": 1}}}},
			{calls: []scriptedCall{{id: "c3", name: "tool_err", args: map[string]any{"k": 1}}}},
			{calls: []scriptedCall{{id: "c4", name: "tool_err", args: map[string]any{"k": 1}}}},
			{text: "stopped on streak"},
		}}
		logs := &logCaptureHandler{}
		metrics := &doomLoopEventCapture{}
		events, db := runDurableBudgetTurn(
			t,
			model,
			broker,
			runtimeengine.Default(),
			slog.New(logs),
			[]ExecutorOption{WithDoomLoopObserver(metrics.observe)},
			nil,
			ownerTurn("turn-streak-precedence"),
		)
		if last := events[len(events)-1].Kind; last != turn.EventKindTurnCompleted {
			t.Fatalf("terminal kind = %q, want %q", last, turn.EventKindTurnCompleted)
		}
		if got := runs.Load(); got != 3 {
			t.Fatalf("tool_err runs = %d, want 3", got)
		}
		if raw := dbActionResult(t, db, "turn-streak-precedence", "call-4-0/budget"); raw != `{"allowed":false,"reason":"streak"}` {
			t.Errorf("call-4-0/budget = %s, want streak refusal", raw)
		}
		for i, req := range model.requests() {
			if nudges := findNudgeParts(req); len(nudges) != 0 {
				t.Errorf("step %d had unexpected nudge: %+v", i, nudges)
			}
		}
		if nudgeLogs := logs.matching("semantic doom loop nudge injected"); len(nudgeLogs) != 0 {
			t.Errorf("unexpected nudge logs: %+v", nudgeLogs)
		}
		if gotMetrics := metrics.snapshot(); len(gotMetrics) != 0 {
			t.Errorf("unexpected doom loop metrics: %+v", gotMetrics)
		}
	})

	t.Run("higher consecutive error limit still nudges on repeated identical errors", func(t *testing.T) {
		var runs atomic.Int64
		broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		registerBudgetTestTool(t, broker, "tool_err", nil, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
			runs.Add(1)
			return toolbroker.ToolResult{}, errors.New("boom")
		})
		model := &scriptedLoopModel{steps: []scriptedLoopStep{
			{calls: []scriptedCall{{id: "c1", name: "tool_err", args: map[string]any{"k": 1}}}},
			{calls: []scriptedCall{{id: "c2", name: "tool_err", args: map[string]any{"k": 1}}}},
			{calls: []scriptedCall{{id: "c3", name: "tool_err", args: map[string]any{"k": 1}}}},
			{text: "pivoted after nudge"},
		}}
		cfg := runtimeengine.Default()
		cfg.MaxConsecutiveToolErrors = 5
		cfg.MaxToolErrorsPerTurn = 10
		metrics := &doomLoopEventCapture{}
		events, _ := runDurableBudgetTurn(
			t,
			model,
			broker,
			cfg,
			nil,
			[]ExecutorOption{WithDoomLoopObserver(metrics.observe)},
			nil,
			ownerTurn("turn-err-nudge"),
		)
		if last := events[len(events)-1].Kind; last != turn.EventKindTurnCompleted {
			t.Fatalf("terminal kind = %q, want %q", last, turn.EventKindTurnCompleted)
		}
		reqs := model.requests()
		if len(reqs) != 4 {
			t.Fatalf("model calls = %d, want 4", len(reqs))
		}
		if nudges := findNudgeParts(reqs[3]); len(nudges) != 1 {
			t.Fatalf("step 3 nudges = %+v, want 1", nudges)
		}
		gotMetrics := metrics.snapshot()
		if len(gotMetrics) != 1 || gotMetrics[0] != (doomLoopMetricEvent{stage: loopStageNudge, kind: loopKindRepeat}) {
			t.Errorf("doom loop metrics = %+v, want [{nudge repeat}]", gotMetrics)
		}
	})
}
