package app

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/staff"
	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestAppActivityServiceTailWindowCrossOwnerAndRedaction(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "activity-int.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), child.Schema(), staff.Schema(), commandcenter.Schema())
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)
	ts := turnstore.NewTurnStore(db)
	for _, s := range []turn.Session{
		{ID: "main/app/owner-s1", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now},
		{ID: "child:ch-tail", OwnerID: principal.OwnerID, AgentID: "researcher", CreatedAt: now, UpdatedAt: now},
	} {
		if err := ts.CreateSession(ctx, &s); err != nil {
			t.Fatalf("CreateSession(%s): %v", s.ID, err)
		}
	}

	childMod, err := child.New(&child.ModuleDeps{
		DB:       db,
		Sessions: turnstore.NewSessionService(db),
	})
	if err != nil {
		t.Fatalf("child.New: %v", err)
	}
	if err := childMod.Store().InsertRun(ctx, &child.Run{
		ID:               "ch-tail",
		IdempotencyKey:   "idem-tail",
		ParentSessionID:  "main/app/owner-s1",
		ParentTurnID:     "turn-1",
		ParentInvocation: "inv-1",
		ChildSessionID:   "child:ch-tail",
		DurableKey:       "child/ch-tail/g1",
		ContextDigest:    "dig-1",
		GrantsJSON:       `[]`,
		BudgetJSON:       `{"max_tokens":64000}`,
		State:            child.StatusRunning,
		Background:       true,
		AgentID:          "researcher",
		TaskSummary:      "search with key super-secret-xyz987",
		Deadline:         now.Add(5 * time.Minute),
		CreatedAt:        now,
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}

	for seq := uint64(1); seq <= 5; seq++ {
		payload := json.RawMessage(`{"content":{"role":"model","parts":[{"text":"step ` + string(rune('0'+seq)) + ` super-secret-xyz987"}]}}`)
		if err := ts.AppendEvent(ctx, &turn.Event{
			ID:            "ev-" + string(rune('0'+seq)),
			SessionID:     "child:ch-tail",
			Sequence:      seq,
			TurnID:        "turn-c",
			InvocationID:  "inv-c",
			Author:        principal.OwnerID,
			Kind:          turnstore.EventKindMessage,
			SchemaVersion: 1,
			Payload:       payload,
			CreatedAt:     now.Add(time.Duration(seq) * time.Second),
		}); err != nil {
			t.Fatalf("AppendEvent(%d): %v", seq, err)
		}
	}

	vault := secret.New()
	vault.Set("secret_key", "super-secret-xyz987")
	svc := newAppActivityService(db, childMod, nil, nil, nil, vault, func() time.Time { return now })

	if _, found, err := svc.GetTrace(ctx, "other-owner", "child", "ch-tail", 2); err != nil || found {
		t.Fatalf("cross-owner GetTrace = (found=%v, err=%v), want (false, nil)", found, err)
	}

	trace, found, err := svc.GetTrace(ctx, principal.OwnerID, "child", "ch-tail", 2)
	if err != nil || !found {
		t.Fatalf("owner GetTrace = (found=%v, err=%v)", found, err)
	}
	if len(trace.Events) != 2 || trace.Events[0].Sequence != 4 || trace.Events[1].Sequence != 5 {
		t.Fatalf("tail events = %+v, want sequences [4, 5]", trace.Events)
	}
	if strings.Contains(trace.Events[1].Summary, "super-secret-xyz987") {
		t.Fatalf("trace event leaked secret: %q", trace.Events[1].Summary)
	}

	adapter := &appStaffClarificationAdapter{
		sessions: turnstore.NewSessionService(db),
		vault:    vault,
	}
	if got := adapter.ownerOfSession(ctx, ""); got != "" {
		t.Fatalf("ownerOfSession(empty) = %q, want fail-closed empty", got)
	}
	item := adapter.toItem(ctx, &staff.ClarificationRecord{
		TokenID:         "tok-1",
		ParentSessionID: "main/app/owner-s1",
		Question:        "use super-secret-xyz987?",
		ContextSummary:  "ctx super-secret-xyz987",
		State:           staff.ClarificationStatePending,
	})
	if strings.Contains(item.Question, "super-secret-xyz987") || strings.Contains(item.ContextSummary, "super-secret-xyz987") {
		t.Fatalf("clarification item leaked secret: %+v", item)
	}
}

func TestAppActivityBridgeReceivesCommandCenterWildcardEvents(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "activity-cc.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), commandcenter.Schema())
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)
	ts := turnstore.NewTurnStore(db)
	if err := ts.CreateSession(ctx, &turn.Session{
		ID: "main/app/cc-s1", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ccCfg := commandcenter.Default()
	ccCfg.Enabled = true
	ccMod, err := commandcenter.New(&commandcenter.ModuleDeps{
		DB:     db,
		Config: ccCfg,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("commandcenter.New: %v", err)
	}

	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sub := hub.Subscribe(ctx, principal.OwnerID, "", 0)
	t.Cleanup(sub.Close)
	<-sub.Frames()

	vault := secret.New()
	vault.Set("cc_secret", "top-secret-cc-12345")
	svc := newAppActivityService(db, nil, nil, ccMod, nil, vault, func() time.Time { return now })
	emitter := appchannel.NewActivityEmitter(hub, 50*time.Millisecond)
	bridge := newAppActivityBridge(svc, emitter, nil)
	t.Cleanup(bridge.Close)

	snap, err := ccMod.Manager().StartRun(ctx, &commandcenter.StartRunInput{
		SessionID:     "main/app/cc-s1",
		ParentTurnID:  "turn-1",
		ParentAgentID: "main",
		ParentOrigin:  turn.OriginApp,
		Title:         "Deploy with top-secret-cc-12345",
		Focus:         "Step 1",
		Steps:         []cc.RunStep{{Position: 1, Title: "Check top-secret-cc-12345", Status: cc.StepPending}},
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}

	select {
	case frame := <-sub.Frames():
		if frame.Stream != turn.HubStreamActivity || frame.Type != appchannel.ActivityFrameCenterSnapshot {
			t.Fatalf("center snapshot frame = %+v", frame)
		}
		if strings.Contains(string(frame.Payload), "top-secret-cc-12345") {
			t.Fatalf("center snapshot leaked secret: %s", frame.Payload)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("did not receive activity.center.snapshot over wildcard Subscribe(\"\")")
	}

	if _, err := ccMod.Control().SteerRun(ctx, snap.RunID, "steer message with top-secret-cc-12345", ""); err != nil {
		t.Fatalf("SteerRun: %v", err)
	}

	gotBoard := false
	deadline := time.After(500 * time.Millisecond)
	for !gotBoard {
		select {
		case frame := <-sub.Frames():
			if frame.Stream == turn.HubStreamActivity && frame.Type == appchannel.ActivityFrameCenterMessage {
				if strings.Contains(string(frame.Payload), "top-secret-cc-12345") {
					t.Fatalf("center message leaked secret: %s", frame.Payload)
				}
				gotBoard = true
			}
		case <-deadline:
			t.Fatal("did not receive activity.center.message over wildcard Subscribe(\"\")")
		}
	}

	if _, found, err := svc.GetTrace(ctx, principal.OwnerID, "center", snap.RunID, 10); err != nil || !found {
		t.Fatalf("center GetTrace = (found=%v, err=%v)", found, err)
	}
}
