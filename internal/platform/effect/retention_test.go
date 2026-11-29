package effect_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type countingProvider struct {
	calls atomic.Int64
}

func (p *countingProvider) SupportsIdempotency() bool { return true }

func (p *countingProvider) Invoke(_ context.Context, _ *effect.Invocation) (effect.Outcome, error) {
	p.calls.Add(1)
	return effect.Outcome{
		Succeeded: true,
		Receipt:   json.RawMessage(`{"ok":true}`),
		Result:    json.RawMessage(`{"sent":true}`),
	}, nil
}

func TestPrunePreservesIntentsOwnedByLiveOrRetainedRunsAndReplaysWithoutSecondEffect(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), durablesqlite.Schema())
	clock := durabletest.NewManualClock(time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC))
	sessions := turnstore.NewSessionService(db)
	if err := sessions.Create(ctx, &turn.Session{
		ID:        "sess-main",
		OwnerID:   "owner-1",
		CreatedAt: clock.Now(),
		UpdatedAt: clock.Now(),
		Metadata:  []byte(`{}`),
	}); err != nil {
		t.Fatalf("create session sess-main: %v", err)
	}
	nowStr := clock.Now().UTC().Format(time.RFC3339Nano)
	for _, wfSess := range []string{"wf-run-dur1", "wf-run-sched1", "wf-run-agent1-step1-1"} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
			wfSess, "owner-1", nowStr, nowStr,
		); err != nil {
			t.Fatalf("insert workflow session %s: %v", wfSess, err)
		}
	}

	runCheck, err := durablesqlite.NewRetainedRunCheck(db)
	if err != nil {
		t.Fatalf("NewRetainedRunCheck: %v", err)
	}
	owners, err := effect.NewDurableOwnerCheck(
		runCheck,
		effect.WithWorkflowRunKeys(func(_ context.Context, runIDs []string) (map[string]string, error) {
			known := map[string]string{
				"run-dur1":   "dur-abc123",
				"run-sched1": "scheduled/cron:daily:1",
				"run-agent1": "dur-agent456",
			}
			out := make(map[string]string)
			for _, id := range runIDs {
				if dk, ok := known[id]; ok {
					out[id] = dk
				}
			}
			return out, nil
		}),
		effect.WithBroadcastDigestMembers(func(_ context.Context, parentIDs []string) (map[string][]string, error) {
			out := make(map[string][]string)
			for _, id := range parentIDs {
				if id == "bcst-digest-parent" {
					out[id] = []string{"bcst-member-live"}
				}
			}
			return out, nil
		}),
	)
	if err != nil {
		t.Fatalf("NewDurableOwnerCheck: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{
		Clock:  clock,
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
	}, effect.WithRetainedOwners(owners))
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	exec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	insertRun := func(key, handler, state string) {
		t.Helper()
		if _, err := db.ExecContext(ctx,
			`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES (?, ?, X'', ?, ?, ?)`,
			key, handler, state, nowStr, nowStr,
		); err != nil {
			t.Fatalf("insert durable_run %s: %v", key, err)
		}
	}
	insertRun("turn-live", "turn.execute", string(durable.RunRunning))
	insertRun("turn-retained", "turn.execute", string(durable.RunSucceeded))
	insertRun("dur-abc123", "workflow", string(durable.RunRunning))
	insertRun("scheduled/cron:daily:1", "workflow", string(durable.RunSucceeded))
	insertRun("dur-agent456", "workflow", string(durable.RunRunning))
	insertRun("child/ch-live/g2", "child.run", string(durable.RunRunning))
	insertRun("bcst-live1", "broadcast.deliver", string(durable.RunRunning))
	insertRun("bcst-member-live", "broadcast.deliver", string(durable.RunRunning))

	events := turnstore.NewEventStore(db)
	seq, err := events.AppendSequenced(ctx, "sess-main", &turn.Event{
		ID:            "ev-queued-turn",
		SessionID:     "sess-main",
		TurnID:        "turn-queued",
		Author:        "owner-1",
		Kind:          turn.EventKindTurnAccepted,
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{}`),
		CreatedAt:     clock.Now(),
	})
	if err != nil {
		t.Fatalf("AppendSequenced: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO durable_session_turn (turn_id, session_id, sequence, state, descriptor_json, created_at, updated_at) VALUES (?, ?, ?, 'queued', '{}', ?, ?)`,
		"turn-queued", "sess-main", seq, nowStr, nowStr,
	); err != nil {
		t.Fatalf("insert durable_session_turn: %v", err)
	}

	type intentCase struct {
		name     string
		req      *effect.PrepareRequest
		provider *countingProvider
		wantKept bool
		intentID string
	}
	cases := []*intentCase{
		{
			name: "live durable turn",
			req: &effect.PrepareRequest{
				SessionID: "sess-main", TurnID: "turn-live", ToolCallID: "call-1",
				IdempotencyKey: "k-turn-live", Provider: "telegram", Operation: "send",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":1}`),
				AllocateSequence: true, EventInvocation: "inv-1", EventBranch: "main", EventAuthor: "agent",
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "ended but retained durable turn",
			req: &effect.PrepareRequest{
				SessionID: "sess-main", TurnID: "turn-retained", ToolCallID: "call-2",
				IdempotencyKey: "k-turn-retained", Provider: "telegram", Operation: "send",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":2}`),
				AllocateSequence: true, EventInvocation: "inv-2", EventBranch: "main", EventAuthor: "agent",
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "queued session turn",
			req: &effect.PrepareRequest{
				SessionID: "sess-main", TurnID: "turn-queued", ToolCallID: "call-3",
				IdempotencyKey: "k-turn-queued", Provider: "telegram", Operation: "send",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":3}`),
				AllocateSequence: true, EventInvocation: "inv-3", EventBranch: "main", EventAuthor: "agent",
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "telegram reply delivery with empty turn id",
			req: &effect.PrepareRequest{
				SessionID: "sess-main", TurnID: "", ToolCallID: "",
				IdempotencyKey: "telegram:turn-live:c0:deadbeef", Provider: "telegram", Operation: "send_message",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":31}`),
				EventKind: effect.EventKindChannelRequested,
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "discord reply delivery with empty turn id",
			req: &effect.PrepareRequest{
				SessionID: "sess-main", TurnID: "", ToolCallID: "",
				IdempotencyKey: "discord:turn-retained:d:cafebabe", Provider: "discord", Operation: "send_message",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":32}`),
				EventKind: effect.EventKindChannelRequested,
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "email reply delivery with empty turn id",
			req: &effect.PrepareRequest{
				SessionID: "sess-main", TurnID: "", ToolCallID: "",
				IdempotencyKey: "email:turn-queued:feedface", Provider: "email", Operation: "send",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":33}`),
				EventKind: effect.EventKindChannelRequested,
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "production dur-* workflow tool step",
			req: &effect.PrepareRequest{
				SessionID: "wf-run-dur1", TurnID: "turn-wf-hash1", ToolCallID: "call-4",
				IdempotencyKey: "wf/run-dur1/step1", Provider: "github", Operation: "comment",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":4}`),
				AllocateSequence: true, EventInvocation: "inv-4", EventBranch: "main", EventAuthor: "workflow",
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "production scheduled/* workflow tool step",
			req: &effect.PrepareRequest{
				SessionID: "wf-run-sched1", TurnID: "turn-wf-hash2", ToolCallID: "call-41",
				IdempotencyKey: "wf/run-sched1/step1", Provider: "github", Operation: "comment",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":41}`),
				AllocateSequence: true, EventInvocation: "inv-41", EventBranch: "main", EventAuthor: "workflow",
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "production workflow agent step",
			req: &effect.PrepareRequest{
				SessionID: "wf-run-agent1-step1-1", TurnID: "wf-run-agent1-step1-1", ToolCallID: "call-42",
				IdempotencyKey: "k-wf-agent-step", Provider: "telegram", Operation: "send",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":42}`),
				AllocateSequence: true, EventInvocation: "inv-42", EventBranch: "main", EventAuthor: "agent",
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "live child run",
			req: &effect.PrepareRequest{
				SessionID: "sess-main", TurnID: "ch-live:g2", ToolCallID: "call-5",
				IdempotencyKey: "k-child-live", Provider: "telegram", Operation: "send",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":5}`),
				AllocateSequence: true, EventInvocation: "inv-5", EventBranch: "main", EventAuthor: "agent",
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "live broadcast run",
			req: &effect.PrepareRequest{
				SessionID: "sess-main", TurnID: "", ToolCallID: "",
				IdempotencyKey: "bcst:bcst-live1:a1", Provider: "discord", Operation: "send_message",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":6}`),
				EventKind: effect.EventKindChannelRequested,
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "broadcast digest parent with live member",
			req: &effect.PrepareRequest{
				SessionID: "sess-main", TurnID: "", ToolCallID: "",
				IdempotencyKey: "bcst:bcst-digest-parent:a1", Provider: "discord", Operation: "send_message",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":61}`),
				EventKind: effect.EventKindChannelRequested,
			},
			provider: &countingProvider{},
			wantKept: true,
		},
		{
			name: "pruned ended run",
			req: &effect.PrepareRequest{
				SessionID: "sess-main", TurnID: "turn-pruned", ToolCallID: "call-7",
				IdempotencyKey: "k-turn-pruned", Provider: "telegram", Operation: "send",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":7}`),
				AllocateSequence: true, EventInvocation: "inv-7", EventBranch: "main", EventAuthor: "agent",
			},
			provider: &countingProvider{},
			wantKept: false,
		},
		{
			name: "anonymous channel delivery with no owning run",
			req: &effect.PrepareRequest{
				SessionID: "sess-main", TurnID: "", ToolCallID: "",
				IdempotencyKey: "telegram:anon:c0:123456", Provider: "telegram", Operation: "send_message",
				Classification: effect.ClassificationEffectful, Request: json.RawMessage(`{"n":8}`),
				EventKind: effect.EventKindChannelRequested,
			},
			provider: &countingProvider{},
			wantKept: false,
		},
	}

	for _, tc := range cases {
		intent, err := exec.Execute(ctx, tc.req, tc.provider)
		if err != nil {
			t.Fatalf("%s initial Execute: %v", tc.name, err)
		}
		if intent.State != effect.StateSucceeded || tc.provider.calls.Load() != 1 {
			t.Fatalf("%s initial state=%s calls=%d, want succeeded and 1", tc.name, intent.State, tc.provider.calls.Load())
		}
		tc.intentID = intent.ID
		if _, err := db.ExecContext(ctx,
			`UPDATE effect_intent SET finished_at = '2000-01-01T00:00:00Z', updated_at = '2000-01-01T00:00:00Z' WHERE id = ?`,
			intent.ID,
		); err != nil {
			t.Fatalf("%s age intent: %v", tc.name, err)
		}
	}

	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	report, err := journal.Prune(ctx, cutoff)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if report.Deleted != 2 || report.PreservedRetained != 12 {
		t.Fatalf("Prune report = %+v, want Deleted=2 PreservedRetained=12", report)
	}

	for _, tc := range cases {
		if !tc.wantKept {
			continue
		}
		replayed, err := exec.Execute(ctx, tc.req, tc.provider)
		if err != nil {
			t.Fatalf("%s replay Execute: %v", tc.name, err)
		}
		if replayed.ID != tc.intentID || replayed.State != effect.StateSucceeded {
			t.Fatalf("%s replayed intent = (%s, %s), want (%s, succeeded)", tc.name, replayed.ID, replayed.State, tc.intentID)
		}
		if got := tc.provider.calls.Load(); got != 1 {
			t.Fatalf("%s replay executed provider again: calls = %d, want 1", tc.name, got)
		}
	}

	if _, err := db.ExecContext(ctx, `DELETE FROM durable_run WHERE key IN ('turn-retained', 'scheduled/cron:daily:1')`); err != nil {
		t.Fatalf("prune durable_run rows: %v", err)
	}
	secondReport, err := journal.Prune(ctx, cutoff)
	if err != nil {
		t.Fatalf("second Prune: %v", err)
	}
	if secondReport.Deleted != 3 || secondReport.PreservedRetained != 9 {
		t.Fatalf("second Prune report = %+v, want Deleted=3 PreservedRetained=9", secondReport)
	}
}
