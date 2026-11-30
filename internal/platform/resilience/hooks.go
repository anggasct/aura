package resilience

import (
	"context"
	"sync"
	"time"
)

const (
	defaultDispatchTimeout  = 5 * time.Second
	defaultDispatchCapacity = 64
)

type AlertNotifier interface {
	NotifyQuarantine(ctx context.Context, event TransitionEvent)
}

type EscalationSink interface {
	RecordDependencyQuarantine(ctx context.Context, event TransitionEvent)
}

type TransitionDispatcher struct {
	alert   AlertNotifier
	sink    EscalationSink
	timeout time.Duration
	ch      chan TransitionEvent

	mu     sync.Mutex
	closed bool
	done   chan struct{}
}

func NewTransitionDispatcher(alert AlertNotifier, sink EscalationSink, timeout time.Duration) *TransitionDispatcher {
	if timeout <= 0 {
		timeout = defaultDispatchTimeout
	}
	d := &TransitionDispatcher{
		alert:   alert,
		sink:    sink,
		timeout: timeout,
		ch:      make(chan TransitionEvent, defaultDispatchCapacity),
		done:    make(chan struct{}),
	}
	go d.run()
	return d
}

func (d *TransitionDispatcher) Dispatch(event *TransitionEvent) {
	if d == nil || event == nil {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	select {
	case d.ch <- *event:
	default:
	}
	d.mu.Unlock()
}

func (d *TransitionDispatcher) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	close(d.ch)
	d.mu.Unlock()
	<-d.done
}

func (d *TransitionDispatcher) run() {
	defer close(d.done)
	for event := range d.ch {
		if !event.QuarantineEntered {
			continue
		}
		if d.alert != nil {
			ctx, cancel := context.WithTimeout(context.Background(), d.timeout)
			d.alert.NotifyQuarantine(ctx, event)
			cancel()
		}
		if d.sink != nil {
			ctx, cancel := context.WithTimeout(context.Background(), d.timeout)
			d.sink.RecordDependencyQuarantine(ctx, event)
			cancel()
		}
	}
}
