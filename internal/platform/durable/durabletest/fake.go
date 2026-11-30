package durabletest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const armedTimerBuffer = 1024

type ManualClock struct {
	mu      sync.Mutex
	current time.Time
	waiters []manualWaiter
	armed   chan struct{}
}

type manualWaiter struct {
	at time.Time
	ch chan time.Time
}

func NewManualClock(start time.Time) *ManualClock {
	return &ManualClock{current: start.UTC(), armed: make(chan struct{}, armedTimerBuffer)}
}

func (c *ManualClock) AwaitArmed(t testing.TB, timers int) {
	t.Helper()
	for range timers {
		select {
		case <-c.armed:
		case <-t.Context().Done():
			t.Fatal("test ended while waiting for a timer to be armed")
		}
	}
}

func (c *ManualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

func (c *ManualClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.current = c.current.Add(d)
	target := c.current
	var due []manualWaiter
	remaining := c.waiters[:0]
	for _, waiter := range c.waiters {
		if !waiter.at.After(target) {
			due = append(due, waiter)
		} else {
			remaining = append(remaining, waiter)
		}
	}
	c.waiters = remaining
	c.mu.Unlock()
	for _, waiter := range due {
		waiter.ch <- target
		close(waiter.ch)
	}
}

func (c *ManualClock) Timer(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	ch := make(chan time.Time, 1)
	c.waiters = append(c.waiters, manualWaiter{at: c.current.Add(d), ch: ch})
	c.mu.Unlock()
	select {
	case c.armed <- struct{}{}:
	default:
	}
	return ch
}

type invocation struct {
	run     durable.RunRef
	payload []byte
	done    <-chan struct{}
	clock   durable.Clock
	mu      *sync.Mutex
	signals map[string]*signalQueue
	journal map[string][]byte
	waits   map[string]waitResult
}

type waitResult struct {
	payload  []byte
	timedOut bool
	ok       bool
}

type signalQueue struct {
	waiter    chan signalDelivery
	delivered []signalDelivery
}

type signalDelivery struct {
	payload []byte
}

func (i *invocation) Run() durable.RunRef { return i.run }

func (i *invocation) Payload() []byte { return i.payload }

func (i *invocation) Signal(ctx context.Context, name string) ([]byte, bool) {
	i.mu.Lock()
	queue := i.signals[name]
	if queue == nil {
		queue = &signalQueue{}
		i.signals[name] = queue
	}
	if len(queue.delivered) > 0 {
		delivery := queue.delivered[0]
		queue.delivered = queue.delivered[1:]
		i.mu.Unlock()
		return delivery.payload, true
	}
	reply := make(chan signalDelivery, 1)
	queue.waiter = reply
	i.mu.Unlock()
	select {
	case delivery := <-reply:
		i.mu.Lock()
		if queue := i.signals[name]; queue != nil && queue.waiter == reply {
			queue.waiter = nil
		}
		i.mu.Unlock()
		return delivery.payload, true
	case <-ctx.Done():
		i.detachWaiter(name, reply)
		return nil, false
	case <-i.done:
		select {
		case delivery := <-reply:
			i.mu.Lock()
			if queue := i.signals[name]; queue != nil && queue.waiter == reply {
				queue.waiter = nil
			}
			i.mu.Unlock()
			return delivery.payload, true
		default:
		}
		i.detachWaiter(name, reply)
		return nil, false
	}
}

func (i *invocation) detachWaiter(name string, reply chan signalDelivery) {
	i.mu.Lock()
	defer i.mu.Unlock()
	queue := i.signals[name]
	if queue == nil {
		return
	}
	if queue.waiter == reply {
		queue.waiter = nil
	}
	select {
	case delivery := <-reply:
		if waiter := queue.waiter; waiter != nil {
			waiter <- delivery
			return
		}
		queue.delivered = append([]signalDelivery{delivery}, queue.delivered...)
	default:
		return
	}
}

func (i *invocation) Sleep(d time.Duration) error {
	timer := i.clock.Timer(d)
	select {
	case <-timer:
		return nil
	case <-i.done:
		return context.Canceled
	}
}

func (i *invocation) Timer(d time.Duration) <-chan time.Time {
	return i.clock.Timer(d)
}

func (i *invocation) Wait(ctx context.Context, name string, timeout time.Duration) (payload []byte, timedOut, ok bool) {
	return i.WaitUntil(ctx, name, i.clock.Now().Add(timeout))
}

func (i *invocation) WaitUntil(ctx context.Context, name string, deadline time.Time) (payload []byte, timedOut, ok bool) {
	i.mu.Lock()
	if cached, found := i.waits[name]; found && cached.ok {
		out := append([]byte(nil), cached.payload...)
		i.mu.Unlock()
		return out, cached.timedOut, true
	}
	queue := i.signals[name]
	if queue == nil {
		queue = &signalQueue{}
		i.signals[name] = queue
	}
	if len(queue.delivered) > 0 {
		delivery := queue.delivered[0]
		queue.delivered = queue.delivered[1:]
		cached := append([]byte(nil), delivery.payload...)
		if i.waits == nil {
			i.waits = map[string]waitResult{}
		}
		i.waits[name] = waitResult{payload: cached, timedOut: false, ok: true}
		i.mu.Unlock()
		return delivery.payload, false, true
	}
	reply := make(chan signalDelivery, 1)
	queue.waiter = reply
	i.mu.Unlock()
	remaining := max(deadline.Sub(i.clock.Now()), 0)
	timer := i.clock.Timer(remaining)
	select {
	case delivery := <-reply:
		i.mu.Lock()
		if queue := i.signals[name]; queue != nil && queue.waiter == reply {
			queue.waiter = nil
		}
		if i.waits == nil {
			i.waits = map[string]waitResult{}
		}
		i.waits[name] = waitResult{payload: append([]byte(nil), delivery.payload...), timedOut: false, ok: true}
		i.mu.Unlock()
		return delivery.payload, false, true
	case <-timer:
		i.detachWaiter(name, reply)
		i.mu.Lock()
		if i.waits == nil {
			i.waits = map[string]waitResult{}
		}
		i.waits[name] = waitResult{timedOut: true, ok: true}
		i.mu.Unlock()
		return nil, true, true
	case <-ctx.Done():
		select {
		case delivery := <-reply:
			i.mu.Lock()
			if queue := i.signals[name]; queue != nil && queue.waiter == reply {
				queue.waiter = nil
			}
			if i.waits == nil {
				i.waits = map[string]waitResult{}
			}
			i.waits[name] = waitResult{payload: append([]byte(nil), delivery.payload...), timedOut: false, ok: true}
			i.mu.Unlock()
			return delivery.payload, false, true
		default:
		}
		i.detachWaiter(name, reply)
		return nil, false, false
	case <-i.done:
		select {
		case delivery := <-reply:
			i.mu.Lock()
			if queue := i.signals[name]; queue != nil && queue.waiter == reply {
				queue.waiter = nil
			}
			if i.waits == nil {
				i.waits = map[string]waitResult{}
			}
			i.waits[name] = waitResult{payload: append([]byte(nil), delivery.payload...), timedOut: false, ok: true}
			i.mu.Unlock()
			return delivery.payload, false, true
		default:
		}
		i.detachWaiter(name, reply)
		return nil, false, false
	}
}

func (i *invocation) ConcurrentActions() bool { return true }

func (i *invocation) RunAction(ctx context.Context, key string, fn func(ctx context.Context) ([]byte, error)) ([]byte, error) {
	if key == "" {
		return nil, errors.New("durable run action requires a key")
	}
	if fn == nil {
		return nil, errors.New("durable run action requires a function")
	}
	i.mu.Lock()
	if i.journal == nil {
		i.journal = map[string][]byte{}
	}
	if cached, ok := i.journal[key]; ok {
		out := append([]byte(nil), cached...)
		i.mu.Unlock()
		return out, nil
	}
	i.mu.Unlock()
	out, err := fn(ctx)
	if err != nil {
		return nil, err
	}
	i.mu.Lock()
	if i.journal == nil {
		i.journal = map[string][]byte{}
	}
	i.journal[key] = append([]byte(nil), out...)
	cached := append([]byte(nil), out...)
	i.mu.Unlock()
	return cached, nil
}

type Fake struct {
	mu        sync.Mutex
	handlers  map[string]durable.Handler
	calls     map[string]durable.CallHandler
	consumed  map[string]struct{}
	deadlines map[string]time.Time
	runs      map[string]*fakeRun
	clock     durable.Clock
	logger    func(format string, args ...any)
}

type fakeRun struct {
	ref        durable.RunRef
	handler    string
	cancel     context.CancelFunc
	done       chan struct{}
	invocation *invocation
	mu         sync.Mutex
	state      durable.RunState
	detail     string
}

func NewFake() *Fake {
	return &Fake{handlers: map[string]durable.Handler{}, runs: map[string]*fakeRun{}, clock: durable.RealClock()}
}

func (f *Fake) Close() {
	f.mu.Lock()
	runs := make([]*fakeRun, 0, len(f.runs))
	for _, run := range f.runs {
		runs = append(runs, run)
	}
	f.mu.Unlock()
	for _, run := range runs {
		run.cancel()
		<-run.done
	}
}

func (f *Fake) WithClock(clock durable.Clock) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = clock
	return f
}

func (f *Fake) WithLogger(logger func(format string, args ...any)) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logger = logger
	return f
}

func (f *Fake) RegisterHandler(name string, fn durable.Handler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[name] = fn
}

func (f *Fake) RegisterCall(service, handler string, fn durable.CallHandler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]durable.CallHandler{}
	}
	f.calls[service+"\x00"+handler] = fn
}

func (f *Fake) Call(ctx context.Context, req durable.CallRequest) ([]byte, error) {
	if req.Service == "" {
		return nil, errors.New("durable call requires a service")
	}
	if req.Key == "" {
		return nil, errors.New("durable call requires a key")
	}
	if req.Handler == "" {
		return nil, errors.New("durable call requires a handler")
	}
	f.mu.Lock()
	fn := f.calls[req.Service+"\x00"+req.Handler]
	f.mu.Unlock()
	if fn == nil {
		return nil, fmt.Errorf("durable call: no handler registered for %q on service %q", req.Handler, req.Service)
	}
	return fn(ctx, req.Key, req.Payload)
}

func (f *Fake) log(format string, args ...any) {
	f.mu.Lock()
	logger := f.logger
	f.mu.Unlock()
	if logger != nil {
		logger(format, args...)
	}
}

func (f *Fake) Start(ctx context.Context, req durable.StartRequest) (durable.RunRef, error) {
	if req.Key == "" {
		return durable.RunRef{}, errors.New("durable start requires a key")
	}
	f.mu.Lock()
	kept, handler, err := f.admit(&req)
	if err != nil {
		f.mu.Unlock()
		return durable.RunRef{}, err
	}
	if kept != nil {
		f.mu.Unlock()
		return kept.ref, nil
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(sqlite.WithoutTx(ctx)))
	run := &fakeRun{ref: durable.RunRef{Key: req.Key}, handler: req.Handler, cancel: cancel, done: make(chan struct{}), state: durable.RunRunning}
	inv := &invocation{
		run:     run.ref,
		payload: append([]byte(nil), req.Payload...),
		done:    runCtx.Done(),
		clock:   f.clock,
		mu:      &sync.Mutex{},
		signals: map[string]*signalQueue{},
	}
	run.invocation = inv
	prev := f.runs[req.Key]
	f.runs[req.Key] = run
	f.mu.Unlock()

	launch := func() {
		go func() {
			defer close(run.done)
			handlerErr := handler(runCtx, inv)
			state := durable.RunSucceeded
			detail := ""
			switch {
			case runCtx.Err() != nil:
				state = durable.RunCancelled
			case handlerErr != nil:
				state = durable.RunFailed
				detail = handlerErr.Error()
			}
			run.mu.Lock()
			run.state = state
			run.detail = detail
			run.mu.Unlock()
			cancel()
			f.log("durable run %s finished as %s", run.ref.Key, state)
		}()
	}
	rollback := func() {
		f.mu.Lock()
		if f.runs[req.Key] == run {
			if prev != nil {
				f.runs[req.Key] = prev
			} else {
				delete(f.runs, req.Key)
			}
		}
		f.mu.Unlock()
		cancel()
		close(run.done)
	}
	sqlite.OnTxComplete(ctx, launch, rollback)
	return run.ref, nil
}

func (f *Fake) admit(req *durable.StartRequest) (*fakeRun, durable.Handler, error) {
	existing, found := f.runs[req.Key]
	if found && req.Reuse != durable.ReuseEnded {
		return existing, nil, nil
	}
	handler, ok := f.handlers[req.Handler]
	if !ok {
		return nil, nil, fmt.Errorf("no durable handler registered for %q", req.Handler)
	}
	if !found {
		return nil, handler, nil
	}
	if existing.handler != req.Handler {
		return nil, nil, fmt.Errorf("%w: %s", durable.ErrKeyInUse, req.Key)
	}
	if !existing.ended() {
		return existing, nil, nil
	}
	return nil, handler, nil
}

func (r *fakeRun) ended() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state == durable.RunSucceeded || r.state == durable.RunFailed || r.state == durable.RunCancelled
}

func (f *Fake) Signal(_ context.Context, run durable.RunRef, name string, payload []byte) error {
	f.mu.Lock()
	run_ := f.runs[run.Key]
	f.mu.Unlock()
	if run_ == nil {
		return fmt.Errorf("%w: %s", durable.ErrUnknownRun, run.Key)
	}
	run_.mu.Lock()
	state := run_.state
	run_.mu.Unlock()
	if state == durable.RunSucceeded || state == durable.RunFailed || state == durable.RunCancelled {
		return fmt.Errorf("durable run %s is %s and cannot receive signals", run.Key, state)
	}
	select {
	case <-run_.done:
		return fmt.Errorf("durable run %s already ended", run.Key)
	default:
	}
	inv := f.invocationFor(run.Key)
	if inv == nil {
		return fmt.Errorf("%w: %s", durable.ErrUnknownRun, run.Key)
	}
	inv.mu.Lock()
	queue := inv.signals[name]
	if queue == nil {
		queue = &signalQueue{}
		inv.signals[name] = queue
	}
	delivery := signalDelivery{payload: append([]byte(nil), payload...)}
	if queue.waiter != nil {
		queue.waiter <- delivery
		queue.waiter = nil
	} else {
		queue.delivered = append(queue.delivered, delivery)
	}
	inv.mu.Unlock()
	f.log("durable run %s signaled %s", run.Key, name)
	return nil
}

func (f *Fake) Cancel(_ context.Context, run durable.RunRef) error {
	f.mu.Lock()
	target := f.runs[run.Key]
	f.mu.Unlock()
	if target == nil {
		return fmt.Errorf("%w: %s", durable.ErrUnknownRun, run.Key)
	}
	target.mu.Lock()
	terminal := target.state != durable.RunRunning && target.state != durable.RunSuspended
	target.mu.Unlock()
	if terminal {
		return nil
	}
	target.cancel()
	<-target.done
	return nil
}

func (f *Fake) Status(_ context.Context, run durable.RunRef) (durable.RunStatus, error) {
	f.mu.Lock()
	target := f.runs[run.Key]
	f.mu.Unlock()
	if target == nil {
		return durable.RunStatus{}, fmt.Errorf("%w: %s", durable.ErrUnknownRun, run.Key)
	}
	target.mu.Lock()
	defer target.mu.Unlock()
	return durable.RunStatus{State: target.state, Detail: target.detail}, nil
}

func (f *Fake) WaitReady(run durable.RunRef) {
	f.mu.Lock()
	target := f.runs[run.Key]
	f.mu.Unlock()
	if target != nil {
		<-target.done
	}
}

func (f *Fake) invocationFor(key string) *invocation {
	f.mu.Lock()
	defer f.mu.Unlock()
	run := f.runs[key]
	if run == nil {
		return nil
	}
	return run.invocation
}

func (f *Fake) ResolveApproval(ctx context.Context, req durable.ResolveApprovalRequest) error {
	if req.ApprovalID == "" {
		return errors.New("durable resolve approval requires an approval id")
	}
	runKey, signal, err := durable.ParseApprovalAddr(req.ApprovalID)
	if err != nil {
		return err
	}
	f.mu.Lock()
	if f.consumed == nil {
		f.consumed = map[string]struct{}{}
	}
	if _, ok := f.consumed[req.ApprovalID]; ok {
		f.mu.Unlock()
		return fmt.Errorf("durable approval %q was already consumed", req.ApprovalID)
	}
	f.consumed[req.ApprovalID] = struct{}{}
	f.mu.Unlock()
	return f.Signal(ctx, durable.RunRef{Key: runKey}, signal, req.Payload)
}

func (f *Fake) RegisterTurnDeadline(sessionID string, deadline time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deadlines == nil {
		f.deadlines = map[string]time.Time{}
	}
	f.deadlines[sessionID] = deadline
}

func (f *Fake) TurnDeadline(_ context.Context, sessionID string) (time.Time, bool, error) {
	if sessionID == "" {
		return time.Time{}, false, errors.New("durable turn deadline requires a session id")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	deadline, ok := f.deadlines[sessionID]
	return deadline, ok, nil
}
