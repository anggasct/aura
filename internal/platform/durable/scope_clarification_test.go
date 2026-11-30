package durable_test

import (
	"context"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
)

type spyInvocation struct {
	durable.Invocation
	lastWaitName string
}

func (s *spyInvocation) WaitUntil(_ context.Context, name string, _ time.Time) (payload []byte, timedOut, ok bool) {
	s.lastWaitName = name
	return []byte(`{}`), false, true
}

func TestTurnScopeClarificationSignalExemptFromDoublePrefix(t *testing.T) {
	t.Parallel()
	spy := &spyInvocation{}
	scope := durable.NewTurnScopeWithin(spy, "child/1/")
	sig := scope.ClarificationSignal("call-0")
	if sig != "clrf-child-1-call-0" {
		t.Fatalf("ClarificationSignal = %q, want %q", sig, "clrf-child-1-call-0")
	}
	_, _, ok := scope.Invocation().WaitUntil(t.Context(), sig, time.Now().Add(time.Minute))
	if !ok {
		t.Fatalf("WaitUntil returned ok=false")
	}
	if spy.lastWaitName != sig {
		t.Fatalf("WaitUntil name = %q, want %q (no double prefix)", spy.lastWaitName, sig)
	}
}

type stubWaitSource struct {
	pending   bool
	intervals []durable.ApprovalWaitInterval
}

func (s stubWaitSource) HasPendingForRun(context.Context, string) (bool, error) {
	return s.pending, nil
}

func (s stubWaitSource) CompletedWaitIntervals(context.Context, string) ([]durable.ApprovalWaitInterval, error) {
	return s.intervals, nil
}

func TestCompositePendingWaitSource(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	src := durable.CompositePendingWaitSource(
		nil,
		stubWaitSource{pending: false, intervals: []durable.ApprovalWaitInterval{{OpenedAt: now, EndedAt: now.Add(time.Minute)}}},
		stubWaitSource{pending: true, intervals: []durable.ApprovalWaitInterval{{OpenedAt: now.Add(2 * time.Minute), EndedAt: now.Add(5 * time.Minute)}}},
	)
	pending, err := src.HasPendingForRun(t.Context(), "run-1")
	if err != nil || !pending {
		t.Fatalf("HasPendingForRun = %v, %v; want true, nil", pending, err)
	}
	intervals, err := src.CompletedWaitIntervals(t.Context(), "run-1")
	if err != nil || len(intervals) != 2 {
		t.Fatalf("CompletedWaitIntervals = %v, %v; want 2 intervals", intervals, err)
	}
}
