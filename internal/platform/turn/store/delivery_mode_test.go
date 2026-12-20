package turnstore

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestTurnStoreDeliveryModePersistenceAndForkInheritance(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	svc := NewSessionService(db)
	store := NewTurnStore(db)
	now := time.Now().UTC().Truncate(time.Millisecond)

	sess := &turn.Session{
		ID:        "main/discord:owner/dm:1",
		OwnerID:   "local-owner",
		AgentID:   "main",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := svc.Create(ctx, sess); err != nil {
		t.Fatalf("Create: %v", err)
	}
	gotMode, err := store.SessionDeliveryMode(ctx, sess.ID)
	if err != nil || gotMode != turn.DeliveryModeDefault {
		t.Fatalf("initial SessionDeliveryMode = (%q, %v), want (%q, nil)", gotMode, err, turn.DeliveryModeDefault)
	}

	if err := store.SetSessionDeliveryMode(ctx, sess.ID, turn.DeliveryModeSteer); err != nil {
		t.Fatalf("SetSessionDeliveryMode(steer): %v", err)
	}
	loaded, err := svc.Get(ctx, sess.ID)
	if err != nil || loaded.DeliveryMode != turn.DeliveryModeSteer {
		t.Fatalf("Get after set = (%q, %v), want steer", loaded.DeliveryMode, err)
	}

	page, err := store.ListOwnerSessions(ctx, &ListSessionsFilter{OwnerID: "local-owner"})
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].DeliveryMode != turn.DeliveryModeSteer {
		t.Fatalf("ListOwnerSessions = (%+v, %v), want steer", page.Sessions, err)
	}

	seq, err := store.AllocateSequence(ctx, sess.ID)
	if err != nil {
		t.Fatalf("AllocateSequence: %v", err)
	}
	if err := store.AppendEvent(ctx, &turn.Event{
		ID:            "ev-1",
		SessionID:     sess.ID,
		Sequence:      seq,
		TurnID:        "turn-1",
		Author:        "local-owner",
		Kind:          turn.EventKindTurnAccepted,
		SchemaVersion: 1,
		Payload:       []byte(`{"origin":"discord:owner","principal":"local-owner"}`),
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	forkRes, err := ForkSession(ctx, db, &ForkRequest{
		SourceSessionID: sess.ID,
		SourceSequence:  seq,
		CallerOwnerID:   "local-owner",
		Now:             now,
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	child, err := svc.Get(ctx, forkRes.ChildSessionID)
	if err != nil || child.DeliveryMode != turn.DeliveryModeSteer {
		t.Fatalf("forked child DeliveryMode = (%q, %v), want steer", child.DeliveryMode, err)
	}

	if err := store.SetSessionDeliveryMode(ctx, sess.ID, turn.DeliveryModeDefault); err != nil {
		t.Fatalf("reset to default: %v", err)
	}
	gotMode, err = store.SessionDeliveryMode(ctx, sess.ID)
	if err != nil || gotMode != turn.DeliveryModeDefault {
		t.Fatalf("after reset = (%q, %v), want empty default", gotMode, err)
	}

	if err := store.SetSessionDeliveryMode(ctx, sess.ID, turn.DeliveryMode("bogus")); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("invalid mode err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	if err := store.SetSessionDeliveryMode(ctx, "missing-session", turn.DeliveryModeSteer); !fault.HasCode(err, ErrorCodeSessionNotFound) {
		t.Fatalf("missing session err = %v, want %s", err, ErrorCodeSessionNotFound)
	}
}
