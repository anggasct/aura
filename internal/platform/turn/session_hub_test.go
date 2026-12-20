package turn

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

func TestSessionHub_SubscribeBeforeSnapshotAndResume(t *testing.T) {
	now := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	hub := NewSessionHub(SessionHubOptions{
		RingSize:         16,
		RingTTL:          5 * time.Minute,
		SubscriberBuffer: 16,
		Clock:            func() time.Time { return now },
	})
	if hub.Epoch() == "" {
		t.Fatal("hub epoch must not be empty")
	}

	f1 := hub.Publish("owner", &HubFrame{Stream: HubStreamChat, Type: "model.delta", SessionID: "s1", SessionSeq: 1, Payload: json.RawMessage(`{"text":"a"}`)})
	f2 := hub.Publish("owner", &HubFrame{Stream: HubStreamChat, Type: "model.delta", SessionID: "s1", SessionSeq: 2, Payload: json.RawMessage(`{"text":"b"}`)})
	f3 := hub.Publish("owner", &HubFrame{Stream: HubStreamApproval, Type: "approval.opened", Payload: json.RawMessage(`{"id":"tok1"}`)})
	if f1.WSSeq != 1 || f2.WSSeq != 2 || f3.WSSeq != 3 {
		t.Fatalf("ws_seq = (%d,%d,%d), want (1,2,3)", f1.WSSeq, f2.WSSeq, f3.WSSeq)
	}

	sub := hub.Subscribe(t.Context(), "owner", hub.Epoch(), 1)
	defer sub.Close()

	f4 := hub.Publish("owner", &HubFrame{Stream: HubStreamChat, Type: "turn.completed", SessionID: "s1", SessionSeq: 3})
	if f4.WSSeq != 4 {
		t.Fatalf("f4 ws_seq = %d, want 4", f4.WSSeq)
	}

	got := make([]HubFrame, 0, 4)
	for range 4 {
		select {
		case fr := <-sub.Frames():
			got = append(got, fr)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for frame %d", len(got))
		}
	}
	if got[0].WSSeq != 2 || got[1].WSSeq != 3 {
		t.Fatalf("replayed seqs = (%d,%d), want (2,3)", got[0].WSSeq, got[1].WSSeq)
	}
	if got[2].Stream != HubStreamSystem || got[2].Type != HubTypeResumed {
		t.Fatalf("boundary frame = %+v, want system/resumed", got[2])
	}
	if got[3].WSSeq != 4 || got[3].Type != "turn.completed" {
		t.Fatalf("live frame = %+v, want seq 4 turn.completed", got[3])
	}
}

func TestSessionHub_EpochMismatchAndRingEvictionEmitSyncRequired(t *testing.T) {
	now := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	hub := NewSessionHub(SessionHubOptions{
		RingSize:         3,
		RingTTL:          time.Minute,
		SubscriberBuffer: 8,
		Clock:            func() time.Time { return now },
	})
	for i := range 5 {
		hub.Publish("owner", &HubFrame{Stream: HubStreamChat, Type: "ev", SessionSeq: uint64(i + 1)})
	}

	t.Run("epoch mismatch", func(t *testing.T) {
		sub := hub.Subscribe(t.Context(), "owner", "old-epoch", 4)
		defer sub.Close()
		first := <-sub.Frames()
		second := <-sub.Frames()
		if first.Stream != HubStreamSystem || first.Type != HubTypeSyncRequired {
			t.Fatalf("first = %+v, want sync.required", first)
		}
		if second.Stream != HubStreamSystem || second.Type != HubTypeResumed {
			t.Fatalf("second = %+v, want resumed", second)
		}
	})

	t.Run("ring evicted", func(t *testing.T) {
		sub := hub.Subscribe(t.Context(), "owner", hub.Epoch(), 1)
		defer sub.Close()
		first := <-sub.Frames()
		second := <-sub.Frames()
		if first.Stream != HubStreamSystem || first.Type != HubTypeSyncRequired {
			t.Fatalf("first = %+v, want sync.required", first)
		}
		if second.Stream != HubStreamSystem || second.Type != HubTypeResumed {
			t.Fatalf("second = %+v, want resumed", second)
		}
	})

	t.Run("ttl expired", func(t *testing.T) {
		now = now.Add(2 * time.Minute)
		sub := hub.Subscribe(t.Context(), "owner", hub.Epoch(), 4)
		defer sub.Close()
		first := <-sub.Frames()
		if first.Stream != HubStreamSystem || first.Type != HubTypeSyncRequired {
			t.Fatalf("first = %+v, want sync.required after TTL", first)
		}
	})
}

func TestSessionHub_ConcurrentPublishAndSlowConsumer(t *testing.T) {
	hub := NewSessionHub(SessionHubOptions{
		RingSize:         64,
		RingTTL:          time.Minute,
		SubscriberBuffer: 2,
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	sub := hub.Subscribe(ctx, "owner", "", 0)
	defer sub.Close()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 40 {
			hub.Publish("owner", &HubFrame{Stream: HubStreamChat, Type: "chunk", SessionSeq: uint64(i + 1)})
		}
	}()
	go func() {
		defer wg.Done()
		sub2 := hub.Subscribe(ctx, "owner", hub.Epoch(), 0)
		defer sub2.Close()
		select {
		case <-sub2.Frames():
		case <-time.After(2 * time.Second):
		}
	}()
	wg.Wait()

	sawSync := false
	deadline := time.After(2 * time.Second)
	for {
		select {
		case fr, ok := <-sub.Frames():
			if !ok {
				return
			}
			if fr.Stream == HubStreamSystem && fr.Type == HubTypeSyncRequired {
				sawSync = true
			}
			if sawSync && len(sub.Frames()) == 0 {
				return
			}
		case <-deadline:
			if !sawSync {
				t.Fatal("expected slow consumer to receive sync.required")
			}
			return
		}
	}
}

func TestOriginApp_AuthoredInputOrigin(t *testing.T) {
	if !authoredInputOrigin(OriginApp) {
		t.Fatal("OriginApp must be an authored input origin")
	}
	if !authoredInputOrigin(Origin("app:dev123456789")) {
		t.Fatal("app:<device> must be an authored input origin")
	}
}

func TestSessionHub_ActiveSubscribers(t *testing.T) {
	t.Parallel()
	hub := NewSessionHub(SessionHubOptions{})
	if got := hub.ActiveSubscribers("owner-1"); got != 0 {
		t.Fatalf("initial ActiveSubscribers = %d, want 0", got)
	}
	sub1 := hub.Subscribe(t.Context(), "owner-1", hub.Epoch(), 0)
	if got := hub.ActiveSubscribers("owner-1"); got != 1 {
		t.Fatalf("after 1 subscribe ActiveSubscribers = %d, want 1", got)
	}
	sub2 := hub.Subscribe(t.Context(), "owner-1", hub.Epoch(), 0)
	if got := hub.ActiveSubscribers("owner-1"); got != 2 {
		t.Fatalf("after 2 subscribes ActiveSubscribers = %d, want 2", got)
	}
	sub1.Close()
	if got := hub.ActiveSubscribers("owner-1"); got != 1 {
		t.Fatalf("after 1 close ActiveSubscribers = %d, want 1", got)
	}
	sub2.Close()
	if got := hub.ActiveSubscribers("owner-1"); got != 0 {
		t.Fatalf("after all closed ActiveSubscribers = %d, want 0", got)
	}
}
