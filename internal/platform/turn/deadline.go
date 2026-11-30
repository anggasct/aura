package turn

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

type WaitInterval struct {
	OpenedAt time.Time
	EndedAt  time.Time
}

type DeadlineControllerOptions struct {
	StartedAt        time.Time
	TurnTimeout      time.Duration
	ExplicitDeadline time.Time
	AnswerReserve    time.Duration
	CompletedWaits   []WaitInterval
	StartPaused      bool
	Clock            func() time.Time
	OnPark           func()
	OnUnpark         func()
}

type DeadlineController struct {
	capCancel        context.CancelFunc
	execCancel       context.CancelCauseFunc
	invDeadline      func() (time.Time, bool)
	invDone          <-chan struct{}
	invErr           func() error
	invValue         func(key any) any
	invStrippedValue func(key any) any
	clock            func() time.Time
	startedAt        time.Time
	explicitCap      time.Time
	answerReserve    time.Duration
	onPark           func()
	onUnpark         func()

	mu            sync.Mutex
	hardDeadline  time.Time
	softDeadline  time.Time
	intervals     []WaitInterval
	unionDuration time.Duration
	pauseCount    int
	startPaused   bool
	timer         *time.Timer
	closed        bool
	onCredit      []func(delta time.Duration)
}

type deadlineControllerKey struct{}

func WithDeadlineController(ctx context.Context, ctrl *DeadlineController) context.Context {
	if ctrl == nil {
		return ctx
	}
	return context.WithValue(ctx, deadlineControllerKey{}, ctrl)
}

func DeadlineControllerFrom(ctx context.Context) *DeadlineController {
	ctrl, _ := ctx.Value(deadlineControllerKey{}).(*DeadlineController)
	return ctrl
}

func ContextErr(ctx context.Context) error {
	err := ctx.Err()
	if err == nil {
		return nil
	}
	if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return err
}

func ComputeSoftDeadline(start, deadline time.Time, reserve time.Duration) time.Time {
	if reserve <= 0 {
		return deadline
	}
	window := deadline.Sub(start)
	if window <= 0 {
		return deadline
	}
	effective := min(reserve, window/2)
	return deadline.Add(-effective)
}

type managedDeadlineContext struct {
	done  <-chan struct{}
	err   func() error
	value func(key any) any
	ctrl  *DeadlineController
}

func (d *managedDeadlineContext) Deadline() (time.Time, bool) {
	return d.ctrl.CurrentHardDeadline(), true
}

func (d *managedDeadlineContext) Done() <-chan struct{} {
	return d.done
}

func (d *managedDeadlineContext) Err() error {
	return d.err()
}

func (d *managedDeadlineContext) Value(key any) any {
	return d.value(key)
}

func NewDeadlineController(invCtx context.Context, opts *DeadlineControllerOptions) (context.Context, *DeadlineController) {
	if opts == nil {
		opts = &DeadlineControllerOptions{}
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	var capCancel context.CancelFunc
	if !opts.ExplicitDeadline.IsZero() {
		invCtx, capCancel = context.WithDeadline(invCtx, opts.ExplicitDeadline.UTC())
	}
	rawExecCtx, execCancel := context.WithCancelCause(invCtx)
	strippedInv := context.WithoutCancel(invCtx)
	c := &DeadlineController{
		capCancel:        capCancel,
		execCancel:       execCancel,
		invDeadline:      invCtx.Deadline,
		invDone:          invCtx.Done(),
		invErr:           invCtx.Err,
		invValue:         invCtx.Value,
		invStrippedValue: strippedInv.Value,
		clock:            clock,
		startedAt:        opts.StartedAt.UTC(),
		explicitCap:      opts.ExplicitDeadline.UTC(),
		answerReserve:    opts.AnswerReserve,
		startPaused:      opts.StartPaused,
		onPark:           opts.OnPark,
		onUnpark:         opts.OnUnpark,
	}
	for _, iv := range opts.CompletedWaits {
		c.addIntervalLocked(iv.OpenedAt, iv.EndedAt)
	}
	if !c.explicitCap.IsZero() {
		c.hardDeadline = c.explicitCap
	} else {
		c.hardDeadline = c.startedAt.Add(opts.TurnTimeout + c.unionDuration)
	}
	c.softDeadline = ComputeSoftDeadline(c.startedAt, c.hardDeadline, c.answerReserve)
	execCtx := WithDeadlineController(&managedDeadlineContext{
		done:  rawExecCtx.Done(),
		err:   func() error { return ContextErr(rawExecCtx) },
		value: rawExecCtx.Value,
		ctrl:  c,
	}, c)

	if !c.startPaused {
		c.armTimerLocked()
	}
	return execCtx, c
}

func (c *DeadlineController) ExplicitDeadline() time.Time {
	return c.explicitCap
}

func (c *DeadlineController) CurrentHardDeadline() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hardDeadline
}

func (c *DeadlineController) CurrentSoftDeadline() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.softDeadline
}

func (c *DeadlineController) OnCredit(fn func(delta time.Duration)) {
	if fn == nil {
		return
	}
	c.mu.Lock()
	c.onCredit = append(c.onCredit, fn)
	c.mu.Unlock()
}

type approvalWaitContext struct {
	deadline         func() (time.Time, bool)
	done             <-chan struct{}
	err              func() error
	invValue         func(key any) any
	invStrippedValue func(key any) any
	ctxValue         func(key any) any
}

func (w *approvalWaitContext) Deadline() (time.Time, bool) { return w.deadline() }
func (w *approvalWaitContext) Done() <-chan struct{}       { return w.done }
func (w *approvalWaitContext) Err() error                  { return w.err() }
func (w *approvalWaitContext) Value(key any) any {
	if w.invStrippedValue(key) == nil {
		if v := w.invValue(key); v != nil {
			return v
		}
	}
	return w.ctxValue(key)
}

func (c *DeadlineController) PauseForApproval(ctx context.Context) (waitCtx context.Context, cleanup func()) {
	c.mu.Lock()
	c.pauseCount++
	park := c.pauseCount == 1
	if park {
		c.stopTimerLocked()
		c.startPaused = false
	}
	onPark := c.onPark
	c.mu.Unlock()
	if park && onPark != nil {
		onPark()
	}
	return &approvalWaitContext{
		deadline:         c.invDeadline,
		done:             c.invDone,
		err:              c.invErr,
		invValue:         c.invValue,
		invStrippedValue: c.invStrippedValue,
		ctxValue:         ctx.Value,
	}, func() {}
}

func (c *DeadlineController) ResumeAfterApproval(openedAt, endedAt time.Time) {
	c.mu.Lock()
	delta := c.creditLocked(openedAt, endedAt)
	var creditors []func(time.Duration)
	if delta > 0 {
		creditors = slices.Clone(c.onCredit)
	}
	unpark := false
	if c.pauseCount > 0 {
		c.pauseCount--
		if c.pauseCount == 0 {
			unpark = true
			if !c.closed {
				c.armTimerLocked()
			}
		}
	}
	onUnpark := c.onUnpark
	c.mu.Unlock()

	if delta > 0 {
		for _, fn := range creditors {
			fn(delta)
		}
	}
	if unpark && onUnpark != nil {
		onUnpark()
	}
}

func (c *DeadlineController) CreditCompletedWait(openedAt, endedAt time.Time) {
	c.mu.Lock()
	delta := c.creditLocked(openedAt, endedAt)
	var creditors []func(time.Duration)
	if delta > 0 {
		creditors = slices.Clone(c.onCredit)
		if c.pauseCount == 0 && !c.startPaused && !c.closed {
			c.armTimerLocked()
		}
	}
	c.mu.Unlock()
	if delta > 0 {
		for _, fn := range creditors {
			fn(delta)
		}
	}
}

func (c *DeadlineController) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.stopTimerLocked()
	c.mu.Unlock()
	c.execCancel(nil)
	if c.capCancel != nil {
		c.capCancel()
	}
}

func (c *DeadlineController) creditLocked(openedAt, endedAt time.Time) time.Duration {
	rawDelta := c.addIntervalLocked(openedAt, endedAt)
	if rawDelta <= 0 {
		return 0
	}
	oldHard := c.hardDeadline
	newHard := oldHard.Add(rawDelta)
	if !c.explicitCap.IsZero() && newHard.After(c.explicitCap) {
		newHard = c.explicitCap
	}
	effectiveDelta := newHard.Sub(oldHard)
	if effectiveDelta <= 0 {
		return 0
	}
	c.hardDeadline = newHard
	c.softDeadline = ComputeSoftDeadline(c.startedAt, c.hardDeadline, c.answerReserve)
	return effectiveDelta
}

func (c *DeadlineController) addIntervalLocked(openedAt, endedAt time.Time) time.Duration {
	openedAt = openedAt.UTC()
	endedAt = endedAt.UTC()
	if openedAt.IsZero() || endedAt.IsZero() || !endedAt.After(openedAt) {
		return 0
	}
	c.intervals = append(c.intervals, WaitInterval{OpenedAt: openedAt, EndedAt: endedAt})
	slices.SortFunc(c.intervals, func(a, b WaitInterval) int {
		if cmpOpen := a.OpenedAt.Compare(b.OpenedAt); cmpOpen != 0 {
			return cmpOpen
		}
		return cmp.Compare(a.EndedAt.UnixNano(), b.EndedAt.UnixNano())
	})
	merged := c.intervals[:0]
	var total time.Duration
	for _, iv := range c.intervals {
		if len(merged) == 0 || iv.OpenedAt.After(merged[len(merged)-1].EndedAt) {
			merged = append(merged, iv)
		} else if iv.EndedAt.After(merged[len(merged)-1].EndedAt) {
			merged[len(merged)-1].EndedAt = iv.EndedAt
		}
	}
	for _, iv := range merged {
		total += iv.EndedAt.Sub(iv.OpenedAt)
	}
	c.intervals = merged
	delta := total - c.unionDuration
	c.unionDuration = total
	return delta
}

func (c *DeadlineController) stopTimerLocked() {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
}

func (c *DeadlineController) armTimerLocked() {
	c.stopTimerLocked()
	remaining := c.hardDeadline.Sub(c.clock().UTC())
	if remaining <= 0 {
		c.execCancel(context.DeadlineExceeded)
		return
	}
	c.timer = time.AfterFunc(remaining, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.closed || c.pauseCount > 0 || c.startPaused {
			return
		}
		if c.clock().UTC().Before(c.hardDeadline) {
			c.armTimerLocked()
			return
		}
		c.execCancel(context.DeadlineExceeded)
	})
}
