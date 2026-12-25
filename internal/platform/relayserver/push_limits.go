package relayserver

import (
	"container/heap"
	"crypto/sha256"
	"sync"
	"time"
)

const (
	pushIPWindowMaxSlots    = 16384
	pushPhoneWindowMaxSlots = 65536
)

type nonceCheckStatus int

const (
	nonceAccepted nonceCheckStatus = iota
	nonceReplay
	nonceStoreFull
)

type nonceHeapItem struct {
	key       [sha256.Size]byte
	expiresAt time.Time
}

type nonceExpiryHeap []nonceHeapItem

func (h *nonceExpiryHeap) Len() int           { return len(*h) }
func (h *nonceExpiryHeap) Less(i, j int) bool { return (*h)[i].expiresAt.Before((*h)[j].expiresAt) }
func (h *nonceExpiryHeap) Swap(i, j int)      { (*h)[i], (*h)[j] = (*h)[j], (*h)[i] }

func (h *nonceExpiryHeap) Push(x any) {
	if item, ok := x.(nonceHeapItem); ok {
		*h = append(*h, item)
	}
}

func (h *nonceExpiryHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

type pushNonceStore struct {
	mu         sync.Mutex
	maxEntries int
	entries    map[[sha256.Size]byte]time.Time
	expiryHeap nonceExpiryHeap
}

func newPushNonceStore(maxEntries int) *pushNonceStore {
	if maxEntries <= 0 {
		maxEntries = DefaultPushMaxNonceEntries
	}
	return &pushNonceStore{
		maxEntries: maxEntries,
		entries:    make(map[[sha256.Size]byte]time.Time),
	}
}

func (s *pushNonceStore) evictExpiredLocked(now time.Time) {
	for len(s.expiryHeap) > 0 && !s.expiryHeap[0].expiresAt.After(now) {
		popped := heap.Pop(&s.expiryHeap)
		item, ok := popped.(nonceHeapItem)
		if !ok {
			continue
		}
		if cur, exists := s.entries[item.key]; exists && !cur.After(now) {
			delete(s.entries, item.key)
		}
	}
}

func nonceKey(serverKey []byte, nonce string) [sha256.Size]byte {
	h := sha256.New()
	_, _ = h.Write(serverKey)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(nonce))
	var key [sha256.Size]byte
	h.Sum(key[:0])
	return key
}

func (s *pushNonceStore) IsReplay(now time.Time, serverKey []byte, nonce string) bool {
	key := nonceKey(serverKey, nonce)
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, exists := s.entries[key]
	return exists && exp.After(now)
}

func (s *pushNonceStore) CheckAndRecord(now time.Time, serverKey []byte, nonce string, expiresAt time.Time) (nonceCheckStatus, time.Duration) {
	key := nonceKey(serverKey, nonce)

	s.mu.Lock()
	defer s.mu.Unlock()

	s.evictExpiredLocked(now)
	if exp, exists := s.entries[key]; exists && exp.After(now) {
		return nonceReplay, 0
	}
	if len(s.entries) >= s.maxEntries {
		retryAfter := time.Second
		if len(s.expiryHeap) > 0 {
			if rem := s.expiryHeap[0].expiresAt.Sub(now); rem > retryAfter {
				retryAfter = rem
			}
		}
		return nonceStoreFull, ceilSeconds(retryAfter)
	}
	s.entries[key] = expiresAt
	heap.Push(&s.expiryHeap, nonceHeapItem{key: key, expiresAt: expiresAt})
	return nonceAccepted, 0
}

type fixedWindow struct {
	start time.Time
	count int
}

type keyedWindowLimiter[K comparable] struct {
	mu       sync.Mutex
	limit    int
	window   time.Duration
	maxSlots int
	slots    map[K]fixedWindow
}

func newKeyedWindowLimiter[K comparable](limit int, window time.Duration, maxSlots int) *keyedWindowLimiter[K] {
	return &keyedWindowLimiter[K]{
		limit:    limit,
		window:   window,
		maxSlots: maxSlots,
		slots:    make(map[K]fixedWindow),
	}
}

func (l *keyedWindowLimiter[K]) Allow(now time.Time, key K) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	w, exists := l.slots[key]
	if exists && now.Sub(w.start) >= l.window {
		exists = false
	}
	if !exists {
		if len(l.slots) >= l.maxSlots {
			for k, entry := range l.slots {
				if now.Sub(entry.start) >= l.window {
					delete(l.slots, k)
				}
			}
			if len(l.slots) >= l.maxSlots {
				return false, ceilSeconds(l.window)
			}
		}
		l.slots[key] = fixedWindow{start: now, count: 1}
		return true, 0
	}
	if w.count >= l.limit {
		return false, ceilSeconds(l.window - now.Sub(w.start))
	}
	w.count++
	l.slots[key] = w
	return true, 0
}

type phoneQuotaState struct {
	minStart time.Time
	minCount int
	dayStart time.Time
	dayCount int
}

type phoneWindowLimiter struct {
	mu       sync.Mutex
	perMin   int
	perDay   int
	maxSlots int
	slots    map[[sha256.Size]byte]phoneQuotaState
}

func newPhoneWindowLimiter(perMin, perDay, maxSlots int) *phoneWindowLimiter {
	return &phoneWindowLimiter{
		perMin:   perMin,
		perDay:   perDay,
		maxSlots: maxSlots,
		slots:    make(map[[sha256.Size]byte]phoneQuotaState),
	}
}

func (l *phoneWindowLimiter) Allow(now time.Time, tokenHash [sha256.Size]byte) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	st, exists := l.slots[tokenHash]
	if !exists {
		if len(l.slots) >= l.maxSlots {
			for k, entry := range l.slots {
				if now.Sub(entry.dayStart) >= 24*time.Hour {
					delete(l.slots, k)
				}
			}
			if len(l.slots) >= l.maxSlots {
				return false, time.Minute
			}
		}
		l.slots[tokenHash] = phoneQuotaState{
			minStart: now,
			minCount: 1,
			dayStart: now,
			dayCount: 1,
		}
		return true, 0
	}
	if now.Sub(st.minStart) >= time.Minute {
		st.minStart = now
		st.minCount = 0
	}
	if now.Sub(st.dayStart) >= 24*time.Hour {
		st.dayStart = now
		st.dayCount = 0
	}
	if st.minCount >= l.perMin {
		l.slots[tokenHash] = st
		return false, ceilSeconds(time.Minute - now.Sub(st.minStart))
	}
	if st.dayCount >= l.perDay {
		l.slots[tokenHash] = st
		return false, ceilSeconds(24*time.Hour - now.Sub(st.dayStart))
	}
	st.minCount++
	st.dayCount++
	l.slots[tokenHash] = st
	return true, 0
}

type singleWindowLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	start  time.Time
	count  int
}

func newSingleWindowLimiter(limit int, window time.Duration) *singleWindowLimiter {
	return &singleWindowLimiter{
		limit:  limit,
		window: window,
	}
}

func (l *singleWindowLimiter) Allow(now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.start.IsZero() || now.Sub(l.start) >= l.window {
		l.start = now
		l.count = 1
		return true, 0
	}
	if l.count >= l.limit {
		return false, ceilSeconds(l.window - now.Sub(l.start))
	}
	l.count++
	return true, 0
}

func ceilSeconds(d time.Duration) time.Duration {
	if d <= time.Second {
		return time.Second
	}
	secs := int64((d + time.Second - 1) / time.Second)
	return time.Duration(secs) * time.Second
}
