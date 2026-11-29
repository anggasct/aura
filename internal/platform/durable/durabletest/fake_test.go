package durabletest

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestFakeStartIsIdempotentPerKey(t *testing.T) {
	fake := NewFake()
	var runs atomic.Int64
	fake.RegisterHandler("svc", func(_ context.Context, inv durable.Invocation) error {
		runs.Add(1)
		return nil
	})
	first, err := fake.Start(context.Background(), durable.StartRequest{Handler: "svc", Key: "run-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	second, err := fake.Start(context.Background(), durable.StartRequest{Handler: "svc", Key: "run-1"})
	if err != nil {
		t.Fatalf("Start again: %v", err)
	}
	if first != second {
		t.Fatalf("refs differ: %v vs %v", first, second)
	}
	fake.WaitReady(first)
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
	status, err := fake.Status(context.Background(), first)
	if err != nil || status.State != durable.RunSucceeded {
		t.Fatalf("status = %+v (%v), want succeeded", status, err)
	}
}

func TestFakeSignalQueuesBeforeAndWakesAfterWait(t *testing.T) {
	fake := NewFake()
	started := make(chan struct{})
	release := make(chan struct{})
	fake.RegisterHandler("svc", func(ctx context.Context, inv durable.Invocation) error {
		close(started)
		payload, ok := inv.Signal(ctx, "go")
		if !ok || string(payload) != "green" {
			t.Errorf("signal = %q, %v; want green", payload, ok)
		}
		close(release)
		return nil
	})
	run, err := fake.Start(context.Background(), durable.StartRequest{Handler: "svc", Key: "run-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-started
	if err := fake.Signal(context.Background(), run, "go", []byte("green")); err != nil {
		t.Fatalf("Signal: %v", err)
	}
	select {
	case <-release:
	case <-time.After(time.Second):
		t.Fatal("queued signal did not wake the handler")
	}
	fake.WaitReady(run)
}

func TestFakeCancelTerminatesWait(t *testing.T) {
	fake := NewFake()
	observed := make(chan error, 1)
	fake.RegisterHandler("svc", func(ctx context.Context, inv durable.Invocation) error {
		_, ok := inv.Signal(ctx, "never")
		observed <- map[bool]error{true: nil, false: context.Canceled}[ok]
		return nil
	})
	run, err := fake.Start(context.Background(), durable.StartRequest{Handler: "svc", Key: "run-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := fake.Cancel(context.Background(), run); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if err := <-observed; !errIs(err, context.Canceled) {
		t.Fatalf("handler observed %v, want context.Canceled", err)
	}
	status, _ := fake.Status(context.Background(), run)
	if status.State != durable.RunCancelled {
		t.Fatalf("state = %s, want cancelled", status.State)
	}
	if err := fake.Signal(context.Background(), run, "x", nil); err == nil {
		t.Fatal("signal accepted on a cancelled run")
	}
}

func TestFakeCloseStopsEveryRunBeforeReturning(t *testing.T) {
	fake := NewFake()
	var finished atomic.Int32
	fake.RegisterHandler("svc", func(ctx context.Context, inv durable.Invocation) error {
		defer finished.Add(1)
		_, _ = inv.Signal(ctx, "never")
		return nil
	})
	fake.RegisterHandler("quick", func(context.Context, durable.Invocation) error {
		defer finished.Add(1)
		return nil
	})
	waiting, err := fake.Start(context.Background(), durable.StartRequest{Handler: "svc", Key: "run-wait"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := fake.Start(context.Background(), durable.StartRequest{Handler: "quick", Key: "run-quick"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fake.Close()
	if got := finished.Load(); got != 2 {
		t.Fatalf("finished handlers after Close = %d, want 2", got)
	}
	status, _ := fake.Status(context.Background(), waiting)
	if status.State != durable.RunCancelled {
		t.Fatalf("waiting run state = %s, want cancelled", status.State)
	}
	fake.Close()
}

func errIs(err, target error) bool {
	return errors.Is(err, target)
}

func TestFakeSleepFiresOnManualClock(t *testing.T) {
	clock := NewManualClock(time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC))
	fake := NewFake().WithClock(clock)
	timerRegistered := make(chan struct{})
	slept := make(chan struct{})
	fake.RegisterHandler("svc", func(ctx context.Context, inv durable.Invocation) error {
		timer := inv.Timer(time.Minute)
		close(timerRegistered)
		select {
		case <-timer:
		case <-ctx.Done():
			t.Errorf("sleep ended by cancellation")
		}
		close(slept)
		return nil
	})
	run, err := fake.Start(context.Background(), durable.StartRequest{Handler: "svc", Key: "run-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-timerRegistered
	clock.Advance(time.Minute)
	select {
	case <-slept:
	case <-time.After(time.Second):
		t.Fatal("manual clock advance did not fire the timer")
	}
	fake.WaitReady(run)
}

func TestFakeUnknownRunOperationsFail(t *testing.T) {
	fake := NewFake()
	missing := durable.RunRef{Key: "nope"}
	if _, err := fake.Status(context.Background(), missing); !errIs(err, durable.ErrUnknownRun) {
		t.Fatalf("Status err = %v, want unknown run", err)
	}
	if err := fake.Signal(context.Background(), missing, "x", nil); !errIs(err, durable.ErrUnknownRun) {
		t.Fatalf("Signal err = %v, want unknown run", err)
	}
	if err := fake.Cancel(context.Background(), missing); !errIs(err, durable.ErrUnknownRun) {
		t.Fatalf("Cancel err = %v, want unknown run", err)
	}
}

func TestFakeFailureCarriesDetail(t *testing.T) {
	fake := NewFake()
	fake.RegisterHandler("svc", func(_ context.Context, inv durable.Invocation) error {
		return errors.New("step exploded")
	})
	run, err := fake.Start(context.Background(), durable.StartRequest{Handler: "svc", Key: "run-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	fake.WaitReady(run)
	status, _ := fake.Status(context.Background(), run)
	if status.State != durable.RunFailed || status.Detail != "step exploded" {
		t.Fatalf("status = %+v, want failed with detail", status)
	}
}

func TestFakeRunCompletionReleasesParkedSignal(t *testing.T) {
	fake := NewFake()
	parked := make(chan struct{})
	released := make(chan struct{})
	fake.RegisterHandler("svc", func(runCtx context.Context, inv durable.Invocation) error {
		go func() {
			close(parked)
			_, ok := inv.Signal(runCtx, "late")
			if ok {
				t.Error("parked signal returned a payload after the run finished")
			}
			close(released)
		}()
		<-parked
		return errors.New("step failed")
	})
	run, err := fake.Start(context.Background(), durable.StartRequest{Handler: "svc", Key: "run-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	fake.WaitReady(run)
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("parked Signal survived run completion")
	}
	if err := fake.Cancel(context.Background(), run); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
}

func TestSignalWaitCancellationPreservesRacedDelivery(t *testing.T) {
	inv := &invocation{run: durable.RunRef{Key: "test"}, clock: durable.RealClock(), done: make(chan struct{}), mu: &sync.Mutex{}, signals: map[string]*signalQueue{}}
	ctx, cancel := context.WithCancel(context.Background())
	type signalResult struct {
		payload []byte
		ok      bool
	}
	result := make(chan signalResult, 1)
	go func() {
		payload, ok := inv.Signal(ctx, "x")
		result <- signalResult{payload: payload, ok: ok}
	}()
	registered := func() bool {
		inv.mu.Lock()
		defer inv.mu.Unlock()
		return inv.signals["x"] != nil && inv.signals["x"].waiter != nil
	}
	detached := func() bool {
		inv.mu.Lock()
		defer inv.mu.Unlock()
		return inv.signals["x"] == nil || inv.signals["x"].waiter == nil
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !registered() {
		time.Sleep(time.Millisecond)
	}
	cancel()
	for time.Now().Before(deadline) && !detached() {
		time.Sleep(time.Millisecond)
	}
	inv.mu.Lock()
	queue := inv.signals["x"]
	if queue == nil {
		queue = &signalQueue{}
		inv.signals["x"] = queue
	}
	if queue.waiter != nil {
		queue.waiter <- signalDelivery{payload: []byte("raced")}
		queue.waiter = nil
	} else {
		queue.delivered = append(queue.delivered, signalDelivery{payload: []byte("raced")})
	}
	inv.mu.Unlock()
	select {
	case got := <-result:
		if got.ok {
			t.Fatalf("cancelled wait returned payload %q", got.payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled Signal never returned")
	}
	payload, ok := inv.Signal(context.Background(), "x")
	if !ok || string(payload) != "raced" {
		t.Fatalf("next Signal = %q, %v; want the raced delivery", payload, ok)
	}
}

func TestFakeCallDispatchesByServiceAndHandler(t *testing.T) {
	fake := NewFake()
	fake.RegisterCall("SessionTurns", "admit", func(_ context.Context, key string, payload []byte) ([]byte, error) {
		return []byte(`{"key":` + strconv.Quote(key) + `,"payload":` + string(payload) + `}`), nil
	})
	out, err := fake.Call(context.Background(), durable.CallRequest{
		Service: "SessionTurns",
		Key:     "session-1",
		Handler: "admit",
		Payload: []byte(`{"turn":"turn-1"}`),
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	want := `{"key":"session-1","payload":{"turn":"turn-1"}}`
	if string(out) != want {
		t.Fatalf("response = %s, want %s", out, want)
	}
}

func TestFakeCallRejectsUnknownAndInvalid(t *testing.T) {
	fake := NewFake()
	cases := map[string]durable.CallRequest{
		"unknown handler": {Service: "SessionTurns", Key: "s", Handler: "nope", Payload: []byte(`{}`)},
		"missing service": {Key: "s", Handler: "admit"},
		"missing key":     {Service: "SessionTurns", Handler: "admit"},
		"missing handler": {Service: "SessionTurns", Key: "s"},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := fake.Call(context.Background(), req); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestFakeResolveApprovalConsumesOnce(t *testing.T) {
	fake := NewFake()
	fake.RegisterHandler("svc", func(ctx context.Context, inv durable.Invocation) error {
		_, _, _ = inv.Wait(ctx, "approval-op-1", time.Minute)
		return nil
	})
	ref, err := fake.Start(context.Background(), durable.StartRequest{Handler: "svc", Key: "turn-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_ = ref
	addr := durable.FormatApprovalAddr("turn-1", "approval-op-1")
	if err := fake.ResolveApproval(context.Background(), durable.ResolveApprovalRequest{ApprovalID: addr, Payload: []byte(`{"decision":"approve"}`)}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if err := fake.ResolveApproval(context.Background(), durable.ResolveApprovalRequest{ApprovalID: addr, Payload: []byte(`{"decision":"approve"}`)}); err == nil {
		t.Fatal("expected a double-consume error")
	}
	if _, _, err := fake.TurnDeadline(context.Background(), "session-1"); err != nil {
		t.Fatalf("deadline lookup: %v", err)
	}
	when := time.Now().Add(time.Hour).Truncate(time.Second)
	fake.RegisterTurnDeadline("session-1", when)
	deadline, ok, err := fake.TurnDeadline(context.Background(), "session-1")
	if err != nil || !ok || !deadline.Equal(when) {
		t.Fatalf("deadline = %v %v (%v), want %v true", deadline, ok, err, when)
	}
	if err := fake.ResolveApproval(context.Background(), durable.ResolveApprovalRequest{}); err == nil {
		t.Fatal("expected an empty-id error")
	}
	if _, _, err := fake.TurnDeadline(context.Background(), ""); err == nil {
		t.Fatal("expected an empty-session error")
	}
}

func TestParseApprovalAddr(t *testing.T) {
	runKey, signal, err := durable.ParseApprovalAddr("turn-1/approval-op-2")
	if err != nil || runKey != "turn-1" || signal != "approval-op-2" {
		t.Fatalf("parsed = %q %q (%v)", runKey, signal, err)
	}
	for _, bad := range []string{"", "noslash", "/signal", "run/"} {
		if _, _, err := durable.ParseApprovalAddr(bad); err == nil {
			t.Fatalf("expected an error for %q", bad)
		}
	}
}

func TestManualClockReportsArmedTimers(t *testing.T) {
	clock := NewManualClock(time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC))
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-clock.Timer(time.Minute)
	}()

	clock.AwaitArmed(t, 1)
	clock.Advance(time.Minute)
	<-done
}

func TestFakeStartDefersLaunchUntilTxCommitsAndRollsBackOnAbort(t *testing.T) {
	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "fake.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE rows_check (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatalf("create table: %v", err)
	}

	t.Run("committing tx defers handler launch until after commit without tx in ctx", func(t *testing.T) {
		fake := NewFake()
		t.Cleanup(fake.Close)
		var started atomic.Bool
		var sawInTx atomic.Bool
		var sawRow atomic.Bool
		fake.RegisterHandler("svc", func(ctx context.Context, _ durable.Invocation) error {
			started.Store(true)
			sawInTx.Store(sqlite.InTx(ctx, db))
			var count int
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rows_check WHERE id = 'r1'`).Scan(&count); err != nil {
				return err
			}
			sawRow.Store(count == 1)
			return nil
		})

		var ref durable.RunRef
		err := sqlite.RunInTx(t.Context(), db, func(txCtx context.Context) error {
			if _, err := sqlite.Conn(txCtx, db).ExecContext(txCtx, `INSERT INTO rows_check (id) VALUES ('r1')`); err != nil {
				return err
			}
			var startErr error
			ref, startErr = fake.Start(txCtx, durable.StartRequest{Handler: "svc", Key: "tx-commit"})
			if startErr != nil {
				return startErr
			}
			if started.Load() {
				t.Error("handler started before transaction committed")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("RunInTx: %v", err)
		}
		fake.WaitReady(ref)
		if !started.Load() {
			t.Fatal("handler did not run after commit")
		}
		if sawInTx.Load() {
			t.Fatal("handler context still carried caller transaction")
		}
		if !sawRow.Load() {
			t.Fatal("handler did not observe committed row")
		}
		status, err := fake.Status(t.Context(), ref)
		if err != nil || status.State != durable.RunSucceeded {
			t.Fatalf("status = %+v (%v), want succeeded", status, err)
		}
	})

	t.Run("aborting tx never runs handler and removes run entry", func(t *testing.T) {
		fake := NewFake()
		t.Cleanup(fake.Close)
		var ran atomic.Bool
		fake.RegisterHandler("svc", func(_ context.Context, _ durable.Invocation) error {
			ran.Store(true)
			return nil
		})

		var ref durable.RunRef
		abortErr := errors.New("abort tx")
		err := sqlite.RunInTx(t.Context(), db, func(txCtx context.Context) error {
			var startErr error
			ref, startErr = fake.Start(txCtx, durable.StartRequest{Handler: "svc", Key: "tx-abort"})
			if startErr != nil {
				return startErr
			}
			return abortErr
		})
		if !errors.Is(err, abortErr) {
			t.Fatalf("err = %v, want %v", err, abortErr)
		}
		if ran.Load() {
			t.Fatal("handler ran for rolled-back transaction")
		}
		if _, err := fake.Status(t.Context(), ref); !errors.Is(err, durable.ErrUnknownRun) {
			t.Fatalf("Status = %v, want %v", err, durable.ErrUnknownRun)
		}
	})

	t.Run("aborting ReuseEnded tx restores prior ended run", func(t *testing.T) {
		fake := NewFake()
		t.Cleanup(fake.Close)
		var runs atomic.Int32
		fake.RegisterHandler("svc", func(_ context.Context, _ durable.Invocation) error {
			runs.Add(1)
			return nil
		})

		ref, err := fake.Start(t.Context(), durable.StartRequest{Handler: "svc", Key: "tx-reuse"})
		if err != nil {
			t.Fatalf("initial Start: %v", err)
		}
		fake.WaitReady(ref)
		if got := runs.Load(); got != 1 {
			t.Fatalf("runs = %d, want 1", got)
		}

		abortErr := errors.New("abort reuse")
		err = sqlite.RunInTx(t.Context(), db, func(txCtx context.Context) error {
			if _, err := fake.Start(txCtx, durable.StartRequest{Handler: "svc", Key: "tx-reuse", Reuse: durable.ReuseEnded}); err != nil {
				return err
			}
			return abortErr
		})
		if !errors.Is(err, abortErr) {
			t.Fatalf("err = %v, want %v", err, abortErr)
		}
		if got := runs.Load(); got != 1 {
			t.Fatalf("runs after aborted reuse = %d, want 1", got)
		}
		status, err := fake.Status(t.Context(), ref)
		if err != nil || status.State != durable.RunSucceeded {
			t.Fatalf("status after aborted reuse = %+v (%v), want succeeded", status, err)
		}
	})
}
