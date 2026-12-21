package turnstore

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestSessionSecurityModesCRUDAndForkReset(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	ss := NewSessionService(db)
	ts := NewTurnStore(db)
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)

	sess := &turn.Session{
		ID:        "main/app/sec-1",
		OwnerID:   "local-owner",
		AgentID:   "main",
		Origin:    "app",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := ss.Create(ctx, sess); err != nil {
		t.Fatalf("Create session: %v", err)
	}

	approvalBypass := "bypass"
	sandboxNone := "none"
	exp := now.Add(30 * time.Minute)
	saved, err := ts.SetSessionSecurityModes(ctx, &SetSessionSecurityModesRequest{
		OwnerID:             "local-owner",
		SessionID:           sess.ID,
		ApprovalMode:        &approvalBypass,
		SandboxMode:         &sandboxNone,
		SandboxExpiresAt:    &exp,
		UpdateSandboxExpiry: true,
	})
	if err != nil {
		t.Fatalf("SetSessionSecurityModes: %v", err)
	}
	if saved.ApprovalMode != "bypass" || saved.SandboxMode != "none" || saved.SandboxExpiresAt == nil || !saved.SandboxExpiresAt.Equal(exp) {
		t.Fatalf("saved modes = %+v, want bypass + none + expiry", saved)
	}

	loaded, found, err := ts.GetSessionSecurityModes(ctx, sess.ID)
	if err != nil || !found {
		t.Fatalf("GetSessionSecurityModes = %+v, %v, %v", loaded, found, err)
	}
	if loaded.ApprovalMode != "bypass" || loaded.SandboxMode != "none" || loaded.SandboxExpiresAt == nil || !loaded.SandboxExpiresAt.Equal(exp) {
		t.Fatalf("loaded modes = %+v", loaded)
	}

	page, err := ts.ListOwnerSessions(ctx, &ListSessionsFilter{OwnerID: "local-owner", Limit: 10})
	if err != nil || len(page.Sessions) != 1 {
		t.Fatalf("ListOwnerSessions = %+v, %v", page, err)
	}
	if page.Sessions[0].ApprovalMode != "bypass" || page.Sessions[0].SandboxMode != "none" || page.Sessions[0].SandboxExpiresAt == nil {
		t.Fatalf("listed summary modes = %+v", page.Sessions[0])
	}

	if err := NewEventStore(db).Append(ctx, &turn.Event{
		ID:            "ev-1",
		SessionID:     sess.ID,
		Sequence:      1,
		TurnID:        "turn-1",
		Author:        "user",
		Kind:          "turn.message",
		SchemaVersion: 1,
		Payload:       []byte(`{"text":"hello"}`),
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("Append event: %v", err)
	}
	forked, err := ForkSession(ctx, db, &ForkRequest{
		CallerOwnerID:   "local-owner",
		SourceSessionID: sess.ID,
		SourceSequence:  1,
		Now:             now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	forkedSess, err := ss.Get(ctx, forked.ChildSessionID)
	if err != nil {
		t.Fatalf("Get forked session: %v", err)
	}
	if forkedSess.ApprovalMode != "" || forkedSess.SandboxMode != "" || forkedSess.SandboxExpiresAt != nil {
		t.Fatalf("forked session inherited security overrides: %+v", forkedSess)
	}

	sandboxEnforce := "enforce"
	cleared, err := ts.SetSessionSecurityModes(ctx, &SetSessionSecurityModesRequest{
		OwnerID:             "local-owner",
		SessionID:           sess.ID,
		SandboxMode:         &sandboxEnforce,
		UpdateSandboxExpiry: true,
	})
	if err != nil {
		t.Fatalf("SetSessionSecurityModes enforce: %v", err)
	}
	if cleared.SandboxMode != "enforce" || cleared.SandboxExpiresAt != nil || cleared.ApprovalMode != "bypass" {
		t.Fatalf("after enforce = %+v, want enforce + nil expiry + preserved bypass", cleared)
	}

	empty := ""
	resetModes, err := ts.SetSessionSecurityModes(ctx, &SetSessionSecurityModesRequest{
		OwnerID:      "local-owner",
		SessionID:    sess.ID,
		ApprovalMode: &empty,
		SandboxMode:  &empty,
	})
	if err != nil {
		t.Fatalf("SetSessionSecurityModes clear: %v", err)
	}
	if resetModes.ApprovalMode != "" || resetModes.SandboxMode != "" || resetModes.SandboxExpiresAt != nil {
		t.Fatalf("after clear = %+v, want all empty", resetModes)
	}

	bad := "yolo"
	if _, err := ts.SetSessionSecurityModes(ctx, &SetSessionSecurityModesRequest{
		OwnerID:      "local-owner",
		SessionID:    sess.ID,
		ApprovalMode: &bad,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("invalid approval_mode err = %v, want invalid_argument", err)
	}
}
