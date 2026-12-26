package inbox

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestOpenOrderingPaginationAndMutation(t *testing.T) {
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	items := make([]Item, 0, 130)
	for i := range 130 {
		group := GroupDecide
		kind := KindDevice
		switch i % 3 {
		case 0:
			group = GroupWaits
			kind = KindPermission
		case 1:
			group = GroupDecide
			kind = KindWorkflow
		case 2:
			group = GroupProblem
			kind = KindAutomation
		}
		var exp *time.Time
		if i%4 == 0 {
			e := now.Add(time.Duration(130-i) * time.Minute)
			exp = &e
		}
		items = append(items, Item{
			ID:        fmt.Sprintf("item-%03d", i),
			Kind:      kind,
			Group:     group,
			Status:    StatusOpen,
			Title:     fmt.Sprintf("Item %03d", i),
			CreatedAt: now.Add(time.Duration(i) * time.Second),
			ExpiresAt: exp,
		})
	}

	src := &FuncSource{
		SourceName: "mixed",
		OpenFn: func(context.Context, string) ([]Item, error) {
			mu.Lock()
			defer mu.Unlock()
			out := make([]Item, len(items))
			copy(out, items)
			return out, nil
		},
		CountFn: func(context.Context, string) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			return len(items), nil
		},
	}

	svc := NewService(&Deps{
		Sources: []InboxSource{src},
		Clock:   func() time.Time { return now },
	})

	p1, err := svc.Open(t.Context(), &ListRequest{OwnerID: "owner-1", View: ViewNeeds})
	if err != nil {
		t.Fatalf("page 1: %v", err)
	}
	if p1.Needs != 130 {
		t.Fatalf("needs = %d, want 130", p1.Needs)
	}
	if len(p1.Items) != 50 || p1.NextCursor == "" {
		t.Fatalf("page 1 len=%d cursor=%q, want 50 non-empty cursor", len(p1.Items), p1.NextCursor)
	}

	if p1.Items[0].Group != GroupWaits || p1.Items[0].ExpiresAt == nil {
		t.Fatalf("first item = %+v, want waits with expiry", p1.Items[0])
	}
	for i := 1; i < len(p1.Items); i++ {
		if compareOpenItems(&p1.Items[i-1], &p1.Items[i]) >= 0 {
			t.Fatalf("items not strictly ordered at %d", i)
		}
	}

	mu.Lock()
	items = append(items, Item{
		ID:        "item-urgent-new",
		Kind:      KindPermission,
		Group:     GroupWaits,
		Status:    StatusOpen,
		Title:     "Urgent",
		CreatedAt: now,
		ExpiresAt: func() *time.Time { x := now.Add(5 * time.Second); return &x }(),
	})
	items = items[1:]
	mu.Unlock()

	p2, err := svc.Open(t.Context(), &ListRequest{OwnerID: "owner-1", View: ViewNeeds, Cursor: p1.NextCursor})
	if err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if len(p2.Items) != 50 || p2.NextCursor == "" {
		t.Fatalf("page 2 len=%d cursor=%q, want 50 non-empty cursor", len(p2.Items), p2.NextCursor)
	}
	if compareOpenItems(&p1.Items[len(p1.Items)-1], &p2.Items[0]) >= 0 {
		t.Fatalf("cursor did not advance cleanly across mutation")
	}

	p3, err := svc.Open(t.Context(), &ListRequest{OwnerID: "owner-1", View: ViewNeeds, Cursor: p2.NextCursor})
	if err != nil {
		t.Fatalf("page 3: %v", err)
	}
	if len(p3.Items) != 30 || p3.NextCursor != "" {
		t.Fatalf("page 3 len=%d cursor=%q, want 30 and empty cursor", len(p3.Items), p3.NextCursor)
	}
}

func TestPartialFailureIsolationAndImprovementDedup(t *testing.T) {
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	broken := &FuncSource{
		SourceName: "broken_source",
		OpenFn: func(context.Context, string) ([]Item, error) {
			return nil, errors.New("sqlite busy")
		},
		CountFn: func(context.Context, string) (int, error) {
			return 0, errors.New("sqlite busy")
		},
	}
	impA := &FuncSource{
		SourceName: "self_improve_proposals",
		OpenFn: func(context.Context, string) ([]Item, error) {
			return []Item{{
				ID:        "prop-1",
				Kind:      KindImprovement,
				Group:     GroupDecide,
				Status:    StatusOpen,
				Title:     "Skill update",
				TokenID:   "tok-shared",
				CreatedAt: now,
			}}, nil
		},
	}
	impB := &FuncSource{
		SourceName: "self_improve_cards",
		OpenFn: func(context.Context, string) ([]Item, error) {
			return []Item{{
				ID:        "tok-shared",
				Kind:      KindImprovement,
				Group:     GroupDecide,
				Status:    StatusOpen,
				Title:     "Duplicate card",
				TokenID:   "tok-shared",
				CreatedAt: now,
			}}, nil
		},
	}

	svc := NewService(&Deps{
		Sources: []InboxSource{broken, impA, impB},
		Clock:   func() time.Time { return now },
	})

	res, err := svc.Open(t.Context(), &ListRequest{OwnerID: "owner-1"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if len(res.Unavailable) != 1 || res.Unavailable[0] != "broken_source" {
		t.Fatalf("unavailable = %v, want [broken_source]", res.Unavailable)
	}
	if len(res.Items) != 1 || res.Items[0].ID != "prop-1" {
		t.Fatalf("items = %+v, want deduplicated prop-1", res.Items)
	}
}

func TestDoneWindowRewindGatingAndSingleItemGet(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	d1 := now.Add(-2 * time.Hour)
	dOld := now.Add(-31 * 24 * time.Hour)

	svc := NewService(&Deps{
		DoneSources: []DoneSource{&FuncDoneSource{
			SourceName: "cards",
			SettledFn: func(_ context.Context, _ string, since time.Time) ([]Item, error) {
				all := []Item{
					{
						ID:        "tok-eligible",
						Kind:      KindPermission,
						Group:     GroupWaits,
						Status:    StatusApproved,
						Title:     "Edited file",
						SessionID: "sess-1",
						TurnID:    "turn-1",
						CreatedAt: d1.Add(-time.Minute),
						DecidedAt: &d1,
					},
					{
						ID:        "tok-reserved",
						Kind:      KindPermission,
						Group:     GroupWaits,
						Status:    StatusApproved,
						Title:     "Workflow turn",
						SessionID: "wf-123",
						TurnID:    "turn-2",
						CreatedAt: d1.Add(-2 * time.Minute),
						DecidedAt: &d1,
					},
					{
						ID:        "tok-old",
						Kind:      KindPermission,
						Group:     GroupWaits,
						Status:    StatusDenied,
						Title:     "Too old",
						SessionID: "sess-1",
						TurnID:    "turn-old",
						CreatedAt: dOld,
						DecidedAt: &dOld,
					},
				}
				var out []Item
				for _, it := range all {
					if it.DecidedAt != nil && !it.DecidedAt.Before(since) {
						out = append(out, it)
					}
				}
				return out, nil
			},
		}},
		Rewinds: RewindLookupFunc(func(_ context.Context, sessionID, turnID string) (*RewindInfo, error) {
			if sessionID == "sess-1" && turnID == "turn-1" {
				return &RewindInfo{
					SessionID:     sessionID,
					TurnID:        turnID,
					CheckpointID:  "chk-1",
					WorkspaceRoot: "/tmp/proj",
				}, nil
			}
			return nil, errorf(ErrorCodeNotFound, "no checkpoint")
		}),
		Sessions: SessionLookupFunc(func(_ context.Context, _ string, ids []string) (map[string]SessionMeta, error) {
			out := map[string]SessionMeta{}
			for _, id := range ids {
				if id == "sess-1" {
					out[id] = SessionMeta{ID: id, Title: "Main chat", Exists: true}
				}
			}
			return out, nil
		}),
		Clock: func() time.Time { return now },
	})

	done, err := svc.Open(t.Context(), &ListRequest{OwnerID: "owner-1", View: ViewDone})
	if err != nil {
		t.Fatalf("done Open: %v", err)
	}
	if len(done.Items) != 2 {
		t.Fatalf("done len = %d, want 2", len(done.Items))
	}
	if done.Items[0].Rewind == nil || done.Items[0].Rewind.CheckpointID != "chk-1" {
		t.Fatalf("eligible item missing rewind: %+v", done.Items[0])
	}
	if done.Items[1].Rewind != nil {
		t.Fatalf("reserved session should not have rewind: %+v", done.Items[1])
	}

	got, err := svc.Get(t.Context(), "owner-1", KindPermission, "tok-eligible")
	if err != nil || !got.Settled || got.Item.Rewind == nil {
		t.Fatalf("Get settled = %+v, err = %v", got, err)
	}
	if _, err := svc.Get(t.Context(), "owner-1", KindPermission, "tok-old"); err == nil {
		t.Fatalf("expected 404 outside 30d window")
	}
}

func TestInvalidCursorsRejected(t *testing.T) {
	svc := NewService(&Deps{})
	if _, err := svc.Open(t.Context(), &ListRequest{OwnerID: "owner-1", Cursor: "not-valid!"}); err == nil {
		t.Fatalf("expected invalid open cursor error")
	}
	if _, err := svc.Open(t.Context(), &ListRequest{OwnerID: "owner-1", View: ViewDone, Cursor: "not-valid!"}); err == nil {
		t.Fatalf("expected invalid done cursor error")
	}
}

type RewindLookupFunc func(ctx context.Context, sessionID, turnID string) (*RewindInfo, error)

func (f RewindLookupFunc) LookupRewind(ctx context.Context, sessionID, turnID string) (*RewindInfo, error) {
	return f(ctx, sessionID, turnID)
}

type SessionLookupFunc func(ctx context.Context, ownerID string, sessionIDs []string) (map[string]SessionMeta, error)

func (f SessionLookupFunc) LookupSessions(ctx context.Context, ownerID string, sessionIDs []string) (map[string]SessionMeta, error) {
	return f(ctx, ownerID, sessionIDs)
}
