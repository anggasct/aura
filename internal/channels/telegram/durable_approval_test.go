package telegram

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/appdevice"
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
	restarted.adapter.now = clock.Now
	var editCalls atomic.Int32
	baseTransport := restarted.adapter.bot.http.Transport
	restarted.adapter.bot.http = &http.Client{
		Transport: inProcessTransport{
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/editMessageText") || strings.HasSuffix(r.URL.Path, "/editMessageCaption") {
					editCalls.Add(1)
				}
				resp, err := baseTransport.RoundTrip(r)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				defer func() { _ = resp.Body.Close() }()
				for k, vals := range resp.Header {
					for _, v := range vals {
						w.Header().Add(k, v)
					}
				}
				w.WriteHeader(resp.StatusCode)
				var buf [4096]byte
				for {
					n, rErr := resp.Body.Read(buf[:])
					if n > 0 {
						_, _ = w.Write(buf[:n])
					}
					if rErr != nil {
						break
					}
				}
			}),
		},
	}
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
	wantScrubbed := durable.ScrubbedApprovalCardText(afterApprove.ToolName, afterApprove.ToolVersion, durable.ApprovalCardStateResolved, durable.ApprovalDecisionApproved, afterApprove.ArgumentsDigest, afterApprove.PreviewDigest)
	if afterApprove.CardText != wantScrubbed || afterApprove.CardEntitiesJSON != "" || strings.Contains(afterApprove.CardText, `"command":"ls"`) {
		t.Fatalf("afterApprove card_text not scrubbed: text=%q entities=%q want=%q", afterApprove.CardText, afterApprove.CardEntitiesJSON, wantScrubbed)
	}
	if got := editCalls.Load(); got != 1 {
		t.Fatalf("edit calls after first approve = %d, want 1", got)
	}

	restarted.adapter.handleCallback(t.Context(), &callbackQuery{
		ID:      "cb-double",
		From:    &user{ID: ownerUserID},
		Message: &message{MessageID: msgID, Chat: chat{ID: ownerUserID, Type: chatTypePrivate}},
		Data:    approval.DurableCallbackData(tokenID, approval.ActionApprove),
	})
	if got := editCalls.Load(); got != 1 {
		t.Fatalf("edit calls after duplicate click on closed card = %d, want 1", got)
	}
}

func TestTelegramDurableFullViewRespectsClockExpiry(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)
	dbPath := filepath.Join(t.TempDir(), "telegram-fullview.db")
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
	if _, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-fv", Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("rt.Start: %v", err)
	}

	store := durablesqlite.NewApprovalCardStore(db)
	fullArgs := `{"command":"echo full-args"}`
	tokenID, err := approval.NewDurableTokenID()
	if err != nil {
		t.Fatalf("NewDurableTokenID: %v", err)
	}
	var sendDocCalls atomic.Int32
	rig := newApprovalRig(t, accessOpts{})
	rig.adapter.bot.http = &http.Client{
		Transport: inProcessTransport{
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(r.URL.Path, "/sendDocument") {
					sendDocCalls.Add(1)
					_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":77}}`))
					return
				}
				w.WriteHeader(http.StatusNotFound)
			}),
		},
	}
	rig.adapter.now = clock.Now
	rig.adapter.SetDurableApproval(store, nil)

	ownerActor := strconv.FormatInt(ownerUserID, 10)
	if err := store.CreateCard(t.Context(), &durable.ApprovalCard{
		TokenID:           tokenID,
		ApprovalID:        durable.FormatApprovalAddr("turn-fv", "appr-call-1-0"),
		RunKey:            "turn-fv",
		SignalName:        "appr-call-1-0",
		SessionID:         "tg:owner",
		TurnID:            "turn-fv",
		ToolName:          "exec",
		ToolVersion:       "v1",
		ArgumentsDigest:   strings.Repeat("c", 64),
		Requester:         principal.OwnerID,
		RequesterClass:    string(principal.ClassOwner),
		PersonaID:         testPersona,
		Channel:           durable.ApprovalChannelTelegram,
		AccountName:       rig.adapter.AccountName(),
		OwnerActor:        ownerActor,
		ScopeA:            ownerActor,
		ScopeB:            "42",
		DeliveryChannel:   ownerActor,
		DeliveryMessageID: "42",
		CardText:          "Run exec?",
		FullArgumentsText: &fullArgs,
		State:             durable.ApprovalCardStatePending,
		CreatedAt:         now,
		ExpiresAt:         now.Add(30 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard: %v", err)
	}

	dest := destination{chatID: ownerUserID}
	scope := [2]string{ownerActor, "42"}
	if ok, msg := rig.adapter.handleDurableFullViewCallback(t.Context(), tokenID, ownerActor, dest, scope); !ok || msg != "" {
		t.Fatalf("live full view = (%v, %q), want (true, \"\")", ok, msg)
	}
	if sendDocCalls.Load() != 1 {
		t.Fatalf("sendDocument calls after live full view = %d, want 1", sendDocCalls.Load())
	}

	clock.Advance(31 * time.Minute)
	if ok, msg := rig.adapter.handleDurableFullViewCallback(t.Context(), tokenID, ownerActor, dest, scope); ok || msg != "" {
		t.Fatalf("expired full view = (%v, %q), want (false, \"\")", ok, msg)
	}
	if sendDocCalls.Load() != 1 {
		t.Fatalf("sendDocument calls after expired full view = %d, want 1", sendDocCalls.Load())
	}
}

func TestTelegramSiblingPairingApprovalCardRendersMatchNumberAbilitiesAndRole(t *testing.T) {
	rig := newApprovalRig(t, accessOpts{})
	var sentText string
	baseTransport := rig.adapter.bot.http.Transport
	rig.adapter.bot.http = &http.Client{
		Transport: inProcessTransport{
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/sendMessage") {
					var req sendMessageRequest
					_ = json.NewDecoder(r.Body).Decode(&req)
					sentText = req.Text
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":77}}`))
					return
				}
				resp, err := baseTransport.RoundTrip(r)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				defer func() { _ = resp.Body.Close() }()
				w.WriteHeader(resp.StatusCode)
			}),
		},
	}

	payload := appdevice.PairingApprovalPayload{
		CodeID:      "code1234",
		DeviceName:  "Pixel 9",
		Platform:    appdevice.PlatformAndroid,
		Role:        appdevice.RoleCompanion,
		RoleLabel:   "Phone",
		MatchNumber: "47",
		Via:         appdevice.PairingViaRelay,
		Abilities:   appdevice.DescribeCapabilities([]string{appdevice.CapabilityChat, appdevice.CapabilityApprovals}),
	}
	card := &durable.ApprovalCard{
		TokenID:   "aprpair_telegram_test_01",
		Kind:      durable.ApprovalKindPairing,
		ToolName:  "devices.pair",
		PersonaID: testPersona,
		CardText:  appdevice.FormatPairingApprovalCardText(&payload),
	}
	del, err := rig.adapter.OpenSiblingApprovalCard(t.Context(), card)
	if err != nil || del == nil {
		t.Fatalf("OpenSiblingApprovalCard: del=%+v err=%v", del, err)
	}
	for _, want := range []string{"Is this your phone?", "Pixel 9 (android)", "Match number: 47", "Chat and see your history", "Answer questions and permissions"} {
		if !strings.Contains(sentText, want) {
			t.Errorf("Telegram pairing card missing %q:\n%s", want, sentText)
		}
	}
}
