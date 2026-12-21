package runtimesessions

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubTitleModel struct {
	name  string
	reply string
	err   error
}

func (m *stubTitleModel) Name() string { return m.name }

func (m *stubTitleModel) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		if m.err != nil {
			yield(nil, m.err)
			return
		}
		yield(&llm.LLMResponse{
			Content:      llm.NewContentFromText(m.reply, llm.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

func TestSessionTitlerGeneratesWithModelAndNotifies(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	db := sqlitetest.OpenMigrated(t, turnstore.Schema())
	store := turnstore.NewTurnStore(db)
	sessions := turnstore.NewSessionService(db)
	now := time.Now().UTC()
	const sessID = "main/app/autotitle1234567890123456"
	if err := sessions.Create(ctx, &turn.Session{
		ID: sessID, OwnerID: "local-owner", AgentID: "main", Origin: "app", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	done := make(chan string, 1)
	titler, err := NewSessionTitler(SessionTitlerDeps{
		Store: store,
		ResolveModel: func(context.Context) (llm.LLM, error) {
			return &stubTitleModel{name: "fast", reply: "\"Setup Android App Pairing.\""}, nil
		},
		OnTitled: func(_, _, title string) { done <- title },
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewSessionTitler: %v", err)
	}
	go titler.Run(ctx)

	req := &turn.TurnRequest{
		TurnID: "t1", SessionID: sessID, Origin: turn.OriginApp,
		Parts: []runtimeingress.InputPart{{Text: "gimana cara konek apk android aura ke server"}},
	}
	if err := titler.AfterTurn(ctx, req, nil); err != nil {
		t.Fatalf("AfterTurn: %v", err)
	}

	select {
	case title := <-done:
		if title != "Setup Android App Pairing" {
			t.Fatalf("title = %q, want %q", title, "Setup Android App Pairing")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auto title")
	}

	got, err := sessions.Get(ctx, sessID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Title != "Setup Android App Pairing" || got.TitleLocked {
		t.Errorf("stored session = (%q, locked=%v)", got.Title, got.TitleLocked)
	}
}

func TestSessionTitlerFallsBackDeterministicallyWhenModelFails(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	db := sqlitetest.OpenMigrated(t, turnstore.Schema())
	store := turnstore.NewTurnStore(db)
	sessions := turnstore.NewSessionService(db)
	now := time.Now().UTC()
	const sessID = "main/app/fallback12345678901234567"
	if err := sessions.Create(ctx, &turn.Session{
		ID: sessID, OwnerID: "local-owner", AgentID: "main", Origin: "app", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	done := make(chan string, 1)
	titler, err := NewSessionTitler(SessionTitlerDeps{
		Store: store,
		ResolveModel: func(context.Context) (llm.LLM, error) {
			return &stubTitleModel{name: "fast", err: errors.New("provider down")}, nil
		},
		OnTitled: func(_, _, title string) { done <- title },
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewSessionTitler: %v", err)
	}
	go titler.Run(ctx)

	req := &turn.TurnRequest{
		TurnID: "t2", SessionID: sessID, Origin: turn.OriginApp,
		Parts: []runtimeingress.InputPart{{Text: "Cek cuaca Jakarta hari ini"}},
	}
	if err := titler.AfterTurn(ctx, req, nil); err != nil {
		t.Fatalf("AfterTurn: %v", err)
	}

	select {
	case title := <-done:
		if title != "Cek cuaca Jakarta hari ini" {
			t.Fatalf("fallback title = %q, want %q", title, "Cek cuaca Jakarta hari ini")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for fallback title")
	}
}

type thoughtCapturingTitleModel struct {
	lastReq *llm.LLMRequest
	parts   []*llm.Part
}

func (m *thoughtCapturingTitleModel) Name() string { return "thinking-model" }

func (m *thoughtCapturingTitleModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	m.lastReq = req
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(&llm.LLMResponse{
			Content: &llm.Content{
				Role:  llm.RoleModel,
				Parts: m.parts,
			},
			TurnComplete: true,
		}, nil)
	}
}

func TestSessionTitlerDisablesThinkingAndStripsThoughtParts(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema())
	store := turnstore.NewTurnStore(db)
	model := &thoughtCapturingTitleModel{
		parts: []*llm.Part{
			{Text: "Let me think about a good concise title...", Thought: true},
			{Text: "Database Migration Plan"},
		},
	}
	titler, err := NewSessionTitler(SessionTitlerDeps{
		Store:  store,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewSessionTitler: %v", err)
	}
	got := titler.generateWithModel(t.Context(), model, titleJob{
		SessionID: "sess-1",
		UserText:  "Help me plan the database migration",
	})
	if got != "Database Migration Plan" {
		t.Fatalf("title = %q, want %q", got, "Database Migration Plan")
	}
	if model.lastReq == nil || model.lastReq.Config == nil || model.lastReq.Config.ThinkingConfig == nil {
		t.Fatalf("ThinkingConfig missing on title request: %+v", model.lastReq)
	}
	tc := model.lastReq.Config.ThinkingConfig
	if tc.IncludeThoughts || tc.ThinkingLevel != "off" {
		t.Fatalf("ThinkingConfig = %+v, want IncludeThoughts=false ThinkingLevel=off", tc)
	}
}
