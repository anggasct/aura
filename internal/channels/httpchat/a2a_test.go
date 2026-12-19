package httpchat_test

import (
	"bytes"
	"context"
	"io"
	"iter"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/httpchat"
	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type testA2APersonas struct {
	defs map[string]agent.Definition
}

func (p *testA2APersonas) Lookup(id string) (agent.Definition, bool) {
	d, ok := p.defs[id]
	return d, ok
}

func (p *testA2APersonas) ExposedA2APersonas() []agent.Definition {
	var out []agent.Definition
	for id := range p.defs {
		d := p.defs[id]
		if d.ExposesA2A() {
			out = append(out, d)
		}
	}
	return out
}

type recordingA2ARuntime struct {
	mu   sync.Mutex
	reqs []*turn.TurnRequest
}

func (r *recordingA2ARuntime) Run(_ context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	r.mu.Lock()
	cp := *req
	r.reqs = append(r.reqs, &cp)
	r.mu.Unlock()
	return func(yield func(turn.Event, error) bool) {
		yield(turn.Event{Kind: turn.EventKindTurnCompleted}, nil)
	}
}

type denyingBudgetGate struct {
	deny bool
}

func (g *denyingBudgetGate) Admit(context.Context, string, principal.Class) (string, error) {
	if g.deny {
		return access.BudgetRefusalRateLimited, nil
	}
	return "", nil
}

type recordingLedger struct {
	mu       sync.Mutex
	recorded []string
	updated  []string
}

func (l *recordingLedger) RecordInboundTask(_ context.Context, id, _, state string, _ time.Time) error {
	l.mu.Lock()
	l.recorded = append(l.recorded, id+":"+state)
	l.mu.Unlock()
	return nil
}

func (l *recordingLedger) UpdateInboundTaskState(_ context.Context, id, state string, _ time.Time) error {
	l.mu.Lock()
	l.updated = append(l.updated, id+":"+state)
	l.mu.Unlock()
	return nil
}

type staticKeyBudget struct {
	deny bool
}

func (b *staticKeyBudget) AllowDailyBudget(context.Context, string, int64) (bool, error) {
	return !b.deny, nil
}

func TestA2AAgentCardDiscoveryPublicAndOptInOnly(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("returns 404 when no persona opts in", func(t *testing.T) {
		t.Parallel()
		personas := &testA2APersonas{defs: map[string]agent.Definition{
			"private": {ID: "private", Name: "Private", Description: "Owner secret persona", Audience: agent.AudienceOwner},
		}}
		a2a, err := httpchat.NewA2ATransport(&httpchat.A2ATransportOptions{Personas: personas})
		if err != nil {
			t.Fatalf("new a2a transport: %v", err)
		}
		h, err := httpchat.NewHandler(&httpchat.Options{
			Keys:                &memKeyStore{},
			A2A:                 a2a,
			MaxBodyBytes:        httpchat.DefaultMaxBodyBytes,
			RequestsPerMinute:   60,
			MaxConcurrentPerKey: 4,
			Logger:              slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("new handler: %v", err)
		}
		srv := httptest.NewServer(h)
		defer srv.Close()

		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/.well-known/agent-card.json", http.NoBody)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("get card: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 when no persona exposes a2a, got %d", resp.StatusCode)
		}
	})

	t.Run("serves unauthenticated card with opt-in personas only and security headers", func(t *testing.T) {
		t.Parallel()
		personas := &testA2APersonas{defs: map[string]agent.Definition{
			"private": {ID: "private", Name: "OwnerPrivate", Description: "Owner secret PII", Audience: agent.AudienceOwner},
			"concierge": {
				ID:          "concierge",
				Name:        "Concierge",
				Description: "Public booking assistant",
				Audience:    agent.AudiencePublic,
				A2A:         &agent.PersonaA2A{Expose: true, Skills: []string{"booking"}},
			},
		}}
		a2a, err := httpchat.NewA2ATransport(&httpchat.A2ATransportOptions{Personas: personas})
		if err != nil {
			t.Fatalf("new a2a transport: %v", err)
		}
		h, err := httpchat.NewHandler(&httpchat.Options{
			Keys:                &memKeyStore{},
			A2A:                 a2a,
			MaxBodyBytes:        httpchat.DefaultMaxBodyBytes,
			RequestsPerMinute:   60,
			MaxConcurrentPerKey: 4,
			Logger:              slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("new handler: %v", err)
		}
		srv := httptest.NewServer(h)
		defer srv.Close()

		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/.well-known/agent-card.json", http.NoBody)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("get card: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(body))
		}
		if resp.Header.Get("Cache-Control") != "public, max-age=60" {
			t.Fatalf("unexpected Cache-Control: %q", resp.Header.Get("Cache-Control"))
		}
		if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("unexpected X-Content-Type-Options: %q", resp.Header.Get("X-Content-Type-Options"))
		}
		if strings.Contains(string(body), "OwnerPrivate") || strings.Contains(string(body), "private") {
			t.Fatalf("card leaked non-exposed persona: %s", string(body))
		}
		if !strings.Contains(string(body), "booking") || !strings.Contains(string(body), "Bearer") {
			t.Fatalf("card missing exposed skill or Bearer auth scheme: %s", string(body))
		}
		var saw429 bool
		for range 65 {
			rReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/.well-known/agent-card.json", http.NoBody)
			rResp, err := srv.Client().Do(rReq)
			if err != nil {
				t.Fatalf("rate limit probe: %v", err)
			}
			_ = rResp.Body.Close()
			if rResp.StatusCode == http.StatusTooManyRequests {
				saw429 = true
				break
			}
		}
		if !saw429 {
			t.Fatal("expected 429 rate limit on /.well-known/agent-card.json after 60 rpm")
		}
	})
}

func TestA2AInboundAuthNonOwnerIsolationAndTaint(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	personas := &testA2APersonas{defs: map[string]agent.Definition{
		"concierge": {
			ID:          "concierge",
			Name:        "Concierge",
			Description: "Public assistant",
			Audience:    agent.AudiencePublic,
			MemoryScope: agent.MemoryScopePersona,
			PublicTools: []string{"web_search"},
			A2A:         &agent.PersonaA2A{Expose: true},
		},
		"internal": {
			ID:       "internal",
			Name:     "Internal",
			Audience: agent.AudienceTrusted,
		},
	}}

	ownerToken, ownerKey := issueTestKey(t, principal.ClassOwner, "concierge", []string{httpchat.A2AScopeInvoke})
	noScopeToken, noScopeKey := issueTestKey(t, principal.ClassPublic, "concierge", []string{httpchat.MCPScopeRead})
	unexposedToken, unexposedKey := issueTestKey(t, principal.ClassTrusted, "internal", []string{httpchat.A2AScopeInvoke})
	publicToken, publicKey := issueTestKey(t, principal.ClassPublic, "concierge", []string{httpchat.A2AScopeInvoke})
	publicKey.DailyBudgetMicros = 1_000_000
	publicKey.MaxRequestsPerMinute = 10

	keys := &memKeyStore{keys: map[string]httpchat.Key{
		ownerKey.ID:     ownerKey,
		noScopeKey.ID:   noScopeKey,
		unexposedKey.ID: unexposedKey,
		publicKey.ID:    publicKey,
	}}

	rt := &recordingA2ARuntime{}
	budgetGate := &denyingBudgetGate{}
	keyBudget := &staticKeyBudget{}
	ledger := &recordingLedger{}
	a2a, err := httpchat.NewA2ATransport(&httpchat.A2ATransportOptions{
		Personas:   personas,
		Runtime:    rt,
		Budgets:    budgetGate,
		KeyBudgets: keyBudget,
		Ledger:     ledger,
	})
	if err != nil {
		t.Fatalf("new a2a transport: %v", err)
	}
	h, err := httpchat.NewHandler(&httpchat.Options{
		Keys:                keys,
		A2A:                 a2a,
		MaxBodyBytes:        httpchat.DefaultMaxBodyBytes,
		RequestsPerMinute:   60,
		MaxConcurrentPerKey: 4,
		Logger:              slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("new handler: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	sendA2A := func(token, body string) *http.Response {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/a2a", bytes.NewBufferString(body))
		if err != nil {
			t.Fatalf("new req: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("do req: %v", err)
		}
		return resp
	}

	validBody := `{"jsonrpc":"2.0","id":1,"method":"tasks/send","params":{"text":"hello external"}}`

	t.Run("rejects missing scope and owner-class key and unexposed persona", func(t *testing.T) {
		respNoAuth := sendA2A("", validBody)
		_ = respNoAuth.Body.Close()
		if respNoAuth.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 without auth, got %d", respNoAuth.StatusCode)
		}

		respNoScope := sendA2A(noScopeToken, validBody)
		_ = respNoScope.Body.Close()
		if respNoScope.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 without a2a:invoke scope, got %d", respNoScope.StatusCode)
		}

		respOwner := sendA2A(ownerToken, validBody)
		_ = respOwner.Body.Close()
		if respOwner.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for owner-class key on /v1/a2a, got %d", respOwner.StatusCode)
		}

		respUnexposed := sendA2A(unexposedToken, validBody)
		_ = respUnexposed.Body.Close()
		if respUnexposed.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for non-exposed persona, got %d", respUnexposed.StatusCode)
		}
	})

	t.Run("stamps TaintSourceA2AInbound and a2a principal and enforces budgets", func(t *testing.T) {
		resp := sendA2A(publicToken, validBody)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(body))
		}
		rt.mu.Lock()
		if len(rt.reqs) != 1 {
			rt.mu.Unlock()
			t.Fatalf("expected 1 turn request, got %d", len(rt.reqs))
		}
		req := rt.reqs[0]
		rt.mu.Unlock()

		if !req.InputTainted || req.InputTaintSource != turn.TaintSourceA2AInbound {
			t.Fatalf("expected InputTainted=true and source=%s, got tainted=%v source=%s", turn.TaintSourceA2AInbound, req.InputTainted, req.InputTaintSource)
		}
		if mark, tainted := req.AdmissionTaint(); !tainted || mark.Source != turn.TaintSourceA2AInbound {
			t.Fatalf("expected AdmissionTaint=%s, got tainted=%v mark=%+v", turn.TaintSourceA2AInbound, tainted, mark)
		}
		if req.PrincipalID != "a2a:"+publicKey.ID || req.PrincipalClass != principal.ClassPublic {
			t.Fatalf("expected isolated a2a principal, got id=%q class=%q", req.PrincipalID, req.PrincipalClass)
		}
		ledger.mu.Lock()
		recCount, updCount := len(ledger.recorded), len(ledger.updated)
		ledger.mu.Unlock()
		if recCount != 1 || updCount != 1 {
			t.Fatalf("expected inbound task persisted to ledger, got recorded=%d updated=%d", recCount, updCount)
		}

		keyBudget.deny = true
		respKeyBudget := sendA2A(publicToken, validBody)
		_ = respKeyBudget.Body.Close()
		if respKeyBudget.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("expected 429 when per-key daily budget exceeded, got %d", respKeyBudget.StatusCode)
		}
		keyBudget.deny = false

		budgetGate.deny = true
		respBudget := sendA2A(publicToken, validBody)
		_ = respBudget.Body.Close()
		if respBudget.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("expected 429 when caller budget exceeded, got %d", respBudget.StatusCode)
		}
	})
}
