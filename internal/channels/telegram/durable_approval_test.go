package telegram

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type telegramCloserFunc func(ctx context.Context, card *durable.ApprovalCard) error

func (f telegramCloserFunc) CloseCard(ctx context.Context, card *durable.ApprovalCard) error {
	return f(ctx, card)
}

func TestTelegramDurableApprovalSurvivesRestartAndHandlesDoubleClick(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)
	dbPath := filepath.Join(t.TempDir(), "telegram-appr.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema())
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	rt, err := durablesqlite.New(&durablesqlite.Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		Clock:        clock,
		PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.DeclareHandlers("turn")
	if _, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-t1", Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("rt.Start: %v", err)
	}

	store := durablesqlite.NewApprovalCardStore(db)
	rig := newApprovalRig(t, accessOpts{})
	rig.adapter.SetDurableApproval(store, nil)

	tokenID, err := approval.NewDurableTokenID()
	if err != nil {
		t.Fatalf("NewDurableTokenID: %v", err)
	}
	digest := strings.Repeat("b", 64)
	replyCtx, err := json.Marshal(replyReference{ChatID: ownerUserID, FromID: ownerUserID})
	if err != nil {
		t.Fatalf("marshal replyCtx: %v", err)
	}
	card, err := rig.adapter.OpenDurableApprovalCard(t.Context(), &toolbroker.DurableApprovalOpenRequest{
		ApprovalID:     durable.FormatApprovalAddr("turn-t1", "appr-call-1-0"),
		RunKey:         "turn-t1",
		SignalName:     "appr-call-1-0",
		RequesterClass: principal.ClassOwner,
		AgentID:        testPersona,
		Origin:         turn.Origin("telegram:" + rig.adapter.AccountName()),
		ReplyContext:   replyCtx,
		OpenedAt:       now,
		ExpiresAt:      now.Add(30 * time.Minute),
		Prompt: &toolbroker.ApprovalPrompt{
			ToolName:        "exec",
			ToolVersion:     "v1",
			SessionID:       "tg:owner",
			TurnID:          "turn-t1",
			PrincipalID:     principal.OwnerID,
			Arguments:       `{"command":"ls"}`,
			ArgumentsDigest: digest,
			ReasonCode:      "require_approval",
		},
	}, tokenID)
	if err != nil {
		t.Fatalf("OpenDurableApprovalCard: %v", err)
	}
	if card.State != durable.ApprovalCardStatePending || card.DeliveryMessageID == "" {
		t.Fatalf("opened card = %+v, want pending with delivery_message_id", card)
	}

	restarted := newApprovalRig(t, accessOpts{})
	resolver := durablesqlite.NewApprovalResolver(db, rt, clock, nil, nil, telegramCloserFunc(restarted.adapter.CloseDurableApprovalCard))
	restarted.adapter.SetDurableApproval(store, resolver)

	msgID, err := strconv.ParseInt(card.DeliveryMessageID, 10, 64)
	if err != nil {
		t.Fatalf("parse DeliveryMessageID: %v", err)
	}

	restarted.adapter.handleCallback(t.Context(), &callbackQuery{
		ID:      "cb-intruder",
		From:    &user{ID: requesterID},
		Message: &message{MessageID: msgID, Chat: chat{ID: ownerUserID, Type: chatTypePrivate}},
		Data:    approval.DurableCallbackData(tokenID, approval.ActionApprove),
	})
	afterIntruder, _, _ := store.GetCardByToken(t.Context(), tokenID)
	if afterIntruder.State != durable.ApprovalCardStatePending {
		t.Fatalf("intruder mutated card: %+v", afterIntruder)
	}

	restarted.adapter.handleCallback(t.Context(), &callbackQuery{
		ID:      "cb-approve",
		From:    &user{ID: ownerUserID},
		Message: &message{MessageID: msgID, Chat: chat{ID: ownerUserID, Type: chatTypePrivate}},
		Data:    approval.DurableCallbackData(tokenID, approval.ActionApprove),
	})
	afterApprove, _, _ := store.GetCardByToken(t.Context(), tokenID)
	if afterApprove.State != durable.ApprovalCardStateResolved || afterApprove.Decision != durable.ApprovalDecisionApproved || !afterApprove.DeliveryClosed {
		t.Fatalf("afterApprove = %+v, want resolved/approved/delivery_closed=true", afterApprove)
	}

	restarted.adapter.handleCallback(t.Context(), &callbackQuery{
		ID:      "cb-double",
		From:    &user{ID: ownerUserID},
		Message: &message{MessageID: msgID, Chat: chat{ID: ownerUserID, Type: chatTypePrivate}},
		Data:    approval.DurableCallbackData(tokenID, approval.ActionApprove),
	})
}
