package turn

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeadlineControllerRefCountedPauseCreditAndExplicitCap(t *testing.T) {
	t.Run("pauses execution timer across long wait and credits union of overlapping waits", func(t *testing.T) {
		now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
		var parked, unparked atomic.Int32
		var credited time.Duration

		execCtx, ctrl := NewDeadlineController(t.Context(), &DeadlineControllerOptions{
			StartedAt:     now,
			TurnTimeout:   5 * time.Minute,
			AnswerReserve: 30 * time.Second,
			Clock:         func() time.Time { return now },
			OnPark:        func() { parked.Add(1) },
			OnUnpark:      func() { unparked.Add(1) },
		})
		defer ctrl.Close()
		ctrl.OnCredit(func(delta time.Duration) { credited += delta })

		if got := ctrl.CurrentHardDeadline(); !got.Equal(now.Add(5 * time.Minute)) {
			t.Fatalf("initial hardDeadline = %v, want %v", got, now.Add(5*time.Minute))
		}
		if got := ctrl.CurrentSoftDeadline(); !got.Equal(now.Add(4*time.Minute + 30*time.Second)) {
			t.Fatalf("initial softDeadline = %v, want %v", got, now.Add(4*time.Minute+30*time.Second))
		}

		_, cleanup1 := ctrl.PauseForApproval(execCtx)
		defer cleanup1()
		_, cleanup2 := ctrl.PauseForApproval(execCtx)
		defer cleanup2()
		if parked.Load() != 1 {
			t.Fatalf("parked = %d, want 1", parked.Load())
		}

		ctrl.ResumeAfterApproval(now, now.Add(10*time.Minute))
		if unparked.Load() != 0 {
			t.Fatalf("unparked = %d while second waiter active, want 0", unparked.Load())
		}
		now = now.Add(12 * time.Minute)
		ctrl.ResumeAfterApproval(now.Add(-10*time.Minute), now)
		if unparked.Load() != 1 {
			t.Fatalf("unparked = %d, want 1", unparked.Load())
		}
		if credited != 12*time.Minute {
			t.Fatalf("credited = %v, want 12m", credited)
		}
		if got := ctrl.CurrentHardDeadline(); !got.Equal(now.Add(5 * time.Minute)) {
			t.Fatalf("post-credit hardDeadline = %v, want %v", got, now.Add(5*time.Minute))
		}
		if got := ctrl.CurrentSoftDeadline(); !got.Equal(now.Add(4*time.Minute + 30*time.Second)) {
			t.Fatalf("post-credit softDeadline = %v, want %v", got, now.Add(4*time.Minute+30*time.Second))
		}
		if execCtx.Err() != nil {
			t.Fatalf("execCtx cancelled unexpectedly: %v", execCtx.Err())
		}
	})

	t.Run("never shifts past explicit caller deadline", func(t *testing.T) {
		now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
		explicit := now.Add(2 * time.Minute)
		execCtx, ctrl := NewDeadlineController(t.Context(), &DeadlineControllerOptions{
			StartedAt:        now,
			TurnTimeout:      5 * time.Minute,
			ExplicitDeadline: explicit,
			AnswerReserve:    30 * time.Second,
			Clock:            func() time.Time { return now },
		})
		defer ctrl.Close()

		_, cleanup := ctrl.PauseForApproval(execCtx)
		defer cleanup()
		ctrl.ResumeAfterApproval(now, now.Add(10*time.Minute))
		if got := ctrl.CurrentHardDeadline(); !got.Equal(explicit) {
			t.Fatalf("hardDeadline = %v, want explicit cap %v", got, explicit)
		}
	})

	t.Run("startPaused prevents immediate expiry on replay of long-parked run", func(t *testing.T) {
		start := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
		now := start.Add(20 * time.Minute)
		execCtx, ctrl := NewDeadlineController(t.Context(), &DeadlineControllerOptions{
			StartedAt:     start,
			TurnTimeout:   5 * time.Minute,
			AnswerReserve: 30 * time.Second,
			StartPaused:   true,
			Clock:         func() time.Time { return now },
		})
		defer ctrl.Close()
		if execCtx.Err() != nil {
			t.Fatalf("startPaused execCtx expired immediately: %v", execCtx.Err())
		}
	})

	t.Run("ContextErr returns context.DeadlineExceeded when execution timer fires", func(t *testing.T) {
		now := time.Now().UTC()
		execCtx, ctrl := NewDeadlineController(t.Context(), &DeadlineControllerOptions{
			StartedAt:     now,
			TurnTimeout:   20 * time.Millisecond,
			AnswerReserve: 5 * time.Millisecond,
		})
		defer ctrl.Close()
		<-execCtx.Done()
		if !errors.Is(ContextErr(execCtx), context.DeadlineExceeded) {
			t.Fatalf("ContextErr(execCtx) = %v, want context.DeadlineExceeded", ContextErr(execCtx))
		}
	})

	t.Run("PauseForApproval propagates invocation cancel cause synchronously", func(t *testing.T) {
		type ctxKey struct{}
		sentinel := errors.New("host stopping")
		invCtx, cancelInv := context.WithCancelCause(t.Context())
		execCtx, ctrl := NewDeadlineController(invCtx, &DeadlineControllerOptions{
			StartedAt:     time.Now().UTC(),
			TurnTimeout:   5 * time.Minute,
			AnswerReserve: 30 * time.Second,
		})
		defer ctrl.Close()

		enriched := context.WithValue(execCtx, ctxKey{}, "preserved-value")
		waitCtx, cleanup := ctrl.PauseForApproval(enriched)
		defer cleanup()

		if got := waitCtx.Value(ctxKey{}); got != "preserved-value" {
			t.Fatalf("waitCtx.Value = %v, want preserved-value", got)
		}
		cancelInv(sentinel)
		if !errors.Is(context.Cause(waitCtx), sentinel) {
			t.Fatalf("context.Cause(waitCtx) = %v, want %v synchronously", context.Cause(waitCtx), sentinel)
		}
	})
}
