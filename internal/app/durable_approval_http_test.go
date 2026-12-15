package app

import (
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestDurableApprovalBridgeHTTPOnlyReachabilityAndSecretScreening(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)
	dbPath := filepath.Join(t.TempDir(), "http-bridge.db")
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
	if _, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-http-1", Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("rt.Start: %v", err)
	}

	store := durablesqlite.NewApprovalCardStore(db)
	bridge := newDurableApprovalBridge(store, nil, nil, nil, nil, clock, slog.New(slog.DiscardHandler))
	if bridge.Reachable("sess-1", turn.Origin(principal.ChannelHTTP), nil, nil) {
		t.Fatal("Reachable = true when HTTP disabled and no messenger adapters, want false")
	}

	bridge.httpEnabled = true
	if !bridge.Reachable("sess-1", turn.Origin(principal.ChannelHTTP), nil, nil) {
		t.Fatal("Reachable = false when HTTP enabled, want true")
	}
	if got := bridge.FullViewLimit("sess-1", turn.Origin(principal.ChannelHTTP), nil, nil); got != tools.ApprovalFullViewLimit {
		t.Fatalf("FullViewLimit = %d, want %d", got, tools.ApprovalFullViewLimit)
	}

	secretReq := &toolbroker.DurableApprovalOpenRequest{
		ApprovalID:     durable.FormatApprovalAddr("turn-http-1", "appr-secret-0"),
		RunKey:         "turn-http-1",
		SignalName:     "appr-secret-0",
		RequesterClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.Origin(principal.ChannelHTTP),
		OpenedAt:       now,
		ExpiresAt:      now.Add(30 * time.Minute),
		Prompt: &toolbroker.ApprovalPrompt{
			ToolName:        "exec",
			ToolVersion:     "v1",
			SessionID:       "sess-1",
			TurnID:          "turn-http-1",
			PrincipalID:     principal.OwnerID,
			Arguments:       `{"token":"sk-ant-api03-1234567890abcdefghijklmnopqrstuvwxyz1234567890"}`,
			ArgumentsDigest: strings.Repeat("a", 64),
		},
	}
	if _, err := bridge.OpenCard(t.Context(), secretReq); err == nil {
		t.Fatal("OpenCard accepted secret-bearing arguments, want fail-closed error")
	}

	openRes, err := bridge.OpenCard(t.Context(), &toolbroker.DurableApprovalOpenRequest{
		ApprovalID:     durable.FormatApprovalAddr("turn-http-1", "appr-call-1-0"),
		RunKey:         "turn-http-1",
		SignalName:     "appr-call-1-0",
		RequesterClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.Origin(principal.ChannelHTTP),
		OpenedAt:       now,
		ExpiresAt:      now.Add(30 * time.Minute),
		Prompt: &toolbroker.ApprovalPrompt{
			ToolName:         "exec",
			ToolVersion:      "v1",
			SessionID:        "sess-1",
			TurnID:           "turn-http-1",
			PrincipalID:      principal.OwnerID,
			Arguments:        `{"command":"ls"}`,
			ArgumentsDigest:  strings.Repeat("b", 64),
			FullArguments:    `{"command":"ls -la /tmp"}`,
			FullViewRequired: true,
			ReasonCode:       "require_approval",
		},
	})
	if err != nil {
		t.Fatalf("OpenCard: %v", err)
	}
	card, found, err := store.GetCardByToken(t.Context(), openRes.TokenID)
	if err != nil || !found {
		t.Fatalf("GetCardByToken: found=%v err=%v", found, err)
	}
	if card.Channel != durable.ApprovalChannelHTTP || card.State != durable.ApprovalCardStatePending || !card.DeliveryClosed || card.FullArgumentsText == nil {
		t.Fatalf("opened HTTP card = %+v, want channel=http state=pending delivery_closed=true non-nil full_arguments_text", card)
	}
}
