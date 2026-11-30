package runtimeadk

import (
	"testing"
	"time"

	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestADKSessionServiceLoadsSingleAndNestedForkedHistory(t *testing.T) {
	db, sessions, events := newSessionTestDB(t)
	svc, err := NewADKSessionService(sessions)
	if err != nil {
		t.Fatalf("NewADKSessionService: %v", err)
	}

	if _, err := svc.Create(t.Context(), &session.CreateRequest{
		AppName: "aura", UserID: "user-1", SessionID: "root-adk",
	}); err != nil {
		t.Fatalf("Create(root): %v", err)
	}

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	persistADK := func(sessionID, id, author, text string, offset int) uint64 {
		t.Helper()
		ev := &session.Event{
			ID:           id,
			Timestamp:    now.Add(time.Duration(offset) * time.Second),
			InvocationID: "inv-" + id,
			Branch:       "main",
			Author:       author,
		}
		ev.Content = genai.NewContentFromText(text, genai.Role(author))
		re, err := turnstore.RuntimeEventFromADK(sessionID, "turn-"+id, ev)
		if err != nil {
			t.Fatalf("RuntimeEventFromADK(%s): %v", id, err)
		}
		seq, err := events.AppendSequenced(t.Context(), sessionID, &re)
		if err != nil {
			t.Fatalf("AppendSequenced(%s): %v", id, err)
		}
		return seq
	}

	persistADK("root-adk", "e1", "user", "hello root", 1)
	seq2 := persistADK("root-adk", "e2", "model", "root reply", 2)
	persistADK("root-adk", "e3", "user", "post-fork root message", 3)

	f1, err := turnstore.ForkSession(t.Context(), db, &turnstore.ForkRequest{
		SourceSessionID: "root-adk", SourceSequence: seq2, CallerOwnerID: "user-1", Now: now.Add(4 * time.Second),
	})
	if err != nil {
		t.Fatalf("ForkSession 1: %v", err)
	}

	child1Resp, err := svc.Get(t.Context(), &session.GetRequest{
		AppName: "aura", UserID: "user-1", SessionID: f1.ChildSessionID,
	})
	if err != nil {
		t.Fatalf("Get(child1): %v", err)
	}
	var gotChild1 []string
	for ev := range child1Resp.Session.Events().All() {
		gotChild1 = append(gotChild1, ev.ID)
	}
	if len(gotChild1) != 2 || gotChild1[0] != "e1" || gotChild1[1] != "e2" {
		t.Fatalf("child1 events = %v, want [e1 e2]", gotChild1)
	}

	seq4 := persistADK(f1.ChildSessionID, "e4", "user", "child1 branch", 5)

	f2, err := turnstore.ForkSession(t.Context(), db, &turnstore.ForkRequest{
		SourceSessionID: f1.ChildSessionID, SourceSequence: seq4, CallerOwnerID: "user-1", Now: now.Add(6 * time.Second),
	})
	if err != nil {
		t.Fatalf("ForkSession 2: %v", err)
	}

	persistADK(f2.ChildSessionID, "e5", "model", "grandchild reply", 7)

	reloaded, err := svc.Get(t.Context(), &session.GetRequest{
		AppName: "aura", UserID: "user-1", SessionID: f2.ChildSessionID,
	})
	if err != nil {
		t.Fatalf("Get(child2 reloaded): %v", err)
	}
	var gotChild2 []string
	for ev := range reloaded.Session.Events().All() {
		gotChild2 = append(gotChild2, ev.ID)
	}
	if len(gotChild2) != 4 || gotChild2[0] != "e1" || gotChild2[1] != "e2" || gotChild2[2] != "e4" || gotChild2[3] != "e5" {
		t.Fatalf("child2 events = %v, want [e1 e2 e4 e5]", gotChild2)
	}

	fEarlier, err := turnstore.ForkSession(t.Context(), db, &turnstore.ForkRequest{
		SourceSessionID: f2.ChildSessionID, SourceSequence: 1, CallerOwnerID: "user-1", Now: now.Add(8 * time.Second),
	})
	if err != nil {
		t.Fatalf("ForkSession earlier ancestor seq 1: %v", err)
	}
	seqEarlier := persistADK(fEarlier.ChildSessionID, "e6", "user", "earlier branch", 9)

	fGrandEarlier, err := turnstore.ForkSession(t.Context(), db, &turnstore.ForkRequest{
		SourceSessionID: fEarlier.ChildSessionID, SourceSequence: seqEarlier, CallerOwnerID: "user-1", Now: now.Add(10 * time.Second),
	})
	if err != nil {
		t.Fatalf("ForkSession from earlier branch: %v", err)
	}
	persistADK(fGrandEarlier.ChildSessionID, "e7", "model", "earlier grandchild", 11)

	reloadedEarlier, err := svc.Get(t.Context(), &session.GetRequest{
		AppName: "aura", UserID: "user-1", SessionID: fGrandEarlier.ChildSessionID,
	})
	if err != nil {
		t.Fatalf("Get(grandEarlier): %v", err)
	}
	var gotEarlier []string
	for ev := range reloadedEarlier.Session.Events().All() {
		gotEarlier = append(gotEarlier, ev.ID)
	}
	if len(gotEarlier) != 3 || gotEarlier[0] != "e1" || gotEarlier[1] != "e6" || gotEarlier[2] != "e7" {
		t.Fatalf("grandEarlier events = %v, want [e1 e6 e7]", gotEarlier)
	}
}
