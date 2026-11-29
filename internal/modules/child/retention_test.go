package child

import (
	"slices"
	"testing"
	"time"
)

func TestProtectedSessionsCoversActiveRecentAndDurableRetainedChildren(t *testing.T) {
	_, db := newTestStore(t)
	ctx := t.Context()

	oldTime := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	recentTime := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	cutoff := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)

	rows := []struct {
		id         string
		parentSess string
		childSess  string
		state      string
		updatedAt  time.Time
		durableKey string
	}{
		{id: "c-queued", parentSess: "p-queued", childSess: "ch-queued", state: StatusQueued, updatedAt: oldTime, durableKey: "child/c-queued"},
		{id: "c-running", parentSess: "p-running", childSess: "ch-running", state: StatusRunning, updatedAt: oldTime, durableKey: "child/c-running"},
		{id: "c-recent", parentSess: "p-recent", childSess: "ch-recent", state: StatusSucceeded, updatedAt: recentTime, durableKey: "child/c-recent"},
		{id: "c-old", parentSess: "p-old", childSess: "ch-old", state: StatusSucceeded, updatedAt: oldTime, durableKey: "child/c-old"},
	}

	for _, r := range rows {
		seedChildSessions(t, db, r.parentSess, r.childSess)
		ts := r.updatedAt.Format(time.RFC3339Nano)
		if _, err := db.ExecContext(ctx,
			`INSERT INTO child_run (id, idempotency_key, parent_session_id, parent_turn_id, parent_invocation_id, child_session_id, durable_key, context_digest, grants_json, budget_json, state, deadline, created_at, updated_at)
			 VALUES (?, ?, ?, 't-1', ?, ?, ?, 'dig', '[]', '{}', ?, ?, ?, ?)`,
			r.id, "idem-"+r.id, r.parentSess, "inv-"+r.id, r.childSess, r.durableKey, r.state, ts, ts, ts,
		); err != nil {
			t.Fatalf("insert child_run %s: %v", r.id, err)
		}
	}

	queryIDs := []string{
		"p-queued", "ch-queued",
		"p-running", "ch-running",
		"p-recent", "ch-recent",
		"p-old", "ch-old",
		"unrelated",
	}
	protected, durableKeys, err := ProtectedSessions(ctx, db, queryIDs, cutoff)
	if err != nil {
		t.Fatalf("ProtectedSessions: %v", err)
	}

	for _, wantProtected := range []string{"p-queued", "ch-queued", "p-running", "ch-running", "p-recent", "ch-recent"} {
		if !protected[wantProtected] {
			t.Fatalf("session %q should be protected", wantProtected)
		}
	}
	for _, wantUnprotected := range []string{"p-old", "ch-old", "unrelated"} {
		if protected[wantUnprotected] {
			t.Fatalf("session %q should not be directly protected", wantUnprotected)
		}
	}
	for _, sid := range []string{"p-old", "ch-old"} {
		if !slices.Equal(durableKeys[sid], []string{"child/c-old"}) {
			t.Fatalf("durableKeys[%q] = %v, want [child/c-old]", sid, durableKeys[sid])
		}
	}
	if len(durableKeys["unrelated"]) != 0 {
		t.Fatalf("durableKeys[unrelated] = %v, want empty", durableKeys["unrelated"])
	}
}
