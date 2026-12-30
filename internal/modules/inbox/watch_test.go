package inbox

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

type watchedSource struct {
	mu    sync.Mutex
	items []Item
	err   error
}

func (w *watchedSource) set(err error, items ...Item) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.items, w.err = items, err
}

func (w *watchedSource) open(context.Context, string) ([]Item, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.items), w.err
}

// A source without hooks stands for any future source whose writers report
// nothing: its changes must still reach subscribers.
func TestWatchNotifiesForSourceThatReportsNothing(t *testing.T) {
	ctx := t.Context()
	src := &watchedSource{}
	needs := &FuncSource{SourceName: "silent", OpenFn: src.open}
	for name, deps := range map[string]*Deps{
		"needs":   {Sources: []InboxSource{needs}},
		"updates": {UpdateSources: []InboxSource{needs}},
	} {
		t.Run(name, func(t *testing.T) {
			src.set(nil)
			s := NewService(deps)
			t.Cleanup(s.Close)
			notified := 0
			s.Subscribe(func(string) { notified++ })
			stop := s.Watch(ctx, "owner", time.Hour)
			t.Cleanup(stop)

			first := Item{ID: "a", Title: "first", CreatedAt: time.Unix(1, 0)}
			second := Item{ID: "b", Title: "second"}
			renamed := Item{ID: "a", Title: "renamed"}
			restamped := Item{ID: "a", Title: "renamed", CreatedAt: time.Unix(2, 0)}
			steps := []struct {
				name  string
				items []Item
				err   error
				want  int
			}{
				{name: "nothing yet", want: 0},
				{name: "added", items: []Item{first}, want: 1},
				{name: "unchanged", items: []Item{first}, want: 1},
				{name: "second added", items: []Item{first, second}, want: 2},
				{name: "reordered", items: []Item{second, first}, want: 2},
				{name: "changed", items: []Item{renamed, second}, want: 3},
				{name: "restamped", items: []Item{restamped, second}, want: 3},
				{name: "read fails", err: errors.New("busy"), want: 3},
				{name: "read recovers", items: []Item{renamed, second}, want: 3},
				{name: "removed", items: []Item{renamed}, want: 4},
			}
			for _, step := range steps {
				src.set(step.err, step.items...)
				s.checkWatched(ctx)
				if notified != step.want {
					t.Fatalf("after %q: notified %d times, want %d", step.name, notified, step.want)
				}
			}
		})
	}
}

func TestMarkAnnouncedPreventsSecondNotification(t *testing.T) {
	ctx := t.Context()
	src := &watchedSource{}
	s := NewService(&Deps{Sources: []InboxSource{&FuncSource{SourceName: "silent", OpenFn: src.open}}})
	t.Cleanup(s.Close)
	notified := 0
	s.Subscribe(func(string) { notified++ })
	stop := s.Watch(ctx, "owner", time.Hour)
	t.Cleanup(stop)

	src.set(nil, Item{ID: "a"})
	s.MarkAnnounced(ctx, "someone-else")
	s.checkWatched(ctx)
	if notified != 1 {
		t.Fatalf("notified %d times after another owner's mark, want 1", notified)
	}

	src.set(nil, Item{ID: "b"})
	s.MarkAnnounced(ctx, "owner")
	s.checkWatched(ctx)
	if notified != 1 {
		t.Fatalf("notified %d times for a change already announced, want 1", notified)
	}
}

func TestWatchChecksOnItsIntervalUntilStopped(t *testing.T) {
	src := &watchedSource{}
	s := NewService(&Deps{Sources: []InboxSource{&FuncSource{SourceName: "silent", OpenFn: src.open}}})
	t.Cleanup(s.Close)
	notified := make(chan struct{}, 8)
	s.Subscribe(func(string) { notified <- struct{}{} })
	stop := s.Watch(t.Context(), "owner", time.Millisecond)

	src.set(nil, Item{ID: "a"})
	select {
	case <-notified:
	case <-time.After(3 * time.Second):
		t.Fatal("no notification while watching")
	}
	stop()

	src.set(nil, Item{ID: "b"})
	select {
	case <-notified:
		t.Fatal("notified after stop")
	case <-time.After(50 * time.Millisecond):
	}
}

type watchedDone struct {
	rules    []StandingRule
	approved int
	settled  []Item
}

func (w *watchedDone) ListStandingRules(context.Context, string, time.Time) ([]StandingRule, error) {
	return slices.Clone(w.rules), nil
}

func (w *watchedDone) CountApprovedSince(context.Context, string, time.Time) (int, error) {
	return w.approved, nil
}

func TestWatchCoversWhatOnlyTheDoneViewShows(t *testing.T) {
	ctx := t.Context()
	done := &watchedDone{}
	s := NewService(&Deps{
		DoneSources: []DoneSource{&FuncDoneSource{SourceName: "done_silent", SettledFn: func(context.Context, string, time.Time) ([]Item, error) {
			return slices.Clone(done.settled), nil
		}}},
		StandingRules: done,
		ReviewerStats: done,
	})
	t.Cleanup(s.Close)
	notified := 0
	s.Subscribe(func(string) { notified++ })
	stop := s.Watch(ctx, "owner", time.Hour)
	t.Cleanup(stop)

	steps := []struct {
		name   string
		change func()
	}{
		{name: "something settled", change: func() { done.settled = []Item{{ID: "a"}} }},
		{name: "rule added", change: func() { done.rules = []StandingRule{{ID: "r"}} }},
		{name: "rule revoked", change: func() { done.rules = nil }},
		{name: "reviewer decided", change: func() { done.approved = 1 }},
	}
	for i, step := range steps {
		step.change()
		s.checkWatched(ctx)
		s.checkWatched(ctx)
		if notified != i+1 {
			t.Fatalf("after %q: notified %d times, want %d", step.name, notified, i+1)
		}
	}
}

func TestWatchDelayGrowsWithASlowCheck(t *testing.T) {
	if got := watchDelay(5*time.Second, 10*time.Millisecond); got != 5*time.Second {
		t.Fatalf("delay after a quick check = %v, want the interval", got)
	}
	if got := watchDelay(5*time.Second, time.Second); got != watchBackoff*time.Second {
		t.Fatalf("delay after a slow check = %v, want %v", got, watchBackoff*time.Second)
	}
	if got := watchDelay(5*time.Second, 10*time.Second); got != watchMaxDelay {
		t.Fatalf("delay after a stalled check = %v, want the cap %v", got, watchMaxDelay)
	}
	if got := watchDelay(time.Hour, 10*time.Second); got != time.Hour {
		t.Fatalf("delay = %v, want the longer interval kept", got)
	}
}
