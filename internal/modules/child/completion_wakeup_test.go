package child

import (
	"slices"
	"testing"
	"time"
)

func TestForbiddenChildCapabilitiesBlockCoordinatorTools(t *testing.T) {
	forbidden := []string{"spawn_child", "plan_submit", "ask_question", "aura_staff_delegate", "workflow_start"}
	parent := []Grant{{Capability: "read_file"}}
	for _, name := range forbidden {
		parent = append(parent, Grant{Capability: name})
	}
	got, err := attenuateGrants(parent, []Grant{{Capability: "read_file"}})
	if err != nil || len(got) != 1 {
		t.Fatalf("attenuateGrants(allowed) = (%v, %v), want read_file", got, err)
	}
	for _, name := range forbidden {
		if _, err := attenuateGrants(parent, []Grant{{Capability: name}}); err == nil {
			t.Errorf("expected coordinator capability %q to be rejected", name)
		}
	}
}

func TestSuppressCompletionWakeupSkipsOutboxAndSettlementBusSubscribeAll(t *testing.T) {
	store, db := newTestStore(t)
	seedChildSessions(t, db, "sess-parent", "sess-child-suppressed")

	now := time.Now().UTC().Truncate(time.Second)
	run := &Run{
		ID:                       "ch-suppressed",
		IdempotencyKey:           "idem-suppressed",
		ParentSessionID:          "sess-parent",
		ParentTurnID:             "turn-1",
		ParentInvocation:         "inv-1",
		ChildSessionID:           "sess-child-suppressed",
		DurableKey:               DurableChildGenKey("ch-suppressed", 1),
		ContextDigest:            "digest-1",
		GrantsJSON:               "[]",
		BudgetJSON:               "{}",
		State:                    StatusRunning,
		Deadline:                 now.Add(5 * time.Minute),
		CreatedAt:                now,
		UpdatedAt:                now,
		Background:               true,
		SuppressCompletionWakeup: true,
		AgentID:                  "main",
		Generation:               1,
	}
	if err := store.InsertRun(t.Context(), run); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}

	loaded, found, err := store.GetRun(t.Context(), run.ID)
	if err != nil || !found {
		t.Fatalf("GetRun = (%v, %v)", found, err)
	}
	if !loaded.SuppressCompletionWakeup {
		t.Fatal("expected SuppressCompletionWakeup == true after round-trip")
	}

	outcome, err := store.SettleWithOutcome(t.Context(), run.ID, 1, StatusSucceeded, &StoredResult{
		Status:     StatusSucceeded,
		Output:     "done",
		TokensUsed: 100,
		CostMicros: 50,
	}, false, now.Add(time.Second))
	if err != nil {
		t.Fatalf("SettleWithOutcome: %v", err)
	}
	if outcome.OutboxEnqueued {
		t.Fatal("expected OutboxEnqueued == false when SuppressCompletionWakeup is true")
	}
	var outboxCount int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM child_completion_outbox WHERE child_id = ?`, run.ID).Scan(&outboxCount); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if outboxCount != 0 {
		t.Fatalf("child_completion_outbox count = %d, want 0", outboxCount)
	}

	bus := NewSettlementBus()
	received := make(chan string, 4)
	unsub := bus.SubscribeAll(func(childID string) {
		received <- childID
	})
	bus.Notify("ch-1")
	bus.Notify("ch-2")
	var seen []string
	for range 2 {
		select {
		case id := <-received:
			seen = append(seen, id)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for SubscribeAll notifications, got %v", seen)
		}
	}
	unsub()
	bus.Notify("ch-3")

	if !slices.Equal(seen, []string{"ch-1", "ch-2"}) {
		t.Fatalf("SubscribeAll seen = %v, want [ch-1 ch-2]", seen)
	}

	blocked := make(chan struct{})
	entered := make(chan struct{})
	unsubBlocked := bus.SubscribeAll(func(string) {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-blocked
	})
	defer func() {
		close(blocked)
		unsubBlocked()
	}()

	notifyDone := make(chan struct{})
	go func() {
		bus.Notify("ch-block-1")
		<-entered
		bus.Notify("ch-block-2")
		close(notifyDone)
	}()
	select {
	case <-notifyDone:
	case <-time.After(2 * time.Second):
		t.Fatal("SettlementBus.Notify blocked on slow SubscribeAll watcher")
	}
}
