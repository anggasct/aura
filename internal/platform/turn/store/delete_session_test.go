package turnstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestDeleteOwnerSessionLeafAndGuards(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	store := NewTurnStore(db)
	sessions := NewSessionService(db)

	leafID := "main/app/deleteleaf1234567890123456"
	otherID := "main/app/otherowner1234567890123456"
	seedPersonaSession(t, db, leafID, "local-owner", "main")
	seedPersonaSession(t, db, otherID, "other-user", "main")

	if _, err := store.DeleteOwnerSession(ctx, &DeleteSessionRequest{
		OwnerID:   "local-owner",
		SessionID: "wf-run-123",
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("reserved session err = %v, want invalid_argument", err)
	}

	if _, err := store.DeleteOwnerSession(ctx, &DeleteSessionRequest{
		OwnerID:   "local-owner",
		SessionID: "main/app/doesnotexist12345678901234",
	}); !fault.HasCode(err, ErrorCodeSessionNotFound) {
		t.Fatalf("missing session err = %v, want session_not_found", err)
	}

	if _, err := store.DeleteOwnerSession(ctx, &DeleteSessionRequest{
		OwnerID:   "local-owner",
		SessionID: otherID,
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("other owner session err = %v, want policy_denied", err)
	}

	if _, err := store.DeleteOwnerSession(ctx, &DeleteSessionRequest{
		OwnerID:   "local-owner",
		SessionID: leafID,
		HasActiveTurn: func(_ context.Context, sid string) (bool, error) {
			return sid == leafID, nil
		},
	}); !fault.HasCode(err, ErrorCodeSessionBusy) {
		t.Fatalf("busy session err = %v, want session_busy", err)
	}

	res, err := store.DeleteOwnerSession(ctx, &DeleteSessionRequest{
		OwnerID:   "local-owner",
		SessionID: leafID,
	})
	if err != nil {
		t.Fatalf("DeleteOwnerSession leaf: %v", err)
	}
	if !slices.Equal(res.DeletedSessionIDs, []string{leafID}) {
		t.Fatalf("DeletedSessionIDs = %v, want [%s]", res.DeletedSessionIDs, leafID)
	}
	if _, err := sessions.Get(ctx, leafID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("Get deleted leaf err = %v, want sql.ErrNoRows", err)
	}
}

func TestDeleteOwnerSessionForkCascadeAndDescendantBusyGuard(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	store := NewTurnStore(db)
	sessions := NewSessionService(db)
	events := NewEventStore(db)

	rootID := "main/app/deleteroot1234567890123456"
	seedPersonaSession(t, db, rootID, "local-owner", "main")
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	if err := events.Append(ctx, &turn.Event{
		ID:            "ev_root_1",
		SessionID:     rootID,
		Sequence:      1,
		TurnID:        "t1",
		Author:        "user",
		Kind:          "message.completed",
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"text":"hello"}`),
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("Append root: %v", err)
	}

	childFork, err := ForkSession(ctx, db, &ForkRequest{
		SourceSessionID: rootID,
		SourceSequence:  1,
		CallerOwnerID:   "local-owner",
		ChildOrigin:     "app",
		Now:             now.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("ForkSession child: %v", err)
	}
	grandChildFork, err := ForkSession(ctx, db, &ForkRequest{
		SourceSessionID: childFork.ChildSessionID,
		SourceSequence:  2,
		CallerOwnerID:   "local-owner",
		ChildOrigin:     "app",
		Now:             now.Add(2 * time.Second),
	})
	if err != nil {
		t.Fatalf("ForkSession grandchild: %v", err)
	}

	if _, err := store.DeleteOwnerSession(ctx, &DeleteSessionRequest{
		OwnerID:      "local-owner",
		SessionID:    rootID,
		CascadeForks: false,
	}); !fault.HasCode(err, ErrorCodeSessionHasForks) {
		t.Fatalf("delete parent without cascade err = %v, want session_has_forks", err)
	}

	if _, err := store.DeleteOwnerSession(ctx, &DeleteSessionRequest{
		OwnerID:      "local-owner",
		SessionID:    rootID,
		CascadeForks: true,
		HasActiveTurn: func(_ context.Context, sid string) (bool, error) {
			return sid == grandChildFork.ChildSessionID, nil
		},
	}); !fault.HasCode(err, ErrorCodeSessionBusy) {
		t.Fatalf("delete parent with busy grandchild err = %v, want session_busy", err)
	}

	res, err := store.DeleteOwnerSession(ctx, &DeleteSessionRequest{
		OwnerID:      "local-owner",
		SessionID:    rootID,
		CascadeForks: true,
	})
	if err != nil {
		t.Fatalf("DeleteOwnerSession cascade: %v", err)
	}
	want := []string{grandChildFork.ChildSessionID, childFork.ChildSessionID, rootID}
	if !slices.Equal(res.DeletedSessionIDs, want) {
		t.Fatalf("DeletedSessionIDs = %v, want %v", res.DeletedSessionIDs, want)
	}
	for _, id := range want {
		if _, err := sessions.Get(ctx, id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("Get(%s) err = %v, want sql.ErrNoRows", id, err)
		}
	}
}
