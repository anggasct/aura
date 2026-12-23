package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/compaction"
	"github.com/anggasct/aura/internal/modules/memory"
	memoryconsolidation "github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type opencodeMockHarness struct {
	mu       sync.Mutex
	sessions []string
	response string
	server   *httptest.Server
	adapter  llm.LLM
}

func newOpencodeMockHarness(t *testing.T, responseText string) *opencodeMockHarness {
	t.Helper()
	h := &opencodeMockHarness{response: responseText}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.sessions = append(h.sessions, r.Header.Get(model.SessionHeaderName))
		text := h.response
		h.mu.Unlock()
		payload, err := json.Marshal(map[string]any{
			"id":     "resp_test_1",
			"object": "response",
			"status": "completed",
			"model":  "opencode-test",
			"output": []map[string]any{
				{
					"type": "message",
					"role": "assistant",
					"content": []map[string]any{
						{"type": "output_text", "text": text},
					},
				},
			},
			"usage": map[string]any{
				"input_tokens":  12,
				"output_tokens": 6,
			},
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	t.Cleanup(h.server.Close)

	t.Setenv("AURA_OPENCODE_AUX_TEST_KEY", "test-key")
	router, err := model.BuildRouter(slog.New(slog.DiscardHandler), model.Config{
		Definitions: map[string]model.Definition{
			"primary": {
				Provider:  "opencode-go",
				Model:     "opencode-test",
				BaseURL:   h.server.URL,
				APIKeyRef: secrettest.Ref("env://AURA_OPENCODE_AUX_TEST_KEY"),
			},
		},
	})
	if err != nil {
		t.Fatalf("BuildRouter: %v", err)
	}
	adapter, err := router.For("agent")
	if err != nil {
		t.Fatalf("router.For: %v", err)
	}
	h.adapter = adapter
	return h
}

func (h *opencodeMockHarness) setResponse(text string) {
	h.mu.Lock()
	h.response = text
	h.mu.Unlock()
}

func (h *opencodeMockHarness) capturedSessions() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, len(h.sessions))
	copy(out, h.sessions)
	return out
}

type opencodeStaticModelSource struct {
	adapter llm.LLM
}

func (s opencodeStaticModelSource) LLM(context.Context, string) (llm.LLM, error) {
	return s.adapter, nil
}

type stubTitleStore struct {
	mu    sync.Mutex
	title string
	done  chan struct{}
}

func (s *stubTitleStore) Get(_ context.Context, sessionID string) (turn.Session, error) {
	return turn.Session{ID: sessionID, OwnerID: principal.OwnerID}, nil
}

func (s *stubTitleStore) SetSessionTitle(_ context.Context, _, title string, _ bool) (updated bool, saved string, err error) {
	s.mu.Lock()
	s.title = title
	s.mu.Unlock()
	select {
	case <-s.done:
	default:
		close(s.done)
	}
	return true, title, nil
}

func TestAuxiliaryCallersPopulateSessionIDForOpencodeProvider(t *testing.T) {
	t.Run("memory summary worker and hook", func(t *testing.T) {
		mock := newOpencodeMockHarness(t, "Concise range summary.")
		migrations, err := sqlite.History(turnstore.Schema(), memory.Schema())
		if err != nil {
			t.Fatalf("History: %v", err)
		}
		db := sqlitetest.OpenMigrations(t, migrations)
		sessions := turnstore.NewSessionService(db)
		memStore, err := memory.NewSQLiteStore(db, sessions)
		if err != nil {
			t.Fatalf("memory.NewSQLiteStore: %v", err)
		}
		svc, err := memory.NewService(memStore, nil, &memory.ServiceOptions{
			RangeThreshold:  2,
			RangeLiveWindow: 1,
		})
		if err != nil {
			t.Fatalf("memory.NewService: %v", err)
		}

		now := time.Now().UTC()
		seedSession := func(sessionID string) {
			if err := sessions.Create(t.Context(), &turn.Session{ID: sessionID, OwnerID: principal.OwnerID, AgentID: "main"}); err != nil {
				t.Fatalf("sessions.Create(%s): %v", sessionID, err)
			}
			events := []*memory.Event{
				{ID: sessionID + "-1", SessionID: sessionID, Sequence: 1, TurnID: "t1", Author: "user", Kind: "message.completed", Payload: json.RawMessage(`{"text":"Remember we moved to Berlin last spring."}`), CreatedAt: now},
				{ID: sessionID + "-2", SessionID: sessionID, Sequence: 2, TurnID: "t1", Author: "assistant", Kind: "message.completed", Payload: json.RawMessage(`{"text":"Noted that you moved to Berlin."}`), CreatedAt: now.Add(time.Second)},
				{ID: sessionID + "-3", SessionID: sessionID, Sequence: 3, TurnID: "t2", Author: "user", Kind: "message.completed", Payload: json.RawMessage(`{"text":"Our office is near Alexanderplatz."}`), CreatedAt: now.Add(2 * time.Second)},
				{ID: sessionID + "-4", SessionID: sessionID, Sequence: 4, TurnID: "t2", Author: "assistant", Kind: "message.completed", Payload: json.RawMessage(`{"text":"Got it, Alexanderplatz office."}`), CreatedAt: now.Add(3 * time.Second)},
			}
			req := &turn.TurnRequest{TurnID: "t1", SessionID: sessionID, PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner, AgentID: "main", Origin: turn.OriginTerminal}
			if _, pErr := svc.ProjectTurnBatch(t.Context(), req, events); pErr != nil {
				t.Fatalf("ProjectTurnBatch(%s): %v", sessionID, pErr)
			}
		}

		modelCfg := &model.Config{
			Definitions: map[string]model.Definition{
				"primary": {
					Provider: "opencode-go",
					Model:    "opencode-test",
					Capabilities: model.Capabilities{
						Tokenizer:        "o200k_base",
						ContextTokens:    128000,
						StructuredOutput: true,
					},
				},
			},
			Routing: map[string]string{"summarize": "primary"},
		}
		summaryModel, summarizer := memory.BuildSummary(t.Context(), modelCfg, nil, opencodeStaticModelSource{adapter: mock.adapter}, slog.New(slog.DiscardHandler), nil)
		if summaryModel == nil || summarizer == nil {
			t.Fatal("BuildSummary returned nil summarizer")
		}

		seedSession("sess-mem-worker")
		worker, err := memory.NewSummaryWorker(svc, summaryModel, summarizer, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatalf("NewSummaryWorker: %v", err)
		}
		workerCtx, cancelWorker := context.WithCancel(t.Context())
		doneWorker := make(chan struct{})
		go func() {
			defer close(doneWorker)
			_ = worker.Run(workerCtx)
		}()
		if !worker.Enqueue(principal.OwnerID, "sess-mem-worker") {
			t.Fatal("SummaryWorker.Enqueue returned false")
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if len(mock.capturedSessions()) >= 1 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		cancelWorker()
		<-doneWorker

		captured := mock.capturedSessions()
		if len(captured) == 0 || captured[0] != "sess-mem-worker" {
			t.Fatalf("SummaryWorker captured sessions = %v, want [sess-mem-worker]", captured)
		}

		if err := sessions.Create(t.Context(), &turn.Session{ID: "sess-mem-hook", OwnerID: principal.OwnerID, AgentID: "main"}); err != nil {
			t.Fatalf("sessions.Create(sess-mem-hook): %v", err)
		}
		hook := memory.NewTurnHook(svc, summaryModel, summarizer, slog.New(slog.DiscardHandler))
		hookEvents := []turn.Event{
			{ID: "sess-mem-hook-1", SessionID: "sess-mem-hook", Sequence: 1, TurnID: "t2", Author: "user", Kind: "message.completed", Payload: json.RawMessage(`{"text":"We prefer dark mode everywhere."}`), CreatedAt: now},
			{ID: "sess-mem-hook-2", SessionID: "sess-mem-hook", Sequence: 2, TurnID: "t2", Author: "assistant", Kind: "message.completed", Payload: json.RawMessage(`{"text":"Saved your dark mode preference."}`), CreatedAt: now.Add(time.Second)},
			{ID: "sess-mem-hook-3", SessionID: "sess-mem-hook", Sequence: 3, TurnID: "t2", Author: "user", Kind: "message.completed", Payload: json.RawMessage(`{"text":"Also use monospace fonts for code."}`), CreatedAt: now.Add(2 * time.Second)},
			{ID: "sess-mem-hook-4", SessionID: "sess-mem-hook", Sequence: 4, TurnID: "t2", Author: "assistant", Kind: "message.completed", Payload: json.RawMessage(`{"text":"Noted monospace preference."}`), CreatedAt: now.Add(3 * time.Second)},
		}
		if err := hook.AfterTurn(t.Context(), &turn.TurnRequest{TurnID: "t2", SessionID: "sess-mem-hook", PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner, AgentID: "main", Origin: turn.OriginTerminal}, hookEvents); err != nil {
			t.Fatalf("NewTurnHook.AfterTurn: %v", err)
		}
		captured = mock.capturedSessions()
		if len(captured) < 2 || captured[1] != "sess-mem-hook" {
			t.Fatalf("hook captured sessions = %v, want second entry sess-mem-hook", captured)
		}
	})

	t.Run("compaction summarizer", func(t *testing.T) {
		mock := newOpencodeMockHarness(t, `{"goal":"verify compaction","facts":["a"],"decisions":[],"open_items":[],"recent_context":"ok"}`)
		summarizer, err := compaction.NewLLMSummarizer(
			mock.adapter,
			compaction.Producer{Provider: "opencode-go", Model: "opencode-test"},
			4096,
		)
		if err != nil {
			t.Fatalf("NewLLMSummarizer: %v", err)
		}
		res, err := summarizer.Summarize(t.Context(), &compaction.SummarizeRequest{
			SessionID:       "sess-compact-1",
			Task:            "compression",
			Prompt:          "Summarize concisely.",
			Sources:         []string{"user: hello", "assistant: hi"},
			MaxOutputTokens: 256,
		})
		if err != nil || res == nil || strings.TrimSpace(res.Text) == "" {
			t.Fatalf("Summarize with session = (%+v, %v)", res, err)
		}
		if _, err := summarizer.Summarize(t.Context(), &compaction.SummarizeRequest{
			Task:            "compression",
			Prompt:          "Summarize concisely.",
			Sources:         []string{"user: hello"},
			MaxOutputTokens: 256,
		}); err != nil {
			t.Fatalf("Summarize fallback failed: %v", err)
		}
		got := mock.capturedSessions()
		if len(got) != 2 || got[0] != "sess-compact-1" || got[1] != "bg:compaction" {
			t.Fatalf("compaction sessions = %v, want [sess-compact-1 bg:compaction]", got)
		}
	})

	t.Run("profile caller and consolidation caller", func(t *testing.T) {
		mock := newOpencodeMockHarness(t, `{"candidates":[]}`)
		caller := profile.NewModelCaller(mock.adapter, profile.ModelProducer{Provider: "opencode-go", Model: "opencode-test"}, 4096)
		if _, err := caller.Extract(t.Context(), &profile.ExtractRequest{
			SessionID:       "sess-profile-1",
			Prompt:          "Extract facts.",
			Sources:         []profile.ExtractSource{{Sequence: 1, EventID: "e1", Text: "I use Neovim."}},
			MaxOutputTokens: 256,
		}); err != nil {
			t.Fatalf("profile.Extract: %v", err)
		}

		mock.setResponse(`{"facts":[]}`)
		consCaller := profile.NewModelConsolidationCaller(mock.adapter, profile.ModelProducer{Provider: "opencode-go", Model: "opencode-test"})
		if _, _, err := consCaller.DistillEpisodes(t.Context(), time.Now().UTC(), nil, []profile.Episode{{ID: "ep-1", Content: "Uses Go", CreatedAt: time.Now().UTC()}}); err != nil {
			t.Fatalf("DistillEpisodes: %v", err)
		}
		got := mock.capturedSessions()
		if len(got) != 2 || got[0] != "sess-profile-1" || !strings.HasPrefix(got[1], "bg:profile-consolidate") {
			t.Fatalf("profile sessions = %v, want [sess-profile-1 bg:profile-consolidate...]", got)
		}
	})

	t.Run("session titler", func(t *testing.T) {
		mock := newOpencodeMockHarness(t, "Quick Go Debugging")
		store := &stubTitleStore{done: make(chan struct{})}
		titler, err := runtimesessions.NewSessionTitler(runtimesessions.SessionTitlerDeps{
			Store:        store,
			ResolveModel: func(context.Context) (llm.LLM, error) { return mock.adapter, nil },
			Logger:       slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("NewSessionTitler: %v", err)
		}
		runCtx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			titler.Run(runCtx)
		}()
		if err := titler.AfterTurn(
			t.Context(),
			&turn.TurnRequest{SessionID: "sess-title-42", PrincipalID: principal.OwnerID, Origin: turn.OriginTerminal, Parts: []runtimeingress.InputPart{{Text: "Help me debug a Go test"}}},
			[]turn.Event{{Author: "assistant", Kind: "turn.message", Payload: json.RawMessage(`{"content":{"role":"model","parts":[{"text":"Let us inspect the trace."}]}}`)}},
		); err != nil {
			t.Fatalf("titler.AfterTurn: %v", err)
		}
		select {
		case <-store.done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for SessionTitler")
		}
		cancel()
		<-done
		got := mock.capturedSessions()
		if len(got) != 1 || got[0] != "sess-title-42" {
			t.Fatalf("titler sessions = %v, want [sess-title-42]", got)
		}
	})

	t.Run("memory consolidation extractor", func(t *testing.T) {
		mock := newOpencodeMockHarness(t, `{"relations":[],"playbooks":[]}`)
		extractor, err := memoryconsolidation.NewLLMExtractor(mock.adapter)
		if err != nil {
			t.Fatalf("NewLLMExtractor: %v", err)
		}
		if _, err := extractor.Extract(t.Context(), &memoryconsolidation.ExtractionInput{
			AgentID: "main",
			Episodes: []memoryconsolidation.Episode{
				{ID: "ep-1", AgentID: "main", SessionID: "s1", Content: "Deployed Aura.", CreatedAt: time.Now().UTC()},
			},
		}); err != nil {
			t.Fatalf("consolidation.Extract: %v", err)
		}
		got := mock.capturedSessions()
		if len(got) != 1 || got[0] != "bg:memory-consolidate:main" {
			t.Fatalf("consolidation sessions = %v, want [bg:memory-consolidate:main]", got)
		}
	})
}
