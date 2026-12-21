package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
)

type countingSessionOwnerLookup struct {
	mu      sync.Mutex
	owners  map[string]string
	failFor map[string]error
	calls   atomic.Int64
}

func (l *countingSessionOwnerLookup) Get(_ context.Context, sessionID string) (turn.Session, error) {
	l.calls.Add(1)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err, bad := l.failFor[sessionID]; bad {
		return turn.Session{}, err
	}
	owner, ok := l.owners[sessionID]
	if !ok {
		return turn.Session{}, errors.New("not found")
	}
	return turn.Session{ID: sessionID, OwnerID: owner}, nil
}

func TestSessionOwnerCacheDeduplicatesLookupsAndEvictsBounded(t *testing.T) {
	t.Parallel()
	lookup := &countingSessionOwnerLookup{
		owners: map[string]string{
			"s1": "owner-a",
			"s2": "owner-b",
			"s3": "owner-c",
		},
		failFor: map[string]error{
			"err-sess": errors.New("db busy"),
		},
	}
	cache := newSessionOwnerCache(2)

	for range 5 {
		got, ok := cache.resolve(t.Context(), "s1", lookup)
		if !ok || got != "owner-a" {
			t.Fatalf("resolve(s1) = (%q, %v), want (owner-a, true)", got, ok)
		}
	}
	if calls := lookup.calls.Load(); calls != 1 {
		t.Fatalf("lookup calls after 5 hits = %d, want 1", calls)
	}

	if _, ok := cache.resolve(t.Context(), "err-sess", lookup); ok {
		t.Fatal("resolve(err-sess) succeeded, want false")
	}
	if _, ok := cache.resolve(t.Context(), "err-sess", lookup); ok {
		t.Fatal("resolve(err-sess) second call succeeded, want false")
	}
	if calls := lookup.calls.Load(); calls != 3 {
		t.Fatalf("errors must not be cached: calls = %d, want 3", calls)
	}

	if got, ok := cache.resolve(t.Context(), "s2", lookup); !ok || got != "owner-b" {
		t.Fatalf("resolve(s2) = (%q, %v), want (owner-b, true)", got, ok)
	}
	if got, ok := cache.resolve(t.Context(), "s3", lookup); !ok || got != "owner-c" {
		t.Fatalf("resolve(s3) = (%q, %v), want (owner-c, true)", got, ok)
	}
	if _, cached := cache.get("s1"); cached {
		t.Fatal("oldest entry s1 was not evicted when capacity 2 exceeded")
	}
	if _, cached := cache.get("s2"); !cached {
		t.Fatal("s2 should still be cached")
	}
	if _, cached := cache.get("s3"); !cached {
		t.Fatal("s3 should still be cached")
	}
}

func TestSessionOwnerCacheConcurrentAccessRaceFree(t *testing.T) {
	t.Parallel()
	owners := make(map[string]string, 32)
	for i := range 32 {
		owners[fmt.Sprintf("sess-%d", i)] = fmt.Sprintf("owner-%d", i%4)
	}
	lookup := &countingSessionOwnerLookup{owners: owners}
	cache := newSessionOwnerCache(8)

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 64 {
				sid := fmt.Sprintf("sess-%d", (worker*7+i)%32)
				want := fmt.Sprintf("owner-%d", ((worker*7+i)%32)%4)
				got, ok := cache.resolve(t.Context(), sid, lookup)
				if !ok || got != want {
					t.Errorf("resolve(%s) = (%q, %v), want (%q, true)", sid, got, ok, want)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
