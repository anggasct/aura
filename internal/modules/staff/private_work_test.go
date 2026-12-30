package staff

import (
	"testing"
	"time"
)

func TestHasPrivateWork(t *testing.T) {
	ctx := t.Context()
	db := openStaffTestDB(t)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	for _, group := range []struct {
		session string
		private bool
	}{{"sess-open", false}, {"sess-private", true}} {
		seedStaffTestSession(ctx, t, db, group.session)
		if err := store.CreateGroup(ctx, &GroupRecord{
			ID: "sg_" + group.session, SessionID: group.session, ParentAgentID: "main",
			IdempotencyKey: group.session, RequestDigest: "digest", Title: "Work", State: GroupStateWorking,
			Round: 1, MaxCostMicros: defaultGroupMaxCostMicros, DeadlineAt: now.Add(time.Hour),
			CheckState: CheckStateNone, CreatedAt: now, UpdatedAt: now,
		}, []GroupTaskRecord{{
			GroupID: "sg_" + group.session, Position: 1, Title: "Task", AgentID: "coder", RequestJSON: "{}",
			AfterJSON: "[]", State: TaskStateWaiting, Attempt: 1, Private: group.private, CreatedAt: now, UpdatedAt: now,
		}}); err != nil {
			t.Fatalf("CreateGroup: %v", err)
		}
	}
	for session, want := range map[string]bool{"sess-open": false, "sess-private": true, "sess-none": false} {
		if got, err := store.HasPrivateWork(ctx, session); err != nil || got != want {
			t.Errorf("HasPrivateWork(%s) = %v, %v; want %v", session, got, err, want)
		}
	}
}
