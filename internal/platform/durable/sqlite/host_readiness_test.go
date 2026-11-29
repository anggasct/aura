package sqlite

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func waitLeaseHealthy(t *testing.T, rt *Runtime, want bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if rt.LeaseHealthy() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("LeaseHealthy() = %t, want %t", rt.LeaseHealthy(), want)
}

func TestRuntimeLeaseHealthyTracksAcquireLossAndRestore(t *testing.T) {
	var nilRuntime *Runtime
	if nilRuntime.LeaseHealthy() {
		t.Fatal("nil runtime reported healthy lease")
	}

	db := sqlitetest.OpenMigrated(t, Schema())
	rt, err := New(&Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		HostTTL:      90 * time.Millisecond,
		PollInterval: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if rt.LeaseHealthy() {
		t.Fatal("LeaseHealthy before Acquire = true, want false")
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := rt.Acquire(ctx); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if !rt.LeaseHealthy() {
		t.Fatal("LeaseHealthy after Acquire = false, want true")
	}

	done := make(chan error, 1)
	go func() { done <- rt.Run(ctx) }()
	waitLeaseHealthy(t, rt, true)

	if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER block_durable_host_insert BEFORE INSERT ON durable_host BEGIN SELECT RAISE(ABORT, 'lease blocked'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `DELETE FROM durable_host`); err != nil {
		t.Fatalf("delete lease: %v", err)
	}
	waitLeaseHealthy(t, rt, false)

	if _, err := db.ExecContext(t.Context(), `DROP TRIGGER block_durable_host_insert`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	waitLeaseHealthy(t, rt, true)

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop on cancel")
	}
	if rt.LeaseHealthy() {
		t.Fatal("LeaseHealthy after Run stopped = true, want false")
	}
}
