package httpchat

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	platformusage "github.com/anggasct/aura/internal/platform/usage"
)

type stubHTTPBotGate struct {
	mu       sync.Mutex
	blocked  map[string]bool
	paceHits map[string]int
	maxPace  int
}

func (g *stubHTTPBotGate) IsBlocked(_ context.Context, botID, principalID string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.blocked[botID+"|"+principalID] || g.blocked["*|"+principalID], nil
}

func (g *stubHTTPBotGate) AdmitMessage(context.Context, *access.BotAdmitRequest) (access.BotAdmitResult, error) {
	return access.BotAdmitResult{Outcome: access.BotOutcomeAllowed}, nil
}

func (g *stubHTTPBotGate) CheckPaceOnly(_ context.Context, botID, principalID string, maxPerMin int) (access.BotAdmitResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.paceHits == nil {
		g.paceHits = map[string]int{}
	}
	limit := maxPerMin
	if g.maxPace > 0 {
		limit = g.maxPace
	}
	key := botID + "|" + principalID
	g.paceHits[key]++
	if g.paceHits[key] > limit {
		return access.BotAdmitResult{Outcome: access.BotOutcomeRateLimited, RetryAfter: 30 * time.Second}, nil
	}
	return access.BotAdmitResult{Outcome: access.BotOutcomeAllowed}, nil
}

func (g *stubHTTPBotGate) EffectiveSpendCap(_ context.Context, botID string, baseSpendMicros int64) (scopeKey string, capMicros int64, err error) {
	return "bot:" + botID + ":2026-12-27", baseSpendMicros, nil
}

func (g *stubHTTPBotGate) HandleAwayNotice(_ context.Context, _, _, awayText string) (string, error) {
	return awayText, nil
}

type stubHTTPHandoffMessages struct {
	mu   sync.Mutex
	msgs []access.HandoffVisitorMessage
}

func (s *stubHTTPHandoffMessages) RecordVisitorMessage(_ context.Context, msg *access.HandoffVisitorMessage) (recorded, hasApp bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, *msg)
	return true, true, nil
}

func TestHTTPOpenHandoffPersistsVisitorMessageBefore409(t *testing.T) {
	gates := &gateLog{}
	keys := &memoryKeys{}
	sessions := &memorySessions{}
	runtime := &scriptedRuntime{reply: testReply}
	handoffMsgs := &stubHTTPHandoffMessages{}
	personas := staticPersonas{
		testPersona: {ID: testPersona, Audience: agent.AudiencePublic, Bot: &agent.PersonaBot{}},
	}
	chat, err := NewChat(&ChatOptions{
		Runtime:            runtime,
		Sessions:           sessions,
		Personas:           personas,
		Budgets:            &fakeBudgets{log: gates},
		Evals:              &fakeEvals{log: gates, evaluated: true},
		Handoffs:           &fakeHandoffs{log: gates, state: access.HandoffStateOpen},
		HandoffMessages:    handoffMsgs,
		Bots:               &stubHTTPBotGate{},
		AnswerTexts:        testAnswerTexts,
		MaxHistoryMessages: 10,
		MaxHistoryBytes:    4096,
		KeepaliveInterval:  testKeepalive,
		Logger:             slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	handler, err := NewHandler(&Options{
		Keys:                keys,
		Chat:                chat,
		MaxBodyBytes:        1 << 20,
		RequestsPerMinute:   600,
		MaxConcurrentPerKey: 4,
		Logger:              slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	issued := keys.add(t, principal.ClassPublic, testPersona)
	sid := testPersona + "/http/" + issued.ID + "/aaaaaaaaaaaaaaaaaaaaaaaaaa"
	sessions.put(Session{ID: sid, OwnerID: "http:" + issued.ID, PersonaID: testPersona})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeChatCompletions, bytes.NewBufferString(chatBody(userMessage("Please call me back"))))
	req.Header.Set("Authorization", "Bearer "+issued.Plaintext)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(SessionHeader, sid)
	req.Header.Set("Idempotency-Key", "http-msg-1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
	if len(handoffMsgs.msgs) != 1 || handoffMsgs.msgs[0].Text != "Please call me back" || handoffMsgs.msgs[0].SessionID != sid || handoffMsgs.msgs[0].IdempotencyKey != "http-msg-1" {
		t.Fatalf("persisted handoff messages = %+v", handoffMsgs.msgs)
	}
	if len(runtime.requests()) != 0 {
		t.Fatalf("runtime executed %d turns during open handoff", len(runtime.requests()))
	}
}

func TestHTTPBlockedCallerAndZeroOverrideBotInheritance(t *testing.T) {
	gates := &gateLog{}
	keys := &memoryKeys{}
	sessions := &memorySessions{}
	runtime := &scriptedRuntime{reply: testReply}
	botGate := &stubHTTPBotGate{
		blocked: map[string]bool{},
		maxPace: agent.DefaultBotPacePerMinute,
	}
	personas := staticPersonas{
		testPersona: {
			ID:       testPersona,
			Audience: agent.AudiencePublic,
			Bot: &agent.PersonaBot{
				SpendPerDayMicros: 2_000_000,
			},
		},
	}
	chat, err := NewChat(&ChatOptions{
		Runtime:            runtime,
		Sessions:           sessions,
		Personas:           personas,
		Budgets:            &fakeBudgets{log: gates},
		Evals:              &fakeEvals{log: gates, evaluated: true},
		Handoffs:           &fakeHandoffs{log: gates},
		Bots:               botGate,
		AnswerTexts:        testAnswerTexts,
		MaxHistoryMessages: 10,
		MaxHistoryBytes:    4096,
		KeepaliveInterval:  testKeepalive,
		Logger:             slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	handler, err := NewHandler(&Options{
		Keys:                keys,
		Chat:                chat,
		MaxBodyBytes:        1 << 20,
		RequestsPerMinute:   600,
		MaxConcurrentPerKey: 4,
		Logger:              slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	issued := keys.add(t, principal.ClassPublic, testPersona)

	for i := range 6 {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeChatCompletions, bytes.NewBufferString(chatBody(userMessage("hello"))))
		req.Header.Set("Authorization", "Bearer "+issued.Plaintext)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("call %d status = %d, want 200 (%s)", i+1, rec.Code, rec.Body.String())
		}
	}
	reqs := runtime.requests()
	if len(reqs) != 6 || reqs[0].BudgetScopeKey != "bot:"+testPersona+":2026-12-27" || reqs[0].BudgetScopeCapMicros != 2_000_000 {
		t.Fatalf("inherited bot spend scope = (%q, %d), want (bot:%s:2026-12-27, 2000000)", reqs[0].BudgetScopeKey, reqs[0].BudgetScopeCapMicros, testPersona)
	}

	req7 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeChatCompletions, bytes.NewBufferString(chatBody(userMessage("7th rapid"))))
	req7.Header.Set("Authorization", "Bearer "+issued.Plaintext)
	req7.Header.Set("Content-Type", "application/json")
	rec7 := httptest.NewRecorder()
	handler.ServeHTTP(rec7, req7)
	if rec7.Code != http.StatusTooManyRequests {
		t.Fatalf("7th rapid call status = %d, want 429", rec7.Code)
	}

	botGate.mu.Lock()
	botGate.blocked[testPersona+"|http:"+issued.ID] = true
	botGate.mu.Unlock()

	reqBlocked := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeChatCompletions, bytes.NewBufferString(chatBody(userMessage("blocked"))))
	reqBlocked.Header.Set("Authorization", "Bearer "+issued.Plaintext)
	reqBlocked.Header.Set("Content-Type", "application/json")
	recBlocked := httptest.NewRecorder()
	handler.ServeHTTP(recBlocked, reqBlocked)
	if recBlocked.Code != http.StatusForbidden {
		t.Fatalf("blocked call status = %d, want 403", recBlocked.Code)
	}
}

type testA2APersonas struct {
	defs map[string]agent.Definition
}

func (p *testA2APersonas) Lookup(id string) (agent.Definition, bool) {
	def, ok := p.defs[id]
	return def, ok
}

func (p *testA2APersonas) ExposedA2APersonas() []agent.Definition {
	out := make([]agent.Definition, 0, len(p.defs))
	for id := range p.defs {
		def := p.defs[id]
		if def.ExposesA2A() {
			out = append(out, def)
		}
	}
	return out
}

func TestA2AKeyWithZeroOverridesInheritsBoundBotSpendAndPace(t *testing.T) {
	botGate := &stubHTTPBotGate{maxPace: agent.DefaultBotPacePerMinute}
	runtime := &scriptedRuntime{reply: "ok"}
	personas := &testA2APersonas{
		defs: map[string]agent.Definition{
			"sales": {
				ID:       "sales",
				Name:     "Sales",
				Audience: agent.AudiencePublic,
				A2A:      &agent.PersonaA2A{Expose: true},
				Bot:      &agent.PersonaBot{SpendPerDayMicros: 2_000_000},
			},
		},
	}
	transport, err := NewA2ATransport(&A2ATransportOptions{
		Personas:    personas,
		Runtime:     runtime,
		Bots:        botGate,
		AnswerTexts: testAnswerTexts,
	})
	if err != nil {
		t.Fatalf("NewA2ATransport: %v", err)
	}
	caller := &Principal{
		ID:                   "http:key123456789",
		KeyID:                "key123456789",
		Class:                principal.ClassPublic,
		PersonaID:            "sales",
		Scopes:               []string{A2AScopeInvoke},
		MaxRequestsPerMinute: 0,
		DailyBudgetMicros:    0,
	}
	body, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  struct {
			Text string `json:"text"`
		} `json:"params"`
	}{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "tasks/send",
		Params: struct {
			Text string `json:"text"`
		}{Text: "hi"},
	})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	for i := range 6 {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeA2ARPC, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		transport.ServeA2A(rec, req, caller)
		if rec.Code != http.StatusOK {
			t.Fatalf("a2a call %d status = %d, want 200 (%s)", i+1, rec.Code, rec.Body.String())
		}
	}
	reqs := runtime.requests()
	if len(reqs) != 6 || reqs[0].BudgetScopeKey != "bot:sales:2026-12-27" || reqs[0].BudgetScopeCapMicros != 2_000_000 {
		t.Fatalf("a2a inherited spend = (%q, %d)", reqs[0].BudgetScopeKey, reqs[0].BudgetScopeCapMicros)
	}
	req7 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeA2ARPC, bytes.NewReader(body))
	req7.Header.Set("Content-Type", "application/json")
	rec7 := httptest.NewRecorder()
	transport.ServeA2A(rec7, req7, caller)
	if rec7.Code != http.StatusTooManyRequests {
		t.Fatalf("7th a2a call status = %d, want 429", rec7.Code)
	}
}

func TestHTTPBlockedCallerSkipsPersonaEvalAndMetrics(t *testing.T) {
	gates := &gateLog{}
	keys := &memoryKeys{}
	sessions := &memorySessions{}
	runtime := &scriptedRuntime{reply: testReply}
	var deniedReasons []string
	botGate := &stubHTTPBotGate{blocked: map[string]bool{}}
	personas := staticPersonas{
		testPersona: {ID: testPersona, Audience: agent.AudiencePublic, Bot: &agent.PersonaBot{}},
	}
	chat, err := NewChat(&ChatOptions{
		Runtime:            runtime,
		Sessions:           sessions,
		Personas:           personas,
		Budgets:            &fakeBudgets{log: gates},
		Evals:              &fakeEvals{log: gates, evaluated: false},
		Handoffs:           &fakeHandoffs{log: gates},
		Bots:               botGate,
		Denied:             func(_ context.Context, reason string) { deniedReasons = append(deniedReasons, reason) },
		AnswerTexts:        testAnswerTexts,
		MaxHistoryMessages: 10,
		MaxHistoryBytes:    4096,
		KeepaliveInterval:  testKeepalive,
		Logger:             slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	handler, err := NewHandler(&Options{
		Keys:                keys,
		Chat:                chat,
		MaxBodyBytes:        1 << 20,
		RequestsPerMinute:   600,
		MaxConcurrentPerKey: 4,
		Logger:              slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	issued := keys.add(t, principal.ClassPublic, testPersona)
	botGate.blocked[testPersona+"|http:"+issued.ID] = true

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeChatCompletions, bytes.NewBufferString(chatBody(userMessage("hi"))))
	req.Header.Set("Authorization", "Bearer "+issued.Plaintext)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if len(gates.order()) != 0 {
		t.Fatalf("blocked caller reached downstream gates: %v", gates.order())
	}
	if len(deniedReasons) != 0 {
		t.Fatalf("blocked caller emitted persona denied metrics: %v", deniedReasons)
	}
}

func TestHTTPOpenHandoffPersistsMoreThanSixMessagesWithoutRateLimiting(t *testing.T) {
	gates := &gateLog{}
	keys := &memoryKeys{}
	sessions := &memorySessions{}
	runtime := &scriptedRuntime{reply: testReply}
	handoffMsgs := &stubHTTPHandoffMessages{}
	botGate := &stubHTTPBotGate{maxPace: 6}
	personas := staticPersonas{
		testPersona: {ID: testPersona, Audience: agent.AudiencePublic, Bot: &agent.PersonaBot{}},
	}
	chat, err := NewChat(&ChatOptions{
		Runtime:            runtime,
		Sessions:           sessions,
		Personas:           personas,
		Budgets:            &fakeBudgets{log: gates},
		Evals:              &fakeEvals{log: gates, evaluated: true},
		Handoffs:           &fakeHandoffs{log: gates, state: access.HandoffStateOpen},
		HandoffMessages:    handoffMsgs,
		Bots:               botGate,
		AnswerTexts:        testAnswerTexts,
		MaxHistoryMessages: 10,
		MaxHistoryBytes:    4096,
		KeepaliveInterval:  testKeepalive,
		Logger:             slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	handler, err := NewHandler(&Options{
		Keys:                keys,
		Chat:                chat,
		MaxBodyBytes:        1 << 20,
		RequestsPerMinute:   600,
		MaxConcurrentPerKey: 4,
		Logger:              slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	issued := keys.add(t, principal.ClassPublic, testPersona)
	sid := testPersona + "/http/" + issued.ID + "/bbbbbbbbbbbbbbbbbbbbbbbbbb"
	sessions.put(Session{ID: sid, OwnerID: "http:" + issued.ID, PersonaID: testPersona})

	for i := range 8 {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeChatCompletions, bytes.NewBufferString(chatBody(userMessage("msg"))))
		req.Header.Set("Authorization", "Bearer "+issued.Plaintext)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(SessionHeader, sid)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("handoff message %d status = %d, want 409 (%s)", i+1, rec.Code, rec.Body.String())
		}
	}
	if len(handoffMsgs.msgs) != 8 {
		t.Fatalf("persisted handoff messages = %d, want 8", len(handoffMsgs.msgs))
	}
	if len(botGate.paceHits) != 0 {
		t.Fatalf("open handoff burned pace slots: %+v", botGate.paceHits)
	}
}

func TestA2ABotSkipsLegacyBudgetsAndOwnerBypassesBotGates(t *testing.T) {
	botGate := &stubHTTPBotGate{
		blocked: map[string]bool{"sales|a2a:ownerkey1234": true, "sales|local-owner": true},
		maxPace: 1,
	}
	runtime := &scriptedRuntime{reply: "ok"}
	personas := &testA2APersonas{
		defs: map[string]agent.Definition{
			"sales": {
				ID:       "sales",
				Name:     "Sales",
				Audience: agent.AudiencePublic,
				A2A:      &agent.PersonaA2A{Expose: true},
				Bot:      &agent.PersonaBot{SpendPerDayMicros: 2_000_000},
			},
		},
	}
	rejectingBudgets := &fakeBudgets{log: &gateLog{}, refusal: access.BudgetRefusalExhausted}
	transport, err := NewA2ATransport(&A2ATransportOptions{
		Personas:    personas,
		Runtime:     runtime,
		Budgets:     rejectingBudgets,
		Bots:        botGate,
		AnswerTexts: testAnswerTexts,
	})
	if err != nil {
		t.Fatalf("NewA2ATransport: %v", err)
	}
	body, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  struct {
			Text string `json:"text"`
		} `json:"params"`
	}{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "tasks/send",
		Params: struct {
			Text string `json:"text"`
		}{Text: "hi"},
	})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	visitor := &Principal{ID: "http:vis123456789", KeyID: "vis123456789", Class: principal.ClassPublic, PersonaID: "sales", Scopes: []string{A2AScopeInvoke}}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeA2ARPC, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	transport.ServeA2A(rec, req, visitor)
	if rec.Code != http.StatusOK {
		t.Fatalf("bot visitor hit legacy budgets: status=%d body=%s", rec.Code, rec.Body.String())
	}

	owner := &Principal{ID: principal.OwnerID, KeyID: "ownerkey1234", Class: principal.ClassOwner, PersonaID: "sales", Scopes: []string{A2AScopeInvoke}}
	ownerReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeA2ARPC, bytes.NewReader(body))
	ownerReq.Header.Set("Content-Type", "application/json")
	ownerRec := httptest.NewRecorder()
	transport.ServeA2A(ownerRec, ownerReq, owner)
	if ownerRec.Code != http.StatusForbidden || !bytes.Contains(ownerRec.Body.Bytes(), []byte("policy_denied")) {
		t.Fatalf("owner A2A call status=%d body=%s, want 403 policy_denied", ownerRec.Code, ownerRec.Body.String())
	}
}

func TestHTTPExplicitKeyBudgetUsesConfiguredOwnerLocation(t *testing.T) {
	loc := time.FixedZone("UTC+14", 14*3600)
	gates := &gateLog{}
	keys := &memoryKeys{}
	sessions := &memorySessions{}
	runtime := &scriptedRuntime{reply: testReply}
	personas := staticPersonas{
		testPersona: {ID: testPersona, Audience: agent.AudiencePublic, Bot: &agent.PersonaBot{}},
	}
	chat, err := NewChat(&ChatOptions{
		Runtime:            runtime,
		Sessions:           sessions,
		Personas:           personas,
		Budgets:            &fakeBudgets{log: gates},
		Evals:              &fakeEvals{log: gates, evaluated: true},
		Handoffs:           &fakeHandoffs{log: gates},
		Bots:               &stubHTTPBotGate{},
		Location:           loc,
		AnswerTexts:        testAnswerTexts,
		MaxHistoryMessages: 10,
		MaxHistoryBytes:    4096,
		KeepaliveInterval:  testKeepalive,
		Logger:             slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	handler, err := NewHandler(&Options{
		Keys:                keys,
		Chat:                chat,
		MaxBodyBytes:        1 << 20,
		RequestsPerMinute:   600,
		MaxConcurrentPerKey: 4,
		Logger:              slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	issued := keys.add(t, principal.ClassPublic, testPersona)
	entry := keys.keys[issued.ID]
	entry.DailyBudgetMicros = 5_000_000
	keys.keys[issued.ID] = entry

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, routeChatCompletions, bytes.NewBufferString(chatBody(userMessage("tz test"))))
	req.Header.Set("Authorization", "Bearer "+issued.Plaintext)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	wantKey := "apikey:" + issued.ID + ":" + platformusage.DayWindow(time.Now().UTC(), loc)
	if got := runtime.requests()[0].BudgetScopeKey; got != wantKey {
		t.Fatalf("BudgetScopeKey = %q, want %q", got, wantKey)
	}
}
