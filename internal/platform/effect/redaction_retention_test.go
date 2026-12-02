package effect

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestPrepareWithStoredRequestRedactsPersistedAndObservedIntent(t *testing.T) {
	clock := durabletest.NewManualClock(testEpoch)
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	if err := seedSession(t, db); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	var observations []Observation
	j, err := NewJournal(db, Options{
		Clock:  clock,
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
		Observer: observerFunc(func(_ context.Context, obs Observation) {
			observations = append(observations, obs)
		}),
	})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}

	fullReq := json.RawMessage(`{"tool_name":"exec","tool_version":"v1","arguments":{"command":["echo","super-secret-arg"]}}`)
	storedReq := json.RawMessage(`{"tool_name":"exec","tool_version":"v1"}`)
	req := validPrepare(1)
	req.Request = fullReq
	req.StoredRequest = storedReq

	intent, err := j.Prepare(t.Context(), req)
	if err != nil {
		t.Fatalf("Prepare redacted: %v", err)
	}
	if !intent.RequestRedacted {
		t.Fatalf("returned intent.RequestRedacted = false, want true")
	}
	if strings.Contains(string(intent.RequestJSON), "super-secret-arg") {
		t.Fatalf("returned intent.RequestJSON leaked raw argument: %s", intent.RequestJSON)
	}
	if string(intent.RequestJSON) != `{"tool_name":"exec","tool_version":"v1"}` {
		t.Fatalf("returned intent.RequestJSON = %s", intent.RequestJSON)
	}
	wantNormalized, err := normalizeRequest(fullReq)
	if err != nil {
		t.Fatalf("normalize fullReq: %v", err)
	}
	if intent.RequestDigest != digestRequest(wantNormalized) {
		t.Fatalf("intent.RequestDigest = %s, want %s", intent.RequestDigest, digestRequest(wantNormalized))
	}

	var storedJSON string
	var storedRedacted int
	if err := db.QueryRowContext(t.Context(),
		`SELECT request_json, request_redacted FROM effect_intent WHERE id = ?`, intent.ID,
	).Scan(&storedJSON, &storedRedacted); err != nil {
		t.Fatalf("query stored intent: %v", err)
	}
	if storedRedacted != 1 || strings.Contains(storedJSON, "super-secret-arg") {
		t.Fatalf("db row = (redacted=%d, json=%s)", storedRedacted, storedJSON)
	}

	reloaded, err := j.Get(t.Context(), intent.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !reloaded.RequestRedacted || string(reloaded.RequestJSON) != string(intent.RequestJSON) {
		t.Fatalf("Get reloaded = %+v", reloaded)
	}

	foundIntent, found, err := j.Lookup(t.Context(), req.Provider, req.Operation, req.IdempotencyKey, fullReq)
	if err != nil || !found || foundIntent.ID != intent.ID || !foundIntent.RequestRedacted {
		t.Fatalf("Lookup matching fullReq = (%+v, %v, %v)", foundIntent, found, err)
	}

	changedFull := json.RawMessage(`{"tool_name":"exec","tool_version":"v1","arguments":{"command":["echo","different-arg"]}}`)
	if _, _, err := j.Lookup(t.Context(), req.Provider, req.Operation, req.IdempotencyKey, changedFull); !fault.HasCode(err, ErrorCodeIdempotencyConflict) {
		t.Fatalf("Lookup changed fullReq err = %v, want %s", err, ErrorCodeIdempotencyConflict)
	}

	reqChanged := validPrepare(1)
	reqChanged.Request = changedFull
	reqChanged.StoredRequest = storedReq
	if _, err := j.Prepare(t.Context(), reqChanged); !fault.HasCode(err, ErrorCodeIdempotencyConflict) {
		t.Fatalf("Prepare changed fullReq err = %v, want %s", err, ErrorCodeIdempotencyConflict)
	}

	if len(observations) == 0 {
		t.Fatalf("expected observer call")
	}

	invalidCases := []struct {
		name     string
		stored   json.RawMessage
		wantCode ErrorCode
		seq      int
	}{
		{name: "invalid JSON stored request", stored: json.RawMessage(`{bad`), wantCode: ErrorCodeInvalidArgument, seq: 2},
		{name: "unsafe secret key in stored request", stored: json.RawMessage(`{"api_key":"raw-secret"}`), wantCode: ErrorCodeRequestUnsafe, seq: 3},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			badReq := validPrepare(tc.seq)
			badReq.StoredRequest = tc.stored
			if _, err := j.Prepare(t.Context(), badReq); !fault.HasCode(err, tc.wantCode) {
				t.Fatalf("Prepare(%s) err = %v, want %s", tc.name, err, tc.wantCode)
			}
		})
	}
}

func TestRetryWithApprovalPreservesRedactedAndRejectsTamperedUnredacted(t *testing.T) {
	t.Run("succeeds for redacted intent and propagates digest and flag", func(t *testing.T) {
		j, db, _ := newClockedJournal(t)
		req := validPrepare(1)
		req.Request = json.RawMessage(`{"tool_name":"exec","tool_version":"v1","arguments":{"command":["ls","-la"]}}`)
		req.StoredRequest = json.RawMessage(`{"tool_name":"exec","tool_version":"v1"}`)

		prepared := mustPrepare(t, j, req)
		started := mustStart(t, j, prepared.ID)
		if _, err := j.MarkUnknown(t.Context(), started.ID, started.LeaseToken); err != nil {
			t.Fatalf("MarkUnknown: %v", err)
		}
		approval, err := j.Approve(t.Context(), &ApprovalRequest{
			IntentID:  started.ID,
			Action:    ApprovalActionRetry,
			Reason:    "retry redacted intent",
			ExpiresIn: time.Minute,
		})
		if err != nil {
			t.Fatalf("Approve: %v", err)
		}
		retried, err := j.RetryWithApproval(t.Context(), started.ID, approval.Token)
		if err != nil {
			t.Fatalf("RetryWithApproval: %v", err)
		}
		if retried.RetryOf != started.ID || retried.RequestDigest != prepared.RequestDigest || !retried.RequestRedacted {
			t.Fatalf("retried = %+v, want retry_of=%s digest=%s redacted=true", retried, started.ID, prepared.RequestDigest)
		}
		reloaded, err := j.Get(t.Context(), retried.ID)
		if err != nil {
			t.Fatalf("Get retried: %v", err)
		}
		if !reloaded.RequestRedacted || reloaded.RequestDigest != prepared.RequestDigest || string(reloaded.RequestJSON) != `{"tool_name":"exec","tool_version":"v1"}` {
			t.Fatalf("reloaded retried = %+v", reloaded)
		}
		var redactedCol int
		if err := db.QueryRowContext(t.Context(), `SELECT request_redacted FROM effect_intent WHERE id = ?`, retried.ID).Scan(&redactedCol); err != nil || redactedCol != 1 {
			t.Fatalf("db request_redacted = %d, err = %v; want 1", redactedCol, err)
		}
	})

	t.Run("fails closed when unredacted request_json is tampered", func(t *testing.T) {
		j, db, _ := newClockedJournal(t)
		prepared := mustPrepare(t, j, validPrepare(1))
		if prepared.RequestRedacted {
			t.Fatalf("expected unredacted intent")
		}
		started := mustStart(t, j, prepared.ID)
		if _, err := j.MarkUnknown(t.Context(), started.ID, started.LeaseToken); err != nil {
			t.Fatalf("MarkUnknown: %v", err)
		}
		approval, err := j.Approve(t.Context(), &ApprovalRequest{
			IntentID:  started.ID,
			Action:    ApprovalActionRetry,
			Reason:    "tamper check",
			ExpiresIn: time.Minute,
		})
		if err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if _, err := db.ExecContext(t.Context(), `UPDATE effect_intent SET request_json = ? WHERE id = ?`, `{"tampered":true}`, started.ID); err != nil {
			t.Fatalf("tamper request_json: %v", err)
		}
		if _, err := j.RetryWithApproval(t.Context(), started.ID, approval.Token); !fault.HasCode(err, ErrorCodeApprovalInvalid) {
			t.Fatalf("tampered RetryWithApproval err = %v, want %s", err, ErrorCodeApprovalInvalid)
		}
	})
}

func TestPruneApprovedRetentionFKSafetyAndSessionUnpinning(t *testing.T) {
	ctx := t.Context()
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(base)
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	nowStr := base.Format(time.RFC3339Nano)
	for _, sess := range []string{"sess-default", "sess-approved-expired", "sess-approved-recent"} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES (?, 'owner-1', 'main', '{}', ?, ?)`,
			sess, nowStr, nowStr,
		); err != nil {
			t.Fatalf("seed session %s: %v", sess, err)
		}
	}

	referencedIDs := map[string]bool{}
	owners, err := NewDurableOwnerCheck(
		noopRunPresence{},
		WithReferencedIntentIDs(func(_ context.Context, ids []string) (map[string]bool, error) {
			out := make(map[string]bool)
			for _, id := range ids {
				if referencedIDs[id] {
					out[id] = true
				}
			}
			return out, nil
		}),
	)
	if err != nil {
		t.Fatalf("NewDurableOwnerCheck: %v", err)
	}
	j, err := NewJournal(db, Options{
		Clock:  clock,
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
	}, WithRetainedOwners(owners))
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}

	seedFinished := func(seq int, sessID string, finishedAt string) *Intent {
		t.Helper()
		req := validPrepare(seq)
		req.SessionID = sessID
		prep, err := j.Prepare(ctx, req)
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		st, err := j.Start(ctx, prep.ID)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if _, err := j.Succeed(ctx, st.ID, st.LeaseToken, json.RawMessage(`{"ok":true}`)); err != nil {
			t.Fatalf("Succeed: %v", err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE effect_intent SET finished_at = ?, updated_at = ? WHERE id = ?`, finishedAt, finishedAt, st.ID); err != nil {
			t.Fatalf("age finished intent: %v", err)
		}
		return st
	}

	seedApproved := func(seq int, sessID, finishedAt, approvalAt string) *Intent {
		t.Helper()
		req := validPrepare(seq)
		req.SessionID = sessID
		prep, err := j.Prepare(ctx, req)
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		st, err := j.Start(ctx, prep.ID)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if _, err := j.MarkUnknown(ctx, st.ID, st.LeaseToken); err != nil {
			t.Fatalf("MarkUnknown: %v", err)
		}
		if _, err := j.ResolveByOperator(ctx, &OperatorResolutionRequest{
			IntentID:  st.ID,
			Succeeded: true,
			OwnerID:   "owner-1",
			Reason:    "verified",
		}); err != nil {
			t.Fatalf("ResolveByOperator: %v", err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE effect_intent SET finished_at = ?, updated_at = ? WHERE id = ?`, finishedAt, finishedAt, st.ID); err != nil {
			t.Fatalf("age approved intent: %v", err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE effect_approval SET issued_at = ?, expires_at = ?, consumed_at = ? WHERE intent_id = ?`, approvalAt, approvalAt, approvalAt, st.ID); err != nil {
			t.Fatalf("age approval row: %v", err)
		}
		return st
	}

	tOldUnapproved := base.Add(-40 * 24 * time.Hour).Format(time.RFC3339Nano)
	tSameSecondFrac := base.Add(-30 * 24 * time.Hour).Add(500 * time.Millisecond).Format(time.RFC3339Nano)
	tApproved45d := base.Add(-45 * 24 * time.Hour).Format(time.RFC3339Nano)
	tApproved100d := base.Add(-100 * 24 * time.Hour).Format(time.RFC3339Nano)

	unapprovedExpired := seedFinished(1, "sess-default", tOldUnapproved)
	sameSecondFractional := seedFinished(2, "sess-default", tSameSecondFrac)
	refUnapproved := seedFinished(3, "sess-default", tOldUnapproved)
	referencedIDs[refUnapproved.ID] = true

	approvedWithin90d := seedApproved(4, "sess-approved-recent", tApproved45d, tApproved45d)
	approvedExpired := seedApproved(5, "sess-approved-expired", tApproved100d, tApproved100d)
	approvedRecentAudit := seedApproved(6, "sess-default", tApproved100d, tApproved45d)
	approvedReferenced := seedApproved(7, "sess-default", tApproved100d, tApproved100d)
	referencedIDs[approvedReferenced.ID] = true

	unknownReq := validPrepare(8)
	unknownReq.SessionID = "sess-default"
	unknownPrep, err := j.Prepare(ctx, unknownReq)
	if err != nil {
		t.Fatalf("Prepare unknown: %v", err)
	}
	unknownStarted, err := j.Start(ctx, unknownPrep.ID)
	if err != nil {
		t.Fatalf("Start unknown: %v", err)
	}
	if _, err := j.MarkUnknown(ctx, unknownStarted.ID, unknownStarted.LeaseToken); err != nil {
		t.Fatalf("MarkUnknown unknown: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE effect_intent SET updated_at = ? WHERE id = ?`, tApproved100d, unknownStarted.ID); err != nil {
		t.Fatalf("age unknown: %v", err)
	}

	protectedBefore, err := ProtectedSessions(ctx, db, []string{"sess-approved-expired", "sess-approved-recent"}, base.Add(-DefaultTerminalRetention))
	if err != nil {
		t.Fatalf("ProtectedSessions before prune: %v", err)
	}
	if !protectedBefore["sess-approved-expired"] || !protectedBefore["sess-approved-recent"] {
		t.Fatalf("ProtectedSessions before prune = %v, want both protected", protectedBefore)
	}

	report, err := j.Prune(ctx, base.Add(-DefaultTerminalRetention))
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if report.Deleted != 1 || report.DeletedAudits != 1 || report.PreservedAudits != 3 || report.PreservedRetained != 1 {
		t.Fatalf("Prune report = %+v, want Deleted=1 DeletedAudits=1 PreservedAudits=3 PreservedRetained=1", report)
	}

	if got := intentCount(t, db, "id = ?", unapprovedExpired.ID); got != 0 {
		t.Fatalf("unapprovedExpired count = %d, want 0", got)
	}
	if got := intentCount(t, db, "id = ?", sameSecondFractional.ID); got != 1 {
		t.Fatalf("sameSecondFractional count = %d, want 1", got)
	}
	if got := intentCount(t, db, "id = ?", refUnapproved.ID); got != 1 {
		t.Fatalf("refUnapproved count = %d, want 1", got)
	}
	if got := intentCount(t, db, "id = ?", approvedWithin90d.ID); got != 1 {
		t.Fatalf("approvedWithin90d count = %d, want 1", got)
	}
	if got := intentCount(t, db, "id = ?", approvedRecentAudit.ID); got != 1 {
		t.Fatalf("approvedRecentAudit count = %d, want 1", got)
	}
	if got := intentCount(t, db, "id = ?", approvedReferenced.ID); got != 1 {
		t.Fatalf("approvedReferenced count = %d, want 1", got)
	}
	if got := intentCount(t, db, "id = ?", unknownStarted.ID); got != 1 {
		t.Fatalf("unknown intent count = %d, want 1", got)
	}
	if got := intentCount(t, db, "id = ?", approvedExpired.ID); got != 0 {
		t.Fatalf("approvedExpired count = %d, want 0", got)
	}
	var approvalCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM effect_approval WHERE intent_id = ?`, approvedExpired.ID).Scan(&approvalCount); err != nil || approvalCount != 0 {
		t.Fatalf("approvedExpired effect_approval count = %d, err = %v; want 0", approvalCount, err)
	}

	protectedAfter, err := ProtectedSessions(ctx, db, []string{"sess-approved-expired", "sess-approved-recent"}, base.Add(-DefaultTerminalRetention))
	if err != nil {
		t.Fatalf("ProtectedSessions after prune: %v", err)
	}
	if protectedAfter["sess-approved-expired"] {
		t.Fatalf("sess-approved-expired remained protected after expired audit prune")
	}
	if !protectedAfter["sess-approved-recent"] {
		t.Fatalf("sess-approved-recent lost protection while within 90d audit window")
	}

	if _, err := db.ExecContext(ctx, `DELETE FROM session WHERE id = ?`, "sess-approved-expired"); err != nil {
		t.Fatalf("DELETE unpinned session failed with FK error: %v", err)
	}
}

type noopRunPresence struct{}

func (noopRunPresence) RetainedKeys(_ context.Context, _, _ []string) (retainedRuns, retainedTurns map[string]bool, err error) {
	return map[string]bool{}, map[string]bool{}, nil
}
