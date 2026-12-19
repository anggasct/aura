package httpchat

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type stubMCPHandler struct {
	lastCaller *Principal
}

func (s *stubMCPHandler) ServeMCP(w http.ResponseWriter, _ *http.Request, caller *Principal) {
	cp := *caller
	s.lastCaller = &cp
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"ok":true}`))
}

type stubA2AHandler struct {
	lastCaller *Principal
}

func (s *stubA2AHandler) ServeAgentCard(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func (s *stubA2AHandler) ServeA2A(w http.ResponseWriter, _ *http.Request, caller *Principal) {
	cp := *caller
	s.lastCaller = &cp
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"ok":true}`))
}

type emptyKeyStore struct{}

func (emptyKeyStore) GetByID(_ context.Context, _ string) (Key, bool, error) {
	return Key{}, false, nil
}

func TestHandlerDelegatedBearerAuthForMCPAndA2A(t *testing.T) {
	path := filepath.Join(t.TempDir(), "httpchat-delegation.db")
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	migrations, err := sqlite.History(delegation.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	store, err := delegation.NewStore(&delegation.StoreOptions{
		DB:     db,
		Config: delegation.Default(),
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	mcpHandler := &stubMCPHandler{}
	a2aHandler := &stubA2AHandler{}
	h, err := NewHandler(&Options{
		Keys:                emptyKeyStore{},
		Capabilities:        store,
		MCP:                 mcpHandler,
		A2A:                 a2aHandler,
		MaxBodyBytes:        65536,
		RequestsPerMinute:   60,
		MaxConcurrentPerKey: 4,
		Logger:              slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	mcpGrant, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:     principal.OwnerID,
		ActorID:     "agent:mcp-client",
		Audience:    routeMCP,
		Scopes:      []string{MCPScopeRead},
		TaskID:      "task-http-mcp",
		Tainted:     true,
		TaintSource: "external_tool",
		TTL:         10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant mcp: %v", err)
	}
	mcpTok, err := store.MintToken(t.Context(), &delegation.MintTokenRequest{
		GrantID: mcpGrant.ID,
		MaxUses: 1,
	})
	if err != nil {
		t.Fatalf("MintToken mcp: %v", err)
	}

	reqMCP := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeMCP, strings.NewReader(`{}`))
	reqMCP.Header.Set("Authorization", "Bearer "+mcpTok.Token)
	recMCP := httptest.NewRecorder()
	h.ServeHTTP(recMCP, reqMCP)
	if recMCP.Code != http.StatusOK {
		t.Fatalf("POST /v1/mcp = %d, want 200", recMCP.Code)
	}
	if mcpHandler.lastCaller == nil || !mcpHandler.lastCaller.Delegated || !mcpHandler.lastCaller.Tainted || mcpHandler.lastCaller.TaskID != "task-http-mcp" {
		t.Fatalf("unexpected MCP delegated caller: %+v", mcpHandler.lastCaller)
	}
	if !slices.Equal(mcpHandler.lastCaller.ActorChain, []string{"agent:mcp-client"}) {
		t.Fatalf("unexpected MCP actor chain: %v", mcpHandler.lastCaller.ActorChain)
	}

	recReplay := httptest.NewRecorder()
	h.ServeHTTP(recReplay, reqMCP)
	if recReplay.Code != http.StatusUnauthorized {
		t.Fatalf("replayed single-use MCP token = %d, want 401", recReplay.Code)
	}

	a2aGrant, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:     principal.OwnerID,
		ActorID:     "agent:a2a-peer",
		Audience:    routeA2ARPC,
		Scopes:      []string{A2AScopeInvoke},
		TaskID:      "task-http-a2a",
		Tainted:     true,
		TaintSource: "a2a_inbound",
		TTL:         10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant a2a: %v", err)
	}
	a2aTok, err := store.MintToken(t.Context(), &delegation.MintTokenRequest{
		GrantID: a2aGrant.ID,
		MaxUses: 1,
	})
	if err != nil {
		t.Fatalf("MintToken a2a: %v", err)
	}

	reqA2A := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeA2ARPC, strings.NewReader(`{}`))
	reqA2A.Header.Set("Authorization", "Bearer "+a2aTok.Token)
	recA2A := httptest.NewRecorder()
	h.ServeHTTP(recA2A, reqA2A)
	if recA2A.Code != http.StatusOK {
		t.Fatalf("POST /v1/a2a = %d, want 200", recA2A.Code)
	}
	if a2aHandler.lastCaller == nil || a2aHandler.lastCaller.Class != principal.ClassTrusted || !a2aHandler.lastCaller.Tainted || a2aHandler.lastCaller.TaskID != "task-http-a2a" {
		t.Fatalf("unexpected A2A delegated caller: %+v", a2aHandler.lastCaller)
	}

	modelsGrant, err := store.IssueGrant(t.Context(), &delegation.IssueGrantRequest{
		OwnerID:  principal.OwnerID,
		ActorID:  "agent:escalate",
		Audience: routeModels,
		Scopes:   []string{"read"},
		TaskID:   "task-http-models",
		TTL:      10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("IssueGrant models: %v", err)
	}
	modelsTok, err := store.MintToken(t.Context(), &delegation.MintTokenRequest{
		GrantID: modelsGrant.ID,
		MaxUses: 1,
	})
	if err != nil {
		t.Fatalf("MintToken models: %v", err)
	}
	reqModels := httptest.NewRequestWithContext(t.Context(), http.MethodGet, routeModels, http.NoBody)
	reqModels.Header.Set("Authorization", "Bearer "+modelsTok.Token)
	recModels := httptest.NewRecorder()
	h.ServeHTTP(recModels, reqModels)
	if recModels.Code != http.StatusUnauthorized {
		t.Fatalf("GET /v1/models with capability token = %d, want 401", recModels.Code)
	}
}
