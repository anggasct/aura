package effect

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
)

func seedStartedIntent(t *testing.T, j *Journal, provider, operation, key, turnID string) *Intent {
	t.Helper()
	req := &PrepareRequest{
		SessionID:        "sess-1",
		TurnID:           turnID,
		IdempotencyKey:   key,
		Provider:         provider,
		Operation:        operation,
		Classification:   ClassificationEffectful,
		Request:          json.RawMessage(`{"k":"` + key + `"}`),
		AllocateSequence: true,
	}
	if turnID == "" {
		req.EventKind = EventKindChannelRequested
	} else {
		req.ToolCallID = "tc-" + key
	}
	prepared, err := j.Prepare(t.Context(), req)
	if err != nil {
		t.Fatalf("Prepare(%s): %v", key, err)
	}
	started, err := j.Start(t.Context(), prepared.ID)
	if err != nil {
		t.Fatalf("Start(%s): %v", key, err)
	}
	return started
}

func TestClaimViaTakeoverRotatesTokenAndFencesZombie(t *testing.T) {
	j, _, clock := newClockedJournal(t)

	started := seedStartedIntent(t, j, "builtin-tools", "code_execute", "k-zombie", "turn-1")

	claimed, err := j.ClaimViaTakeover(t.Context(), started.ID)
	if err != nil || claimed {
		t.Fatalf("live lease ClaimViaTakeover = (%t, %v), want (false, nil)", claimed, err)
	}

	clock.Advance(leaseDuration + time.Second)
	claimed, err = j.ClaimViaTakeover(t.Context(), started.ID)
	if err != nil || !claimed {
		t.Fatalf("expired lease ClaimViaTakeover = (%t, %v), want (true, nil)", claimed, err)
	}

	got, err := j.Get(t.Context(), started.ID)
	if err != nil || got.State != StateUnknown {
		t.Fatalf("intent after takeover = %+v, %v; want unknown", got, err)
	}

	if _, err := j.renewLease(t.Context(), started); !fault.HasCode(err, ErrorCodeLeaseLost) {
		t.Fatalf("zombie renewLease = %v, want %s", err, ErrorCodeLeaseLost)
	}
	if _, err := j.Succeed(t.Context(), started.ID, started.LeaseToken, json.RawMessage(`{"ok":true}`)); !fault.HasCode(err, ErrorCodeLeaseLost) {
		t.Fatalf("zombie Succeed = %v, want %s", err, ErrorCodeLeaseLost)
	}
	got, err = j.Get(t.Context(), started.ID)
	if err != nil || got.State != StateUnknown {
		t.Fatalf("intent after zombie attempt = %+v, %v; want unknown", got, err)
	}

	if again, err := j.ClaimViaTakeover(t.Context(), started.ID); err != nil || again {
		t.Fatalf("second ClaimViaTakeover = (%t, %v), want (false, nil)", again, err)
	}
	if missing, err := j.ClaimViaTakeover(t.Context(), "missing-id"); err != nil || missing {
		t.Fatalf("missing ClaimViaTakeover = (%t, %v), want (false, nil)", missing, err)
	}
}

func TestSweepExpiredCrossProviderNoStarvation(t *testing.T) {
	j, _, clock := newClockedJournal(t)

	deferredIDs := make(map[string]bool)
	for i := range 5 {
		intent := seedStartedIntent(t, j, "operation", "aura_cron_add", fmt.Sprintf("op-live-%d", i), fmt.Sprintf("turn-live-%d", i))
		deferredIDs[intent.ID] = true
	}
	expiredProviders := []struct {
		provider  string
		operation string
		key       string
	}{
		{"builtin-tools", "code_execute", "bt-1"},
		{"operation", "aura_cron_add", "op-ended-1"},
		{"email", "send_message", "em-1"},
		{"discord", "send_message", "dc-1"},
		{"telegram", "send_message", "tg-1"},
		{"git-sync", "push", "gs-1"},
	}
	var shouldSweep []*Intent
	for _, tc := range expiredProviders {
		shouldSweep = append(shouldSweep, seedStartedIntent(t, j, tc.provider, tc.operation, tc.key, ""))
	}
	nullLease := seedStartedIntent(t, j, "builtin-tools", "shell_exec", "null-lease", "")
	if _, err := j.db.ExecContext(t.Context(), `UPDATE effect_intent SET lease_expires_at = NULL WHERE id = ?`, nullLease.ID); err != nil {
		t.Fatalf("clear lease_expires_at: %v", err)
	}
	shouldSweep = append(shouldSweep, nullLease)

	clock.Advance(leaseDuration + time.Second)
	live := seedStartedIntent(t, j, "builtin-tools", "shell_exec", "live-1", "")

	report, err := j.SweepExpired(t.Context(), SweepOptions{
		BatchSize: 2,
		ActiveCheck: func(_ context.Context, candidates []Intent) (map[string]bool, error) {
			active := map[string]bool{}
			for i := range candidates {
				if deferredIDs[candidates[i].ID] {
					active[candidates[i].ID] = true
				}
			}
			return active, nil
		},
	})
	if err != nil {
		t.Fatalf("SweepExpired: %v", err)
	}
	if report.Scanned != len(deferredIDs)+len(shouldSweep) || report.Claimed != len(shouldSweep) {
		t.Fatalf("report = %+v, want scanned=%d claimed=%d", report, len(deferredIDs)+len(shouldSweep), len(shouldSweep))
	}
	for id := range deferredIDs {
		got, err := j.Get(t.Context(), id)
		if err != nil || got.State != StateStarted {
			t.Fatalf("deferred intent %s = %+v, %v; want started", id, got, err)
		}
	}
	for _, intent := range shouldSweep {
		got, err := j.Get(t.Context(), intent.ID)
		if err != nil || got.State != StateUnknown {
			t.Fatalf("expired intent %s (%s) = %+v, %v; want unknown", intent.ID, intent.Provider, got, err)
		}
	}
	gotLive, err := j.Get(t.Context(), live.ID)
	if err != nil || gotLive.State != StateStarted {
		t.Fatalf("live intent = %+v, %v; want started", gotLive, err)
	}
}

func TestSweeperRunPeriodicWithSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		j, _ := newJournalOnClock(t, durable.RealClock(), nil)
		intent := seedStartedIntent(t, j, "builtin-tools", "code_execute", "synctest-sweep", "")
		sweeper, err := NewSweeper(j, SweepOptions{Interval: DefaultSweepInterval})
		if err != nil {
			t.Fatalf("NewSweeper: %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			sweeper.Run(ctx)
		}()

		time.Sleep(DefaultSweepInterval)
		synctest.Wait()
		got, err := j.Get(t.Context(), intent.ID)
		if err != nil || got.State != StateStarted {
			t.Fatalf("before expiry state = %+v, %v; want started", got, err)
		}

		time.Sleep(leaseDuration)
		synctest.Wait()
		got, err = j.Get(t.Context(), intent.ID)
		if err != nil || got.State != StateUnknown {
			t.Fatalf("after expiry state = %+v, %v; want unknown", got, err)
		}

		cancel()
		<-done
	})
}

type stubReconciler struct {
	evidence Evidence
	err      error
}

func (s stubReconciler) Reconcile(context.Context, *Intent) (Evidence, error) {
	return s.evidence, s.err
}

func TestReconcilerRegistryExactAndFallbackAndNonIdempotent(t *testing.T) {
	reg := NewReconcilerRegistry()
	fallback := stubReconciler{evidence: Evidence{Definitive: true, Succeeded: false, SafeErrorCode: "fallback"}}
	exact := stubReconciler{evidence: Evidence{Definitive: true, Succeeded: true}}
	if err := reg.Register("builtin-tools", "", nil, fallback); err != nil {
		t.Fatalf("Register fallback: %v", err)
	}
	if err := reg.Register("builtin-tools", "email_send", nil, exact); err != nil {
		t.Fatalf("Register exact: %v", err)
	}
	p, r, ok := reg.Resolve("builtin-tools", "email_send")
	if !ok || p.SupportsIdempotency() {
		t.Fatalf("Resolve exact = ok=%t idempotent=%t", ok, p.SupportsIdempotency())
	}
	ev, _ := r.Reconcile(t.Context(), &Intent{})
	if !ev.Succeeded {
		t.Fatalf("exact reconciler did not win: %+v", ev)
	}
	_, r2, ok := reg.Resolve("builtin-tools", "other")
	if !ok {
		t.Fatal("fallback reconciler not resolved")
	}
	ev2, _ := r2.Reconcile(t.Context(), &Intent{})
	if ev2.SafeErrorCode != "fallback" {
		t.Fatalf("fallback evidence = %+v", ev2)
	}
	if _, _, ok := reg.Resolve("unknown-provider", "op"); ok {
		t.Fatal("unexpected reconciler resolved")
	}
}
