package durable

import (
	"context"
	"testing"
	"time"
)

type noopInvocation struct{}

func (noopInvocation) Run() RunRef                                   { return RunRef{} }
func (noopInvocation) Payload() []byte                               { return nil }
func (noopInvocation) Signal(context.Context, string) ([]byte, bool) { return nil, false }
func (noopInvocation) Sleep(time.Duration) error                     { return nil }
func (noopInvocation) Timer(time.Duration) <-chan time.Time          { return nil }
func (noopInvocation) Wait(context.Context, string, time.Duration) (payload []byte, ok, waited bool) {
	return nil, false, false
}
func (noopInvocation) WaitUntil(context.Context, string, time.Time) (payload []byte, ok, waited bool) {
	return nil, false, false
}
func (noopInvocation) RunAction(ctx context.Context, _ string, fn func(context.Context) ([]byte, error)) ([]byte, error) {
	return fn(ctx)
}

func TestWithoutTurnScopeStripsScopeAndPreservesCancellation(t *testing.T) {
	var nilCtx context.Context
	if WithoutTurnScope(nilCtx) != nil {
		t.Fatal("WithoutTurnScope(nil) != nil")
	}
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	scoped := WithTurnScope(base, NewTurnScope(noopInvocation{}))
	if _, ok := TurnScopeFrom(scoped); !ok {
		t.Fatal("expected turn scope on scoped ctx")
	}
	stripped := WithoutTurnScope(scoped)
	if _, ok := TurnScopeFrom(stripped); ok {
		t.Fatal("WithoutTurnScope left turn scope attached")
	}
	cancel()
	select {
	case <-stripped.Done():
	default:
		t.Fatal("WithoutTurnScope did not preserve parent cancellation")
	}
}
