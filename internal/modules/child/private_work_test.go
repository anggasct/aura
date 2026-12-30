package child

import "testing"

func TestHasPrivateWork(t *testing.T) {
	s, db := newTestStore(t)
	ctx := t.Context()
	seedChildSessions(t, db, "sess-parent", "sess-child-open")
	seedChildSessions(t, db, "sess-other", "sess-child-secret")
	if err := s.InsertRun(ctx, testChildRun("open")); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	private := testChildRun("secret")
	private.ParentSessionID = "sess-other"
	private.Private = true
	if err := s.InsertRun(ctx, private); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	for session, want := range map[string]bool{"sess-parent": false, "sess-other": true, "sess-none": false} {
		if got, err := s.HasPrivateWork(ctx, session); err != nil || got != want {
			t.Errorf("HasPrivateWork(%s) = %v, %v; want %v", session, got, err, want)
		}
	}
}
