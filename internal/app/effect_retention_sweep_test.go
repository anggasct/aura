package app

import (
	"encoding/json"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestRetentionSweepPrunesEffectsHonorsBroadcastFKAndSurvivesAccessSweepError(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataRoot := t.TempDir()
	dbPath := filepath.Join(dataRoot, "aura.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	nowStr := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES ('sess-sweep', 'owner-1', 'main', '{}', ?, ?)`,
		nowStr, nowStr,
	); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	journal, err := effect.NewJournal(db, effect.Options{
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
	})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}

	seedFinished := func(key string, finishedAt time.Time) *effect.Intent {
		t.Helper()
		prep, err := journal.Prepare(ctx, &effect.PrepareRequest{
			SessionID:        "sess-sweep",
			TurnID:           "turn-" + key,
			ToolCallID:       "call-" + key,
			IdempotencyKey:   "idem-" + key,
			Provider:         "builtin-tools",
			Operation:        "exec",
			Classification:   effect.ClassificationEffectful,
			Request:          json.RawMessage(`{"tool_name":"exec","arguments":{"command":["true"]}}`),
			StoredRequest:    json.RawMessage(`{"tool_name":"exec"}`),
			AllocateSequence: true,
			EventInvocation:  "inv-" + key,
			EventAuthor:      "agent",
		})
		if err != nil {
			t.Fatalf("Prepare %s: %v", key, err)
		}
		st, err := journal.Start(ctx, prep.ID)
		if err != nil {
			t.Fatalf("Start %s: %v", key, err)
		}
		if _, err := journal.Succeed(ctx, st.ID, st.LeaseToken, json.RawMessage(`{"ok":true}`)); err != nil {
			t.Fatalf("Succeed %s: %v", key, err)
		}
		ts := finishedAt.UTC().Format(time.RFC3339Nano)
		if _, err := db.ExecContext(ctx, `UPDATE effect_intent SET finished_at = ?, updated_at = ? WHERE id = ?`, ts, ts, st.ID); err != nil {
			t.Fatalf("age %s: %v", key, err)
		}
		return st
	}

	seedApproved := func(key string, finishedAt, approvalAt time.Time) *effect.Intent {
		t.Helper()
		prep, err := journal.Prepare(ctx, &effect.PrepareRequest{
			SessionID:        "sess-sweep",
			TurnID:           "turn-" + key,
			ToolCallID:       "call-" + key,
			IdempotencyKey:   "idem-" + key,
			Provider:         "builtin-tools",
			Operation:        "exec",
			Classification:   effect.ClassificationEffectful,
			Request:          json.RawMessage(`{"tool_name":"exec","arguments":{"command":["true"]}}`),
			StoredRequest:    json.RawMessage(`{"tool_name":"exec"}`),
			AllocateSequence: true,
			EventInvocation:  "inv-" + key,
			EventAuthor:      "agent",
		})
		if err != nil {
			t.Fatalf("Prepare %s: %v", key, err)
		}
		st, err := journal.Start(ctx, prep.ID)
		if err != nil {
			t.Fatalf("Start %s: %v", key, err)
		}
		if _, err := journal.MarkUnknown(ctx, st.ID, st.LeaseToken); err != nil {
			t.Fatalf("MarkUnknown %s: %v", key, err)
		}
		if _, err := journal.ResolveByOperator(ctx, &effect.OperatorResolutionRequest{
			IntentID:  st.ID,
			Succeeded: true,
			OwnerID:   "owner-1",
			Reason:    "resolved",
		}); err != nil {
			t.Fatalf("ResolveByOperator %s: %v", key, err)
		}
		finTS := finishedAt.UTC().Format(time.RFC3339Nano)
		appTS := approvalAt.UTC().Format(time.RFC3339Nano)
		if _, err := db.ExecContext(ctx, `UPDATE effect_intent SET finished_at = ?, updated_at = ? WHERE id = ?`, finTS, finTS, st.ID); err != nil {
			t.Fatalf("age approved %s: %v", key, err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE effect_approval SET issued_at = ?, expires_at = ?, consumed_at = ? WHERE intent_id = ?`, appTS, appTS, appTS, st.ID); err != nil {
			t.Fatalf("age approval %s: %v", key, err)
		}
		return st
	}

	expiredUnapproved := seedFinished("expired-unapproved", now.Add(-40*24*time.Hour))
	broadcastReferenced := seedFinished("broadcast-ref", now.Add(-100*24*time.Hour))
	approvedRecent := seedApproved("approved-recent", now.Add(-45*24*time.Hour), now.Add(-45*24*time.Hour))
	approvedExpired := seedApproved("approved-expired", now.Add(-100*24*time.Hour), now.Add(-100*24*time.Hour))

	unknownPrep, err := journal.Prepare(ctx, &effect.PrepareRequest{
		SessionID:        "sess-sweep",
		TurnID:           "turn-unknown",
		ToolCallID:       "call-unknown",
		IdempotencyKey:   "idem-unknown",
		Provider:         "builtin-tools",
		Operation:        "exec",
		Classification:   effect.ClassificationEffectful,
		Request:          json.RawMessage(`{"tool_name":"exec","arguments":{"command":["true"]}}`),
		StoredRequest:    json.RawMessage(`{"tool_name":"exec"}`),
		AllocateSequence: true,
		EventInvocation:  "inv-unknown",
		EventAuthor:      "agent",
	})
	if err != nil {
		t.Fatalf("Prepare unknown: %v", err)
	}
	unknownStarted, err := journal.Start(ctx, unknownPrep.ID)
	if err != nil {
		t.Fatalf("Start unknown: %v", err)
	}
	if _, err := journal.MarkUnknown(ctx, unknownStarted.ID, unknownStarted.LeaseToken); err != nil {
		t.Fatalf("MarkUnknown: %v", err)
	}

	if _, err := db.ExecContext(ctx,
		`INSERT INTO broadcast_item (id, producer, idempotency_key, content_digest, priority, destination_alias, content_json, state, not_before, attempt_count, effect_id, created_at, updated_at)
		VALUES ('bcst-fk-1', 'cron', 'key-fk-1', 'cd', 'info', 'default', '{}', 'succeeded', ?, 1, ?, ?, ?)`,
		nowStr, broadcastReferenced.ID, nowStr, nowStr,
	); err != nil {
		t.Fatalf("seed broadcast_item: %v", err)
	}

	brokenCfg := appconfig.Default()
	brokenCfg.Owner = &principal.Owner{Identities: []string{"invalid-identity-without-channel"}}

	runRetentionSweepOnce(ctx, &brokenCfg, db, filepath.Join(dataRoot, "artifacts"), slog.New(slog.DiscardHandler), now)

	exists := func(id string) bool {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM effect_intent WHERE id = ?`, id).Scan(&n); err != nil {
			t.Fatalf("count intent %s: %v", id, err)
		}
		return n == 1
	}

	if exists(expiredUnapproved.ID) {
		t.Fatalf("expiredUnapproved intent should have been pruned even when access sweep failed")
	}
	if exists(approvedExpired.ID) {
		t.Fatalf("approvedExpired intent should have been pruned")
	}
	var expiredApprovalCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM effect_approval WHERE intent_id = ?`, approvedExpired.ID).Scan(&expiredApprovalCount); err != nil || expiredApprovalCount != 0 {
		t.Fatalf("approvedExpired effect_approval count = %d, err = %v; want 0", expiredApprovalCount, err)
	}
	if !exists(approvedRecent.ID) {
		t.Fatalf("approvedRecent intent within 90d should be preserved")
	}
	if !exists(broadcastReferenced.ID) {
		t.Fatalf("broadcastReferenced intent protected by broadcast_item.effect_id should be preserved")
	}
	if !exists(unknownStarted.ID) {
		t.Fatalf("unknown intent should be preserved")
	}
}
