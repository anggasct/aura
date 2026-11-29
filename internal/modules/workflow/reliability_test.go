package workflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type runtimeOnly struct {
	durable.Runtime
}

type panickingToolRunner struct{}

func (panickingToolRunner) Invoke(context.Context, string, json.RawMessage) (ToolStepResult, error) {
	panic("tool step panicked")
}

type gatedToolRunner struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *gatedToolRunner) Invoke(ctx context.Context, _ string, _ json.RawMessage) (ToolStepResult, error) {
	g.once.Do(func() { close(g.entered) })
	select {
	case <-g.release:
		return ToolStepResult{Output: json.RawMessage(`{"ok":true}`)}, nil
	case <-ctx.Done():
		return ToolStepResult{}, ctx.Err()
	}
}

type countingFlakyToolRunner struct {
	failCount atomic.Int32
	calls     atomic.Int32
}

func (c *countingFlakyToolRunner) Invoke(_ context.Context, _ string, _ json.RawMessage) (ToolStepResult, error) {
	n := c.calls.Add(1)
	if n <= c.failCount.Load() {
		return ToolStepResult{}, codedError(ErrorCodeStepFailed, "transient tool failure")
	}
	return ToolStepResult{Output: json.RawMessage(`{"ok":true}`)}, nil
}

type preemptingInvocation struct {
	durable.Invocation
	err error
}

func (p *preemptingInvocation) RunAction(context.Context, string, func(context.Context) ([]byte, error)) ([]byte, error) {
	return nil, p.err
}

func openReliabilityDB(t *testing.T) *sql.DB {
	t.Helper()
	return sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), effect.Schema(), storage.Schema(), Schema())
}

func newSQLiteDurableRuntime(t *testing.T, db *sql.DB, poll time.Duration) *durablesqlite.Runtime {
	t.Helper()
	rt, err := durablesqlite.New(&durablesqlite.Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		PollInterval: poll,
		HostTTL:      time.Second,
		StopGrace:    5 * time.Second,
	})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	return rt
}

func runDurableHost(t *testing.T, rt *durablesqlite.Runtime) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan error, 1)
	go func() {
		done <- rt.Run(ctx)
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("durable host Run: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Error("durable host did not stop")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

func waitForDurableState(t *testing.T, rt *durablesqlite.Runtime, key string, want durable.RunState, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, err := rt.Status(t.Context(), durable.RunRef{Key: key})
		if err == nil && status.State == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	status, err := rt.Status(t.Context(), durable.RunRef{Key: key})
	t.Fatalf("durable run %s state = %+v (err=%v), want %s", key, status, err, want)
}

func countTableRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func clearSpecCache(interpreter *Interpreter) {
	interpreter.specs.mu.Lock()
	clear(interpreter.specs.specs)
	interpreter.specs.mu.Unlock()
}

func invalidateReadFileTool(interpreter *Interpreter) {
	deps := testValidationDeps()
	deps.KnownTools = []string{"other_tool"}
	interpreter.setDeps(deps)
	clearSpecCache(interpreter)
}

func TestHandlerFailureBeforeFirstStepSettlesRunFailed(t *testing.T) {
	t.Run("uncompilable stored definition (serial host)", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		rt := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter := mustNewInterpreter(t, disk, rt, &Options{
			Tools:  &fakeToolRunner{},
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		installAll(t, interpreter, toolSpec("uncompilable"))
		run, err := interpreter.Start(t.Context(), "uncompilable", &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		invalidateReadFileTool(interpreter)

		stop := runDurableHost(t, rt)
		waitForDurableState(t, rt, run.DurableKey, durable.RunFailed, 5*time.Second)
		stop()

		stored, err := disk.Run(t.Context(), run.ID)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stored.Status != RunFailed {
			t.Fatalf("workflow_run status = %s, want %s", stored.Status, RunFailed)
		}
	})

	t.Run("corrupt run input (serial host)", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		rt := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter := mustNewInterpreter(t, disk, rt, &Options{
			Tools:  &fakeToolRunner{},
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		installAll(t, interpreter, toolSpec("corrupt-input"))
		run, err := interpreter.Start(t.Context(), "corrupt-input", &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if _, err := db.ExecContext(t.Context(), `UPDATE workflow_run SET input_json = '{"objective":123}' WHERE id = ?`, run.ID); err != nil {
			t.Fatalf("corrupt input_json: %v", err)
		}

		stop := runDurableHost(t, rt)
		waitForDurableState(t, rt, run.DurableKey, durable.RunFailed, 5*time.Second)
		stop()

		stored, err := disk.Run(t.Context(), run.ID)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stored.Status != RunFailed {
			t.Fatalf("workflow_run status = %s, want %s", stored.Status, RunFailed)
		}
	})

	t.Run("handler panic (serial host)", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		rt := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter := mustNewInterpreter(t, disk, rt, &Options{
			Tools:  panickingToolRunner{},
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		installAll(t, interpreter, toolSpec("panicking"))
		run, err := interpreter.Start(t.Context(), "panicking", &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}

		stop := runDurableHost(t, rt)
		waitForDurableState(t, rt, run.DurableKey, durable.RunFailed, 5*time.Second)
		stop()

		stored, err := disk.Run(t.Context(), run.ID)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stored.Status != RunFailed {
			t.Fatalf("workflow_run status = %s, want %s", stored.Status, RunFailed)
		}
	})

	t.Run("cancelled before first step (serial)", func(t *testing.T) {
		interpreter, fake, disk := serialTestSetup(t, &fakeToolRunner{})
		spec := toolSpec("cancelled-early")
		installAll(t, interpreter, spec)
		run, err := disk.newRun(t.Context(), spec, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("newRun: %v", err)
		}
		invalidateReadFileTool(interpreter)

		inv, _ := holdInvocation(t, fake, "holder-cancel-early")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := interpreter.DriveSerial(ctx, inv, run.ID); err == nil {
			t.Fatal("DriveSerial succeeded with uncompilable definition")
		}
		stored, err := disk.Run(t.Context(), run.ID)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stored.Status != RunCancelled {
			t.Fatalf("workflow_run status = %s, want %s", stored.Status, RunCancelled)
		}
	})

	t.Run("preempted before first step leaves run queued (serial)", func(t *testing.T) {
		interpreter, fake, disk := serialTestSetup(t, &fakeToolRunner{})
		spec := toolSpec("preempted-early")
		installAll(t, interpreter, spec)
		run, err := disk.newRun(t.Context(), spec, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("newRun: %v", err)
		}
		invalidateReadFileTool(interpreter)

		inv, _ := holdInvocation(t, fake, "holder-preempt-early")
		ctx, cancel := context.WithCancelCause(t.Context())
		cancel(durable.ErrHostStopping)
		if _, err := interpreter.DriveSerial(ctx, inv, run.ID); err == nil {
			t.Fatal("DriveSerial succeeded with uncompilable definition")
		}
		stored, err := disk.Run(t.Context(), run.ID)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stored.Status != RunQueued {
			t.Fatalf("workflow_run status = %s, want %s", stored.Status, RunQueued)
		}
	})

	t.Run("concurrent driver definition missing", func(t *testing.T) {
		interpreter, fake, disk := driverTestSetup(t, &fakeToolRunner{}, DriverConcurrent)
		spec := toolSpec("concurrent-missing")
		installAll(t, interpreter, spec)
		run, err := disk.newRun(t.Context(), spec, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("newRun: %v", err)
		}
		invalidateReadFileTool(interpreter)

		ref, err := fake.Start(t.Context(), durable.StartRequest{
			Handler: HandlerName,
			Key:     run.DurableKey,
			Payload: mustEncode(tickPayload{RunID: run.ID, DefinitionID: spec.ID, Version: spec.Version}),
		})
		if err != nil {
			t.Fatalf("fake.Start: %v", err)
		}
		fake.WaitReady(ref)

		stored, err := disk.Run(t.Context(), run.ID)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stored.Status != RunFailed {
			t.Fatalf("workflow_run status = %s, want %s", stored.Status, RunFailed)
		}
	})

	t.Run("child run uncompilable on driveSerial and driveInline", func(t *testing.T) {
		for _, mode := range []string{"driveSerial", "driveInline"} {
			t.Run(mode, func(t *testing.T) {
				interpreter, fake, disk := serialTestSetup(t, &fakeToolRunner{})
				leaf := toolSpec("leaf-uncompilable")
				top := composingSpec("top-uncompilable", "leaf-uncompilable")
				installAll(t, interpreter, leaf, top)
				parent, err := disk.newRun(t.Context(), top, &RunInput{}, ownerOrigin())
				if err != nil {
					t.Fatalf("newRun parent: %v", err)
				}
				child, err := interpreter.createChildRun(t.Context(), &childRunRequest{
					WorkflowID:  leaf.ID,
					Input:       &RunInput{},
					ParentRunID: parent.ID,
					Origin:      ownerOrigin(),
					DurableKey:  childDurableKey(childActionKey(parent.ID, "childa", 0)),
				})
				if err != nil {
					t.Fatalf("createChildRun: %v", err)
				}
				invalidateReadFileTool(interpreter)

				inv, _ := holdInvocation(t, fake, "holder-child-"+mode)
				var driveErr error
				if mode == "driveSerial" {
					_, driveErr = interpreter.driveSerial(t.Context(), inv, child.ID, nil)
				} else {
					_, driveErr = interpreter.driveInline(t.Context(), inv, child.ID, nil)
				}
				if driveErr == nil {
					t.Fatalf("%s succeeded with uncompilable child", mode)
				}
				stored, err := disk.Run(t.Context(), child.ID)
				if err != nil {
					t.Fatalf("Run child: %v", err)
				}
				if stored.Status != RunFailed {
					t.Fatalf("child workflow_run status = %s, want %s", stored.Status, RunFailed)
				}
			})
		}
	})
}

func TestStartIsAtomicWithDurableStart(t *testing.T) {
	t.Run("durable_run insert refused rolls back Start", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		rt := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter := mustNewInterpreter(t, disk, rt, &Options{
			Tools:  &fakeToolRunner{},
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		installAll(t, interpreter, toolSpec("atomic-refused"))

		if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER refuse_durable_run BEFORE INSERT ON durable_run BEGIN SELECT RAISE(ABORT, 'durable refused'); END`); err != nil {
			t.Fatalf("create trigger: %v", err)
		}
		if _, err := interpreter.Start(t.Context(), "atomic-refused", &RunInput{}, ownerOrigin()); err == nil {
			t.Fatal("Start succeeded although durable_run insert was refused")
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM workflow_run`); got != 0 {
			t.Fatalf("workflow_run rows = %d, want 0", got)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM workflow_step_run`); got != 0 {
			t.Fatalf("workflow_step_run rows = %d, want 0", got)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM session WHERE id LIKE 'wf-%'`); got != 0 {
			t.Fatalf("wf session rows = %d, want 0", got)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM durable_run`); got != 0 {
			t.Fatalf("durable_run rows = %d, want 0", got)
		}
	})

	t.Run("unregistered durable handler rolls back StartConfigured and retry succeeds", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		rt := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter := mustNewInterpreter(t, disk, runtimeOnly{Runtime: rt}, &Options{
			Tools:  &fakeToolRunner{},
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		installAll(t, interpreter, toolSpec("atomic-retry"))

		req := &ConfiguredStart{
			DefinitionID: "atomic-retry",
			Input:        &RunInput{},
			PrincipalID:  principal.OwnerID,
			Class:        principal.ClassOwner,
			DurableKey:   "sched-atomic-1",
		}
		if _, err := interpreter.StartConfigured(t.Context(), req); err == nil {
			t.Fatal("StartConfigured succeeded with unregistered durable handler")
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM workflow_run`); got != 0 {
			t.Fatalf("workflow_run rows = %d, want 0", got)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM session WHERE id LIKE 'wf-%'`); got != 0 {
			t.Fatalf("wf session rows = %d, want 0", got)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM durable_run`); got != 0 {
			t.Fatalf("durable_run rows = %d, want 0", got)
		}

		rt.RegisterHandler(HandlerName, interpreter.HandleSerial)
		run, err := interpreter.StartConfigured(t.Context(), req)
		if err != nil {
			t.Fatalf("retry StartConfigured: %v", err)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM workflow_run`); got != 1 {
			t.Fatalf("workflow_run rows = %d, want 1", got)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM durable_run`); got != 1 {
			t.Fatalf("durable_run rows = %d, want 1", got)
		}

		stop := runDurableHost(t, rt)
		waitForDurableState(t, rt, run.DurableKey, durable.RunSucceeded, 5*time.Second)
		stop()
		stored, err := disk.Run(t.Context(), run.ID)
		if err != nil || stored.Status != RunSucceeded {
			t.Fatalf("workflow_run = %+v (%v), want %s", stored, err, RunSucceeded)
		}
	})

	t.Run("durable start failure leaves tainted proposal claim unspent", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		rt := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter := mustNewInterpreter(t, disk, rt, &Options{
			Tools:  &fakeToolRunner{},
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		approveGenerated(t, interpreter, disk, "prop_atomic_durable", true)

		if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER refuse_durable_proposal BEFORE INSERT ON durable_run BEGIN SELECT RAISE(ABORT, 'durable refused'); END`); err != nil {
			t.Fatalf("create trigger: %v", err)
		}
		if _, err := interpreter.StartApproved(t.Context(), "prop_atomic_durable", &RunInput{}, ownerOrigin()); err == nil {
			t.Fatal("StartApproved succeeded although durable_run insert was refused")
		}
		if got := proposalRunID(t, disk, "prop_atomic_durable"); got != "" {
			t.Fatalf("proposal run_id = %q after refused durable start, want empty", got)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM workflow_run`); got != 0 {
			t.Fatalf("workflow_run rows = %d, want 0", got)
		}

		if _, err := db.ExecContext(t.Context(), `DROP TRIGGER refuse_durable_proposal`); err != nil {
			t.Fatalf("drop trigger: %v", err)
		}
		run, err := interpreter.StartApproved(t.Context(), "prop_atomic_durable", &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("retry StartApproved: %v", err)
		}
		if got := proposalRunID(t, disk, "prop_atomic_durable"); got != run.ID {
			t.Fatalf("proposal run_id = %q, want %q", got, run.ID)
		}
	})

	t.Run("concurrent keyed StartConfigured returns the same run", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		rt := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter := mustNewInterpreter(t, disk, rt, &Options{
			Tools:  &fakeToolRunner{},
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		installAll(t, interpreter, toolSpec("concurrent-keyed"))

		const workers = 8
		gate := make(chan struct{})
		type outcome struct {
			id  string
			err error
		}
		results := make(chan outcome, workers)
		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-gate
				summary, err := interpreter.StartConfigured(t.Context(), &ConfiguredStart{
					DefinitionID: "concurrent-keyed",
					Input:        &RunInput{},
					PrincipalID:  principal.OwnerID,
					Class:        principal.ClassOwner,
					DurableKey:   "concurrent-key-1",
				})
				var id string
				if summary != nil {
					id = summary.ID
				}
				results <- outcome{id: id, err: err}
			}()
		}
		close(gate)
		wg.Wait()
		close(results)

		var firstID string
		for res := range results {
			if res.err != nil {
				t.Fatalf("StartConfigured: %v", res.err)
			}
			if firstID == "" {
				firstID = res.id
			} else if res.id != firstID {
				t.Fatalf("run id = %q, want %q", res.id, firstID)
			}
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM workflow_run`); got != 1 {
			t.Fatalf("workflow_run rows = %d, want 1", got)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM durable_run`); got != 1 {
			t.Fatalf("durable_run rows = %d, want 1", got)
		}
	})

	t.Run("StartConfigured rejects reserved child prefix", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		rt := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter := mustNewInterpreter(t, disk, rt, &Options{
			Tools:  &fakeToolRunner{},
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		installAll(t, interpreter, toolSpec("reserved-prefix"))

		_, err := interpreter.StartConfigured(t.Context(), &ConfiguredStart{
			DefinitionID: "reserved-prefix",
			Input:        &RunInput{},
			PrincipalID:  principal.OwnerID,
			Class:        principal.ClassOwner,
			DurableKey:   ChildKeyPrefix + "forged",
		})
		if !hasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("StartConfigured err = %v, want %s", err, ErrorCodeInvalidArgument)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM workflow_run`); got != 0 {
			t.Fatalf("workflow_run rows = %d, want 0", got)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM durable_run`); got != 0 {
			t.Fatalf("durable_run rows = %d, want 0", got)
		}
	})
}

func TestTerminalStatusGuardAndCancelRace(t *testing.T) {
	t.Run("all terminal states reject every overwrite and keep updated_at", func(t *testing.T) {
		disk := newTestStore(t)
		spec := toolSpec("terminal-matrix")
		if err := disk.SaveDefinition(t.Context(), spec); err != nil {
			t.Fatalf("SaveDefinition: %v", err)
		}
		terminals := []string{RunSucceeded, RunFailed, RunCancelled}
		candidates := []string{RunQueued, RunRunning, RunSuspended, RunSucceeded, RunFailed, RunCancelled}
		const fixedTime = "2025-01-01T00:00:00Z"

		for _, terminal := range terminals {
			for _, candidate := range candidates {
				t.Run(terminal+"_to_"+candidate, func(t *testing.T) {
					run, err := disk.newRun(t.Context(), spec, &RunInput{}, ownerOrigin())
					if err != nil {
						t.Fatalf("newRun: %v", err)
					}
					if err := disk.SetRunStatus(t.Context(), run.ID, terminal); err != nil {
						t.Fatalf("SetRunStatus(%s): %v", terminal, err)
					}
					if _, err := disk.db.ExecContext(t.Context(), `UPDATE workflow_run SET updated_at = ? WHERE id = ?`, fixedTime, run.ID); err != nil {
						t.Fatalf("pin updated_at: %v", err)
					}
					if err := disk.SetRunStatus(t.Context(), run.ID, candidate); err != nil {
						t.Fatalf("SetRunStatus(%s): %v", candidate, err)
					}
					var gotStatus, gotUpdated string
					if err := disk.db.QueryRowContext(t.Context(), `SELECT status, updated_at FROM workflow_run WHERE id = ?`, run.ID).Scan(&gotStatus, &gotUpdated); err != nil {
						t.Fatalf("read row: %v", err)
					}
					if gotStatus != terminal || gotUpdated != fixedTime {
						t.Fatalf("status=%s updated_at=%s, want %s %s", gotStatus, gotUpdated, terminal, fixedTime)
					}
				})
			}
		}
	})

	t.Run("live host cancel race preserves cancelled status", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		rt := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		runner := &gatedToolRunner{entered: make(chan struct{}), release: make(chan struct{})}
		interpreter := mustNewInterpreter(t, disk, rt, &Options{
			Tools:  runner,
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		installAll(t, interpreter, toolSpec("cancel-race"))
		run, err := interpreter.Start(t.Context(), "cancel-race", &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}

		stop := runDurableHost(t, rt)
		select {
		case <-runner.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("tool step never started")
		}

		if _, err := db.ExecContext(t.Context(), `UPDATE durable_run SET cancel_requested = 1 WHERE key = ?`, run.DurableKey); err != nil {
			t.Fatalf("set cancel_requested: %v", err)
		}
		if err := disk.SetRunStatus(t.Context(), run.ID, RunCancelled); err != nil {
			t.Fatalf("SetRunStatus(cancelled): %v", err)
		}
		close(runner.release)

		waitForDurableState(t, rt, run.DurableKey, durable.RunCancelled, 5*time.Second)
		stop()

		stored, err := disk.Run(t.Context(), run.ID)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stored.Status != RunCancelled {
			t.Fatalf("workflow_run status = %s, want %s", stored.Status, RunCancelled)
		}
	})

	t.Run("cancelling parent offline cascades to active children and preserves succeeded sibling", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		rt := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter := mustNewInterpreter(t, disk, rt, &Options{
			Tools:  &fakeToolRunner{},
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		leaf := toolSpec("offline-leaf")
		mid := composingSpec("offline-mid", "offline-leaf")
		top := composingSpec("offline-top", "offline-mid")
		installAll(t, interpreter, leaf, mid, top)

		parent, err := interpreter.Start(t.Context(), top.ID, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("Start parent: %v", err)
		}
		if err := disk.SetRunStatus(t.Context(), parent.ID, RunRunning); err != nil {
			t.Fatalf("set parent running: %v", err)
		}
		c1, err := interpreter.createChildRun(t.Context(), &childRunRequest{
			WorkflowID: leaf.ID, Input: &RunInput{}, ParentRunID: parent.ID, Origin: ownerOrigin(),
			DurableKey: childDurableKey(childActionKey(parent.ID, "c1", 0)),
		})
		if err != nil {
			t.Fatalf("create c1: %v", err)
		}
		if err := disk.SetRunStatus(t.Context(), c1.ID, RunSucceeded); err != nil {
			t.Fatalf("set c1 succeeded: %v", err)
		}
		c2, err := interpreter.createChildRun(t.Context(), &childRunRequest{
			WorkflowID: mid.ID, Input: &RunInput{}, ParentRunID: parent.ID, Origin: ownerOrigin(),
			DurableKey: childDurableKey(childActionKey(parent.ID, "c2", 0)),
		})
		if err != nil {
			t.Fatalf("create c2: %v", err)
		}
		if err := disk.SetRunStatus(t.Context(), c2.ID, RunSuspended); err != nil {
			t.Fatalf("set c2 suspended: %v", err)
		}
		g2, err := interpreter.createChildRun(t.Context(), &childRunRequest{
			WorkflowID: leaf.ID, Input: &RunInput{}, ParentRunID: c2.ID, Origin: ownerOrigin(),
			DurableKey: childDurableKey(childActionKey(c2.ID, "g2", 0)),
		})
		if err != nil {
			t.Fatalf("create g2: %v", err)
		}
		if err := disk.SetRunStatus(t.Context(), g2.ID, RunRunning); err != nil {
			t.Fatalf("set g2 running: %v", err)
		}

		if err := interpreter.Cancel(t.Context(), parent.ID); err != nil {
			t.Fatalf("Cancel: %v", err)
		}

		durStatus, err := rt.Status(t.Context(), durable.RunRef{Key: parent.DurableKey})
		if err != nil || durStatus.State != durable.RunCancelled {
			t.Fatalf("durable_run status = %+v (%v), want %s", durStatus, err, durable.RunCancelled)
		}
		for _, tc := range []struct {
			name string
			id   string
			want string
		}{
			{"parent", parent.ID, RunCancelled},
			{"c1", c1.ID, RunSucceeded},
			{"c2", c2.ID, RunCancelled},
			{"g2", g2.ID, RunCancelled},
		} {
			got, err := disk.Run(t.Context(), tc.id)
			if err != nil {
				t.Fatalf("Run(%s): %v", tc.name, err)
			}
			if got.Status != tc.want {
				t.Errorf("%s status = %s, want %s", tc.name, got.Status, tc.want)
			}
		}
	})

	t.Run("cancelling an already succeeded parent does not touch rows", func(t *testing.T) {
		interpreter, _, disk := serialTestSetup(t, &fakeToolRunner{})
		leaf := toolSpec("done-leaf")
		top := composingSpec("done-top", "done-leaf")
		installAll(t, interpreter, leaf, top)

		parent, err := disk.newRun(t.Context(), top, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("newRun parent: %v", err)
		}
		child, err := interpreter.createChildRun(t.Context(), &childRunRequest{
			WorkflowID: leaf.ID, Input: &RunInput{}, ParentRunID: parent.ID, Origin: ownerOrigin(),
			DurableKey: childDurableKey(childActionKey(parent.ID, "childa", 0)),
		})
		if err != nil {
			t.Fatalf("createChildRun: %v", err)
		}
		if err := disk.SetRunStatus(t.Context(), parent.ID, RunSucceeded); err != nil {
			t.Fatalf("set parent succeeded: %v", err)
		}
		if err := disk.SetRunStatus(t.Context(), child.ID, RunSucceeded); err != nil {
			t.Fatalf("set child succeeded: %v", err)
		}
		const fixedTime = "2025-01-01T00:00:00Z"
		if _, err := disk.db.ExecContext(t.Context(), `UPDATE workflow_run SET updated_at = ? WHERE id IN (?, ?)`, fixedTime, parent.ID, child.ID); err != nil {
			t.Fatalf("pin updated_at: %v", err)
		}

		if err := disk.SetRunStatus(t.Context(), parent.ID, RunCancelled); err != nil {
			t.Fatalf("SetRunStatus(cancelled): %v", err)
		}
		for _, id := range []string{parent.ID, child.ID} {
			var status, updated string
			if err := disk.db.QueryRowContext(t.Context(), `SELECT status, updated_at FROM workflow_run WHERE id = ?`, id).Scan(&status, &updated); err != nil {
				t.Fatalf("read %s: %v", id, err)
			}
			if status != RunSucceeded || updated != fixedTime {
				t.Fatalf("run %s = (%s, %s), want (%s, %s)", id, status, updated, RunSucceeded, fixedTime)
			}
		}
	})
}

func TestChildRunCreationIsIdempotentAcrossCrashReplay(t *testing.T) {
	t.Run("crash between createChildRun commit and durable_action commit reuses the same child", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		tools := &countingFlakyToolRunner{}
		rt1 := newSQLiteDurableRuntime(t, db, 10*time.Second)
		interpreter1 := mustNewInterpreter(t, disk, runtimeOnly{Runtime: rt1}, &Options{
			Tools:  tools,
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		leaf := toolSpec("leaf")
		top := composingSpec("top", "leaf")
		installAll(t, interpreter1, leaf, top)

		life1Done := make(chan error, 1)
		rt1.RegisterHandler(HandlerName, func(ctx context.Context, inv durable.Invocation) error {
			err := interpreter1.HandleSerial(ctx, inv)
			select {
			case life1Done <- err:
			default:
			}
			return err
		})

		if _, err := db.ExecContext(t.Context(), `
CREATE TRIGGER preempt_after_child_create
AFTER INSERT ON workflow_run
WHEN NEW.parent_run_id IS NOT NULL
BEGIN
    UPDATE durable_run SET claim = claim + 1, owner = NULL WHERE state = 'running';
END`); err != nil {
			t.Fatalf("create trigger: %v", err)
		}

		stop1 := runDurableHost(t, rt1)
		parent, err := interpreter1.Start(t.Context(), top.ID, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		select {
		case <-life1Done:
		case <-time.After(5 * time.Second):
			t.Fatal("host life 1 handler did not return after preemption")
		}
		stop1()

		if got := countTableRows(t, db, `SELECT COUNT(*) FROM durable_action WHERE action_key LIKE '%/child'`); got != 0 {
			t.Fatalf("durable_action child rows after life 1 = %d, want 0", got)
		}
		var child1ID, child1Status string
		if err := db.QueryRowContext(t.Context(), `SELECT id, status FROM workflow_run WHERE definition_id = 'leaf'`).Scan(&child1ID, &child1Status); err != nil {
			t.Fatalf("read child1: %v", err)
		}
		if child1Status != RunQueued {
			t.Fatalf("child1 status after life 1 = %s, want %s", child1Status, RunQueued)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM workflow_run WHERE definition_id = 'leaf'`); got != 1 {
			t.Fatalf("leaf workflow_run rows after life 1 = %d, want 1", got)
		}
		parentAfterLife1, err := disk.Run(t.Context(), parent.ID)
		if err != nil || parentAfterLife1.Status != RunRunning {
			t.Fatalf("parent after life 1 = %+v (%v), want %s", parentAfterLife1, err, RunRunning)
		}
		durAfterLife1, err := rt1.Status(t.Context(), durable.RunRef{Key: parent.DurableKey})
		if err != nil || durAfterLife1.State != durable.RunRunning {
			t.Fatalf("durable_run after life 1 = %+v (%v), want %s", durAfterLife1, err, durable.RunRunning)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM session WHERE id = ?`, RunSessionID(child1ID)); got != 1 {
			t.Fatalf("child1 session rows after life 1 = %d, want 1", got)
		}

		if _, err := db.ExecContext(t.Context(), `DROP TRIGGER preempt_after_child_create`); err != nil {
			t.Fatalf("drop trigger: %v", err)
		}

		rt2 := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter2 := mustNewInterpreter(t, disk, rt2, &Options{
			Tools:  tools,
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		installAll(t, interpreter2, leaf, top)
		stop2 := runDurableHost(t, rt2)
		waitForDurableState(t, rt2, parent.DurableKey, durable.RunSucceeded, 5*time.Second)
		stop2()

		parentAfterLife2, err := disk.Run(t.Context(), parent.ID)
		if err != nil || parentAfterLife2.Status != RunSucceeded {
			t.Fatalf("parent after life 2 = %+v (%v), want %s", parentAfterLife2, err, RunSucceeded)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM workflow_run WHERE definition_id = 'leaf'`); got != 1 {
			t.Fatalf("leaf workflow_run rows after life 2 = %d, want 1", got)
		}
		childAfterLife2, err := disk.Run(t.Context(), child1ID)
		if err != nil || childAfterLife2.Status != RunSucceeded {
			t.Fatalf("child1 after life 2 = %+v (%v), want %s", childAfterLife2, err, RunSucceeded)
		}
		if got := countTableRows(t, db, `SELECT COUNT(*) FROM session WHERE id LIKE 'wf-%' AND id != ?`, RunSessionID(parent.ID)); got != 1 {
			t.Fatalf("child session rows after life 2 = %d, want 1", got)
		}
		var actionResult []byte
		if err := db.QueryRowContext(t.Context(), `SELECT result FROM durable_action WHERE action_key LIKE '%/child'`).Scan(&actionResult); err != nil {
			t.Fatalf("read child durable_action: %v", err)
		}
		if string(actionResult) != child1ID {
			t.Fatalf("durable_action child result = %q, want %q", string(actionResult), child1ID)
		}
		if got := tools.calls.Load(); got != 1 {
			t.Fatalf("tool calls = %d, want 1", got)
		}
	})

	t.Run("nested grandchild composition (top -> middle -> leaf) replay creates one run per level", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		tools := &countingFlakyToolRunner{}
		rt1 := newSQLiteDurableRuntime(t, db, 10*time.Second)
		interpreter1 := mustNewInterpreter(t, disk, runtimeOnly{Runtime: rt1}, &Options{
			Tools:  tools,
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		leaf := toolSpec("nest-leaf")
		middle := composingSpec("nest-middle", "nest-leaf")
		top := composingSpec("nest-top", "nest-middle")
		installAll(t, interpreter1, leaf, middle, top)

		life1Done := make(chan error, 1)
		rt1.RegisterHandler(HandlerName, func(ctx context.Context, inv durable.Invocation) error {
			err := interpreter1.HandleSerial(ctx, inv)
			select {
			case life1Done <- err:
			default:
			}
			return err
		})

		if _, err := db.ExecContext(t.Context(), `
CREATE TRIGGER preempt_nested_child
AFTER INSERT ON workflow_run
WHEN NEW.parent_run_id IS NOT NULL
BEGIN
    UPDATE durable_run SET claim = claim + 1, owner = NULL WHERE state = 'running';
END`); err != nil {
			t.Fatalf("create trigger: %v", err)
		}

		stop1 := runDurableHost(t, rt1)
		parent, err := interpreter1.Start(t.Context(), top.ID, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		select {
		case <-life1Done:
		case <-time.After(5 * time.Second):
			t.Fatal("host life 1 did not return")
		}
		stop1()

		if _, err := db.ExecContext(t.Context(), `DROP TRIGGER preempt_nested_child`); err != nil {
			t.Fatalf("drop trigger: %v", err)
		}

		rt2 := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter2 := mustNewInterpreter(t, disk, rt2, &Options{
			Tools:  tools,
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		installAll(t, interpreter2, leaf, middle, top)
		stop2 := runDurableHost(t, rt2)
		waitForDurableState(t, rt2, parent.DurableKey, durable.RunSucceeded, 5*time.Second)
		stop2()

		for _, defID := range []string{top.ID, middle.ID, leaf.ID} {
			if got := countTableRows(t, db, `SELECT COUNT(*) FROM workflow_run WHERE definition_id = ?`, defID); got != 1 {
				t.Fatalf("workflow_run count for %s = %d, want 1", defID, got)
			}
		}
		var midID, midKey, leafKey string
		if err := db.QueryRowContext(t.Context(), `SELECT id, durable_key FROM workflow_run WHERE definition_id = ?`, middle.ID).Scan(&midID, &midKey); err != nil {
			t.Fatalf("read middle run: %v", err)
		}
		if want := childDurableKey(childActionKey(parent.ID, "childa", 0)); midKey != want {
			t.Fatalf("middle durable_key = %q, want %q", midKey, want)
		}
		if err := db.QueryRowContext(t.Context(), `SELECT durable_key FROM workflow_run WHERE definition_id = ?`, leaf.ID).Scan(&leafKey); err != nil {
			t.Fatalf("read leaf run: %v", err)
		}
		if want := childDurableKey(childActionKey(midID, "childa", 0)); leafKey != want {
			t.Fatalf("leaf durable_key = %q, want %q", leafKey, want)
		}
		if got := tools.calls.Load(); got != 1 {
			t.Fatalf("tool calls = %d, want 1", got)
		}
	})

	t.Run("retrying a failed child step creates a distinct child per attempt", func(t *testing.T) {
		db := openReliabilityDB(t)
		disk := mustNewStore(t, db)
		tools := &countingFlakyToolRunner{}
		tools.failCount.Store(1)
		rt := newSQLiteDurableRuntime(t, db, 10*time.Millisecond)
		interpreter := mustNewInterpreter(t, disk, rt, &Options{
			Tools:  tools,
			Driver: DriverSerial,
			Logger: slog.New(slog.DiscardHandler),
		})
		leaf := toolSpec("retry-leaf")
		top := composingSpec("retry-top", "retry-leaf")
		top.Steps[0].Retry = RetryPolicy{Attempts: 1, Backoff: time.Millisecond}
		installAll(t, interpreter, leaf, top)

		stop := runDurableHost(t, rt)
		parent, err := interpreter.Start(t.Context(), top.ID, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitForDurableState(t, rt, parent.DurableKey, durable.RunSucceeded, 5*time.Second)
		stop()

		rows, err := db.QueryContext(t.Context(), `SELECT durable_key, status FROM workflow_run WHERE definition_id = ? ORDER BY durable_key`, leaf.ID)
		if err != nil {
			t.Fatalf("query leaf runs: %v", err)
		}
		defer func() { _ = rows.Close() }()
		type childRow struct {
			key    string
			status string
		}
		var got []childRow
		for rows.Next() {
			var r childRow
			if err := rows.Scan(&r.key, &r.status); err != nil {
				t.Fatalf("scan leaf run: %v", err)
			}
			got = append(got, r)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate leaf runs: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("leaf runs = %+v, want 2", got)
		}
		if !strings.HasSuffix(got[0].key, "/attempt/0/child") || got[0].status != RunFailed {
			t.Fatalf("attempt 0 child = %+v, want /attempt/0/child failed", got[0])
		}
		if !strings.HasSuffix(got[1].key, "/attempt/1/child") || got[1].status != RunSucceeded {
			t.Fatalf("attempt 1 child = %+v, want /attempt/1/child succeeded", got[1])
		}
	})

	t.Run("mismatched existing child durable key fails closed", func(t *testing.T) {
		interpreter, _, disk := serialTestSetup(t, &fakeToolRunner{})
		leafA := toolSpec("mismatch-a")
		leafB := toolSpec("mismatch-b")
		top := composingSpec("mismatch-top", "mismatch-a")
		installAll(t, interpreter, leafA, leafB, top)

		parent1, err := disk.newRun(t.Context(), top, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("newRun parent1: %v", err)
		}
		parent2, err := disk.newRun(t.Context(), top, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("newRun parent2: %v", err)
		}
		sharedKey := childDurableKey(childActionKey(parent1.ID, "childa", 0))
		if _, err := interpreter.createChildRun(t.Context(), &childRunRequest{
			WorkflowID:  leafA.ID,
			Input:       &RunInput{},
			ParentRunID: parent1.ID,
			Origin:      ownerOrigin(),
			DurableKey:  sharedKey,
		}); err != nil {
			t.Fatalf("initial createChildRun: %v", err)
		}
		if _, err := interpreter.createChildRun(t.Context(), &childRunRequest{
			WorkflowID:  leafA.ID,
			Input:       &RunInput{},
			ParentRunID: parent2.ID,
			Origin:      ownerOrigin(),
			DurableKey:  sharedKey,
		}); !hasCode(err, ErrorCodeCompositionInvalid) {
			t.Fatalf("mismatched parent err = %v, want %s", err, ErrorCodeCompositionInvalid)
		}
		if _, err := interpreter.createChildRun(t.Context(), &childRunRequest{
			WorkflowID:  leafB.ID,
			Input:       &RunInput{},
			ParentRunID: parent1.ID,
			Origin:      ownerOrigin(),
			DurableKey:  sharedKey,
		}); !hasCode(err, ErrorCodeCompositionInvalid) {
			t.Fatalf("mismatched definition err = %v, want %s", err, ErrorCodeCompositionInvalid)
		}
	})

	t.Run("preemption during child creation logs no step failure", func(t *testing.T) {
		warnings := &warningLog{}
		fake := durabletest.NewFake()
		disk := newTestStore(t)
		interpreter := mustNewInterpreter(t, disk, fake, &Options{
			Tools:  &fakeToolRunner{},
			Driver: DriverSerial,
			Logger: warnings,
		})
		leaf := toolSpec("preempt-leaf")
		top := composingSpec("preempt-top", "preempt-leaf")
		installAll(t, interpreter, leaf, top)

		parent, err := disk.newRun(t.Context(), top, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("newRun parent: %v", err)
		}
		baseInv, _ := holdInvocation(t, fake, "holder-preempt-child")
		preemptCtx, cancel := context.WithCancelCause(t.Context())
		cancel(durable.ErrOwnershipLost)

		_, driveErr := interpreter.DriveSerial(preemptCtx, &preemptingInvocation{
			Invocation: baseInv,
			err:        durable.ErrOwnershipLost,
		}, parent.ID)
		if !errors.Is(driveErr, context.Canceled) {
			t.Fatalf("DriveSerial err = %v, want context.Canceled", driveErr)
		}
		if slices.Contains(warnings.logged(), "workflow step failed") {
			t.Fatalf("unexpected step failure warning logged on preemption: %v", warnings.logged())
		}
	})
}
