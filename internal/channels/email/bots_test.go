package email

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/channels/kit/access"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
)

type stubEmailHandoffMessages struct {
	mu   sync.Mutex
	msgs []access.HandoffVisitorMessage
	err  error
}

func (s *stubEmailHandoffMessages) RecordVisitorMessage(_ context.Context, msg *access.HandoffVisitorMessage) (recorded, hasApp bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false, true, s.err
	}
	s.msgs = append(s.msgs, *msg)
	return true, true, nil
}

type stubEmailBotGate struct {
	mu      sync.Mutex
	blocked map[string]bool
}

func (g *stubEmailBotGate) IsBlocked(_ context.Context, botID, principalID string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.blocked[botID+"|"+principalID], nil
}

func (g *stubEmailBotGate) AdmitMessage(context.Context, *access.BotAdmitRequest) (access.BotAdmitResult, error) {
	return access.BotAdmitResult{
		Outcome:              access.BotOutcomeAllowed,
		BudgetScopeKey:       "bot:support:2026-12-27",
		BudgetScopeCapMicros: 2_000_000,
	}, nil
}

func (g *stubEmailBotGate) CheckPaceOnly(context.Context, string, string, int) (access.BotAdmitResult, error) {
	return access.BotAdmitResult{Outcome: access.BotOutcomeAllowed}, nil
}

func (g *stubEmailBotGate) EffectiveSpendCap(_ context.Context, botID string, baseSpendMicros int64) (scopeKey string, capMicros int64, err error) {
	return "bot:" + botID + ":2026-12-27", baseSpendMicros, nil
}

func (g *stubEmailBotGate) HandleAwayNotice(_ context.Context, _, _, awayText string) (string, error) {
	return awayText, nil
}

func TestEmailOpenHandoffPersistsVisitorMessageAtomically(t *testing.T) {
	t.Run("persists visitor email during open handoff", func(t *testing.T) {
		hm := &stubEmailHandoffMessages{}
		h := newHarness(t, harnessOptions{
			audience: auraagent.AudiencePublic,
			handoffs: loggedHandoffs{log: &gateLog{}, state: access.HandoffStateOpen},
		})
		h.adapter.access.HandoffMessages = hm
		h.start()
		h.deliver(mailSpec{from: strangerAddr, messageID: "hm1@example.com", subject: "Order status", body: "Where is my parcel?"}.raw())
		h.wantTurns(0)
		h.wantDrops(string(dropHandoffHeld))
		if len(hm.msgs) != 1 || hm.msgs[0].Channel != principal.ChannelEmail || !strings.Contains(hm.msgs[0].Text, "Where is my parcel?") {
			t.Fatalf("persisted handoff emails = %+v", hm.msgs)
		}
	})

	t.Run("fails retryably when persistence fails", func(t *testing.T) {
		hm := &stubEmailHandoffMessages{err: errors.New("disk error")}
		h := newHarness(t, harnessOptions{
			audience: auraagent.AudiencePublic,
			handoffs: loggedHandoffs{log: &gateLog{}, state: access.HandoffStateOpen},
		})
		h.adapter.access.HandoffMessages = hm
		raw := mailSpec{from: strangerAddr, messageID: "hm2@example.com", subject: "Urgent", body: "Do not drop me"}.raw()
		uid := h.mailbox.add(raw)
		sess, err := h.adapter.connector.Connect(t.Context())
		if err != nil {
			t.Fatalf("Connect: %v", err)
		}
		defer func() { _ = sess.Close() }()
		if err := h.adapter.ingest(t.Context(), sess, MessageInfo{UID: uid, Size: int64(len(raw))}); err == nil {
			t.Fatal("expected error when handoff persistence fails")
		}
	})
}

type previewRouter struct {
	def auraagent.Definition
}

func (r previewRouter) Resolve(*auraagent.RouteScope) (auraagent.RouteMatch, bool) {
	return auraagent.RouteMatch{Persona: r.def.ID}, true
}

func (r previewRouter) Persona(id string) (auraagent.Definition, bool) {
	return r.def, id == r.def.ID
}

func (r previewRouter) ServesPublic(string, string) bool { return true }

func TestEmailBlockedAndOwnerAsVisitor(t *testing.T) {
	botGate := &stubEmailBotGate{
		blocked: map[string]bool{"support|email:" + strangerAddr: true},
	}
	h := newHarness(t, harnessOptions{
		audience: auraagent.AudiencePublic,
	})
	h.adapter.access.Bots = botGate
	h.adapter.router = previewRouter{
		def: auraagent.Definition{
			ID:       "support",
			Audience: auraagent.AudiencePublic,
			Bot:      &auraagent.PersonaBot{OwnerAsVisitor: true},
		},
	}
	h.start()

	h.deliver(mailSpec{from: strangerAddr, messageID: "blk1@example.com", body: "blocked hello"}.raw())
	h.wantTurns(0)
	h.wantDrops(string(dropBlocked))

	h.deliver(mailSpec{from: ownerAddress, messageID: "own1@example.com", body: "owner preview email"}.raw())
	h.wantTurns(1)
	envelopes := h.sink.all()
	if envelopes[0].PrincipalID != principal.BotOwnerPreviewID("support") || envelopes[0].PrincipalClass != string(principal.ClassPublic) {
		t.Fatalf("owner preview envelope = (%q, %q)", envelopes[0].PrincipalID, envelopes[0].PrincipalClass)
	}
}
