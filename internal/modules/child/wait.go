package child

import (
	"context"
	"sync"
	"time"
)

const waitPollInterval = 100 * time.Millisecond

type SettlementBus struct {
	mu      sync.Mutex
	waiters map[string]map[chan struct{}]struct{}
}

func NewSettlementBus() *SettlementBus {
	return &SettlementBus{
		waiters: make(map[string]map[chan struct{}]struct{}),
	}
}

func (b *SettlementBus) Subscribe(childID string) (ch <-chan struct{}, unsubscribe func()) {
	if b == nil {
		closed := make(chan struct{})
		close(closed)
		return closed, func() {}
	}
	waitCh := make(chan struct{}, 1)
	b.mu.Lock()
	if b.waiters == nil {
		b.waiters = make(map[string]map[chan struct{}]struct{})
	}
	set := b.waiters[childID]
	if set == nil {
		set = make(map[chan struct{}]struct{})
		b.waiters[childID] = set
	}
	set[waitCh] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return waitCh, func() {
		once.Do(func() {
			b.mu.Lock()
			if s := b.waiters[childID]; s != nil {
				delete(s, waitCh)
				if len(s) == 0 {
					delete(b.waiters, childID)
				}
			}
			b.mu.Unlock()
		})
	}
}

func (b *SettlementBus) Notify(childID string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	set := b.waiters[childID]
	for ch := range set {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	b.mu.Unlock()
}

func waitForChildren(
	ctx context.Context,
	store *SQLiteStore,
	bus *SettlementBus,
	childIDs []string,
	deadline time.Time,
	now func() time.Time,
) (runs []Run, timedOut bool, err error) {
	if len(childIDs) == 0 {
		return nil, false, nil
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	merged := make(chan struct{}, 1)
	if bus != nil {
		stopForward := make(chan struct{})
		unsubs := make([]func(), 0, len(childIDs))
		defer func() {
			close(stopForward)
			for _, unsub := range unsubs {
				unsub()
			}
		}()
		for _, id := range childIDs {
			sub, unsub := bus.Subscribe(id)
			unsubs = append(unsubs, unsub)
			go func(in <-chan struct{}) {
				for {
					select {
					case <-in:
						select {
						case merged <- struct{}{}:
						default:
						}
					case <-stopForward:
						return
					}
				}
			}(sub)
		}
	}

	readAll := func(readCtx context.Context) ([]Run, bool, error) {
		out := make([]Run, len(childIDs))
		allTerminal := true
		for i, id := range childIDs {
			run, found, err := store.GetRun(readCtx, id)
			if err != nil {
				return nil, false, err
			}
			if !found {
				return nil, false, Errorf(ErrorCodeChildNotFound, "child %q is not found", id)
			}
			out[i] = run
			if !isTerminalState(run.State) {
				allTerminal = false
			}
		}
		return out, allTerminal, nil
	}

	runs, done, err := readAll(ctx)
	if err != nil || done {
		return runs, false, err
	}

	var deadlineCh <-chan time.Time
	var timer *time.Timer
	if !deadline.IsZero() {
		rem := deadline.Sub(now().UTC())
		if rem <= 0 {
			return runs, true, nil
		}
		timer = time.NewTimer(rem)
		defer timer.Stop()
		deadlineCh = timer.C
	}

	ticker := time.NewTicker(waitPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			if ctx.Err() == context.DeadlineExceeded {
				snapCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				snap, snapDone, readErr := readAll(snapCtx)
				cancel()
				if readErr == nil {
					return snap, !snapDone, nil
				}
			}
			return nil, false, ctx.Err()
		case <-deadlineCh:
			snap, snapDone, readErr := readAll(ctx)
			if readErr != nil {
				return nil, false, readErr
			}
			return snap, !snapDone, nil
		case <-merged:
		case <-ticker.C:
		}
		runs, done, err = readAll(ctx)
		if err != nil || done {
			return runs, false, err
		}
	}
}
