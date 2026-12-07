package commandcenter

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/turn"
)

type trackingCancelLauncher struct {
	mu        sync.Mutex
	db        *sql.DB
	t         *testing.T
	cancelled []string
}

func (l *trackingCancelLauncher) SpawnWorker(ctx context.Context, req *WorkerSpawnRequest) (WorkerSpawnResult, error) {
	childSess := "child:ch-" + req.WorkerName
	seedTestSession(ctx, l.t, l.db, childSess)
	return WorkerSpawnResult{
		ChildID:        "ch-" + req.WorkerName,
		ChildSessionID: childSess,
		AgentID:        req.TargetAgentID,
		State:          "running",
	}, nil
}

func (l *trackingCancelLauncher) MessageWorker(context.Context, string, string, string, bool, bool, string) error {
	return nil
}

func (l *trackingCancelLauncher) CancelWorker(_ context.Context, childID string) (string, error) {
	l.mu.Lock()
	l.cancelled = append(l.cancelled, childID)
	l.mu.Unlock()
	return "cancelled", nil
}

func (l *trackingCancelLauncher) GetWorker(context.Context, string) (WorkerStateView, bool, error) {
	return WorkerStateView{}, false, nil
}

func (l *trackingCancelLauncher) SubscribeSettlements(func(string)) func() {
	return func() {}
}

func TestCancelWorkerStopsOnlyTargetWorkerAndParentTurnCancelCascades(t *testing.T) {
	t.Parallel()
	db := openCommandCenterTestDB(t)
	seedTestSession(t.Context(), t, db, "sess-cc-cancel")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	launcher := &trackingCancelLauncher{db: db, t: t}
	mgr, err := NewManager(&ManagerDeps{
		Config:   Default(),
		Store:    store,
		Launcher: launcher,
		Now:      func() time.Time { return time.Date(2026, 12, 7, 6, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	snap, err := mgr.StartRun(t.Context(), &StartRunInput{
		SessionID:     "sess-cc-cancel",
		ParentTurnID:  "turn-cc-1",
		ParentAgentID: "main",
		ParentOrigin:  turn.OriginTerminal,
		Title:         "Parallel investigation",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	for _, name := range []string{"alpha", "beta"} {
		if _, err := mgr.SpawnWorker(t.Context(), &SpawnWorkerInput{
			RunID:         snap.RunID,
			WorkerName:    name,
			Role:          cc.WorkerRoleSpecialist,
			SessionID:     "sess-cc-cancel",
			TargetAgentID: "researcher",
			Task:          "work " + name,
		}); err != nil {
			t.Fatalf("SpawnWorker(%s): %v", name, err)
		}
	}

	afterWorker, err := mgr.CancelWorker(t.Context(), snap.RunID, "alpha")
	if err != nil {
		t.Fatalf("CancelWorker(alpha): %v", err)
	}
	if afterWorker.State != cc.RunStateRunning {
		t.Fatalf("run state = %q, want running after cancelling one worker", afterWorker.State)
	}
	states := map[string]string{}
	for _, w := range afterWorker.Workers {
		states[w.Name] = w.State
	}
	if states["alpha"] != "cancelled" || states["beta"] != "running" {
		t.Fatalf("worker states = %+v, want alpha=cancelled beta=running", states)
	}

	cancelledRuns, err := mgr.CancelRunsByParentTurn(t.Context(), "sess-cc-cancel", "turn-cc-1")
	if err != nil {
		t.Fatalf("CancelRunsByParentTurn: %v", err)
	}
	if cancelledRuns != 1 {
		t.Fatalf("cancelledRuns = %d, want 1", cancelledRuns)
	}
	finalSnap, err := mgr.GetSnapshot(t.Context(), snap.RunID, false)
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if finalSnap.State != cc.RunStateCancelled {
		t.Fatalf("final run state = %q, want cancelled", finalSnap.State)
	}
	launcher.mu.Lock()
	cancelledIDs := append([]string(nil), launcher.cancelled...)
	launcher.mu.Unlock()
	if len(cancelledIDs) != 2 || cancelledIDs[0] != "ch-alpha" || cancelledIDs[1] != "ch-beta" {
		t.Fatalf("cancelled child IDs = %v, want [ch-alpha ch-beta]", cancelledIDs)
	}
}
