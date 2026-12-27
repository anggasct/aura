package discord

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/channels/kit/access"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type stubDiscordBotGate struct {
	mu      sync.Mutex
	blocked map[string]bool
	reqs    []access.BotAdmitRequest
}

func (g *stubDiscordBotGate) IsBlocked(_ context.Context, botID, principalID string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.blocked[botID+"|"+principalID], nil
}

func (g *stubDiscordBotGate) AdmitMessage(_ context.Context, req *access.BotAdmitRequest) (access.BotAdmitResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reqs = append(g.reqs, *req)
	return access.BotAdmitResult{
		Outcome:              access.BotOutcomeAllowed,
		BudgetScopeKey:       "bot:" + req.BotID + ":2026-12-27",
		BudgetScopeCapMicros: 2_000_000,
	}, nil
}

func (g *stubDiscordBotGate) CheckPaceOnly(context.Context, string, string, int) (access.BotAdmitResult, error) {
	return access.BotAdmitResult{Outcome: access.BotOutcomeAllowed}, nil
}

func (g *stubDiscordBotGate) EffectiveSpendCap(_ context.Context, botID string, baseSpendMicros int64) (scopeKey string, capMicros int64, err error) {
	return "bot:" + botID + ":2026-12-27", baseSpendMicros, nil
}

func (g *stubDiscordBotGate) HandleAwayNotice(_ context.Context, _, _, awayText string) (string, error) {
	return awayText, nil
}

type stubDiscordHandoffMessages struct {
	mu     sync.Mutex
	msgs   []access.HandoffVisitorMessage
	hasApp bool
	err    error
}

func (s *stubDiscordHandoffMessages) RecordVisitorMessage(_ context.Context, msg *access.HandoffVisitorMessage) (recorded, hasApp bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false, s.hasApp, s.err
	}
	s.msgs = append(s.msgs, *msg)
	return true, s.hasApp, nil
}

func TestDiscordOwnerAsVisitorDisplayNameAndHandoffPersistence(t *testing.T) {
	personas := []auraagent.Persona{
		{
			ID:           "lobby",
			Name:         "Lobby",
			Description:  "Lobby bot",
			Instructions: "Help visitors.",
			Audience:     auraagent.AudiencePublic,
			Bot:          &auraagent.PersonaBot{OwnerAsVisitor: true},
		},
	}
	botGate := &stubDiscordBotGate{
		blocked: map[string]bool{"lobby|discord:999": true},
	}
	hm := &stubDiscordHandoffMessages{hasApp: true}
	stub := newApprovalStub(t)
	adapter, sink, observer := newAccessAdapter(t, "lobby", []string{"discord:777"}, personas)
	settings := observer.settings()
	settings.Bots = botGate
	adapter.access = settings
	adapter.restBase = stub.srv.URL

	ownerMsg := textMessage("m1", "4400", "", "777", "owner preview", nil)
	ownerMsg.Author.GlobalName = "Owner Global"
	ownerMsg.Author.Username = "owner_u"
	if ok, err := adapter.admit(t.Context(), ownerMsg); err != nil || !ok {
		t.Fatalf("admit owner preview = (%v, %v)", ok, err)
	}
	env := routedEnvelope(t, sink, "message:m1")
	if env.PrincipalID != principal.BotOwnerPreviewID("lobby") || env.PrincipalClass != string(principal.ClassPublic) || !strings.Contains(env.ConversationID, "/preview:") {
		t.Fatalf("owner preview envelope = %+v", env)
	}
	if len(botGate.reqs) != 1 || botGate.reqs[0].DisplayName != "Owner Global" || botGate.reqs[0].Username != "owner_u" {
		t.Fatalf("bot admit reqs = %+v", botGate.reqs)
	}

	blockedMsg := textMessage("m2", "4401", "", "999", "blocked visitor", nil)
	if ok, err := adapter.admit(t.Context(), blockedMsg); err != nil || ok {
		t.Fatalf("blocked visitor admitted: (%v, %v)", ok, err)
	}

	adapter.access.Handoffs = &fakeHandoffGate{state: HandoffStateOpen}
	adapter.access.HandoffMessages = hm
	handoffMsg := textMessage("m3", "4402", "", "601", "save me during takeover", nil)
	handoffMsg.Author.GlobalName = "Rina"
	if ok, err := adapter.admit(t.Context(), handoffMsg); err != nil || !ok {
		t.Fatalf("handoff message admit = (%v, %v)", ok, err)
	}
	if len(hm.msgs) != 1 || hm.msgs[0].Text != "save me during takeover" || hm.msgs[0].DisplayName != "Rina" {
		t.Fatalf("persisted handoff messages = %+v", hm.msgs)
	}
	if forwarded := postContents(stub, "555"); len(forwarded) != 0 {
		t.Fatalf("unexpected owner DM forward when app connected: %v", forwarded)
	}

	hm.err = errors.New("db down")
	if _, err := adapter.admit(t.Context(), textMessage("m4", "4402", "", "601", "fail retryably", nil)); err == nil {
		t.Fatal("expected error when handoff persistence fails")
	}
}

func TestDiscordDisplayNameOrderAndPreviewThreadPrefix(t *testing.T) {
	msg := &messagePayload{
		ID:        "m10",
		ChannelID: "ch1",
		GuildID:   "g1",
		Author: userPayload{
			ID:         "123",
			GlobalName: "Global Preferred",
			Username:   "fallback_user",
		},
		Member: &memberPayload{Nick: "Guild Nick"},
	}
	displayName, username := discordSenderNames(msg)
	if displayName != "Global Preferred" || username != "fallback_user" {
		t.Fatalf("discordSenderNames = (%q, %q), want (Global Preferred, fallback_user)", displayName, username)
	}
	msg.Author.GlobalName = ""
	displayName, _ = discordSenderNames(msg)
	if displayName != "Guild Nick" {
		t.Fatalf("discordSenderNames fallback to nick = %q, want Guild Nick", displayName)
	}

	env := &runtimeingress.IngressEnvelope{ConversationID: "preview:channel:ch1"}
	if err := rewriteEnvelopeForThread(env, msg, "th99", "ch1"); err != nil {
		t.Fatalf("rewriteEnvelopeForThread: %v", err)
	}
	if env.ConversationID != "preview:thread:th99" {
		t.Fatalf("ConversationID = %q, want preview:thread:th99", env.ConversationID)
	}
}
