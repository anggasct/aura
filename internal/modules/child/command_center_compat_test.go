package child

import (
	"slices"
	"testing"
	"time"
)

func TestForbiddenChildCapabilitiesBlockCoordinatorTools(t *testing.T) {
	parent := []Grant{
		{Capability: "read_file"},
		{Capability: "cc_post_message"},
		{Capability: "cc_read_board"},
		{Capability: "cc_start_run"},
		{Capability: "cc_spawn_worker"},
		{Capability: "cc_update_steps"},
		{Capability: "cc_verify_proposal"},
		{Capability: "cc_finish_run"},
	}

	got, err := attenuateGrants(parent, []Grant{
		{Capability: "read_file"},
		{Capability: "cc_post_message"},
		{Capability: "cc_read_board"},
	})
	if err != nil {
		t.Fatalf("attenuateGrants(allowed): %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("attenuateGrants len = %d, want 3", len(got))
	}

	for _, forbidden := range []string{
		"cc_start_run",
		"cc_spawn_worker",
		"cc_update_steps",
		"cc_verify_proposal",
		"cc_finish_run",
	} {
		if _, err := attenuateGrants(parent, []Grant{{Capability: forbidden}}); err == nil {
			t.Errorf("expected forbidden coordinator capability %q to be rejected", forbidden)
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
