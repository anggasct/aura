package inbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"sync"
	"time"
)

const (
	DefaultWatchInterval = 5 * time.Second

	watchTimeout      = 10 * time.Second
	watchUpdatesLimit = 200
	// Not a source name a module would pick, so it cannot collide with one.
	watchUpdatesKey = "\x00updates"
)

type inboxDigests map[string][sha256.Size]byte

type ownerWatch struct {
	ownerID string
	mu      sync.Mutex
	version uint64
	seen    inboxDigests
}

// absorb records next and reports whether it differs from what was seen. A
// source missing from next failed to read, so its previous digest stays.
func (w *ownerWatch) absorb(next inboxDigests) bool {
	changed := false
	for name, sum := range next {
		if prev, ok := w.seen[name]; !ok || prev != sum {
			changed = true
		}
		w.seen[name] = sum
	}
	return changed
}

// Watch notifies subscribers when ownerID's Inbox changes. It compares what the
// sources return, so it also covers writers that report nothing, items that
// appear or expire because time passed, and writes made by another process.
func (s *Service) Watch(ctx context.Context, ownerID string, interval time.Duration) (stop func()) {
	if s == nil {
		return func() {}
	}
	if interval <= 0 {
		interval = DefaultWatchInterval
	}
	ctx, cancel := context.WithCancel(ctx)
	s.watch.Store(&ownerWatch{ownerID: ownerID, seen: s.digest(ctx, ownerID)})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.checkWatched(ctx)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// MarkAnnounced records the current Inbox as already known to subscribers, so a
// change announced by its writer is not announced a second time. Call it before
// publishing: a later change then still differs from what was recorded.
func (s *Service) MarkAnnounced(ctx context.Context, ownerID string) {
	if s == nil {
		return
	}
	w := s.watch.Load()
	if w == nil || w.ownerID != ownerID {
		return
	}
	next := s.digest(ctx, ownerID)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.absorb(next)
	w.version++
}

func (s *Service) checkWatched(ctx context.Context) {
	w := s.watch.Load()
	if w == nil {
		return
	}
	w.mu.Lock()
	version := w.version
	w.mu.Unlock()

	next := s.digest(ctx, w.ownerID)
	if ctx.Err() != nil {
		return
	}

	w.mu.Lock()
	// MarkAnnounced ran while we were reading, so next may be older than seen.
	changed := w.version == version && w.absorb(next)
	w.mu.Unlock()
	if changed {
		s.Notify(w.ownerID)
	}
}

func (s *Service) digest(ctx context.Context, ownerID string) inboxDigests {
	ctx, cancel := context.WithTimeout(ctx, watchTimeout)
	defer cancel()
	out := make(inboxDigests)
	for _, sources := range [][]InboxSource{s.sources, s.updateSources} {
		for _, src := range sources {
			if src == nil {
				continue
			}
			items, err := src.Open(ctx, ownerID)
			if err != nil {
				continue
			}
			// CreatedAt never makes an item different, and a source may fill
			// it from the clock when it has no stored time.
			for i := range items {
				items[i].CreatedAt = time.Time{}
			}
			if sum, ok := digestOf(items); ok {
				out[src.Name()] = sum
			}
		}
	}
	if s.updates != nil {
		since := s.now(time.Time{}).Add(-UpdateRetention)
		if recs, err := s.updates.ListPage(ctx, ownerID, since, nil, watchUpdatesLimit); err == nil {
			if sum, ok := digestOf(recs); ok {
				out[watchUpdatesKey] = sum
			}
		}
	}
	return out
}

// digestOf ignores order, so a source that lists the same entries in another
// order is unchanged.
func digestOf[T any](entries []T) ([sha256.Size]byte, bool) {
	encoded := make([][]byte, 0, len(entries))
	for i := range entries {
		raw, err := json.Marshal(&entries[i])
		if err != nil {
			return [sha256.Size]byte{}, false
		}
		encoded = append(encoded, raw)
	}
	slices.SortFunc(encoded, bytes.Compare)
	return sha256.Sum256(bytes.Join(encoded, []byte{'\n'})), true
}
