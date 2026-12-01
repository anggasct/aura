package runtimeadk

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

type stubBudgetReader struct {
	snap  BudgetSnapshot
	err   error
	calls atomic.Int32
}

func (s *stubBudgetReader) BudgetSnapshot(ctx context.Context) (BudgetSnapshot, error) {
	s.calls.Add(1)
	if s.err != nil {
		return BudgetSnapshot{}, s.err
	}
	return s.snap, nil
}

type capableCapturingModel struct {
	*capturingModel
	caps auramodel.Capabilities
}

func (m *capableCapturingModel) Capabilities() (auramodel.Capabilities, bool) {
	return m.caps, m.caps.ContextTokens > 0
}

type singleModelSource struct {
	llm adkmodel.LLM
}

func (s singleModelSource) LLM(_ context.Context, _ string) (adkmodel.LLM, error) {
	return s.llm, nil
}

func TestRuntimeBudgetLineFormatAndBounds(t *testing.T) {
	t.Run("zero window emits empty", func(t *testing.T) {
		if got := formatRuntimeBudgetLine(100, 0, 0, 0.90, true, BudgetSnapshot{}); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	t.Run("basic format without caps or advisory", func(t *testing.T) {
		got := formatRuntimeBudgetLine(1200, 10000, 10000, 0.90, true, BudgetSnapshot{})
		want := "[runtime_budget context_used=1200/10000 (12%) compaction_threshold=90% headroom=7800 compact_available=true]"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
		if len(got) > maxBudgetLineBytes || strings.Contains(got, "\n") {
			t.Fatalf("budget line exceeded bounds or multiline: %q", got)
		}
	})

	t.Run("daily monthly caps clamp negative remaining and advisory triggers near threshold", func(t *testing.T) {
		snap := BudgetSnapshot{
			DailyCapMicros:         5_000_000,
			DailyRemainingMicros:   -250_000,
			MonthlyCapMicros:       50_000_000,
			MonthlyRemainingMicros: 12_340_000,
		}
		got := formatRuntimeBudgetLine(8000, 10000, 9500, 0.90, true, snap)
		want := "[runtime_budget context_used=8000/10000 (80%) compaction_threshold=90% headroom=550 compact_available=true daily_remaining=$0.00/$5.00 monthly_remaining=$12.34/$50.00 advisory=approaching_threshold]"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
		if len(got) > maxBudgetLineBytes {
			t.Fatalf("budget line len = %d > %d", len(got), maxBudgetLineBytes)
		}
	})

	t.Run("advisory omitted when compact unavailable", func(t *testing.T) {
		got := formatRuntimeBudgetLine(8500, 10000, 10000, 0.90, false, BudgetSnapshot{})
		if strings.Contains(got, "advisory=approaching_threshold") {
			t.Fatalf("unexpected advisory when compact_available=false: %q", got)
		}
		if !strings.Contains(got, "compact_available=false") {
			t.Fatalf("missing compact_available=false: %q", got)
		}
	})

	t.Run("extreme numbers remain bounded and well-formed", func(t *testing.T) {
		snap := BudgetSnapshot{
			DailyCapMicros:         9_000_000_000_000_000,
			DailyRemainingMicros:   8_000_000_000_000_000,
			MonthlyCapMicros:       9_000_000_000_000_000,
			MonthlyRemainingMicros: 8_000_000_000_000_000,
		}
		got := formatRuntimeBudgetLine(999_999_999, 1_000_000_000, 1_000_000_000, 0.90, true, snap)
		if len(got) > maxBudgetLineBytes {
			t.Fatalf("budget line len = %d > %d: %q", len(got), maxBudgetLineBytes, got)
		}
		if !strings.HasPrefix(got, "[runtime_budget ") || !strings.HasSuffix(got, "]") {
			t.Fatalf("malformed budget line: %q", got)
		}
	})
}

func TestEphemeralBudgetPreservesHistoryPrefixAndToolLoopStability(t *testing.T) {
	blocks := []turn.ContextBlock{
		{Order: turn.ContextOrderRecall, Placement: turn.ContextPlacementEphemeral, Content: "RECALL-BLOCK"},
	}
	var calls atomic.Int32
	cb := withUntrustedContextAndBudget(blocks, nil, "turn-1", "sess-1", func(_ context.Context, _ contextLayerMetrics) string {
		n := calls.Add(1)
		if n == 1 {
			return "[runtime_budget context_used=500/10000 (5%) compaction_threshold=90% headroom=8500 compact_available=true]"
		}
		return "[runtime_budget context_used=9999/10000 (99%) compaction_threshold=90% headroom=0 compact_available=true]"
	})

	call1 := &adkmodel.LLMRequest{
		Config: &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText("STATIC-SYSTEM", genai.RoleUser),
		},
		Contents: []*genai.Content{
			genai.NewContentFromText("Prior user", genai.RoleUser),
			genai.NewContentFromText("Prior model", genai.RoleModel),
			genai.NewContentFromText("Current user question", genai.RoleUser),
		},
	}
	if _, err := cb(nil, call1); err != nil {
		t.Fatalf("call1 callback: %v", err)
	}
	wantBudget := "[runtime_budget context_used=500/10000 (5%) compaction_threshold=90% headroom=8500 compact_available=true]"
	if len(call1.Contents) != 5 {
		t.Fatalf("call1 contents len = %d, want 5", len(call1.Contents))
	}
	if call1.Config.SystemInstruction.Parts[0].Text != "STATIC-SYSTEM" {
		t.Fatalf("SystemInstruction mutated: %q", call1.Config.SystemInstruction.Parts[0].Text)
	}
	if call1.Contents[0].Parts[0].Text != "Prior user" || call1.Contents[1].Parts[0].Text != "Prior model" {
		t.Fatalf("call1 history prefix mutated: %q, %q", call1.Contents[0].Parts[0].Text, call1.Contents[1].Parts[0].Text)
	}
	if call1.Contents[2].Parts[0].Text != "RECALL-BLOCK" || call1.Contents[3].Parts[0].Text != wantBudget || call1.Contents[4].Parts[0].Text != "Current user question" {
		t.Fatalf("call1 ephemeral order unexpected: [2]=%q [3]=%q [4]=%q", call1.Contents[2].Parts[0].Text, call1.Contents[3].Parts[0].Text, call1.Contents[4].Parts[0].Text)
	}

	call2 := &adkmodel.LLMRequest{
		Config: &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText("STATIC-SYSTEM", genai.RoleUser),
		},
		Contents: []*genai.Content{
			genai.NewContentFromText("Prior user", genai.RoleUser),
			genai.NewContentFromText("Prior model", genai.RoleModel),
			genai.NewContentFromText("Current user question", genai.RoleUser),
			{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: "fc-1", Name: "read_file"}}}},
			{Role: genai.RoleUser, Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{ID: "fc-1", Name: "read_file", Response: map[string]any{"ok": true}}}}},
		},
	}
	if _, err := cb(nil, call2); err != nil {
		t.Fatalf("call2 callback: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("budgetProvider calls = %d, want 1", calls.Load())
	}
	if len(call2.Contents) != 7 {
		t.Fatalf("call2 contents len = %d, want 7", len(call2.Contents))
	}
	if call2.Contents[0].Parts[0].Text != "Prior user" || call2.Contents[1].Parts[0].Text != "Prior model" {
		t.Fatalf("call2 history prefix mutated")
	}
	if call2.Contents[3].Parts[0].Text != wantBudget {
		t.Fatalf("call2 budget line drifted: got %q, want %q", call2.Contents[3].Parts[0].Text, wantBudget)
	}
	if call2.Contents[4].Parts[0].Text != "Current user question" {
		t.Fatalf("call2 user turn shifted: %q", call2.Contents[4].Parts[0].Text)
	}
	if call2.Contents[5].Parts[0].FunctionCall == nil || call2.Contents[6].Parts[0].FunctionResponse == nil {
		t.Fatalf("call2 tool call/response split")
	}
}

func TestExecutorInjectsEphemeralBudgetLineAndPreservesTaintInvariants(t *testing.T) {
	t.Run("clean turn with capabilities and budget reader", func(t *testing.T) {
		db, sessions, eventStore := newSessionTestDB(t)
		mustCreateSession(t, db, "session-budget-1")

		baseTime := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		hist := &session.Event{ID: "h1", Timestamp: baseTime, InvocationID: "inv-0", Author: userAuthor}
		hist.Content = genai.NewContentFromText("Prior question", genai.RoleUser)
		re, err := turnstore.RuntimeEventFromADK("session-budget-1", "turn-0", hist)
		if err != nil {
			t.Fatalf("RuntimeEventFromADK: %v", err)
		}
		re.Sequence = 1
		if err := eventStore.Append(t.Context(), &re); err != nil {
			t.Fatalf("Append: %v", err)
		}

		baseModel := &capturingModel{answer: "ok", tokens: 1}
		model := &capableCapturingModel{
			capturingModel: baseModel,
			caps:           auramodel.Capabilities{ContextTokens: 10000},
		}
		reader := &stubBudgetReader{
			snap: BudgetSnapshot{
				DailyCapMicros:         10_000_000,
				DailyRemainingMicros:   7_500_000,
				MonthlyCapMicros:       100_000_000,
				MonthlyRemainingMicros: 80_000_000,
			},
		}
		resolver := &stubResolver{definition: auraagent.Definition{
			ID:           auraagent.DefaultID,
			Name:         "aura",
			Instructions: "STATIC-SOUL",
		}}
		executor, err := NewADKExecutor("aura", "capable-model", singleModelSource{llm: model}, sessions, &fakeBroker{}, nil, slog.New(slog.DiscardHandler),
			WithAgentResolver(resolver, nil),
			WithBudgetSnapshotReader(reader),
			WithContextBudgetPolicy(0.90, true),
		)
		if err != nil {
			t.Fatalf("NewADKExecutor: %v", err)
		}

		emitted := drainTurn(t, executor, &turn.TurnRequest{
			TurnID:         "turn-1",
			SessionID:      "session-budget-1",
			PrincipalID:    "user-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Parts:          []runtimeingress.InputPart{{Text: "Check status"}},
		})

		for i := range emitted {
			if emitted[i].Kind == turn.EventKindSessionTainted {
				t.Fatalf("budget hint unexpectedly tainted clean turn: %+v", emitted[i])
			}
		}
		if strings.Contains(strings.Join(baseModel.systems, "\n"), "[runtime_budget") {
			t.Fatalf("budget line leaked into SystemInstruction")
		}
		if len(baseModel.contents) != 3 {
			t.Fatalf("contents len = %d, want 3", len(baseModel.contents))
		}
		if baseModel.contents[0].Parts[0].Text != "Prior question" {
			t.Fatalf("history prefix mutated: %q", baseModel.contents[0].Parts[0].Text)
		}
		budgetText := baseModel.contents[1].Parts[0].Text
		for _, wantSub := range []string{
			"[runtime_budget context_used=",
			"/10000 (",
			"compaction_threshold=90%",
			"headroom=",
			"compact_available=true",
			"daily_remaining=$7.50/$10.00",
			"monthly_remaining=$80.00/$100.00",
		} {
			if !strings.Contains(budgetText, wantSub) {
				t.Errorf("budget line %q missing %q", budgetText, wantSub)
			}
		}
		if baseModel.contents[2].Parts[0].Text != "Check status" {
			t.Fatalf("user turn displaced: %q", baseModel.contents[2].Parts[0].Text)
		}
		if reader.calls.Load() != 1 {
			t.Fatalf("budget reader calls = %d, want 1", reader.calls.Load())
		}
	})

	t.Run("reader error degrades fail-open and existing session taint is preserved", func(t *testing.T) {
		db, sessions, eventStore := newSessionTestDB(t)
		mustCreateSession(t, db, "session-budget-tainted")

		markPayload, err := turn.EncodeTaintMark(turn.TaintMark{Source: turn.TaintSourceRelayedInput})
		if err != nil {
			t.Fatalf("EncodeTaintMark: %v", err)
		}
		if err := eventStore.Append(t.Context(), &turn.Event{
			ID:            "taint-1",
			SessionID:     "session-budget-tainted",
			Sequence:      1,
			TurnID:        "turn-0",
			InvocationID:  "turn-0",
			Author:        turn.AuthorSystem,
			Kind:          turn.EventKindSessionTainted,
			SchemaVersion: 1,
			Payload:       markPayload,
			CreatedAt:     time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		}); err != nil {
			t.Fatalf("append taint: %v", err)
		}

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		baseModel := &capturingModel{answer: "ok", tokens: 1}
		model := &capableCapturingModel{
			capturingModel: baseModel,
			caps:           auramodel.Capabilities{ContextTokens: 8000},
		}
		reader := &stubBudgetReader{err: errors.New("ledger unavailable")}
		executor, err := NewADKExecutor("aura", "capable-model", singleModelSource{llm: model}, sessions, &fakeBroker{}, nil, logger,
			WithBudgetSnapshotReader(reader),
			WithContextBudgetPolicy(0.85, false),
		)
		if err != nil {
			t.Fatalf("NewADKExecutor: %v", err)
		}

		drainTurn(t, executor, &turn.TurnRequest{
			TurnID:         "turn-2",
			SessionID:      "session-budget-tainted",
			PrincipalID:    "user-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Parts:          []runtimeingress.InputPart{{Text: "Proceed"}},
		})

		if len(baseModel.contents) != 2 {
			t.Fatalf("contents len = %d, want 2", len(baseModel.contents))
		}
		budgetText := baseModel.contents[0].Parts[0].Text
		if !strings.HasPrefix(budgetText, "[runtime_budget ") || strings.Contains(budgetText, "daily_remaining") || strings.Contains(budgetText, "monthly_remaining") {
			t.Fatalf("unexpected budget line on reader error: %q", budgetText)
		}
		if !strings.Contains(logBuf.String(), "runtime budget snapshot unavailable") {
			t.Fatalf("expected debug log on budget reader error, got %s", logBuf.String())
		}

		stored, err := sessions.ListEvents(t.Context(), "session-budget-tainted", 0, 100)
		if err != nil {
			t.Fatalf("ListEvents: %v", err)
		}
		foundTaint := false
		for i := range stored {
			if stored[i].Kind == turn.EventKindSessionTainted {
				foundTaint = true
				break
			}
		}
		if !foundTaint {
			t.Fatalf("existing session taint mark was lost")
		}
	})
}

func TestWithBudgetOptionsValidation(t *testing.T) {
	if err := WithBudgetSnapshotReader(nil)(&ADKExecutor{}); !fault.HasCode(err, turn.ErrorCodeInvalidArgument) {
		t.Fatalf("nil reader err = %v, want %s", err, turn.ErrorCodeInvalidArgument)
	}
	if err := WithContextBudgetPolicy(0, true)(&ADKExecutor{}); !fault.HasCode(err, turn.ErrorCodeInvalidArgument) {
		t.Fatalf("zero ratio err = %v, want %s", err, turn.ErrorCodeInvalidArgument)
	}
	if err := WithContextBudgetPolicy(1, true)(&ADKExecutor{}); !fault.HasCode(err, turn.ErrorCodeInvalidArgument) {
		t.Fatalf("one ratio err = %v, want %s", err, turn.ErrorCodeInvalidArgument)
	}
	if err := WithContextBudgetPolicy(math.NaN(), true)(&ADKExecutor{}); !fault.HasCode(err, turn.ErrorCodeInvalidArgument) {
		t.Fatalf("NaN ratio err = %v, want %s", err, turn.ErrorCodeInvalidArgument)
	}
}
