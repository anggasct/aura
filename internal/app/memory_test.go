package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"iter"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/compaction"
	"github.com/anggasct/aura/internal/modules/memory"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeadk "github.com/anggasct/aura/internal/platform/turn/adk"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func newMemoryTestDB(t *testing.T) *sql.DB {
	t.Helper()
	return sqlitetest.OpenMigrated(t, Schemas()...)
}

func TestMemoryDocumentStoreRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := newMemoryTestDB(t)
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?,?,?,?,?)`,
		"sess-1", "owner-1", `{}`, "2026-09-13T00:00:00Z", "2026-09-13T00:00:00Z"); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	memStore := newTestMemoryStore(t, db)
	now := time.Now().UTC().Truncate(time.Second)
	inserted, err := memStore.UpsertDocument(ctx, &memory.StoredDocument{
		ID: "mem_cli", OwnerID: "owner-1", SessionID: "sess-1", Kind: memory.KindEventText,
		FromSequence: 1, ToSequence: 1, Content: "the nightly backup finished",
		TrustLabel: "owner_input", PromptVersion: "", CreatedAt: now,
	})
	if err != nil || !inserted {
		t.Fatalf("UpsertDocument() = %v, %v", inserted, err)
	}
	hits, err := memStore.Search(ctx, &memory.StoredQuery{
		OwnerID: "owner-1", SessionID: "sess-1", Terms: "nightly backup", Limit: 10,
	})
	if err != nil {
		t.Fatalf("Search(): %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "mem_cli" || hits[0].TrustLabel != "owner_input" {
		t.Fatalf("hits = %+v", hits)
	}
	mark, found, err := memStore.ProjectionWatermark(ctx, "sess-1")
	if err != nil || !found || mark != 1 {
		t.Fatalf("watermark = %d, %v, %v", mark, found, err)
	}
	if err := memStore.DeleteSessionDocuments(ctx, "sess-1"); err != nil {
		t.Fatalf("DeleteSessionDocuments(): %v", err)
	}
}

func TestBuildMemoryRuntime(t *testing.T) {
	t.Parallel()
	db := newMemoryTestDB(t)
	cfg := appconfig.Default()
	mod, err := memory.New(t.Context(), &memory.Deps{
		Config:      cfg.Memory,
		DB:          db,
		Sessions:    turnstore.NewSessionService(db),
		Scopes:      testRecallScopes(t, &cfg),
		Secrets:     secret.New(),
		Models:      auramodel.Set{},
		ModelConfig: &cfg.Models,
		ModelRoutes: cfg.ModelRoutes,
	})
	if err != nil {
		t.Fatalf("memory.New(): %v", err)
	}
	if mod.Service() == nil {
		t.Fatal("service missing")
	}
	if mod.PurgeLoop() == nil {
		t.Fatal("purge loop missing")
	}
	if observer := memoryRecorderObserver(nil); observer != nil {
		t.Error("nil recorder produced an observer")
	}
	recorder, err := telemetry.NewMemoryRecorder(nil)
	if err != nil {
		t.Fatalf("NewMemoryRecorder(): %v", err)
	}
	if observer := memoryRecorderObserver(recorder); observer == nil {
		t.Error("observer missing")
	}
}

type countingSummaryLLM struct {
	answer string
	calls  int
}

func (f *countingSummaryLLM) Name() string { return "counting-summary" }

func (f *countingSummaryLLM) GenerateContent(context.Context, *adkmodel.LLMRequest, bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		f.calls++
		yield(&adkmodel.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{Text: f.answer}}}}, nil)
	}
}

type recordingSummary struct {
	text  string
	calls int
	last  *memory.SummaryPrompt
}

func (s *recordingSummary) Summarize(_ context.Context, prompt *memory.SummaryPrompt) (string, error) {
	s.calls++
	s.last = prompt
	return s.text, nil
}

func summaryDefinition(protocol, modelName string) auramodel.Definition {
	return auramodel.Definition{
		Protocol: protocol,
		Model:    modelName,
		Capabilities: auramodel.Capabilities{
			Tokenizer:        "cl100k_base",
			ContextTokens:    200000,
			StructuredOutput: true,
		},
	}
}

func seedMemorySession(t *testing.T, db *sql.DB, sessionID string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?,?,?,?,?)`,
		sessionID, "owner-1", `{}`, "2026-09-13T00:00:00Z", "2026-09-13T00:00:00Z"); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func seedRawMemoryDocs(t *testing.T, memStore *memory.SQLiteStore, sessionID string, count int) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC()
	for i := 1; i <= count; i++ {
		document := &memory.StoredDocument{
			ID:           "mem-" + sessionID + "-" + strconv.Itoa(i),
			OwnerID:      "owner-1",
			SessionID:    sessionID,
			Kind:         memory.KindEventText,
			FromSequence: int64(i),
			ToSequence:   int64(i),
			Content:      "backup note " + strconv.Itoa(i),
			TrustLabel:   "owner_input",
			CreatedAt:    now,
		}
		if _, err := memStore.UpsertDocument(ctx, document); err != nil {
			t.Fatalf("seed raw %d: %v", i, err)
		}
	}
}

func recallTurnRequest(sessionID, text string) *turn.TurnRequest {
	return &turn.TurnRequest{
		TurnID:      "turn-1",
		SessionID:   sessionID,
		PrincipalID: "owner-1",
		AgentID:     "main",
		Parts:       []runtimeingress.InputPart{{Text: text}},
	}
}

func TestBuildMemorySummaryDefaultsToAuxiliaryRoute(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	auxModel := "aux-" + suffix
	models := auramodel.Set{"auxiliary": &countingSummaryLLM{answer: "digest"}}
	cfg := appconfig.Default()
	cfg.Models.Routing = nil
	cfg.Models.Definitions = map[string]auramodel.Definition{
		"primary": summaryDefinition("primary-protocol", "primary-"+suffix),
		"aux":     summaryDefinition("aux-protocol", auxModel),
	}
	cfg.ModelRoutes = map[string]auramodel.ModelRoute{
		"auxiliary": {Candidates: []string{"aux"}},
	}
	model, summarizer := memory.BuildSummary(ctx, &cfg.Models, cfg.ModelRoutes, models, nil, nil)
	if model == nil || summarizer == nil {
		t.Fatal("summary route not resolved")
	}
	if model.Protocol != "aux-protocol" || model.Name != auxModel {
		t.Errorf("summary model = %+v, want the auxiliary route definition", model)
	}

	db := newMemoryTestDB(t)
	seedMemorySession(t, db, "sess-route")
	memStore := newTestMemoryStore(t, db)
	seedRawMemoryDocs(t, memStore, "sess-route", 6)
	service, err := memory.NewService(memStore, nil, &memory.ServiceOptions{RangeThreshold: 6, RangeLiveWindow: 2})
	if err != nil {
		t.Fatalf("NewService(): %v", err)
	}
	recorder := &recordingSummary{text: "digest"}
	if _, summarized, err := service.SummarizeClosedRange(ctx, "owner-1", "sess-route", model, recorder); err != nil {
		t.Fatalf("SummarizeClosedRange(): %v", err)
	} else if !summarized {
		t.Fatal("range not summarized")
	}
	summaries, err := memStore.ListSessionDocumentsByKind(ctx, "owner-1", "sess-route", memory.KindSummary, 10)
	if err != nil || len(summaries) != 1 {
		t.Fatalf("summaries = %d, %v; want 1", len(summaries), err)
	}
	if summaries[0].ModelName != auxModel || summaries[0].ModelProtocol != "aux-protocol" {
		t.Errorf("summary model = %q/%q, want %q/aux-protocol", summaries[0].ModelProtocol, summaries[0].ModelName, auxModel)
	}
}

func TestBuildMemorySummaryHonorsSummarizeOverride(t *testing.T) {
	t.Parallel()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	route := "summary-route-" + suffix
	overrideModel := "override-" + suffix
	models := auramodel.Set{route: &countingSummaryLLM{answer: "digest"}}
	cfg := appconfig.Default()
	cfg.Models.Routing = map[string]string{"summarize": route}
	cfg.Models.Definitions = map[string]auramodel.Definition{
		"primary":  summaryDefinition("primary-protocol", "primary-"+suffix),
		"override": summaryDefinition("override-protocol", overrideModel),
	}
	cfg.ModelRoutes = map[string]auramodel.ModelRoute{
		route: {Candidates: []string{"override"}},
	}
	model, summarizer := memory.BuildSummary(t.Context(), &cfg.Models, cfg.ModelRoutes, models, nil, nil)
	if model == nil || summarizer == nil {
		t.Fatal("summary route not resolved")
	}
	if model.Protocol != "override-protocol" || model.Name != overrideModel {
		t.Errorf("summary model = %+v, want the summarize override definition", model)
	}
}

func TestMemoryRuntimeRecallStaysRaw(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	route := "memory-recall-" + suffix
	llm := &countingSummaryLLM{answer: "digest"}
	models := auramodel.Set{route: llm}
	cfg := appconfig.Default()
	cfg.Memory.RangeThreshold = 6
	cfg.Memory.RangeLiveWindow = 2
	cfg.Models.Routing = map[string]string{"summarize": route}
	cfg.Models.Definitions = map[string]auramodel.Definition{
		"aux": summaryDefinition("aux-protocol", "aux-"+suffix),
	}
	cfg.ModelRoutes = map[string]auramodel.ModelRoute{
		route: {Candidates: []string{"aux"}},
	}
	db := newMemoryTestDB(t)
	mod, err := memory.New(ctx, &memory.Deps{
		Config:      cfg.Memory,
		DB:          db,
		Sessions:    turnstore.NewSessionService(db),
		Scopes:      testRecallScopes(t, &cfg),
		Secrets:     secret.New(),
		Models:      models,
		ModelConfig: &cfg.Models,
		ModelRoutes: cfg.ModelRoutes,
	})
	if err != nil {
		t.Fatalf("memory.New(): %v", err)
	}
	memStore := newTestMemoryStore(t, db)
	seedMemorySession(t, db, "sess-below")
	seedRawMemoryDocs(t, memStore, "sess-below", 2)

	blocks, err := mod.TurnContext(ctx, recallTurnRequest("sess-active", "backup"))
	if err != nil {
		t.Fatalf("TurnContext(): %v", err)
	}
	if len(blocks) != 1 || !strings.Contains(blocks[0].Content, "backup note 1") {
		t.Fatalf("blocks = %+v, want raw documents", blocks)
	}
	if llm.calls != 0 {
		t.Errorf("summarizer calls = %d, want 0 below the range threshold", llm.calls)
	}
	summaries, err := memStore.ListSessionDocumentsByKind(ctx, "owner-1", "sess-below", memory.KindSummary, 10)
	if err != nil || len(summaries) != 0 {
		t.Errorf("summaries = %d, %v; want none below the range threshold", len(summaries), err)
	}

	seedMemorySession(t, db, "sess-closed")
	seedRawMemoryDocs(t, memStore, "sess-closed", 6)
	recorder := &recordingSummary{text: "backup digest"}
	backgroundModel := &memory.SummaryModel{
		Protocol:         "aux-protocol",
		Name:             "aux-" + suffix,
		Tokenizer:        "cl100k_base",
		ContextTokens:    200000,
		StructuredOutput: true,
	}
	if _, summarized, err := mod.Service().SummarizeClosedRange(ctx, "owner-1", "sess-closed", backgroundModel, recorder); err != nil {
		t.Fatalf("SummarizeClosedRange(): %v", err)
	} else if !summarized {
		t.Fatal("closed range not summarized")
	}
	before := llm.calls
	blocks, err = mod.TurnContext(ctx, recallTurnRequest("sess-active-2", "backup"))
	if err != nil {
		t.Fatalf("TurnContext(): %v", err)
	}
	if llm.calls != before {
		t.Errorf("recall invoked the summarizer %d times, want zero", llm.calls-before)
	}
	if recorder.calls != 1 {
		t.Fatalf("background summarizer calls = %d, want 1", recorder.calls)
	}
	for _, document := range recorder.last.Documents {
		if document.PromptVersion != "" {
			t.Errorf("background summary input includes derived document %+v, want raw only", document)
		}
	}
	if len(blocks) != 1 || !strings.Contains(blocks[0].Content, "trust=derived_untrusted") {
		t.Errorf("recall blocks = %+v, want the existing summary document", blocks)
	}
}

func testRecallScopes(t *testing.T, cfg *appconfig.Config) memory.RecallScopes {
	t.Helper()
	registry, err := buildAgentRegistry(cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry(): %v", err)
	}
	return registry
}

type capturingRecallLLM struct {
	requests []*adkmodel.LLMRequest
}

func (f *capturingRecallLLM) Name() string { return "capturing-recall" }

func (f *capturingRecallLLM) GenerateContent(_ context.Context, req *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	f.requests = append(f.requests, req)
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		yield(&adkmodel.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{Text: "ok"}}}}, nil)
	}
}

func TestBuildMemoryWiresCompactionLiveWindow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := newMemoryTestDB(t)
	cfg := appconfig.Default()
	registry, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry(): %v", err)
	}
	b := &build{
		opts:     &Options{Surface: SurfaceCommand},
		cfg:      &cfg,
		db:       db,
		registry: registry,
		logger:   slog.New(slog.DiscardHandler),
	}
	if err := b.buildMemory(ctx); err != nil {
		t.Fatalf("buildMemory(): %v", err)
	}

	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	memStore := newTestMemoryStore(t, db)
	now := time.Now().UTC().Truncate(time.Second)

	for _, id := range []string{"sess-past", "sess-live", "sess-compacted"} {
		if err := sessions.Create(ctx, &turn.Session{
			ID:        id,
			OwnerID:   principal.OwnerID,
			AgentID:   "main",
			Metadata:  json.RawMessage(`{}`),
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("create session %s: %v", id, err)
		}
	}

	seedDoc := func(id, sessionID string, seq int64, content string) {
		t.Helper()
		clean := false
		if _, err := memStore.UpsertDocument(ctx, &memory.StoredDocument{
			ID:           id,
			OwnerID:      principal.OwnerID,
			SessionID:    sessionID,
			Kind:         memory.KindEventText,
			FromSequence: seq,
			ToSequence:   seq,
			Content:      content,
			TrustLabel:   "owner_input",
			Tainted:      &clean,
			CreatedAt:    now.Add(-time.Minute),
		}); err != nil {
			t.Fatalf("UpsertDocument(%s): %v", id, err)
		}
	}
	seedDoc("mem-past-1", "sess-past", 1, "deployment runbook from previous quarter")
	seedDoc("mem-live-1", "sess-live", 1, "deployment live echo should never appear")
	seedDoc("mem-compacted-2", "sess-compacted", 2, "deployment compacted milestone two")
	seedDoc("mem-compacted-4", "sess-compacted", 4, "deployment compacted milestone four")
	seedDoc("mem-compacted-live-6", "sess-compacted", 6, "deployment active tail six must stay excluded")

	for i, endSeq := range []uint64{2, 4} {
		payload := json.RawMessage(`{"source":{"start_sequence":1,"end_sequence":` + strconv.FormatUint(endSeq, 10) + `,"event_ids":[],"digest":"d"},"producer":{"provider":"p","model":"m","prompt_version":"v1","prompt_digest":"d"},"tokens":{"source":10,"summary":5,"accounting":"exact"},"trust":"derived_untrusted","summary":{"goals":[],"decisions":[],"constraints":[],"open_work":[],"facts":[]},"generated_at":"2026-11-29T00:00:00Z","kind":"` + compaction.SummaryKind + `","schema_version":1}`)
		if _, err := events.AppendSequenced(ctx, "sess-compacted", &turn.Event{
			ID:            "ev-comp-" + strconv.Itoa(i+1),
			SessionID:     "sess-compacted",
			TurnID:        "turn-comp-" + strconv.Itoa(i+1),
			Author:        turn.AuthorSystem,
			Kind:          compaction.SummaryKind,
			SchemaVersion: 1,
			Payload:       payload,
			CreatedAt:     now.Add(-time.Minute),
		}); err != nil {
			t.Fatalf("AppendSequenced(%d): %v", endSeq, err)
		}
	}

	llm := &capturingRecallLLM{}
	execOpts := append([]runtimeadk.ExecutorOption{
		runtimeadk.WithAgentResolver(registry, func(string) (string, error) { return "primary", nil }),
	}, b.execOpts...)
	executor, err := runtimeadk.NewADKExecutor(
		"aura",
		"primary",
		auramodel.Set{"primary": llm},
		sessions,
		personaEvalDenyAll{},
		nil,
		slog.New(slog.DiscardHandler),
		execOpts...,
	)
	if err != nil {
		t.Fatalf("NewADKExecutor(): %v", err)
	}

	runAndCapture := func(sessionID, turnID string) string {
		t.Helper()
		before := len(llm.requests)
		for _, err := range executor.Execute(ctx, &turn.TurnRequest{
			TurnID:         turnID,
			SessionID:      sessionID,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Parts:          []runtimeingress.InputPart{{Text: "deployment"}},
		}) {
			if err != nil {
				t.Fatalf("Execute(%s): %v", sessionID, err)
			}
		}
		if len(llm.requests) != before+1 {
			t.Fatalf("model calls for %s = %d, want 1", sessionID, len(llm.requests)-before)
		}
		return contentText(llm.requests[len(llm.requests)-1])
	}

	uncompactedPrompt := runAndCapture("sess-live", "turn-live-1")
	if !strings.Contains(uncompactedPrompt, "[untrusted recall evidence") {
		t.Fatalf("uncompacted prompt missing recall evidence:\n%s", uncompactedPrompt)
	}
	if !strings.Contains(uncompactedPrompt, "deployment runbook from previous quarter") {
		t.Errorf("uncompacted prompt missing cross-session memory:\n%s", uncompactedPrompt)
	}
	if strings.Contains(uncompactedPrompt, "deployment live echo should never appear") {
		t.Errorf("uncompacted prompt echoed active live session event:\n%s", uncompactedPrompt)
	}

	compactedPrompt := runAndCapture("sess-compacted", "turn-comp-run")
	if !strings.Contains(compactedPrompt, "deployment compacted milestone two") || !strings.Contains(compactedPrompt, "deployment compacted milestone four") {
		t.Errorf("compacted prompt missing compacted active-session docs <= 4:\n%s", compactedPrompt)
	}
	if !strings.Contains(compactedPrompt, "deployment runbook from previous quarter") {
		t.Errorf("compacted prompt missing cross-session memory:\n%s", compactedPrompt)
	}
	if strings.Contains(compactedPrompt, "deployment active tail six must stay excluded") {
		t.Errorf("compacted prompt leaked live active-session event > end_sequence 4:\n%s", compactedPrompt)
	}
}
