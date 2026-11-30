package durableops

import (
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestApprovalOperationsListShowResolve(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)
	dbPath := filepath.Join(t.TempDir(), "durable-ops.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), operation.Schema())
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
	if _, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-cli-1", Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("rt.Start: %v", err)
	}

	store := durablesqlite.NewApprovalCardStore(db)
	tokenID := "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	digest := strings.Repeat("d", 64)
	fullArgs := `{"command":"echo full-cli"}`
	if err := store.CreateCard(t.Context(), &durable.ApprovalCard{
		TokenID:           tokenID,
		ApprovalID:        durable.FormatApprovalAddr("turn-cli-1", "appr-call-1-0"),
		RunKey:            "turn-cli-1",
		SignalName:        "appr-call-1-0",
		SessionID:         "sess-cli",
		TurnID:            "turn-cli-1",
		ToolName:          "exec",
		ToolVersion:       "v1",
		ArgumentsDigest:   digest,
		Requester:         principal.OwnerID,
		RequesterClass:    string(principal.ClassOwner),
		PersonaID:         "main",
		Channel:           durable.ApprovalChannelDiscord,
		AccountName:       "main",
		OwnerActor:        principal.OwnerID,
		DeliveryChannel:   "chan-1",
		DeliveryMessageID: "msg-99",
		DeliveryClosed:    false,
		CardText:          `{"command":"echo preview"}`,
		FullArgumentsText: &fullArgs,
		ReasonCode:        "require_approval",
		State:             durable.ApprovalCardStatePending,
		CreatedAt:         now,
		ExpiresAt:         now.Add(30 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard: %v", err)
	}

	resolver := durablesqlite.NewApprovalResolver(db, rt, clock, nil, nil, nil)
	ops, err := NewOperations(&OperationDeps{Store: store, Resolver: resolver})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return ops.Bindings()
		},
	})
	registry := rig.Registry

	caller := operation.Caller{
		Surface:     operation.SurfaceCLI,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
	}

	listRes, err := registry.Invoke(t.Context(), operationList, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"session":"sess-cli","limit":10}`),
	})
	if err != nil {
		t.Fatalf("approvals.list: %v", err)
	}
	if !strings.Contains(string(listRes.Data), tokenID) {
		t.Fatalf("list data = %s, want token %s", listRes.Data, tokenID)
	}

	showRes, err := registry.Invoke(t.Context(), operationShow, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"token_id":"` + tokenID + `"}`),
	})
	if err != nil {
		t.Fatalf("approvals.show: %v", err)
	}
	if !strings.Contains(string(showRes.Data), "full-cli") {
		t.Fatalf("show data = %s, want full_arguments", showRes.Data)
	}

	if _, err := registry.Invoke(t.Context(), operationResolve, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"token_id":"` + tokenID + `","decision":"approve","digest":"` + strings.Repeat("e", 64) + `"}`),
	}); err == nil {
		t.Fatal("approvals.resolve with mismatched digest succeeded, want error")
	}

	resolveRes, err := registry.Invoke(t.Context(), operationResolve, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"token_id":"` + tokenID + `","decision":"approve","digest":"` + digest + `"}`),
	})
	if err != nil {
		t.Fatalf("approvals.resolve: %v", err)
	}
	if !strings.Contains(string(resolveRes.Data), `"approved"`) {
		t.Fatalf("resolve data = %s, want approved", resolveRes.Data)
	}

	updated, found, err := store.GetCardByToken(t.Context(), tokenID)
	if err != nil || !found {
		t.Fatalf("GetCardByToken: found=%v err=%v", found, err)
	}
	if updated.State != durable.ApprovalCardStateResolved || updated.FullArgumentsText != nil || updated.DeliveryClosed {
		t.Fatalf("updated card = %+v, want resolved, nil full_arguments_text, delivery_closed=false", updated)
	}
}
