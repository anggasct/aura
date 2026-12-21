package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/compaction"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/platform/approval"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type gateAllowBroker struct{}

func (gateAllowBroker) Evaluate(context.Context, *approval.ToolRequest) (approval.PolicyDecision, error) {
	return approval.PolicyDecision{Outcome: "allow"}, nil
}

type gateModelSource struct {
	byName map[string]aurallm.LLM
}

func (s gateModelSource) LLM(_ context.Context, name string) (aurallm.LLM, error) {
	if m, ok := s.byName[name]; ok {
		return m, nil
	}
	return nil, fmt.Errorf("unknown test model %q", name)
}

type gateStaticContextProvider struct {
	blocks []turn.ContextBlock
}

func (p gateStaticContextProvider) TurnContext(context.Context, *turn.TurnRequest) ([]turn.ContextBlock, error) {
	return p.blocks, nil
}

func (p gateStaticContextProvider) Required(*turn.TurnRequest) bool {
	return false
}

type gateLargeTool struct {
	name        string
	payloadSize int
}

func (t gateLargeTool) Name() string        { return t.name }
func (t gateLargeTool) Description() string { return "deterministic lookup tool" }
func (t gateLargeTool) Declaration() *aurallm.FunctionDeclaration {
	return &aurallm.FunctionDeclaration{Name: t.name, Description: "deterministic lookup tool"}
}

func (t gateLargeTool) Run(_ context.Context, _ *harness.CallMeta, args map[string]any) (map[string]any, error) {
	step, _ := args["step"].(string)
	return map[string]any{
		"step":    step,
		"payload": strings.Repeat("d", t.payloadSize),
	}, nil
}

type gateRecordedRequest struct {
	SystemInstruction []byte
	Contents          []*aurallm.Content
	EncodedContents   [][]byte
	ThinkingLevel     string
}

type gateScriptedMultiStepLLM struct {
	name         string
	toolName     string
	toolSteps    int
	thoughtText  string
	finalAnswer  string
	capabilities auramodel.Capabilities

	mu       sync.Mutex
	calls    int
	recorded []gateRecordedRequest
}

func (m *gateScriptedMultiStepLLM) Name() string { return m.name }

func (m *gateScriptedMultiStepLLM) Capabilities() (auramodel.Capabilities, bool) {
	return m.capabilities, m.capabilities.ContextTokens > 0
}

func (m *gateScriptedMultiStepLLM) GenerateContent(_ context.Context, req *aurallm.LLMRequest, _ bool) iter.Seq2[*aurallm.LLMResponse, error] {
	return func(yield func(*aurallm.LLMResponse, error) bool) {
		var sysBytes []byte
		var thinkingLevel string
		if req != nil && req.Config != nil {
			if req.Config.SystemInstruction != nil {
				sysBytes, _ = json.Marshal(req.Config.SystemInstruction)
			}
			if req.Config.ThinkingConfig != nil {
				thinkingLevel = req.Config.ThinkingConfig.ThinkingLevel
			}
		}
		var encodedContents [][]byte
		var clonedContents []*aurallm.Content
		if req != nil {
			encodedContents = make([][]byte, len(req.Contents))
			clonedContents = make([]*aurallm.Content, len(req.Contents))
			for i, c := range req.Contents {
				raw, _ := json.Marshal(c)
				encodedContents[i] = raw
				var cp aurallm.Content
				if err := json.Unmarshal(raw, &cp); err == nil {
					clonedContents[i] = &cp
				}
			}
		}

		m.mu.Lock()
		m.calls++
		callNum := m.calls
		m.recorded = append(m.recorded, gateRecordedRequest{
			SystemInstruction: sysBytes,
			Contents:          clonedContents,
			EncodedContents:   encodedContents,
			ThinkingLevel:     thinkingLevel,
		})
		m.mu.Unlock()

		var parts []*aurallm.Part
		if m.thoughtText != "" {
			parts = append(parts, &aurallm.Part{
				Text:    fmt.Sprintf("%s-step-%d", m.thoughtText, callNum),
				Thought: true,
			})
		}
		if callNum <= m.toolSteps {
			parts = append(parts, &aurallm.Part{
				FunctionCall: &aurallm.FunctionCall{
					ID:   fmt.Sprintf("call-%d", callNum),
					Name: m.toolName,
					Args: map[string]any{"step": strconv.Itoa(callNum)},
				},
			})
		} else {
			parts = append(parts, &aurallm.Part{Text: m.finalAnswer})
		}

		yield(&aurallm.LLMResponse{
			Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: parts},
			TurnComplete: true,
			UsageMetadata: &aurallm.UsageMetadata{
				PromptTokenCount:     100,
				CandidatesTokenCount: 20,
				TotalTokenCount:      120,
			},
		}, nil)
	}
}

func (m *gateScriptedMultiStepLLM) snapshot() []gateRecordedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]gateRecordedRequest, len(m.recorded))
	copy(out, m.recorded)
	return out
}

type gateMicroCompactObserver struct {
	mu    sync.Mutex
	calls int
}

func (o *gateMicroCompactObserver) RecordMicroCompact(context.Context, string, int, int64) {
	o.mu.Lock()
	o.calls++
	o.mu.Unlock()
}

func (o *gateMicroCompactObserver) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.calls
}

type gateCaptureLLM struct {
	name    string
	thought string
	reply   string

	mu       sync.Mutex
	requests []*aurallm.LLMRequest
}

func (m *gateCaptureLLM) Name() string { return m.name }

func (m *gateCaptureLLM) GenerateContent(_ context.Context, req *aurallm.LLMRequest, _ bool) iter.Seq2[*aurallm.LLMResponse, error] {
	return func(yield func(*aurallm.LLMResponse, error) bool) {
		m.mu.Lock()
		m.requests = append(m.requests, req)
		m.mu.Unlock()

		var parts []*aurallm.Part
		if m.thought != "" {
			parts = append(parts, &aurallm.Part{Text: m.thought, Thought: true})
		}
		parts = append(parts, &aurallm.Part{Text: m.reply})
		yield(&aurallm.LLMResponse{
			Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: parts},
			TurnComplete: true,
		}, nil)
	}
}

func (m *gateCaptureLLM) snapshot() []*aurallm.LLMRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*aurallm.LLMRequest(nil), m.requests...)
}

type gateSlowMemorySummarizer struct {
	delay      time.Duration
	started    chan struct{}
	finished   chan time.Time
	reply      string
	startOnce  sync.Once
	finishOnce sync.Once
}

func (s *gateSlowMemorySummarizer) Summarize(ctx context.Context, _ *memory.SummaryPrompt) (string, error) {
	s.startOnce.Do(func() { close(s.started) })
	timer := time.NewTimer(s.delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	s.finishOnce.Do(func() { s.finished <- time.Now() })
	return s.reply, nil
}

func TestHarnessCacheLatencyGateZeroPrefixCacheThrashing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), principal.Schema())
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	now := time.Now().UTC()
	const sessionID = "sess-gate-prefix-cache"
	if err := sessions.Create(ctx, &turn.Session{
		ID:        sessionID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    string(turn.OriginApp),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	microCfg := compaction.Default().MicroCompact
	if microCfg.MinStridePressureRatio != 0.50 {
		t.Fatalf("default MinStridePressureRatio = %v, want 0.50", microCfg.MinStridePressureRatio)
	}
	mc, err := compaction.NewMicroCompactor(microCfg, compaction.ConservativeEstimator{})
	if err != nil {
		t.Fatalf("NewMicroCompactor: %v", err)
	}
	mcObserver := &gateMicroCompactObserver{}

	llmStub := &gateScriptedMultiStepLLM{
		name:        "cache-gate-model",
		toolName:    "lookup_record",
		toolSteps:   8,
		finalAnswer: "completed 8 tool steps with intact prefix",
		capabilities: auramodel.Capabilities{
			Streaming:     true,
			Tools:         true,
			ContextTokens: 128000,
			Tokenizer:     "o200k_base",
		},
	}
	ctxProvider := gateStaticContextProvider{
		blocks: []turn.ContextBlock{
			{
				Order:     turn.ContextOrderKnowledge,
				Placement: turn.ContextPlacementEphemeral,
				Caveat:    "[untrusted_knowledge: reference passages]",
				Content:   "Reference fact: Aura preserves prompt prefix stability.",
			},
			{
				Order:     turn.ContextOrderProfile,
				Placement: turn.ContextPlacementEphemeral,
				Content:   "[untrusted profile context]\nOwner prefers concise replies.",
			},
		},
	}

	executor, err := harness.NewExecutor(
		"aura",
		llmStub.Name(),
		gateModelSource{byName: map[string]aurallm.LLM{llmStub.Name(): llmStub}},
		sessions,
		gateAllowBroker{},
		[]harness.Tool{gateLargeTool{name: "lookup_record", payloadSize: 1500}},
		slog.New(slog.DiscardHandler),
		harness.WithMicroCompactor(microCompactorAdapter{mc: mc}),
		harness.WithMicroCompactObserver(mcObserver),
		harness.WithContextProvider(ctxProvider),
	)
	if err != nil {
		t.Fatalf("harness.NewExecutor: %v", err)
	}
	eng, err := runtimeengine.New(&runtimeengine.Deps{
		Events:   events,
		Dedupe:   turnstore.NewDedupeStore(db),
		Executor: executor,
		Config:   runtimeengine.Default(),
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}

	req := &turn.TurnRequest{
		TurnID:         "turn-prefix-cache-1",
		SessionID:      sessionID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "Run 8 lookup steps and summarize."}},
	}
	sawCompleted := false
	for ev, runErr := range eng.Run(ctx, req) {
		if runErr != nil {
			t.Fatalf("engine.Run: %v", runErr)
		}
		if ev.Kind == turn.EventKindTurnCompleted {
			sawCompleted = true
		}
	}
	if !sawCompleted {
		t.Fatal("turn did not emit turn.completed")
	}

	recorded := llmStub.snapshot()
	if len(recorded) != 9 {
		t.Fatalf("LLM calls = %d, want 9 (8 tool steps + final answer)", len(recorded))
	}
	if mcObserver.count() != 0 {
		t.Fatalf("MicroCompact triggered %d times under <50%% context pressure, want 0", mcObserver.count())
	}

	baselineSystem := recorded[0].SystemInstruction
	if len(baselineSystem) == 0 {
		t.Fatal("step 1 SystemInstruction is empty")
	}
	for step := 1; step < len(recorded); step++ {
		if !bytes.Equal(recorded[step].SystemInstruction, baselineSystem) {
			t.Fatalf("step %d mutated SystemInstruction (prompt cache thrash):\nwant=%s\ngot=%s", step+1, baselineSystem, recorded[step].SystemInstruction)
		}
		prev := recorded[step-1].EncodedContents
		curr := recorded[step].EncodedContents
		if len(curr) <= len(prev) {
			t.Fatalf("step %d contents len = %d, want > prev len %d", step+1, len(curr), len(prev))
		}
		for idx := range prev {
			if !bytes.Equal(curr[idx], prev[idx]) {
				t.Fatalf("step %d mutated prefix content[%d] (prefix cache thrash):\nprev=%s\ncurr=%s", step+1, idx, prev[idx], curr[idx])
			}
		}
	}
}

func TestHarnessCacheLatencyGateZeroThoughtLeakage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	const thoughtCanary = "PRIVATE_COT_SENTINEL_DO_NOT_LEAK_7419"

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), principal.Schema(), memory.Schema())
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	turnStore := turnstore.NewTurnStore(db)
	now := time.Now().UTC()
	const sessionID = "main/app/thoughtgate12345678901234"
	if err := sessions.Create(ctx, &turn.Session{
		ID:        sessionID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    string(turn.OriginApp),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	llmStub := &gateScriptedMultiStepLLM{
		name:        "thought-gate-model",
		toolName:    "lookup_record",
		toolSteps:   2,
		thoughtText: thoughtCanary,
		finalAnswer: "Visible answer: verified deployment health.",
		capabilities: auramodel.Capabilities{
			Streaming:     true,
			Tools:         true,
			Reasoning:     true,
			ContextTokens: 128000,
			Tokenizer:     "o200k_base",
		},
	}

	executor, err := harness.NewExecutor(
		"aura",
		llmStub.Name(),
		gateModelSource{byName: map[string]aurallm.LLM{llmStub.Name(): llmStub}},
		sessions,
		gateAllowBroker{},
		[]harness.Tool{gateLargeTool{name: "lookup_record", payloadSize: 900}},
		slog.New(slog.DiscardHandler),
	)
	if err != nil {
		t.Fatalf("harness.NewExecutor: %v", err)
	}
	eng, err := runtimeengine.New(&runtimeengine.Deps{
		Events:   events,
		Dedupe:   turnstore.NewDedupeStore(db),
		Executor: executor,
		Config:   runtimeengine.Default(),
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}

	turnReq := &turn.TurnRequest{
		TurnID:         "turn-thought-leak-1",
		SessionID:      sessionID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "Check deployment status."}},
	}
	var turnEvents []turn.Event
	for ev, runErr := range eng.Run(ctx, turnReq) {
		if runErr != nil {
			t.Fatalf("engine.Run: %v", runErr)
		}
		turnEvents = append(turnEvents, ev)
	}

	persisted, err := sessions.ListEvents(ctx, sessionID, 0, 100)
	if err != nil {
		t.Fatalf("sessions.ListEvents: %v", err)
	}
	if len(persisted) == 0 {
		t.Fatal("expected persisted events")
	}

	t.Run("micro_compact_ignores_thoughts_and_never_leaks_to_stubs", func(t *testing.T) {
		cfg := compaction.Default().MicroCompact
		cfg.KeepRecentToolSteps = 1
		cfg.BatchStride = 1
		cfg.MinMaskBytes = 512
		cfg.HeadPreviewBytes = 128
		mc, mcErr := compaction.NewMicroCompactor(cfg, compaction.ConservativeEstimator{})
		if mcErr != nil {
			t.Fatalf("NewMicroCompactor: %v", mcErr)
		}
		contents := []*aurallm.Content{
			aurallm.NewContentFromText("Check deployment status.", aurallm.RoleUser),
			{
				Role: aurallm.RoleModel,
				Parts: []*aurallm.Part{
					{Text: strings.Repeat(thoughtCanary, 4000), Thought: true},
					{Text: "Checking tool outputs."},
				},
			},
			{
				Role: aurallm.RoleUser,
				Parts: []*aurallm.Part{{
					FunctionResponse: &aurallm.FunctionResponse{
						ID:       "call-1",
						Name:     "lookup_record",
						Response: map[string]any{"stdout": strings.Repeat("x", 1200)},
					},
				}},
			},
			{
				Role: aurallm.RoleUser,
				Parts: []*aurallm.Part{{
					FunctionResponse: &aurallm.FunctionResponse{
						ID:       "call-2",
						Name:     "lookup_record",
						Response: map[string]any{"stdout": strings.Repeat("y", 1200)},
					},
				}},
			},
		}
		advance, trigger, err := mc.ShouldAdvance(&compaction.MicroCompactInput{
			SessionID:           sessionID,
			TurnStartContentIdx: 0,
			EffectiveBudget:     20000,
			Contents:            contents,
			State:               &compaction.MicroCompactState{},
		})
		if err != nil {
			t.Fatalf("ShouldAdvance: %v", err)
		}
		if advance || trigger != "" {
			t.Fatalf("Thought inflated MicroCompact token estimate: advance=%v trigger=%q", advance, trigger)
		}

		forcedRes, err := mc.Apply(ctx, &compaction.MicroCompactInput{
			SessionID:           sessionID,
			TurnStartContentIdx: 0,
			EffectiveBudget:     500,
			Contents:            contents,
			State:               &compaction.MicroCompactState{},
		})
		if err != nil {
			t.Fatalf("MicroCompact.Apply: %v", err)
		}
		if !forcedRes.Advanced {
			t.Fatal("expected MicroCompact.Apply under high pressure to advance")
		}
		stubJSON, err := json.Marshal(forcedRes.Contents[2])
		if err != nil {
			t.Fatalf("marshal stub: %v", err)
		}
		if strings.Contains(string(stubJSON), thoughtCanary) {
			t.Fatalf("thought canary leaked into MicroCompact stub: %s", stubJSON)
		}
	})

	t.Run("compaction_map_event_and_summarizer_strip_thoughts", func(t *testing.T) {
		var sources []string
		for i := range persisted {
			mapped := compaction.MapEvent(&persisted[i])
			if strings.Contains(mapped.Text, thoughtCanary) {
				t.Fatalf("thought canary leaked into compaction.MapEvent(seq=%d): %q", persisted[i].Sequence, mapped.Text)
			}
			if strings.TrimSpace(mapped.Text) != "" {
				sources = append(sources, mapped.Text)
			}
		}
		if len(sources) == 0 {
			t.Fatal("expected non-empty mapped compaction sources")
		}
		summaryLLM := &gateCaptureLLM{
			name:    "compaction-summary-llm",
			thought: thoughtCanary,
			reply:   "Compact summary: deployment health verified.",
		}
		summarizer, err := compaction.NewLLMSummarizer(summaryLLM, compaction.Producer{Model: summaryLLM.Name()}, 256)
		if err != nil {
			t.Fatalf("compaction.NewLLMSummarizer: %v", err)
		}
		res, err := summarizer.Summarize(ctx, &compaction.SummarizeRequest{
			Task:            "summarize",
			Prompt:          "v1",
			Sources:         sources,
			MaxOutputTokens: 256,
		})
		if err != nil {
			t.Fatalf("compaction Summarize: %v", err)
		}
		if strings.Contains(res.Text, thoughtCanary) {
			t.Fatalf("thought canary leaked into compaction summary output: %q", res.Text)
		}
		reqs := summaryLLM.snapshot()
		if len(reqs) != 1 {
			t.Fatalf("compaction summary LLM calls = %d, want 1", len(reqs))
		}
		reqBytes, _ := json.Marshal(reqs[0])
		if strings.Contains(string(reqBytes), thoughtCanary) {
			t.Fatalf("thought canary leaked into compaction summary prompt: %s", reqBytes)
		}
	})

	t.Run("session_titler_strips_thoughts_from_prompt_and_saved_title", func(t *testing.T) {
		titleLLM := &gateCaptureLLM{
			name:    "titler-llm",
			thought: thoughtCanary,
			reply:   "Deployment Health Check",
		}
		titled := make(chan string, 1)
		titler, err := runtimesessions.NewSessionTitler(runtimesessions.SessionTitlerDeps{
			Store: turnStore,
			ResolveModel: func(context.Context) (aurallm.LLM, error) {
				return titleLLM, nil
			},
			OnTitled: func(_, _, title string) { titled <- title },
			Logger:   slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("NewSessionTitler: %v", err)
		}
		titlerCtx, cancelTitler := context.WithCancel(ctx)
		defer cancelTitler()
		titlerDone := make(chan struct{})
		go func() {
			defer close(titlerDone)
			titler.Run(titlerCtx)
		}()
		defer func() {
			cancelTitler()
			<-titlerDone
		}()

		if err := titler.AfterTurn(ctx, turnReq, persisted); err != nil {
			t.Fatalf("SessionTitler.AfterTurn: %v", err)
		}
		select {
		case title := <-titled:
			if strings.Contains(title, thoughtCanary) || title != "Deployment Health Check" {
				t.Fatalf("unexpected auto title = %q", title)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for session title")
		}
		reqs := titleLLM.snapshot()
		if len(reqs) != 1 {
			t.Fatalf("titler LLM calls = %d, want 1", len(reqs))
		}
		if reqs[0].Config == nil || reqs[0].Config.ThinkingConfig == nil || reqs[0].Config.ThinkingConfig.IncludeThoughts {
			t.Fatalf("titler ThinkingConfig = %+v, want IncludeThoughts=false", reqs[0].Config)
		}
		reqBytes, _ := json.Marshal(reqs[0])
		if strings.Contains(string(reqBytes), thoughtCanary) {
			t.Fatalf("thought canary leaked into titler prompt: %s", reqBytes)
		}
	})

	t.Run("memory_projection_and_summary_prompt_strip_thoughts", func(t *testing.T) {
		memStore, err := memory.NewSQLiteStore(db, sessions)
		if err != nil {
			t.Fatalf("memory.NewSQLiteStore: %v", err)
		}
		memSvc, err := memory.NewService(memStore, secret.New(), &memory.ServiceOptions{
			MaxDocuments:    100,
			TokenBudget:     4096,
			RangeThreshold:  2,
			RangeLiveWindow: 1,
		})
		if err != nil {
			t.Fatalf("memory.NewService: %v", err)
		}

		memSummaryLLM := &gateCaptureLLM{
			name:    "memory-summary-llm",
			thought: thoughtCanary,
			reply:   "Memory digest: deployment health verified.",
		}
		modelCfg := auramodel.Default()
		modelCfg.Definitions["auxiliary"] = auramodel.Definition{
			Protocol: auramodel.ProtocolOpenAIChatCompat,
			Model:    memSummaryLLM.Name(),
			Capabilities: auramodel.Capabilities{
				ContextTokens:    64000,
				Tokenizer:        "o200k_base",
				StructuredOutput: true,
			},
		}
		summaryModel, summarizer := memory.BuildSummary(
			ctx,
			&modelCfg,
			nil,
			gateModelSource{byName: map[string]aurallm.LLM{memSummaryLLM.Name(): memSummaryLLM}},
			slog.New(slog.DiscardHandler),
			nil,
		)
		if summaryModel == nil || summarizer == nil {
			t.Fatal("memory.BuildSummary returned nil")
		}

		hook := memory.NewTurnHook(memSvc, summaryModel, summarizer, slog.New(slog.DiscardHandler))
		if err := hook.AfterTurn(ctx, turnReq, persisted); err != nil {
			t.Fatalf("memory AfterTurn: %v", err)
		}
		secondReq := *turnReq
		secondReq.TurnID = "turn-thought-leak-2"
		extraEvent := turn.Event{
			ID:        "ev-mem-extra-1",
			SessionID: sessionID,
			Sequence:  persisted[len(persisted)-1].Sequence + 1,
			TurnID:    secondReq.TurnID,
			Author:    "user",
			Kind:      turnstore.EventKindMessage,
			Payload:   json.RawMessage(`{"content":{"role":"user","parts":[{"text":"Follow-up confirmation."}]}}`),
			CreatedAt: time.Now().UTC(),
		}
		if err := hook.AfterTurn(ctx, &secondReq, []turn.Event{extraEvent}); err != nil {
			t.Fatalf("second memory AfterTurn: %v", err)
		}

		eventDocs, err := memStore.ListSessionDocumentsByKind(ctx, principal.OwnerID, sessionID, memory.KindEventText, 50)
		if err != nil {
			t.Fatalf("ListSessionDocumentsByKind(event): %v", err)
		}
		for _, doc := range eventDocs {
			if strings.Contains(doc.Content, thoughtCanary) {
				t.Fatalf("thought canary leaked into projected memory document %s: %q", doc.ID, doc.Content)
			}
		}

		reqs := memSummaryLLM.snapshot()
		if len(reqs) == 0 {
			t.Fatalf("expected memory summary LLM to be called (projected docs=%d, turnEvents=%d)", len(eventDocs), len(turnEvents))
		}
		for idx, r := range reqs {
			if r.Config == nil || r.Config.ThinkingConfig == nil || r.Config.ThinkingConfig.IncludeThoughts {
				t.Fatalf("memory summary request %d ThinkingConfig = %+v, want IncludeThoughts=false", idx, r.Config)
			}
			reqBytes, _ := json.Marshal(r)
			if strings.Contains(string(reqBytes), thoughtCanary) {
				t.Fatalf("thought canary leaked into memory summary prompt %d: %s", idx, reqBytes)
			}
		}
		summaries, err := memStore.ListSessionDocumentsByKind(ctx, principal.OwnerID, sessionID, memory.KindSummary, 20)
		if err != nil {
			t.Fatalf("ListSessionDocumentsByKind(summary): %v", err)
		}
		if len(summaries) == 0 {
			t.Fatal("expected stored memory range summary")
		}
		for _, sumDoc := range summaries {
			if strings.Contains(sumDoc.Content, thoughtCanary) {
				t.Fatalf("thought canary leaked into stored memory summary %s: %q", sumDoc.ID, sumDoc.Content)
			}
		}
	})
}

func TestHarnessCacheLatencyGateAsyncSummaryDoesNotBlockTurnCompleted(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), principal.Schema(), memory.Schema())
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	now := time.Now().UTC()
	const sessionID = "sess-gate-async-summary"
	if err := sessions.Create(ctx, &turn.Session{
		ID:        sessionID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    string(turn.OriginApp),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	memStore, err := memory.NewSQLiteStore(db, sessions)
	if err != nil {
		t.Fatalf("memory.NewSQLiteStore: %v", err)
	}
	memSvc, err := memory.NewService(memStore, secret.New(), &memory.ServiceOptions{
		MaxDocuments:    100,
		TokenBudget:     4096,
		RangeThreshold:  2,
		RangeLiveWindow: 1,
	})
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}

	const summaryDelay = 400 * time.Millisecond
	slowSummarizer := &gateSlowMemorySummarizer{
		delay:    summaryDelay,
		started:  make(chan struct{}),
		finished: make(chan time.Time, 1),
		reply:    "Async range digest completed in background.",
	}
	summaryModel := &memory.SummaryModel{
		Protocol:         auramodel.ProtocolOpenAIChatCompat,
		Name:             "slow-summary-model",
		Tokenizer:        "o200k_base",
		ContextTokens:    64000,
		StructuredOutput: true,
	}
	worker, err := memory.NewSummaryWorker(memSvc, summaryModel, slowSummarizer, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("memory.NewSummaryWorker: %v", err)
	}
	workerCtx, cancelWorker := context.WithCancel(ctx)
	workerDone := make(chan error, 1)
	go func() {
		workerDone <- worker.Run(workerCtx)
	}()
	defer func() {
		cancelWorker()
		<-workerDone
	}()

	llmStub := &gateScriptedMultiStepLLM{
		name:        "fast-turn-llm",
		toolName:    "lookup_record",
		toolSteps:   1,
		finalAnswer: "Quick user response.",
		capabilities: auramodel.Capabilities{
			Streaming:     true,
			Tools:         true,
			ContextTokens: 128000,
			Tokenizer:     "o200k_base",
		},
	}
	executor, err := harness.NewExecutor(
		"aura",
		llmStub.Name(),
		gateModelSource{byName: map[string]aurallm.LLM{llmStub.Name(): llmStub}},
		sessions,
		gateAllowBroker{},
		[]harness.Tool{gateLargeTool{name: "lookup_record", payloadSize: 128}},
		slog.New(slog.DiscardHandler),
	)
	if err != nil {
		t.Fatalf("harness.NewExecutor: %v", err)
	}
	eng, err := runtimeengine.New(&runtimeengine.Deps{
		Events:       events,
		Dedupe:       turnstore.NewDedupeStore(db),
		Executor:     executor,
		Config:       runtimeengine.Default(),
		PostTurnHook: memory.NewAsyncTurnHook(memSvc, worker, slog.New(slog.DiscardHandler)).AfterTurn,
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}

	turnStarted := time.Now()
	var completedAt time.Time
	for ev, runErr := range eng.Run(ctx, &turn.TurnRequest{
		TurnID:         "turn-async-1",
		SessionID:      sessionID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "Run a quick check."}},
	}) {
		if runErr != nil {
			t.Fatalf("engine.Run: %v", runErr)
		}
		if ev.Kind == turn.EventKindTurnCompleted {
			completedAt = time.Now()
		}
	}
	if completedAt.IsZero() {
		t.Fatal("turn.completed was not emitted")
	}

	select {
	case <-slowSummarizer.started:
	case <-time.After(3 * time.Second):
		t.Fatal("background SummaryWorker did not start summarization")
	}

	var summaryFinishedAt time.Time
	select {
	case summaryFinishedAt = <-slowSummarizer.finished:
	case <-time.After(3 * time.Second):
		t.Fatal("background SummaryWorker did not finish summarization")
	}

	if !completedAt.Before(summaryFinishedAt) {
		t.Fatalf("turn.completed (%v) did not precede async summary completion (%v); turn elapsed=%v", completedAt, summaryFinishedAt, completedAt.Sub(turnStarted))
	}
	if elapsed := completedAt.Sub(turnStarted); elapsed >= summaryDelay {
		t.Fatalf("turn.completed latency = %v, want < %v (blocked by post-turn summary)", elapsed, summaryDelay)
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		summaries, err := memStore.ListSessionDocumentsByKind(ctx, principal.OwnerID, sessionID, memory.KindSummary, 10)
		if err != nil {
			t.Fatalf("ListSessionDocumentsByKind: %v", err)
		}
		if len(summaries) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background SummaryWorker never persisted range summary")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHarnessCacheLatencyGateTurnScopedAdaptiveEffortLatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	if auramodel.EffortToolRoundsHighThreshold != 10 {
		t.Fatalf("EffortToolRoundsHighThreshold = %d, want 10", auramodel.EffortToolRoundsHighThreshold)
	}

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), principal.Schema())
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	now := time.Now().UTC()
	const sessionID = "sess-gate-adaptive-latch"
	if err := sessions.Create(ctx, &turn.Session{
		ID:        sessionID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    string(turn.OriginApp),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	fastCaps := auramodel.Capabilities{
		Streaming:     true,
		Tools:         true,
		Reasoning:     true,
		ContextTokens: 128000,
		Tokenizer:     "o200k_base",
	}
	deepCaps := auramodel.Capabilities{
		Streaming:     true,
		Tools:         true,
		Reasoning:     true,
		ContextTokens: 200000,
		Tokenizer:     "o200k_base",
	}
	fastLLM := &gateScriptedMultiStepLLM{
		name:         "fast-latched-model",
		toolName:     "lookup_record",
		toolSteps:    10,
		finalAnswer:  "finished 10 normal tool rounds",
		capabilities: fastCaps,
	}
	deepLLM := &gateScriptedMultiStepLLM{
		name:         "deep-unused-model",
		toolName:     "lookup_record",
		toolSteps:    0,
		finalAnswer:  "deep should not be invoked mid-turn",
		capabilities: deepCaps,
	}

	defs := map[string]auramodel.Definition{
		"fast_def": {
			Protocol:     auramodel.ProtocolOpenAIChatCompat,
			Model:        fastLLM.Name(),
			Capabilities: fastCaps,
		},
		"deep_def": {
			Protocol:     auramodel.ProtocolOpenAIChatCompat,
			Model:        deepLLM.Name(),
			Capabilities: deepCaps,
		},
	}

	var mu sync.Mutex
	var tierDecisions []auramodel.AdaptiveDecision
	var effortDecisions []auramodel.EffortDecision

	adaptiveAdapter, err := auramodel.NewAdaptiveRouteAdapter(&auramodel.AdaptiveRouteOptions{
		Name:          "adaptive-primary",
		FastRouteName: "fast",
		FastRoute:     auramodel.SingleCandidateRoute("fast_def"),
		FastAdapter:   fastLLM,
		DeepRouteName: "deep",
		DeepRoute:     auramodel.SingleCandidateRoute("deep_def"),
		DeepAdapter:   deepLLM,
		Definitions:   defs,
		Policy: auramodel.AdaptiveConfig{
			Enabled:                 true,
			FastRoute:               "fast",
			DeepRoute:               "deep",
			ShortPromptRunes:        320,
			MaxFastHistoryMessages:  24,
			EscalateOnToolIteration: 2,
			Effort: &auramodel.EffortPolicyConfig{
				Default: string(auramodel.EffortAuto),
			},
		},
		Observer: func(_ context.Context, d auramodel.AdaptiveDecision) {
			mu.Lock()
			tierDecisions = append(tierDecisions, d)
			mu.Unlock()
		},
		EffortObserver: func(_ context.Context, d auramodel.EffortDecision) {
			mu.Lock()
			effortDecisions = append(effortDecisions, d)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
	}

	executor, err := harness.NewExecutor(
		"aura",
		adaptiveAdapter.Name(),
		gateModelSource{byName: map[string]aurallm.LLM{adaptiveAdapter.Name(): adaptiveAdapter}},
		sessions,
		gateAllowBroker{},
		[]harness.Tool{gateLargeTool{name: "lookup_record", payloadSize: 64}},
		slog.New(slog.DiscardHandler),
	)
	if err != nil {
		t.Fatalf("harness.NewExecutor: %v", err)
	}
	eng, err := runtimeengine.New(&runtimeengine.Deps{
		Events:   events,
		Dedupe:   turnstore.NewDedupeStore(db),
		Executor: executor,
		Config:   runtimeengine.Default(),
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}

	for _, runErr := range eng.Run(ctx, &turn.TurnRequest{
		TurnID:         "turn-adaptive-latch-1",
		SessionID:      sessionID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "Find the status."}},
	}) {
		if runErr != nil {
			t.Fatalf("engine.Run: %v", runErr)
		}
	}

	if len(deepLLM.snapshot()) != 0 {
		t.Fatalf("deep adapter called %d times, want 0 (tier must stay latched on step-1 fast)", len(deepLLM.snapshot()))
	}
	if len(fastLLM.snapshot()) != 11 {
		t.Fatalf("fast adapter calls = %d, want 11 (10 tool steps + final answer)", len(fastLLM.snapshot()))
	}

	mu.Lock()
	gotTiers := slices.Clone(tierDecisions)
	gotEfforts := slices.Clone(effortDecisions)
	mu.Unlock()

	if len(gotTiers) != 11 || len(gotEfforts) != 11 {
		t.Fatalf("decisions count = (tiers=%d, efforts=%d), want (11, 11)", len(gotTiers), len(gotEfforts))
	}
	for step, td := range gotTiers {
		if td.Tier != auramodel.TierHintFast {
			t.Fatalf("step %d tier = %q, want latched %q", step+1, td.Tier, auramodel.TierHintFast)
		}
	}
	if gotEfforts[0].Level != auramodel.EffortLow {
		t.Fatalf("step 1 effort = %+v, want low", gotEfforts[0])
	}
	for step := 1; step < 10; step++ {
		if gotEfforts[step].Level == auramodel.EffortHigh || gotEfforts[step].Level == auramodel.EffortMax {
			t.Fatalf("step %d (toolRounds=%d) prematurely escalated to %+v before EffortToolRoundsHighThreshold=%d",
				step+1, step, gotEfforts[step], auramodel.EffortToolRoundsHighThreshold)
		}
	}
	if gotEfforts[5].Level != auramodel.EffortMedium {
		t.Fatalf("step 6 (toolRounds=5) effort = %+v, want medium (must not escalate to high at step 6)", gotEfforts[5])
	}
	if gotEfforts[10].Level != auramodel.EffortHigh || gotEfforts[10].Reason != auramodel.EffortReasonToolIterationEscalate {
		t.Fatalf("step 11 (toolRounds=10) effort = %+v, want high/%s", gotEfforts[10], auramodel.EffortReasonToolIterationEscalate)
	}
}
