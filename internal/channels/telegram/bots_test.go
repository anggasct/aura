package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/approval"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type stubBotGate struct {
	mu           sync.Mutex
	blocked      map[string]bool
	admitRes     access.BotAdmitResult
	admitReqs    []access.BotAdmitRequest
	awaySent     map[string]bool
	isBlockCalls int
}

func (g *stubBotGate) IsBlocked(_ context.Context, botID, principalID string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.isBlockCalls++
	return g.blocked[botID+"|"+principalID] || g.blocked["*|"+principalID], nil
}

func (g *stubBotGate) AdmitMessage(_ context.Context, req *access.BotAdmitRequest) (access.BotAdmitResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.admitReqs = append(g.admitReqs, *req)
	if g.blocked[req.BotID+"|"+req.PrincipalID] {
		return access.BotAdmitResult{Outcome: access.BotOutcomeBlocked}, nil
	}
	res := g.admitRes
	if res.Outcome == "" {
		res.Outcome = access.BotOutcomeAllowed
	}
	return res, nil
}

func (g *stubBotGate) CheckPaceOnly(context.Context, string, string, int) (access.BotAdmitResult, error) {
	return access.BotAdmitResult{Outcome: access.BotOutcomeAllowed}, nil
}

func (g *stubBotGate) EffectiveSpendCap(_ context.Context, botID string, baseSpendMicros int64) (scopeKey string, capMicros int64, err error) {
	return "bot:" + botID + ":2026-12-27", baseSpendMicros, nil
}

func (g *stubBotGate) HandleAwayNotice(_ context.Context, botID, principalID, awayText string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.blocked[botID+"|"+principalID] {
		return "", nil
	}
	if g.awaySent == nil {
		g.awaySent = map[string]bool{}
	}
	key := botID + "|" + principalID
	if g.awaySent[key] {
		return "", nil
	}
	g.awaySent[key] = true
	return awayText, nil
}

type stubDetailedPairing struct {
	mu      sync.Mutex
	granted map[string]bool
	inputs  []access.PairingRequestInput
	result  access.PairingResult
}

func (p *stubDetailedPairing) Granted(_ context.Context, principalID, account string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.granted[principalID+"@"+account], nil
}

func (p *stubDetailedPairing) Request(ctx context.Context, principalID, account string) (access.PairingResult, error) {
	return p.RequestWithDetails(ctx, &access.PairingRequestInput{PrincipalID: principalID, Account: account})
}

func (p *stubDetailedPairing) RequestWithDetails(_ context.Context, in *access.PairingRequestInput) (access.PairingResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inputs = append(p.inputs, *in)
	return p.result, nil
}

type stubHandoffMessages struct {
	mu     sync.Mutex
	msgs   []access.HandoffVisitorMessage
	hasApp bool
	err    error
}

func (s *stubHandoffMessages) RecordVisitorMessage(_ context.Context, msg *access.HandoffVisitorMessage) (recorded, hasApp bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false, s.hasApp, s.err
	}
	s.msgs = append(s.msgs, *msg)
	return true, s.hasApp, nil
}

type stubHaltGate struct {
	halted bool
}

func (g stubHaltGate) IsHalted(context.Context, string) (bool, error) {
	return g.halted, nil
}

func TestOwnerAsVisitorIsolationSlashCommandsAndCallbackApprovals(t *testing.T) {
	eraser := &fakeEraser{}
	def := auraagent.Definition{
		ID:       testPersona,
		Name:     "Sales",
		Audience: auraagent.AudiencePublic,
		Bot: &auraagent.PersonaBot{
			OwnerAsVisitor: true,
		},
	}
	cmdRig := newCommandRig(t, accessOpts{
		definition: def,
		public:     true,
		settings: access.Settings{
			Erasure: eraser,
		},
	})

	cmdRig.run(t,
		privateText(10, ownerUserID, "hello bot"),
		privateText(11, ownerUserID, "/new"),
		privateText(12, ownerUserID, "/forgetme confirm"),
	)

	if created := cmdRig.sessions.createdSessions(); len(created) != 0 {
		t.Fatalf("owner /new slash command executed despite owner_as_visitor: %v", created)
	}
	envelopes := cmdRig.sink.accepted()
	if len(envelopes) != 2 {
		t.Fatalf("accepted envelopes = %d, want 2 (hello bot + non-executed /new)", len(envelopes))
	}
	wantPreviewID := principal.BotOwnerPreviewID(testPersona)
	if envelopes[0].PrincipalID != wantPreviewID || envelopes[0].PrincipalClass != string(principal.ClassPublic) {
		t.Fatalf("preview envelope = (%q, %q), want (%q, %q)", envelopes[0].PrincipalID, envelopes[0].PrincipalClass, wantPreviewID, principal.ClassPublic)
	}
	if !strings.Contains(envelopes[0].ConversationID, "/preview:") {
		t.Fatalf("preview session not isolated: %q", envelopes[0].ConversationID)
	}
	if forgotten := eraser.erased(); !slices.Equal(forgotten, []string{wantPreviewID}) {
		t.Fatalf("forgetme erased = %v, want [%s]", forgotten, wantPreviewID)
	}

	binding := approval.Binding{
		Principal: principal.OwnerID,
		Class:     principal.ClassOwner,
		Persona:   testPersona,
		Actor:     strconv.Itoa(ownerUserID),
		Scope:     scopeOf(destination{chatID: ownerUserID}),
	}
	expiresAt := time.Now().Add(time.Minute)
	tokenID, pending, err := cmdRig.adapter.approvals.Issue(&binding, expiresAt)
	if err != nil {
		t.Fatalf("approvals.Issue: %v", err)
	}
	cbData := cmdRig.adapter.approvals.Callback(tokenID, approval.ActionApprove, &binding, expiresAt)
	cmdRig.adapter.handleCallback(t.Context(), &callbackQuery{
		ID:      "cb-owner-1",
		From:    &user{ID: ownerUserID},
		Message: &message{MessageID: 99, Chat: chat{ID: ownerUserID, Type: chatTypePrivate}},
		Data:    cbData,
	})
	outcome, timedOut, err := cmdRig.adapter.approvals.Await(t.Context(), tokenID, pending)
	if err != nil || timedOut || !outcome.Accepted {
		t.Fatalf("owner callback approval failed: outcome=%+v timedOut=%v err=%v", outcome, timedOut, err)
	}
}

func TestTelegramBlockedCheckedBeforePairingAndHandoffStorage(t *testing.T) {
	const strangerID = 777001
	pairings := &stubDetailedPairing{
		result: access.PairingResult{Outcome: access.PairingOutcomeIssued, ID: "pr_1", Code: "ABCD2345"},
	}
	botGate := &stubBotGate{
		blocked: map[string]bool{
			testPersona + "|telegram:" + strconv.Itoa(strangerID): true,
		},
	}
	handoffMsgs := &stubHandoffMessages{hasApp: true}
	def := auraagent.Definition{
		ID:       testPersona,
		Name:     "Sales",
		Audience: auraagent.AudienceTrusted,
		Pairing:  true,
		Bot:      &auraagent.PersonaBot{},
	}
	rig := newAccessRig(t, accessOpts{
		definition: def,
		settings: access.Settings{
			Pairing:         pairings,
			Bots:            botGate,
			Handoffs:        &fakeHandoffs{state: access.HandoffStateOpen},
			HandoffMessages: handoffMsgs,
		},
	})
	rig.run(t, update{
		UpdateID: 10,
		Message: &message{
			MessageID: 10,
			From:      &user{ID: strangerID, FirstName: "Mallory", LastName: "Bot", Username: "mallory"},
			Chat:      chat{ID: strangerID, Type: chatTypePrivate},
			Text:      "let me in",
		},
	})
	if len(pairings.inputs) != 0 {
		t.Fatalf("blocked sender created pairing request: %+v", pairings.inputs)
	}
	if len(handoffMsgs.msgs) != 0 {
		t.Fatalf("blocked sender stored handoff message: %+v", handoffMsgs.msgs)
	}
	if sends := rig.h.api.sends(); len(sends) != 0 {
		t.Fatalf("blocked sender received %d replies", len(sends))
	}
	if accepted := rig.sink.accepted(); len(accepted) != 0 {
		t.Fatalf("blocked sender admitted %d turns", len(accepted))
	}
}

func TestTelegramDetailedPairingReadsNamesAndRepliesAskedOwner(t *testing.T) {
	const strangerID = 777002
	pairings := &stubDetailedPairing{
		result: access.PairingResult{Outcome: access.PairingOutcomeIssued, ID: "pr_42", Code: "ABCD2345"},
	}
	def := auraagent.Definition{
		ID:       testPersona,
		Name:     "Sales",
		Audience: auraagent.AudienceTrusted,
		Pairing:  true,
		Bot:      &auraagent.PersonaBot{},
	}
	rig := newAccessRig(t, accessOpts{
		definition: def,
		settings: access.Settings{
			Pairing: pairings,
			Bots:    &stubBotGate{},
		},
	})
	rig.run(t, update{
		UpdateID: 10,
		Message: &message{
			MessageID: 10,
			From:      &user{ID: strangerID, FirstName: "Rina", LastName: "Santoso", Username: "rina_s"},
			Chat:      chat{ID: strangerID, Type: chatTypePrivate},
			Text:      "Do you ship to Bali?",
		},
	})
	if len(pairings.inputs) != 1 {
		t.Fatalf("pairing inputs = %+v, want 1", pairings.inputs)
	}
	got := pairings.inputs[0]
	if got.DisplayName != "Rina Santoso" || got.Username != "rina_s" || got.FirstMessage != "Do you ship to Bali?" || got.BotID != testPersona || got.ReplyContext == "" {
		t.Fatalf("pairing input = %+v", got)
	}
	replies := sentTo(rig.h.api, strangerID)
	want := auraagent.DefaultMessage(auraagent.MessagePairingAskedOwner)
	if !slices.Equal(replies, []string{want}) {
		t.Fatalf("pairing reply = %v, want [%q]", replies, want)
	}
}

func TestTelegramHandoffPersistsAtomicallyAndSkipsForwardWhenAppConnected(t *testing.T) {
	t.Run("persists and skips private forward when app is connected", func(t *testing.T) {
		hm := &stubHandoffMessages{hasApp: true}
		rig := newAccessRig(t, accessOpts{
			allowed: []string{strconv.Itoa(allowedUserID)},
			settings: access.Settings{
				Handoffs:        &fakeHandoffs{state: access.HandoffStateOpen},
				HandoffMessages: hm,
			},
		})
		rig.run(t, update{
			UpdateID: 20,
			Message: &message{
				MessageID: 20,
				From:      &user{ID: allowedUserID, FirstName: "Rina"},
				Chat:      chat{ID: allowedUserID, Type: chatTypePrivate},
				Text:      "Are you there?",
			},
		})
		if len(hm.msgs) != 1 || hm.msgs[0].Text != "Are you there?" || hm.msgs[0].DisplayName != "Rina" {
			t.Fatalf("persisted handoff messages = %+v", hm.msgs)
		}
		if forwarded := sentTo(rig.h.api, ownerUserID); len(forwarded) != 0 {
			t.Fatalf("unexpected private forward when app is connected: %v", forwarded)
		}
	})

	t.Run("persists and forwards when no app is connected", func(t *testing.T) {
		hm := &stubHandoffMessages{hasApp: false}
		rig := newAccessRig(t, accessOpts{
			allowed: []string{strconv.Itoa(allowedUserID)},
			settings: access.Settings{
				Handoffs:        &fakeHandoffs{state: access.HandoffStateOpen},
				HandoffMessages: hm,
			},
		})
		rig.run(t, privateText(21, allowedUserID, "Fallback message"))
		if len(hm.msgs) != 1 || hm.msgs[0].Text != "Fallback message" {
			t.Fatalf("persisted handoff messages = %+v", hm.msgs)
		}
		if forwarded := sentTo(rig.h.api, ownerUserID); len(forwarded) != 1 {
			t.Fatalf("expected private forward without app, got %v", forwarded)
		}
	})

	t.Run("persistence failure returns retryable error", func(t *testing.T) {
		hm := &stubHandoffMessages{err: errors.New("sqlite busy")}
		rig := newAccessRig(t, accessOpts{
			allowed: []string{strconv.Itoa(allowedUserID)},
			settings: access.Settings{
				Handoffs:        &fakeHandoffs{state: access.HandoffStateOpen},
				HandoffMessages: hm,
			},
		})
		rig.adapter.sink = rig.sink
		u := privateText(22, allowedUserID, "Must not lose")
		if err := rig.adapter.handleUpdate(t.Context(), &u); err == nil {
			t.Fatal("expected error when handoff message persistence fails")
		}
	})
}

func TestTelegramBotDisclosureAndOncePerDayStopAwayNotice(t *testing.T) {
	botGate := &stubBotGate{
		admitRes: access.BotAdmitResult{
			Outcome:              access.BotOutcomeAllowed,
			DisclosureText:       "I am an automated assistant.",
			BudgetScopeKey:       "bot:main:2026-12-27",
			BudgetScopeCapMicros: 2_000_000,
		},
	}
	def := auraagent.Definition{
		ID:       testPersona,
		Name:     "Sales",
		Audience: auraagent.AudiencePublic,
		Bot:      &auraagent.PersonaBot{},
	}
	rig := newAccessRig(t, accessOpts{
		definition: def,
		public:     true,
		settings: access.Settings{
			Bots: botGate,
		},
	})
	rig.run(t, privateText(30, publicUserID, "hi"))
	replies := sentTo(rig.h.api, publicUserID)
	if !slices.Equal(replies, []string{"I am an automated assistant."}) {
		t.Fatalf("disclosure notices = %v", replies)
	}
	accepted := rig.sink.accepted()
	if len(accepted) != 1 || accepted[0].BudgetScopeKey != "bot:main:2026-12-27" || accepted[0].BudgetScopeCapMicros != 2_000_000 {
		t.Fatalf("accepted = %+v", accepted)
	}

	rig.adapter.haltGate = stubHaltGate{halted: true}
	botGate.admitRes.DisclosureText = ""
	admitBeforeHalt := len(botGate.admitReqs)
	rig.run(t, privateText(31, publicUserID, "hello while stopped"), privateText(32, publicUserID, "still stopped"))
	afterStop := sentTo(rig.h.api, publicUserID)
	if len(afterStop) != 2 {
		t.Fatalf("expected 1 disclosure + 1 once-per-day away reply, got %d: %v", len(afterStop), afterStop)
	}
	if len(botGate.admitReqs) != admitBeforeHalt {
		t.Fatalf("halted messages consumed bot admission quota: before=%d after=%d", admitBeforeHalt, len(botGate.admitReqs))
	}
}

func TestTelegramCoalesceFlushChecksHandoffHaltAndLimit(t *testing.T) {
	def := auraagent.Definition{
		ID:       testPersona,
		Name:     "Sales",
		Audience: auraagent.AudiencePublic,
		Bot:      &auraagent.PersonaBot{},
	}
	replyRef, err := json.Marshal(replyReference{ChatID: publicUserID, MessageID: 55, ChatType: "private", FromID: publicUserID})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	makeEnv := func() *runtimeingress.IngressEnvelope {
		return &runtimeingress.IngressEnvelope{
			Source:         "telegram:shop",
			AgentID:        testPersona,
			ExternalID:     "55",
			PrincipalID:    "telegram:777",
			PrincipalClass: string(principal.ClassPublic),
			ConversationID: testPersona + "/telegram:shop/chat:777",
			ReplyContext:   replyRef,
		}
	}

	t.Run("persists coalesced message when handoff opens before flush", func(t *testing.T) {
		hm := &stubHandoffMessages{hasApp: true}
		rig := newAccessRig(t, accessOpts{
			definition: def,
			public:     true,
			settings: access.Settings{
				Handoffs:        &fakeHandoffs{state: access.HandoffStateOpen},
				HandoffMessages: hm,
				Bots:            &stubBotGate{admitRes: access.BotAdmitResult{Outcome: access.BotOutcomeAllowed}},
			},
		})
		rig.adapter.sink = rig.sink
		rig.adapter.flushCoalescedBotMessage("k", makeEnv(), "part1\npart2")
		if len(hm.msgs) != 1 || hm.msgs[0].Text != "part1\npart2" {
			t.Fatalf("handoff messages = %+v", hm.msgs)
		}
		if len(rig.sink.accepted()) != 0 {
			t.Fatalf("sink accepted %d turns while handoff open", len(rig.sink.accepted()))
		}
	})

	t.Run("sends away notice and skips admit when halted before flush", func(t *testing.T) {
		botGate := &stubBotGate{admitRes: access.BotAdmitResult{Outcome: access.BotOutcomeAllowed}}
		rig := newAccessRig(t, accessOpts{
			definition: def,
			public:     true,
			settings:   access.Settings{Bots: botGate},
		})
		rig.adapter.sink = rig.sink
		rig.adapter.haltGate = stubHaltGate{halted: true}
		rig.adapter.flushCoalescedBotMessage("k", makeEnv(), "coalesced while halted")
		if len(botGate.admitReqs) != 0 || len(rig.sink.accepted()) != 0 {
			t.Fatalf("halted flush admitted=%d accepted=%d", len(botGate.admitReqs), len(rig.sink.accepted()))
		}
		if replies := sentTo(rig.h.api, publicUserID); len(replies) != 1 {
			t.Fatalf("halted flush replies = %v, want 1 away notice", replies)
		}
	})

	t.Run("posts daily limit notice on flush", func(t *testing.T) {
		botGate := &stubBotGate{admitRes: access.BotAdmitResult{Outcome: access.BotOutcomeDailyLimit, ReplyText: "Daily limit reached."}}
		rig := newAccessRig(t, accessOpts{
			definition: def,
			public:     true,
			settings:   access.Settings{Bots: botGate},
		})
		rig.adapter.sink = rig.sink
		rig.adapter.flushCoalescedBotMessage("k", makeEnv(), "coalesced over limit")
		if replies := sentTo(rig.h.api, publicUserID); !slices.Equal(replies, []string{"Daily limit reached."}) {
			t.Fatalf("daily limit flush replies = %v", replies)
		}
	})
}

type servingStubRouter struct {
	def     auraagent.Definition
	serving auraagent.Definition
	verID   string
}

func (r servingStubRouter) Resolve(*auraagent.RouteScope) (auraagent.RouteMatch, bool) {
	return auraagent.RouteMatch{Persona: r.def.ID}, true
}

func (r servingStubRouter) Persona(id string) (auraagent.Definition, bool) {
	return r.def, id == r.def.ID
}

func (r servingStubRouter) PersonaForClass(_ context.Context, id string, _ principal.Class) (def auraagent.Definition, versionID string, ok bool, err error) {
	return r.serving, r.verID, id == r.serving.ID, nil
}

func (r servingStubRouter) ServesPublic(string, string) bool {
	return r.serving.Audience == auraagent.AudiencePublic
}

func (r servingStubRouter) ServesPersona(_, _, persona string) bool {
	return persona == r.def.ID
}

func TestTelegramDisabledServingBotDropsWithAwayNoticeAndBlocksPairing(t *testing.T) {
	disabledDef := auraagent.Definition{
		ID:       testPersona,
		Name:     "Sales",
		Enabled:  false,
		Audience: auraagent.AudiencePublic,
		Bot:      &auraagent.PersonaBot{},
		Messages: map[string]string{auraagent.MessageUnavailable: "Shop bot is switched off."},
	}
	botGate := &stubBotGate{
		admitRes: access.BotAdmitResult{Outcome: access.BotOutcomeAllowed, DisclosureText: "Should not send"},
	}
	rig := newAccessRig(t, accessOpts{
		definition: disabledDef,
		public:     true,
		settings:   access.Settings{Bots: botGate},
	})
	rig.adapter.router = servingStubRouter{def: disabledDef, serving: disabledDef, verID: "bv_1"}
	rig.run(t, privateText(41, publicUserID, "hello 1"), privateText(42, publicUserID, "hello 2"))

	if len(rig.sink.accepted()) != 0 {
		t.Fatalf("disabled bot must not accept turns, got %d", len(rig.sink.accepted()))
	}
	if len(botGate.admitReqs) != 0 {
		t.Fatalf("disabled bot must not record bot_person or bot_day, got %d admit calls", len(botGate.admitReqs))
	}
	replies := sentTo(rig.h.api, publicUserID)
	if !slices.Equal(replies, []string{"Shop bot is switched off."}) {
		t.Fatalf("expected exactly one away notice per day, got %v", replies)
	}

	pairing := &stubDetailedPairing{result: access.PairingResult{Outcome: access.PairingOutcomeIssued, Code: "123456"}}
	livePublicDef := auraagent.Definition{
		ID:       testPersona,
		Name:     "Sales",
		Enabled:  true,
		Audience: auraagent.AudiencePublic,
		Bot:      &auraagent.PersonaBot{},
	}
	tightenedPairingDef := auraagent.Definition{
		ID:       testPersona,
		Name:     "Sales",
		Enabled:  true,
		Audience: auraagent.AudienceTrusted,
		Pairing:  true,
		Bot:      &auraagent.PersonaBot{},
	}
	rigPair := newAccessRig(t, accessOpts{
		definition: livePublicDef,
		settings:   access.Settings{Pairing: pairing, Bots: &stubBotGate{}},
	})
	rigPair.adapter.router = servingStubRouter{def: livePublicDef, serving: tightenedPairingDef, verID: "bv_1"}
	rigPair.run(t, privateText(43, publicUserID, "let me in"))
	if len(pairing.inputs) != 1 {
		t.Fatalf("expected serving-version pairing rule to issue request, got %d", len(pairing.inputs))
	}

	disabledPairingDef := tightenedPairingDef
	disabledPairingDef.Enabled = false
	pairOffStub := &stubDetailedPairing{result: access.PairingResult{Outcome: access.PairingOutcomeIssued}}
	rigPairOff := newAccessRig(t, accessOpts{
		definition: livePublicDef,
		settings:   access.Settings{Pairing: pairOffStub, Bots: &stubBotGate{}},
	})
	rigPairOff.adapter.router = servingStubRouter{def: livePublicDef, serving: disabledPairingDef, verID: "bv_1"}
	rigPairOff.run(t, privateText(44, publicUserID, "pair while off"))
	if len(pairOffStub.inputs) != 0 {
		t.Fatalf("disabled bot must not issue pairing requests")
	}
}
