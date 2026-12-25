package discord

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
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

type discordCloserFunc func(ctx context.Context, card *durable.ApprovalCard) error

func (f discordCloserFunc) CloseCard(ctx context.Context, card *durable.ApprovalCard) error {
	return f(ctx, card)
}

func TestDiscordDurableApprovalSurvivesRestartAndHandlesFullViewAndDoubleClick(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)
	dbPath := filepath.Join(t.TempDir(), "discord-appr.db")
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
	if _, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-d1", Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("rt.Start: %v", err)
	}

	store := durablesqlite.NewApprovalCardStore(db)
	stub := newApprovalStub(t)
	opener := newApprovalAdapter(t, stub, nil)
	opener.now = clock.Now
	opener.targetsMu.Lock()
	clear(opener.targets)
	opener.targetsMu.Unlock()
	opener.SetDurableApproval(store, nil)

	tokenID, err := approval.NewDurableTokenID()
	if err != nil {
		t.Fatalf("NewDurableTokenID: %v", err)
	}
	digest := strings.Repeat("a", 64)
	replyCtx, err := json.Marshal(replyReference{ChannelID: "333", GuildID: "222", AuthorID: "111"})
	if err != nil {
		t.Fatalf("marshal replyCtx: %v", err)
	}
	card, err := opener.OpenDurableApprovalCard(t.Context(), &toolbroker.DurableApprovalOpenRequest{
		ApprovalID:     durable.FormatApprovalAddr("turn-d1", "appr-call-1-0"),
		RunKey:         "turn-d1",
		SignalName:     "appr-call-1-0",
		RequesterClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.Origin("discord:" + opener.AccountName()),
		ReplyContext:   replyCtx,
		OpenedAt:       now,
		ExpiresAt:      now.Add(30 * time.Minute),
		Prompt: &toolbroker.ApprovalPrompt{
			ToolName:         "write_file",
			ToolVersion:      "v1",
			SessionID:        "channel:333",
			TurnID:           "turn-d1",
			PrincipalID:      principal.OwnerID,
			Arguments:        "write summary",
			ArgumentsDigest:  digest,
			FullArguments:    "full file body content",
			FullViewRequired: true,
			ReasonCode:       "require_approval",
		},
	}, tokenID)
	if err != nil {
		t.Fatalf("OpenDurableApprovalCard: %v", err)
	}
	if card.State != durable.ApprovalCardStatePending || card.DeliveryMessageID == "" {
		t.Fatalf("opened card = %+v, want pending with delivery_message_id", card)
	}

	restarted := newApprovalAdapter(t, stub, nil)
	restarted.now = clock.Now
	restarted.targetsMu.Lock()
	clear(restarted.targets)
	restarted.targetsMu.Unlock()
	resolver := durablesqlite.NewApprovalResolver(db, rt, clock, nil, nil, discordCloserFunc(restarted.CloseDurableApprovalCard))
	restarted.SetDurableApproval(store, resolver)

	restarted.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-intruder",
		Token:     "tok-intruder",
		Type:      interactionMessageComponent,
		GuildID:   "222",
		ChannelID: "333",
		User:      &userPayload{ID: "999"},
		Message:   &interactionMessageRef{ID: card.DeliveryMessageID},
		Data:      interactionData{CustomID: approval.DurableCallbackData(tokenID, approval.ActionApprove)},
	})
	afterIntruder, found, err := store.GetCardByToken(t.Context(), tokenID)
	if err != nil || !found || afterIntruder.State != durable.ApprovalCardStatePending {
		t.Fatalf("intruder mutated card: found=%v err=%v card=%+v", found, err, afterIntruder)
	}

	restarted.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-view",
		Token:     "tok-view",
		Type:      interactionMessageComponent,
		GuildID:   "222",
		ChannelID: "333",
		User:      &userPayload{ID: "111"},
		Message:   &interactionMessageRef{ID: card.DeliveryMessageID},
		Data:      interactionData{CustomID: approval.DurableCallbackData(tokenID, approval.ActionFullView)},
	})
	afterView, _, _ := store.GetCardByToken(t.Context(), tokenID)
	if afterView.State != durable.ApprovalCardStatePending {
		t.Fatalf("full view consumed card: state=%q", afterView.State)
	}

	restarted.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-approve",
		Token:     "tok-approve",
		Type:      interactionMessageComponent,
		GuildID:   "222",
		ChannelID: "333",
		User:      &userPayload{ID: "111"},
		Message:   &interactionMessageRef{ID: card.DeliveryMessageID},
		Data:      interactionData{CustomID: approval.DurableCallbackData(tokenID, approval.ActionApprove)},
	})
	afterApprove, _, _ := store.GetCardByToken(t.Context(), tokenID)
	if afterApprove.State != durable.ApprovalCardStateResolved || afterApprove.Decision != durable.ApprovalDecisionApproved || !afterApprove.DeliveryClosed || afterApprove.FullArgumentsText != nil {
		t.Fatalf("afterApprove = %+v, want resolved/approved/delivery_closed=true/full_args=nil", afterApprove)
	}
	wantScrubbed := durable.ScrubbedApprovalCardText(afterApprove.ToolName, afterApprove.ToolVersion, durable.ApprovalCardStateResolved, durable.ApprovalDecisionApproved, afterApprove.ArgumentsDigest, afterApprove.PreviewDigest)
	if afterApprove.CardText != wantScrubbed || afterApprove.CardEntitiesJSON != "" || strings.Contains(afterApprove.CardText, "write summary") {
		t.Fatalf("afterApprove card_text not scrubbed: text=%q entities=%q want=%q", afterApprove.CardText, afterApprove.CardEntitiesJSON, wantScrubbed)
	}
	_, _, patchesBeforeDouble := stub.counts()
	if patchesBeforeDouble != 1 {
		t.Fatalf("patches after first approve = %d, want 1", patchesBeforeDouble)
	}

	restarted.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-double",
		Token:     "tok-double",
		Type:      interactionMessageComponent,
		GuildID:   "222",
		ChannelID: "333",
		User:      &userPayload{ID: "111"},
		Message:   &interactionMessageRef{ID: card.DeliveryMessageID},
		Data:      interactionData{CustomID: approval.DurableCallbackData(tokenID, approval.ActionApprove)},
	})
	posts, callbacks, patches := stub.counts()
	if posts != 1 || callbacks < 4 || patches != 1 {
		t.Fatalf("stub counts = (posts=%d, callbacks=%d, patches=%d), want posts=1, callbacks>=4, patches=1", posts, callbacks, patches)
	}
}

func TestDiscordSiblingPairingApprovalCardRendersMatchNumberAbilitiesAndRole(t *testing.T) {
	stub := newApprovalStub(t)
	adapter, _ := newHTTPOwnerAdapter(t, stub, []string{"discord:777"}, accessPersonas())

	payload := appdevice.PairingApprovalPayload{
		CodeID:      "code5678",
		DeviceName:  "Workstation",
		Platform:    appdevice.PlatformLinux,
		Role:        appdevice.RoleStandalone,
		RoleLabel:   appdevice.DescribePairingRole(appdevice.RoleStandalone, true),
		MatchNumber: "83",
		Via:         appdevice.PairingViaLocal,
		Abilities:   appdevice.DescribeCapabilities([]string{appdevice.CapabilityNodes}),
		Mesh: &appdevice.PairingApprovalMesh{
			NodeID:       "node-ws-1",
			MeshRole:     appdevice.MeshRoleStandby,
			SigAlg:       "ed25519",
			SigKeyPrefix: "abcdef0123456789",
			KEMAlg:       "x25519",
			KEMKeyPrefix: "0123456789abcdef",
			LeaderNotice: "Single-leader fencing remains active for cron and bots.",
		},
	}
	card := &durable.ApprovalCard{
		TokenID:   "aprpair_discord_test_01",
		Kind:      durable.ApprovalKindPairing,
		ToolName:  "devices.pair",
		PersonaID: "main",
		CardText:  appdevice.FormatPairingApprovalCardText(&payload),
	}
	del, err := adapter.OpenSiblingApprovalCard(t.Context(), card)
	if err != nil || del == nil {
		t.Fatalf("OpenSiblingApprovalCard: del=%+v err=%v", del, err)
	}
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.posts) != 1 {
		t.Fatalf("discord posts = %d, want 1", len(stub.posts))
	}
	content, _ := stub.posts[0].body["content"].(string)
	for _, want := range []string{
		"Connect this computer to your Aura?",
		"Workstation (linux)",
		"Match number: 83",
		"Standalone Aura computer (standby sync)",
		"Use Screen control and phone sensors, only after you turn them on",
		"node-ws-1",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("Discord pairing card missing %q:\n%s", want, content)
		}
	}
}
