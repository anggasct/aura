package operation

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestOperationReconcilerTransactionalAndNonTransactional(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, effect.Schema(), Schema())
	clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC))
	catalogs := []Catalog{
		{
			Group: Group{Name: "cron", Summary: "cron"},
			Descriptors: []Descriptor{
				{ID: "cron.add", Exposure: ExposureAgent, Risk: RiskChange, Commit: CommitTransactional},
				{ID: "cron.sync", Exposure: ExposureAgent, Risk: RiskChange, Commit: CommitExternalIdempotent},
			},
		},
	}
	rec, err := NewReconciler(db, catalogs, clock)
	if err != nil {
		t.Fatalf("NewReconciler: %v", err)
	}
	store := receiptStore{db: db}
	if err := store.insert(t.Context(), &receipt{
		key:       "key-ok",
		operation: "cron.add",
		digest:    "unrelated-toolbroker-digest",
		surface:   SurfaceAgent,
		result:    json.RawMessage(`{"id":"job-1"}`),
		createdAt: clock.Now(),
	}); err != nil {
		t.Fatalf("insert receipt: %v", err)
	}

	ev, err := rec.Reconcile(t.Context(), &effect.Intent{
		IdempotencyKey: "key-ok",
		Operation:      ToolName("cron.add"),
		RequestDigest:  "different-effect-payload-digest",
		PreparedAt:     clock.Now(),
	})
	if err != nil || !ev.Definitive || !ev.Succeeded {
		t.Fatalf("reconcile tool name = %+v, %v; want definitive succeeded", ev, err)
	}

	ev, err = rec.Reconcile(t.Context(), &effect.Intent{
		IdempotencyKey: "key-ok",
		Operation:      "cron.add",
		PreparedAt:     clock.Now(),
	})
	if err != nil || !ev.Definitive || !ev.Succeeded {
		t.Fatalf("reconcile descriptor id = %+v, %v; want definitive succeeded", ev, err)
	}

	if err := store.insert(t.Context(), &receipt{
		key:       "key-mismatch",
		operation: "cron.delete",
		digest:    "d",
		surface:   SurfaceChat,
		result:    json.RawMessage(`{}`),
		createdAt: clock.Now(),
	}); err != nil {
		t.Fatalf("insert mismatch receipt: %v", err)
	}
	if _, err := rec.Reconcile(t.Context(), &effect.Intent{
		IdempotencyKey: "key-mismatch",
		Operation:      "cron.add",
		PreparedAt:     clock.Now(),
	}); err == nil {
		t.Fatal("mismatched receipt operation succeeded, want error")
	}

	ev, err = rec.Reconcile(t.Context(), &effect.Intent{
		IdempotencyKey: "key-absent-fresh",
		Operation:      ToolName("cron.add"),
		PreparedAt:     clock.Now().Add(-time.Hour),
	})
	if err != nil || !ev.Definitive || ev.Succeeded || ev.SafeErrorCode != string(ErrorCodeNotCommitted) {
		t.Fatalf("absent within retention = %+v, %v; want definitive failed %s", ev, err, ErrorCodeNotCommitted)
	}

	ev, err = rec.Reconcile(t.Context(), &effect.Intent{
		IdempotencyKey: "key-absent-old",
		Operation:      ToolName("cron.add"),
		PreparedAt:     clock.Now().Add(-ReceiptRetention - time.Minute),
	})
	if err != nil || ev.Definitive {
		t.Fatalf("absent past retention = %+v, %v; want non-definitive", ev, err)
	}

	ev, err = rec.Reconcile(t.Context(), &effect.Intent{
		IdempotencyKey: "key-ext",
		Operation:      "cron.sync",
		PreparedAt:     clock.Now(),
	})
	if err != nil || ev.Definitive {
		t.Fatalf("non-transactional = %+v, %v; want non-definitive", ev, err)
	}
}
