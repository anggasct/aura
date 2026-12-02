package effect

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestJournalResolveByOperatorFencesZombieHolder(t *testing.T) {
	t.Run("takes over expired started intent, fences old lease token, and writes consumed audit", func(t *testing.T) {
		j, db, clock := newClockedJournal(t)
		prepared := mustPrepare(t, j, validPrepare(1))
		started := mustStart(t, j, prepared.ID)

		if _, err := j.ResolveByOperator(t.Context(), &OperatorResolutionRequest{
			IntentID:  started.ID,
			Succeeded: true,
			OwnerID:   "owner-1",
			Reason:    "still live",
		}); !fault.HasCode(err, ErrorCodeInProgress) {
			t.Fatalf("live lease ResolveByOperator err = %v, want %s", err, ErrorCodeInProgress)
		}

		lapseLeases(clock)

		resolved, err := j.ResolveByOperator(t.Context(), &OperatorResolutionRequest{
			IntentID:  started.ID,
			Succeeded: true,
			OwnerID:   "owner-1",
			Reason:    "confirmed in channel",
		})
		if err != nil {
			t.Fatalf("ResolveByOperator after lease expiry: %v", err)
		}
		if resolved.State != StateSucceeded {
			t.Fatalf("resolved.State = %s, want %s", resolved.State, StateSucceeded)
		}
		if resolved.FinishedAt == nil || resolved.ReconciledAt == nil {
			t.Fatalf("expected finished_at and reconciled_at to be set: %+v", resolved)
		}

		if _, err := j.Succeed(t.Context(), started.ID, started.LeaseToken, json.RawMessage(`{"id":"m1"}`)); !fault.HasCode(err, ErrorCodeLeaseLost) {
			t.Fatalf("zombie Succeed err = %v, want %s", err, ErrorCodeLeaseLost)
		}
		if _, err := j.Fail(t.Context(), started.ID, started.LeaseToken, "late_error"); !fault.HasCode(err, ErrorCodeLeaseLost) {
			t.Fatalf("zombie Fail err = %v, want %s", err, ErrorCodeLeaseLost)
		}
		if _, err := j.MarkUnknown(t.Context(), started.ID, started.LeaseToken); !fault.HasCode(err, ErrorCodeLeaseLost) {
			t.Fatalf("zombie MarkUnknown err = %v, want %s", err, ErrorCodeLeaseLost)
		}

		var action, ownerID, reason, requestDigest, issuedAt, expiresAt, consumedAt string
		err = db.QueryRowContext(t.Context(), `
			SELECT action, owner_id, reason, request_digest, issued_at, expires_at, consumed_at
			FROM effect_approval WHERE intent_id = ?`, started.ID).Scan(
			&action, &ownerID, &reason, &requestDigest, &issuedAt, &expiresAt, &consumedAt,
		)
		if err != nil {
			t.Fatalf("query effect_approval: %v", err)
		}
		if action != string(ApprovalActionMarkSucceeded) || ownerID != "owner-1" || reason != "confirmed in channel" || requestDigest != prepared.RequestDigest {
			t.Fatalf("audit row mismatch: action=%q owner=%q reason=%q digest=%q", action, ownerID, reason, requestDigest)
		}
		if issuedAt == "" || issuedAt != expiresAt || issuedAt != consumedAt {
			t.Fatalf("audit timestamps mismatch: issued=%q expires=%q consumed=%q", issuedAt, expiresAt, consumedAt)
		}
	})

	t.Run("marks unknown intent failed with custom safe error code and refuses terminal or prepared intents", func(t *testing.T) {
		j, db, clock := newClockedJournal(t)

		preparedOnly := mustPrepare(t, j, validPrepare(1))
		if _, err := j.ResolveByOperator(t.Context(), &OperatorResolutionRequest{
			IntentID:      preparedOnly.ID,
			Succeeded:     false,
			SafeErrorCode: "broadcast_operator_abandoned",
			OwnerID:       "owner-1",
			Reason:        "cannot resolve prepared",
		}); !fault.HasCode(err, ErrorCodeTransitionInvalid) {
			t.Fatalf("prepared intent err = %v, want %s", err, ErrorCodeTransitionInvalid)
		}

		prepared := mustPrepare(t, j, validPrepare(2))
		started := mustStart(t, j, prepared.ID)
		if _, err := j.MarkUnknown(t.Context(), started.ID, started.LeaseToken); err != nil {
			t.Fatalf("MarkUnknown: %v", err)
		}

		resolved, err := j.ResolveByOperator(t.Context(), &OperatorResolutionRequest{
			IntentID:      started.ID,
			Succeeded:     false,
			SafeErrorCode: "broadcast_operator_abandoned",
			OwnerID:       "owner-1",
			Reason:        "operator abandoned",
		})
		if err != nil {
			t.Fatalf("ResolveByOperator failed: %v", err)
		}
		if resolved.State != StateFailed || resolved.SafeErrorCode != "broadcast_operator_abandoned" {
			t.Fatalf("resolved = %+v, want failed with broadcast_operator_abandoned", resolved)
		}

		if _, err := j.ResolveByOperator(t.Context(), &OperatorResolutionRequest{
			IntentID:  started.ID,
			Succeeded: true,
			OwnerID:   "owner-1",
			Reason:    "second resolution",
		}); !fault.HasCode(err, ErrorCodeTransitionInvalid) {
			t.Fatalf("terminal intent err = %v, want %s", err, ErrorCodeTransitionInvalid)
		}

		var approvals int
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM effect_approval WHERE intent_id = ?`, started.ID).Scan(&approvals); err != nil {
			t.Fatalf("count approvals: %v", err)
		}
		if approvals != 1 {
			t.Fatalf("approvals = %d, want 1", approvals)
		}

		reportWithinWindow, err := j.Prune(t.Context(), clock.Now().Add(45*24*60*60*1e9))
		if err != nil {
			t.Fatalf("Prune within audit retention: %v", err)
		}
		if reportWithinWindow.Deleted != 0 || reportWithinWindow.DeletedAudits != 0 || reportWithinWindow.PreservedAudits != 1 {
			t.Fatalf("prune within audit window = %+v, want Deleted=0 DeletedAudits=0 PreservedAudits=1", reportWithinWindow)
		}

		reportExpired, err := j.Prune(t.Context(), clock.Now().Add(365*24*60*60*1e9))
		if err != nil {
			t.Fatalf("Prune after audit retention: %v", err)
		}
		if reportExpired.Deleted != 0 || reportExpired.DeletedAudits != 1 || reportExpired.PreservedAudits != 0 {
			t.Fatalf("prune expired audit = %+v, want Deleted=0 DeletedAudits=1 PreservedAudits=0", reportExpired)
		}
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM effect_approval WHERE intent_id = ?`, started.ID).Scan(&approvals); err != nil {
			t.Fatalf("count approvals after expiry: %v", err)
		}
		if approvals != 0 {
			t.Fatalf("approvals after expiry = %d, want 0", approvals)
		}
	})

	t.Run("rolls back cleanly when outer transaction aborts and validates input", func(t *testing.T) {
		j, db, _ := newClockedJournal(t)

		if _, err := j.ResolveByOperator(t.Context(), nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("nil req err = %v, want %s", err, ErrorCodeInvalidArgument)
		}
		if _, err := j.ResolveByOperator(t.Context(), &OperatorResolutionRequest{
			IntentID: "missing",
			OwnerID:  "owner-1",
			Reason:   "missing intent",
		}); !fault.HasCode(err, ErrorCodeNotFound) {
			t.Fatalf("missing intent err = %v, want %s", err, ErrorCodeNotFound)
		}
		if _, err := j.ResolveByOperator(t.Context(), &OperatorResolutionRequest{
			IntentID: "eff-1",
			OwnerID:  " ",
			Reason:   strings.Repeat("x", maxApprovalReasonLen+1),
		}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("invalid req err = %v, want %s", err, ErrorCodeInvalidArgument)
		}

		prepared := mustPrepare(t, j, validPrepare(1))
		started := mustStart(t, j, prepared.ID)
		if _, err := j.MarkUnknown(t.Context(), started.ID, started.LeaseToken); err != nil {
			t.Fatalf("MarkUnknown: %v", err)
		}

		sentinel := errors.New("outer abort")
		err := sqlite.RunInTx(t.Context(), db, func(txCtx context.Context) error {
			if _, err := j.ResolveByOperator(txCtx, &OperatorResolutionRequest{
				IntentID:  started.ID,
				Succeeded: true,
				OwnerID:   "owner-1",
				Reason:    "will rollback",
			}); err != nil {
				return err
			}
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("outer tx err = %v, want %v", err, sentinel)
		}

		got, err := j.Get(t.Context(), started.ID)
		if err != nil {
			t.Fatalf("Get after rollback: %v", err)
		}
		if got.State != StateUnknown {
			t.Fatalf("state after rollback = %s, want %s", got.State, StateUnknown)
		}
		var approvals int
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM effect_approval WHERE intent_id = ?`, started.ID).Scan(&approvals); err != nil {
			t.Fatalf("count approvals: %v", err)
		}
		if approvals != 0 {
			t.Fatalf("approvals after rollback = %d, want 0", approvals)
		}
	})

	t.Run("suppresses all observations when outer transaction aborts after expired started takeover", func(t *testing.T) {
		clock := durabletest.NewManualClock(testEpoch)
		db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
		if err := seedSession(t, db); err != nil {
			t.Fatalf("seed session: %v", err)
		}
		var obsMu sync.Mutex
		var observed []Observation
		spy := observerFunc(func(_ context.Context, obs Observation) {
			obsMu.Lock()
			observed = append(observed, obs)
			obsMu.Unlock()
		})
		j, err := NewJournal(db, Options{
			Clock:    clock,
			Logger:   slog.New(slog.DiscardHandler),
			Turns:    turnstore.NewTurnStore(db),
			Observer: spy,
		})
		if err != nil {
			t.Fatalf("NewJournal: %v", err)
		}

		prepared := mustPrepare(t, j, validPrepare(1))
		started := mustStart(t, j, prepared.ID)
		lapseLeases(clock)

		obsMu.Lock()
		observed = nil
		obsMu.Unlock()

		sentinel := errors.New("outer abort after takeover")
		err = sqlite.RunInTx(t.Context(), db, func(txCtx context.Context) error {
			if _, resolveErr := j.ResolveByOperator(txCtx, &OperatorResolutionRequest{
				IntentID:  started.ID,
				Succeeded: true,
				OwnerID:   "owner-1",
				Reason:    "aborted resolution",
			}); resolveErr != nil {
				return resolveErr
			}
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("outer tx err = %v, want %v", err, sentinel)
		}

		obsMu.Lock()
		leaked := append([]Observation(nil), observed...)
		obsMu.Unlock()
		if len(leaked) != 0 {
			t.Fatalf("observations leaked on rollback = %+v, want 0", leaked)
		}
		got, err := j.Get(t.Context(), started.ID)
		if err != nil {
			t.Fatalf("Get after rollback: %v", err)
		}
		if got.State != StateStarted {
			t.Fatalf("state after rollback = %s, want %s", got.State, StateStarted)
		}
	})
}
