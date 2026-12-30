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
	// A check that grows slow with history waits this many times its own
	// duration, so watching never takes more than a twentieth of the time.
	watchBackoff = 20
	// Caps that wait, so one stalled check does not delay the next by minutes.
	watchMaxDelay = 30 * time.Second

	// Not source names a module would pick, so they cannot collide with one.
	watchUpdatesKey  = "\x00updates"
	watchUnseenKey   = "\x00unseen"
	watchRulesKey    = "\x00rules"
	watchReviewerKey = "\x00reviewer"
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
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				started := time.Now()
				s.checkWatched(ctx)
				timer.Reset(watchDelay(interval, time.Since(started)))
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func watchDelay(interval, took time.Duration) time.Duration {
	return max(interval, min(watchBackoff*took, watchMaxDelay))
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
			addDigest(out, src.Name(), items)
		}
	}
	now := s.now(time.Time{})
	if s.updates != nil {
		since := now.Add(-UpdateRetention)
		if recs, err := s.updates.ListPage(ctx, ownerID, since, nil, watchUpdatesLimit); err == nil {
			addDigest(out, watchUpdatesKey, recs)
		}
		// Covers entries older than the newest page.
		if unseen, err := s.updates.CountUnseen(ctx, ownerID, since); err == nil {
			addDigest(out, watchUnseenKey, []int{unseen})
		}
	}
	s.digestDone(ctx, ownerID, now, out)
	return out
}

// digestDone covers what only the Done view shows.
func (s *Service) digestDone(ctx context.Context, ownerID string, now time.Time, out inboxDigests) {
	since := now.Add(-DoneRetention)
	for _, src := range s.doneSources {
		if src == nil {
			continue
		}
		if items, err := src.SettledSince(ctx, ownerID, since); err == nil {
			addDigest(out, src.Name(), items)
		}
	}
	if s.standingRules != nil {
		if rules, err := s.standingRules.ListStandingRules(ctx, ownerID, now); err == nil {
			addDigest(out, watchRulesKey, rules)
		}
	}
	if s.reviewerStats != nil {
		if approved, err := s.reviewerStats.CountApprovedSince(ctx, ownerID, since); err == nil {
			addDigest(out, watchReviewerKey, []int{approved})
		}
	}
}

func addDigest[T any](out inboxDigests, key string, entries []T) {
	if sum, ok := digestOf(entries); ok {
		out[key] = sum
	}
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
