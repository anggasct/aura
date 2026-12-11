package app

import (
	"context"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type spyClarificationAdapter struct {
	name         string
	openCount    int
	siblingCount int
}

func (s *spyClarificationAdapter) ChannelName() string { return s.name }
func (s *spyClarificationAdapter) SetClarification(durable.ClarificationStore, durable.ClarificationResolver) {
}
func (s *spyClarificationAdapter) OpenPrompt(context.Context, *durable.PendingClarification) (deliveryChannel, deliveryMessageID string, err error) {
	s.openCount++
	return s.name, "msg-primary-1", nil
}
func (s *spyClarificationAdapter) EditPrompt(context.Context, *durable.PendingClarification) error {
	return nil
}
func (s *spyClarificationAdapter) ClosePrompt(context.Context, *durable.PendingClarification) error {
	return nil
}
func (s *spyClarificationAdapter) OpenSiblingPrompt(_ context.Context, rec *durable.PendingClarification) (*durable.ClarificationDelivery, error) {
	s.siblingCount++
	return &durable.ClarificationDelivery{
		ID:          "sibling:" + s.name + ":" + rec.TokenID,
		TokenID:     rec.TokenID,
		Surface:     s.name,
		AccountName: "owner",
		OwnerActor:  principal.OwnerID,
		MessageID:   "msg-sibling-1",
		CreatedAt:   time.Now().UTC(),
	}, nil
}

func TestOriginScopedPromptFanoutPolicy(t *testing.T) {
	t.Parallel()
	for _, interactive := range []turn.Origin{
		"telegram:owner",
		"discord:owner",
		turn.OriginApp,
		"app:device-1",
	} {
		if shouldFanoutApprovalSiblings(interactive) {
			t.Fatalf("shouldFanoutApprovalSiblings(%q) = true, want false", interactive)
		}
	}
	for _, background := range []turn.Origin{
		turn.OriginSchedule,
		turn.OriginWorkflow,
		turn.OriginWebhook,
		turn.OriginHTTP,
		turn.OriginProactive,
		turn.OriginSelfImprove,
		"email:inbox",
	} {
		if !shouldFanoutApprovalSiblings(background) {
			t.Fatalf("shouldFanoutApprovalSiblings(%q) = false, want true", background)
		}
	}
}

func TestClarificationBridgeDoesNotFanoutAcrossInteractiveChatChannels(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema())
	now := time.Now().UTC().Truncate(time.Millisecond)
	sessID := "main/telegram:owner/chat:1"
	sessHTTP := "main/http/chat:2"
	for _, id := range []string{sessID, sessHTTP} {
		if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
			ID: id, OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("Create session %s: %v", id, err)
		}
	}
	ts := now.Format(time.RFC3339Nano)
	for _, key := range []string{"run-tg", "run-http"} {
		if _, err := db.ExecContext(t.Context(),
			`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES (?, 'turn', X'7B7D', 'running', ?, ?)`,
			key, ts, ts); err != nil {
			t.Fatalf("insert durable_run %s: %v", key, err)
		}
	}
	store := durablesqlite.NewClarificationStore(db)
	tg := &spyClarificationAdapter{name: "telegram:owner"}
	dc := &spyClarificationAdapter{name: "discord:owner"}
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sub := hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	defer sub.Close()

	bridge := &durableClarificationBridge{
		adapters: map[string]clarificationChannelAdapter{
			"telegram:owner": tg,
			"discord:owner":  dc,
		},
		store:      store,
		appEnabled: true,
		hub:        hub,
	}

	tgRec := &durable.PendingClarification{
		TokenID:          "tok-tg-1",
		ClarificationID:  "run-tg:clrf-1",
		RunKey:           "run-tg",
		SignalName:       "clrf-1",
		SessionID:        sessID,
		TurnID:           "turn-tg-1",
		PersonaID:        "main",
		Channel:          durable.ClarificationChannelTelegram,
		AccountName:      "owner",
		OwnerActor:       "1065778107",
		QuestionsJSON:    `[{"id":"q1","prompt":"pick"}]`,
		DraftAnswersJSON: `{}`,
		State:            durable.ClarificationStateOpening,
		CreatedAt:        now,
		ExpiresAt:        now.Add(15 * time.Minute),
	}
	if err := store.Create(t.Context(), tgRec); err != nil {
		t.Fatalf("Create tg: %v", err)
	}
	if _, _, err := bridge.OpenPrompt(t.Context(), tgRec); err != nil {
		t.Fatalf("OpenPrompt tg: %v", err)
	}
	if tg.openCount != 1 {
		t.Fatalf("telegram openCount = %d, want 1", tg.openCount)
	}
	if dc.siblingCount != 0 {
		t.Fatalf("discord siblingCount = %d for telegram chat clarification, want 0", dc.siblingCount)
	}

	httpRec := &durable.PendingClarification{
		TokenID:          "tok-http-1",
		ClarificationID:  "run-http:clrf-1",
		RunKey:           "run-http",
		SignalName:       "clrf-1",
		SessionID:        sessHTTP,
		TurnID:           "turn-http-1",
		PersonaID:        "main",
		Channel:          durable.ClarificationChannelHTTP,
		AccountName:      "http",
		OwnerActor:       principal.OwnerID,
		QuestionsJSON:    `[{"id":"q1","prompt":"pick"}]`,
		DraftAnswersJSON: `{}`,
		State:            durable.ClarificationStateOpening,
		CreatedAt:        now,
		ExpiresAt:        now.Add(15 * time.Minute),
	}
	if err := store.Create(t.Context(), httpRec); err != nil {
		t.Fatalf("Create http: %v", err)
	}
	bridge.fanoutClarificationOpened(t.Context(), httpRec, "")
	if tg.siblingCount != 1 || dc.siblingCount != 1 {
		t.Fatalf("non-chat clarification sibling fanout = (tg=%d, dc=%d), want (1, 1)", tg.siblingCount, dc.siblingCount)
	}
}
