package broadcast

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func broadcastBaselineMigrations(t *testing.T) []sqlite.Migration {
	t.Helper()
	migrations, err := sqlite.History(turnstore.Schema(), effect.Schema(), Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	return migrations
}

func testBroadcastItem(id, producer, key string) *ItemRecord {
	now := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)
	return &ItemRecord{
		ID:               id,
		Producer:         producer,
		IdempotencyKey:   key,
		ContentDigest:    "digest-" + key,
		Priority:         PriorityInfo,
		DestinationAlias: "default",
		ContentJSON:      `{"text":"hello"}`,
		State:            StateScheduled,
		NotBefore:        now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
}

func mustNewSQLiteStore(t *testing.T) (*sql.DB, *SQLiteStore) {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), Schema())
	s, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore(): %v", err)
	}
	return db, s
}

func TestNewSQLiteStoreRefusesNilDB(t *testing.T) {
	if _, err := NewSQLiteStore(nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("NewSQLiteStore(nil) = %v, want invalid_argument", err)
	}
}

func TestBroadcastStore_InsertLoadRoundTrip(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()

	item := testBroadcastItem("bcst-1", "cron", "key-1")
	stored, replayed, err := s.Insert(ctx, item)
	if err != nil {
		t.Fatalf("Insert(): %v", err)
	}
	if replayed {
		t.Error("first insert reported replay")
	}
	if stored.ID != "bcst-1" || stored.State != StateScheduled {
		t.Errorf("stored item mismatch: %+v", stored)
	}

	loaded, err := s.Item(ctx, "bcst-1")
	if err != nil {
		t.Fatalf("Item(): %v", err)
	}
	if loaded.Producer != "cron" || loaded.ContentJSON != `{"text":"hello"}` || loaded.AttemptCount != 0 {
		t.Errorf("loaded item mismatch: %+v", loaded)
	}
	if !loaded.NotBefore.Equal(item.NotBefore) || !loaded.CreatedAt.Equal(item.CreatedAt) {
		t.Errorf("timestamps not preserved: %+v", loaded)
	}
	if loaded.EffectID != "" || loaded.DigestParentID != "" {
		t.Errorf("nullable links not empty: %+v", loaded)
	}

	byKey, found, err := s.ItemByKey(ctx, "cron", "key-1")
	if err != nil || !found || byKey.ID != "bcst-1" {
		t.Errorf("ItemByKey() = %+v, %v, %v; want bcst-1", byKey.ID, found, err)
	}
	if _, found, err := s.ItemByKey(ctx, "cron", "missing"); err != nil || found {
		t.Errorf("ItemByKey(missing) = %v, %v; want not found", found, err)
	}
	if _, err := s.Item(ctx, "missing"); err == nil {
		t.Error("Item(missing) accepted")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeNotFound {
		t.Errorf("Item(missing) code = %v, %v; want broadcast_not_found", code, ok)
	}
}

func TestBroadcastStore_IdenticalReplayReturnsID(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()

	first, replayed, err := s.Insert(ctx, testBroadcastItem("bcst-1", "cron", "key-1"))
	if err != nil || replayed {
		t.Fatalf("first insert = %+v, %v, %v", first.ID, replayed, err)
	}
	second, replayed, err := s.Insert(ctx, testBroadcastItem("bcst-2", "cron", "key-1"))
	if err != nil {
		t.Fatalf("replay insert: %v", err)
	}
	if !replayed {
		t.Error("identical replay did not report replay")
	}
	if second.ID != "bcst-1" {
		t.Errorf("replay ID = %q, want bcst-1", second.ID)
	}
}

func TestBroadcastStore_MismatchedReuseConflicts(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()

	if _, _, err := s.Insert(ctx, testBroadcastItem("bcst-1", "cron", "key-1")); err != nil {
		t.Fatalf("first insert: %v", err)
	}
	changed := testBroadcastItem("bcst-2", "cron", "key-1")
	changed.ContentDigest = "digest-changed"
	if _, _, err := s.Insert(ctx, changed); err == nil {
		t.Fatal("mismatched reuse accepted")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeConflict {
		t.Errorf("mismatch code = %v, %v; want conflict", code, ok)
	}
	tainted := testBroadcastItem("bcst-3", "cron", "key-1")
	tainted.Tainted = true
	if _, _, err := s.Insert(ctx, tainted); err == nil {
		t.Fatal("mismatched taint reuse accepted")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeConflict {
		t.Errorf("taint mismatch code = %v, %v; want conflict", code, ok)
	}
}

func TestBroadcastStore_RejectsInvalidRows(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()

	valid := func() *ItemRecord { return testBroadcastItem("bcst-1", "cron", "key-1") }
	cases := []struct {
		name   string
		mutate func(*ItemRecord)
	}{
		{"empty id", func(item *ItemRecord) { item.ID = "" }},
		{"empty producer", func(item *ItemRecord) { item.Producer = "" }},
		{"empty key", func(item *ItemRecord) { item.IdempotencyKey = "" }},
		{"bad priority", func(item *ItemRecord) { item.Priority = "critical" }},
		{"empty destination", func(item *ItemRecord) { item.DestinationAlias = "" }},
		{"non-json content", func(item *ItemRecord) { item.ContentJSON = "not json" }},
		{"bad state", func(item *ItemRecord) { item.State = "flying" }},
		{"negative attempts", func(item *ItemRecord) { item.AttemptCount = -1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := valid()
			tc.mutate(item)
			if _, _, err := s.Insert(ctx, item); err == nil {
				t.Errorf("invalid row accepted: %+v", item)
			}
		})
	}
	if _, _, err := s.Insert(ctx, nil); err == nil {
		t.Error("nil item accepted")
	}
}

func TestBroadcastStore_ConcurrentSameKeySingleID(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()

	const writers = 8
	ids := make([]string, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stored, _, err := s.Insert(ctx, testBroadcastItem("bcst-new", "cron", "shared-key"))
			if err != nil {
				t.Errorf("concurrent insert: %v", err)
				return
			}
			ids[i] = stored.ID
		}()
	}
	wg.Wait()
	for i := range writers {
		if ids[i] == "" {
			t.Fatalf("writer %d recorded no ID", i)
		}
		if ids[i] != ids[0] {
			t.Fatalf("IDs diverged: %q vs %q", ids[i], ids[0])
		}
	}
}

func TestBroadcastStore_RejectsCorruptRow(t *testing.T) {
	db, s := mustNewSQLiteStore(t)
	ctx := t.Context()

	if _, _, err := s.Insert(ctx, testBroadcastItem("bcst-1", "cron", "key-1")); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE broadcast_item SET not_before = 'not-a-time' WHERE id = 'bcst-1'`); err != nil {
		t.Fatalf("corrupt timestamp: %v", err)
	}
	if _, err := s.Item(ctx, "bcst-1"); err == nil {
		t.Error("corrupt timestamp accepted")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeUnavailable {
		t.Errorf("corrupt row code = %v, %v; want unavailable", code, ok)
	}
}

func digestParentFixture(id string) *ItemRecord {
	now := time.Date(2026, 9, 13, 7, 0, 0, 0, time.UTC)
	return &ItemRecord{
		ID:               id,
		Producer:         "system:digest",
		IdempotencyKey:   "digest:2026-09-13T07:00:00Z:default:info:0",
		ContentDigest:    "digest-parent",
		Priority:         PriorityInfo,
		DestinationAlias: "default",
		ContentJSON:      `{"count":2}`,
		State:            StateScheduled,
		NotBefore:        now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
}

func TestBroadcastStore_CreateDigestLinksChildren(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()

	held := testBroadcastItem("bcst-1", "cron", "key-1")
	held.State = StateHeld
	if _, _, err := s.Insert(ctx, held); err != nil {
		t.Fatalf("seed child: %v", err)
	}
	held2 := testBroadcastItem("bcst-2", "cron", "key-2")
	held2.State = StateHeld
	if _, _, err := s.Insert(ctx, held2); err != nil {
		t.Fatalf("seed child: %v", err)
	}

	parent, replayed, err := s.CreateDigest(ctx, digestParentFixture("bcst-dg-1"), []string{"bcst-1", "bcst-2"})
	if err != nil {
		t.Fatalf("CreateDigest(): %v", err)
	}
	if replayed || parent.ID != "bcst-dg-1" {
		t.Errorf("digest = %+v, %v", parent.ID, replayed)
	}
	for _, id := range []string{"bcst-1", "bcst-2"} {
		child, err := s.Item(ctx, id)
		if err != nil {
			t.Fatalf("child %s: %v", id, err)
		}
		if child.State != StateCancelled || child.DigestParentID != "bcst-dg-1" {
			t.Errorf("child %s not linked: %+v", id, child)
		}
	}

	same, replayed, err := s.CreateDigest(ctx, digestParentFixture("bcst-dg-9"), []string{"bcst-1"})
	if err != nil || !replayed || same.ID != "bcst-dg-1" {
		t.Errorf("digest replay = %+v, %v, %v; want existing parent replayed", same.ID, replayed, err)
	}
}

func TestBroadcastStore_CreateDigestReplaySameID(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()

	held := testBroadcastItem("bcst-1", "cron", "key-1")
	held.State = StateHeld
	if _, _, err := s.Insert(ctx, held); err != nil {
		t.Fatalf("seed child: %v", err)
	}
	parent := digestParentFixture("bcst-dg-same")
	first, replayed, err := s.CreateDigest(ctx, parent, []string{"bcst-1"})
	if err != nil || replayed || first.ID != "bcst-dg-same" {
		t.Fatalf("first CreateDigest = %+v, %v, %v", first.ID, replayed, err)
	}
	again, replayed, err := s.CreateDigest(ctx, digestParentFixture("bcst-dg-same"), []string{"bcst-1"})
	if err != nil || !replayed || again.ID != "bcst-dg-same" {
		t.Fatalf("same-ID CreateDigest replay = %+v, %v, %v; want replayed existing parent", again.ID, replayed, err)
	}
}

func TestBroadcastStore_CreateDigestRejectsUnheld(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()

	scheduled := testBroadcastItem("bcst-1", "cron", "key-1")
	if _, _, err := s.Insert(ctx, scheduled); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, _, err := s.CreateDigest(ctx, digestParentFixture("bcst-dg-1"), []string{"bcst-1"}); err == nil {
		t.Fatal("non-held child linked")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeConflict {
		t.Errorf("code = %v, %v; want conflict", code, ok)
	}
	if _, err := s.Item(ctx, "bcst-dg-1"); err == nil {
		t.Error("parent persisted despite child failure")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeNotFound {
		t.Errorf("parent lookup = %v, %v; want not found", code, ok)
	}
	if _, _, err := s.CreateDigest(ctx, digestParentFixture("bcst-dg-2"), nil); err == nil {
		t.Error("empty children accepted")
	}
}

func TestBroadcastStore_DispatchSlotsArePaced(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()
	now := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)
	gap := 5 * time.Second

	first, err := s.ClaimDispatchSlot(ctx, "default", now, gap)
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if !first.Equal(now) {
		t.Errorf("first slot = %v, want now", first)
	}
	second, err := s.ClaimDispatchSlot(ctx, "default", now, gap)
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}
	if !second.Equal(now.Add(gap)) {
		t.Errorf("second slot = %v, want now+gap", second)
	}
	cursor, found, err := s.DestinationCursor(ctx, "default")
	if err != nil || !found || !cursor.Equal(now.Add(2*gap)) {
		t.Errorf("cursor = %v, %v, %v; want now+2gap", cursor, found, err)
	}
	if _, found, err := s.DestinationCursor(ctx, "missing"); err != nil || found {
		t.Errorf("missing cursor = %v, %v; want not found", found, err)
	}
}

func TestBroadcastStore_CursorSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	dsn := dir + "/broadcast.db"
	open := func(t *testing.T) *SQLiteStore {
		t.Helper()
		db, err := sqlite.Open(t.Context(), dsn, sqlite.Options{})
		if err != nil {
			t.Fatalf("OpenDB: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if err := sqlite.Migrate(t.Context(), db, broadcastBaselineMigrations(t)); err != nil {
			t.Fatalf("Migrate: %v", err)
		}
		s, err := NewSQLiteStore(db)
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		return s
	}
	now := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)
	first := open(t)
	if _, err := first.ClaimDispatchSlot(t.Context(), "default", now, 5*time.Second); err != nil {
		t.Fatalf("claim: %v", err)
	}
	second := open(t)
	cursor, found, err := second.DestinationCursor(t.Context(), "default")
	if err != nil || !found || !cursor.Equal(now.Add(5*time.Second)) {
		t.Errorf("reopened cursor = %v, %v, %v; want persisted now+gap", cursor, found, err)
	}
	slot, err := second.ClaimDispatchSlot(t.Context(), "default", now, 5*time.Second)
	if err != nil || !slot.Equal(now.Add(5*time.Second)) {
		t.Errorf("post-restart slot = %v, %v; want no burst", slot, err)
	}
}

func TestBroadcastStore_DeferExtendsCursor(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()
	now := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)

	if err := s.DeferDestination(ctx, "default", now.Add(time.Minute)); err != nil {
		t.Fatalf("defer: %v", err)
	}
	slot, err := s.ClaimDispatchSlot(ctx, "default", now, 5*time.Second)
	if err != nil || !slot.Equal(now.Add(time.Minute)) {
		t.Errorf("slot after defer = %v, %v; want deferred instant", slot, err)
	}
	if err := s.DeferDestination(ctx, "default", now); err != nil {
		t.Fatalf("shorter defer: %v", err)
	}
	cursor, _, err := s.DestinationCursor(ctx, "default")
	if err != nil || !cursor.Equal(now.Add(time.Minute).Add(5*time.Second)) {
		t.Errorf("cursor = %v, %v; want shorter defer ignored", cursor, err)
	}
	if err := s.DeferDestination(ctx, "", now); err == nil {
		t.Error("empty alias defer accepted")
	}
}

func TestBroadcastStore_DeferNoopReleasesTransaction(t *testing.T) {
	db, s := mustNewSQLiteStore(t)
	ctx := t.Context()
	now := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)

	if err := s.DeferDestination(ctx, "default", now.Add(time.Minute)); err != nil {
		t.Fatalf("defer: %v", err)
	}
	for range 20 {
		if err := s.DeferDestination(ctx, "default", now); err != nil {
			t.Fatalf("noop defer: %v", err)
		}
	}
	slot, err := s.ClaimDispatchSlot(ctx, "default", now, 5*time.Second)
	if err != nil {
		t.Fatalf("write after noop defers: %v", err)
	}
	if !slot.Equal(now.Add(time.Minute)) {
		t.Errorf("slot after noop defers = %v, want deferred instant", slot)
	}
	if got := db.Stats().InUse; got != 0 {
		t.Errorf("open connections in use = %d, want 0 (leaked transaction)", got)
	}
}

func TestBroadcastStore_ConcurrentSlotsSerialized(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()
	now := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)

	const claims = 8
	slots := make([]time.Time, claims)
	var wg sync.WaitGroup
	for i := range claims {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slot, err := s.ClaimDispatchSlot(ctx, "burst", now, 5*time.Second)
			if err != nil {
				t.Errorf("claim: %v", err)
				return
			}
			slots[i] = slot
		}()
	}
	wg.Wait()
	seen := map[time.Time]bool{}
	for _, slot := range slots {
		if slot.IsZero() {
			t.Fatal("claim recorded no slot")
		}
		if seen[slot] {
			t.Fatalf("duplicate slot %v: burst not paced", slot)
		}
		seen[slot] = true
	}
}

func TestBroadcastStore_ListHeldAndActive(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()

	seed := func(id, state, alias string, notBefore time.Time) {
		t.Helper()
		item := testBroadcastItem(id, "cron", "key-"+id)
		item.State = state
		item.DestinationAlias = alias
		item.NotBefore = notBefore
		if _, _, err := s.Insert(ctx, item); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	morning := time.Date(2026, 9, 13, 7, 0, 0, 0, time.UTC)
	seed("held-1", StateHeld, "default", morning)
	seed("held-2", StateHeld, "default", morning.Add(time.Hour))
	seed("held-other", StateHeld, "plain", morning)
	seed("sched-1", StateScheduled, "default", morning)
	seed("done-1", StateSucceeded, "default", morning)

	held, err := s.ListHeld(ctx, "default", PriorityInfo, morning, 10)
	if err != nil {
		t.Fatalf("ListHeld(): %v", err)
	}
	if len(held) != 1 || held[0].ID != "held-1" {
		t.Errorf("held due = %v, want [held-1]", held)
	}
	all, err := s.ListHeld(ctx, "default", PriorityInfo, morning.Add(2*time.Hour), 10)
	if err != nil || len(all) != 2 || all[0].ID != "held-1" || all[1].ID != "held-2" {
		t.Errorf("held window = %v, %v; want ordered held-1, held-2", all, err)
	}
	if _, err := s.ListHeld(ctx, "", PriorityInfo, morning, 10); err == nil {
		t.Error("empty alias accepted")
	}
	if _, err := s.ListHeld(ctx, "default", PriorityInfo, morning, 0); err == nil {
		t.Error("non-positive limit accepted")
	}

	active, err := s.ListActive(ctx, 10)
	if err != nil {
		t.Fatalf("ListActive(): %v", err)
	}
	if len(active) != 4 {
		t.Fatalf("active = %d, want 4 (done excluded)", len(active))
	}
	for _, item := range active {
		if item.State == StateSucceeded {
			t.Errorf("terminal item listed: %+v", item)
		}
	}
}

func TestBroadcastStore_SettleAndAttempt(t *testing.T) {
	db, s := mustNewSQLiteStore(t)
	ctx := t.Context()
	now := time.Date(2026, 9, 13, 7, 0, 0, 0, time.UTC)

	if _, _, err := s.Insert(ctx, testBroadcastItem("bcst-1", "cron", "key-1")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES ('sess-1','cron','{}','2026-09-12T12:00:00Z','2026-09-12T12:00:00Z')`); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO effect_intent (id, session_id, turn_id, tool_call_id, idempotency_key, provider, operation, classification, state, request_digest, request_json, prepared_at, updated_at) VALUES ('effect-1','sess-1','','','key-1','discord','send_message','effectful','succeeded','digest','{}','2026-09-12T12:00:00Z','2026-09-12T12:00:00Z')`); err != nil {
		t.Fatalf("seed effect: %v", err)
	}
	if err := s.NoteAttempt(ctx, "bcst-1", 2, now); err != nil {
		t.Fatalf("NoteAttempt(): %v", err)
	}
	if err := s.Settle(ctx, "bcst-1", StateSucceeded, "effect-1", now); err != nil {
		t.Fatalf("Settle(): %v", err)
	}
	item, err := s.Item(ctx, "bcst-1")
	if err != nil {
		t.Fatalf("Item(): %v", err)
	}
	if item.State != StateSucceeded || item.EffectID != "effect-1" || item.AttemptCount != 2 {
		t.Errorf("settled item mismatch: %+v", item)
	}
	if err := s.Settle(ctx, "bcst-1", StateFailed, "", now); err == nil {
		t.Error("double settle accepted")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeConflict {
		t.Errorf("double settle code = %v, %v; want conflict", code, ok)
	}
	if err := s.Settle(ctx, "missing", StateFailed, "", now); err == nil {
		t.Error("missing settle accepted")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeNotFound {
		t.Errorf("missing settle code = %v, %v; want broadcast_not_found", code, ok)
	}
	if err := s.Settle(ctx, "bcst-1", "flying", "", now); err == nil {
		t.Error("non-terminal settle accepted")
	}
	if err := s.NoteAttempt(ctx, "bcst-1", -1, now); err == nil {
		t.Error("negative attempt accepted")
	}
}

func TestBroadcastStore_ListHeldHonorsLimit(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()
	morning := time.Date(2026, 9, 13, 7, 0, 0, 0, time.UTC)
	for i := range 5 {
		item := testBroadcastItem("held-"+string(rune('a'+i)), "cron", "key-"+string(rune('a'+i)))
		item.State = StateHeld
		item.NotBefore = morning
		if _, _, err := s.Insert(ctx, item); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	held, err := s.ListHeld(ctx, "default", PriorityInfo, morning, 3)
	if err != nil {
		t.Fatalf("ListHeld(): %v", err)
	}
	if len(held) != 3 {
		t.Errorf("held rows = %d, want bounded 3", len(held))
	}
	active, err := s.ListActive(ctx, 2)
	if err != nil {
		t.Fatalf("ListActive(): %v", err)
	}
	if len(active) != 2 {
		t.Errorf("active rows = %d, want bounded 2", len(active))
	}
}

func TestBroadcastStore_SchemaVersion(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), Schema())
	applied, latest, err := sqlite.SchemaVersions(t.Context(), db, broadcastBaselineMigrations(t))
	if err != nil {
		t.Fatalf("SchemaVersions(): %v", err)
	}
	if applied != latest {
		t.Errorf("applied schema = %d, latest = %d; want fully migrated", applied, latest)
	}
	var ddl string
	if err := db.QueryRowContext(t.Context(), `SELECT sql FROM sqlite_master WHERE name = 'broadcast_item'`).Scan(&ddl); err != nil {
		t.Fatalf("broadcast_item DDL: %v", err)
	}
	var indexDDL string
	if err := db.QueryRowContext(t.Context(), `SELECT sql FROM sqlite_master WHERE name = 'broadcast_due_idx'`).Scan(&indexDDL); err != nil {
		t.Fatalf("broadcast_due_idx: %v", err)
	}
	if !strings.Contains(ddl, "UNIQUE(producer, idempotency_key)") {
		t.Error("broadcast_item misses the idempotency uniqueness constraint")
	}
}

func TestBroadcastStoreJoinsCallersTransaction(t *testing.T) {
	db, s := mustNewSQLiteStore(t)
	ctx := t.Context()
	now := time.Date(2026, 9, 13, 7, 0, 0, 0, time.UTC)
	rollbackErr := errors.New("abort outer transaction")

	err := sqlite.RunInTx(ctx, db, func(txCtx context.Context) error {
		held := testBroadcastItem("bcst-tx-child", "cron", "key-tx-child")
		held.State = StateHeld
		if _, _, err := s.Insert(txCtx, held); err != nil {
			return err
		}
		if _, _, err := s.CreateDigest(txCtx, digestParentFixture("bcst-tx-dg"), []string{"bcst-tx-child"}); err != nil {
			return err
		}
		if _, err := s.ClaimDispatchSlot(txCtx, "tx-alias", now, 5*time.Second); err != nil {
			return err
		}
		return rollbackErr
	})
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("RunInTx err = %v, want %v", err, rollbackErr)
	}
	if _, found, err := s.Load(ctx, "bcst-tx-child"); err != nil || found {
		t.Fatalf("child survived rollback: found=%v err=%v", found, err)
	}
	if _, found, err := s.Load(ctx, "bcst-tx-dg"); err != nil || found {
		t.Fatalf("digest parent survived rollback: found=%v err=%v", found, err)
	}
	if _, found, err := s.DestinationCursor(ctx, "tx-alias"); err != nil || found {
		t.Fatalf("cursor survived rollback: found=%v err=%v", found, err)
	}
}

func TestBroadcastStore_PersistsTaintedAndEnforcesCheck(t *testing.T) {
	db, s := mustNewSQLiteStore(t)
	ctx := t.Context()
	clean := testBroadcastItem("bcst-clean", "cron", "key-clean")
	clean.State = StateHeld
	if _, _, err := s.Insert(ctx, clean); err != nil {
		t.Fatalf("insert clean: %v", err)
	}
	tainted := testBroadcastItem("bcst-tainted", "cron", "key-tainted")
	tainted.State = StateHeld
	tainted.Tainted = true
	if _, _, err := s.Insert(ctx, tainted); err != nil {
		t.Fatalf("insert tainted: %v", err)
	}
	loadedClean, err := s.Item(ctx, "bcst-clean")
	if err != nil || loadedClean.Tainted {
		t.Fatalf("clean item = %+v, %v", loadedClean, err)
	}
	loadedTainted, found, err := s.Load(ctx, "bcst-tainted")
	if err != nil || !found || !loadedTainted.Tainted {
		t.Fatalf("tainted load = %+v, %v, %v", loadedTainted, found, err)
	}
	held, err := s.ListHeld(ctx, "default", PriorityInfo, clean.NotBefore, 10)
	if err != nil || len(held) != 2 {
		t.Fatalf("ListHeld = %+v, %v", held, err)
	}
	parent := digestParentFixture("bcst-dg-tainted")
	parent.Tainted = true
	created, _, err := s.CreateDigest(ctx, parent, []string{"bcst-clean", "bcst-tainted"})
	if err != nil || !created.Tainted {
		t.Fatalf("CreateDigest = %+v, %v", created, err)
	}
	reloaded, err := s.Item(ctx, "bcst-dg-tainted")
	if err != nil || !reloaded.Tainted {
		t.Fatalf("reloaded digest = %+v, %v", reloaded, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE broadcast_item SET tainted = 2 WHERE id = 'bcst-clean'`); !fault.HasCode(sqlite.Classify(err), sqlite.ErrorCodeConstraintCheck) {
		t.Errorf("invalid tainted value error = %v, want check constraint", err)
	}
}

func seedHeldWindowItem(t *testing.T, s *SQLiteStore, item *ItemRecord) {
	t.Helper()
	item.State = StateHeld
	if _, _, err := s.Insert(t.Context(), item); err != nil {
		t.Fatalf("Insert(%s): %v", item.ID, err)
	}
}

func TestSQLiteStoreReleaseWindowAtomicityAndMultiBatch(t *testing.T) {
	window := time.Date(2026, 9, 13, 7, 0, 0, 0, time.UTC)
	releaseNow := window.Add(30 * time.Second)

	t.Run("single promotion and second call idempotency", func(t *testing.T) {
		_, s := mustNewSQLiteStore(t)
		ctx := t.Context()
		rec := testBroadcastItem("bcst-single", "cron", "key-single")
		rec.NotBefore = window
		seedHeldWindowItem(t, s, rec)

		req := &WindowReleaseRequest{
			Alias: "default", Priority: PriorityInfo, NotBefore: window,
			MaxDigestItems: 20, MaxDigestBytes: 12000, Limit: 100, Now: releaseNow,
		}
		released, err := s.ReleaseWindow(ctx, req)
		if err != nil {
			t.Fatalf("ReleaseWindow(): %v", err)
		}
		if len(released.Digests) != 0 || len(released.Singles) != 1 || released.Singles[0] != "bcst-single" {
			t.Fatalf("released = %+v, want single [bcst-single]", released)
		}
		loaded, err := s.Item(ctx, "bcst-single")
		if err != nil {
			t.Fatalf("Item(): %v", err)
		}
		if loaded.State != StateScheduled || !loaded.UpdatedAt.Equal(releaseNow) {
			t.Errorf("promoted item = %+v, want scheduled at %v", loaded, releaseNow)
		}
		again, err := s.ReleaseWindow(ctx, req)
		if err != nil {
			t.Fatalf("second ReleaseWindow(): %v", err)
		}
		if len(again.Digests) != 0 || len(again.Singles) != 0 {
			t.Errorf("second release = %+v, want empty", again)
		}
	})

	t.Run("digest creation links children propagates taint and uses deterministic now", func(t *testing.T) {
		_, s := mustNewSQLiteStore(t)
		ctx := t.Context()
		first := testBroadcastItem("bcst-d1", "cron", "key-d1")
		first.NotBefore = window
		first.CreatedAt = window.Add(-10 * time.Minute)
		seedHeldWindowItem(t, s, first)
		second := testBroadcastItem("bcst-d2", "cron", "key-d2")
		second.NotBefore = window
		second.CreatedAt = window.Add(-5 * time.Minute)
		second.Tainted = true
		seedHeldWindowItem(t, s, second)

		released, err := s.ReleaseWindow(ctx, &WindowReleaseRequest{
			Alias: "default", Priority: PriorityInfo, NotBefore: window,
			MaxDigestItems: 20, MaxDigestBytes: 12000, Limit: 100, Now: releaseNow,
		})
		if err != nil {
			t.Fatalf("ReleaseWindow(): %v", err)
		}
		if len(released.Singles) != 0 || len(released.Digests) != 1 {
			t.Fatalf("released = %+v, want 1 digest", released)
		}
		dg := released.Digests[0]
		if dg.MemberCount != 2 || !dg.Parent.Tainted || dg.Parent.State != StateScheduled || !dg.Parent.CreatedAt.Equal(releaseNow) {
			t.Errorf("digest parent = %+v (count %d), want tainted scheduled at %v", dg.Parent, dg.MemberCount, releaseNow)
		}
		parentRow, err := s.Item(ctx, dg.Parent.ID)
		if err != nil || !parentRow.CreatedAt.Equal(releaseNow) || !parentRow.UpdatedAt.Equal(releaseNow) {
			t.Errorf("stored parent = %+v, err=%v; want stamps %v", parentRow, err, releaseNow)
		}
		for _, id := range []string{"bcst-d1", "bcst-d2"} {
			child, err := s.Item(ctx, id)
			if err != nil {
				t.Fatalf("child %s: %v", id, err)
			}
			if child.State != StateCancelled || child.DigestParentID != dg.Parent.ID {
				t.Errorf("child %s = %+v, want cancelled linked to %s", id, child, dg.Parent.ID)
			}
		}
	})

	t.Run("exact alias priority and not_before isolation", func(t *testing.T) {
		_, s := mustNewSQLiteStore(t)
		ctx := t.Context()
		target := testBroadcastItem("bcst-target", "cron", "key-target")
		target.NotBefore = window
		seedHeldWindowItem(t, s, target)

		earlier := testBroadcastItem("bcst-earlier", "cron", "key-earlier")
		earlier.NotBefore = window.Add(-time.Minute)
		seedHeldWindowItem(t, s, earlier)

		later := testBroadcastItem("bcst-later", "cron", "key-later")
		later.NotBefore = window.Add(time.Minute)
		seedHeldWindowItem(t, s, later)

		otherAlias := testBroadcastItem("bcst-alias", "cron", "key-alias")
		otherAlias.DestinationAlias = "alerts"
		otherAlias.NotBefore = window
		seedHeldWindowItem(t, s, otherAlias)

		otherPriority := testBroadcastItem("bcst-prio", "cron", "key-prio")
		otherPriority.Priority = PriorityWarning
		otherPriority.NotBefore = window
		seedHeldWindowItem(t, s, otherPriority)

		released, err := s.ReleaseWindow(ctx, &WindowReleaseRequest{
			Alias: "default", Priority: PriorityInfo, NotBefore: window,
			MaxDigestItems: 20, MaxDigestBytes: 12000, Limit: 100, Now: releaseNow,
		})
		if err != nil {
			t.Fatalf("ReleaseWindow(): %v", err)
		}
		if len(released.Singles) != 1 || released.Singles[0] != "bcst-target" || len(released.Digests) != 0 {
			t.Fatalf("released = %+v, want only [bcst-target]", released)
		}
		for _, id := range []string{"bcst-earlier", "bcst-later", "bcst-alias", "bcst-prio"} {
			row, err := s.Item(ctx, id)
			if err != nil {
				t.Fatalf("Item(%s): %v", id, err)
			}
			if row.State != StateHeld {
				t.Errorf("isolated item %s state = %q, want held", id, row.State)
			}
		}
	})

	t.Run("multi-batch release produces distinct parent keys without collision", func(t *testing.T) {
		_, s := mustNewSQLiteStore(t)
		ctx := t.Context()
		for i := range 4 {
			id := "bcst-mb-" + string(rune('a'+i))
			rec := testBroadcastItem(id, "cron", "key-"+id)
			rec.NotBefore = window
			rec.CreatedAt = window.Add(-time.Duration(4-i) * time.Minute)
			seedHeldWindowItem(t, s, rec)
		}
		req := &WindowReleaseRequest{
			Alias: "default", Priority: PriorityInfo, NotBefore: window,
			MaxDigestItems: 20, MaxDigestBytes: 12000, Limit: 2, Now: releaseNow,
		}
		first, err := s.ReleaseWindow(ctx, req)
		if err != nil {
			t.Fatalf("first batch: %v", err)
		}
		second, err := s.ReleaseWindow(ctx, req)
		if err != nil {
			t.Fatalf("second batch: %v", err)
		}
		if len(first.Digests) != 1 || len(second.Digests) != 1 {
			t.Fatalf("batches = %+v / %+v, want 1 digest each", first, second)
		}
		if first.Digests[0].Parent.ID == second.Digests[0].Parent.ID {
			t.Errorf("multi-batch parents collided on ID %q", first.Digests[0].Parent.ID)
		}
		if first.Digests[0].Parent.IdempotencyKey == second.Digests[0].Parent.IdempotencyKey {
			t.Errorf("multi-batch parents collided on key %q", first.Digests[0].Parent.IdempotencyKey)
		}
		third, err := s.ReleaseWindow(ctx, req)
		if err != nil || len(third.Digests) != 0 || len(third.Singles) != 0 {
			t.Errorf("third batch = %+v, %v; want empty", third, err)
		}
	})

	t.Run("concurrent callers serialize so exactly one wins", func(t *testing.T) {
		_, s := mustNewSQLiteStore(t)
		ctx := t.Context()
		for i := range 3 {
			id := "bcst-race-" + string(rune('a'+i))
			rec := testBroadcastItem(id, "cron", "key-"+id)
			rec.NotBefore = window
			rec.CreatedAt = window.Add(-time.Duration(3-i) * time.Minute)
			seedHeldWindowItem(t, s, rec)
		}
		const callers = 8
		results := make([]ReleasedWindow, callers)
		errs := make([]error, callers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				results[i], errs[i] = s.ReleaseWindow(ctx, &WindowReleaseRequest{
					Alias: "default", Priority: PriorityInfo, NotBefore: window,
					MaxDigestItems: 20, MaxDigestBytes: 12000, Limit: 100, Now: releaseNow,
				})
			}()
		}
		close(start)
		wg.Wait()

		winners := 0
		for i := range callers {
			if errs[i] != nil {
				t.Errorf("caller %d err = %v", i, errs[i])
				continue
			}
			if len(results[i].Digests) > 0 || len(results[i].Singles) > 0 {
				winners++
				if len(results[i].Digests) != 1 || results[i].Digests[0].MemberCount != 3 {
					t.Errorf("winner %d = %+v, want 1 digest of 3", i, results[i])
				}
			}
		}
		if winners != 1 {
			t.Fatalf("winners = %d, want exactly 1", winners)
		}
	})

	t.Run("urgent held items promote as singles without digesting", func(t *testing.T) {
		_, s := mustNewSQLiteStore(t)
		ctx := t.Context()
		for i := range 2 {
			id := "bcst-urg-" + string(rune('a'+i))
			rec := testBroadcastItem(id, "cron", "key-"+id)
			rec.Priority = PriorityUrgent
			rec.NotBefore = window
			seedHeldWindowItem(t, s, rec)
		}
		released, err := s.ReleaseWindow(ctx, &WindowReleaseRequest{
			Alias: "default", Priority: PriorityUrgent, NotBefore: window,
			MaxDigestItems: 20, MaxDigestBytes: 12000, Limit: 100, Now: releaseNow,
		})
		if err != nil {
			t.Fatalf("ReleaseWindow(urgent): %v", err)
		}
		if len(released.Digests) != 0 || len(released.Singles) != 2 {
			t.Fatalf("urgent released = %+v, want 2 singles and 0 digests", released)
		}
	})

	t.Run("invalid argument validation matrix", func(t *testing.T) {
		_, s := mustNewSQLiteStore(t)
		ctx := t.Context()
		valid := func() *WindowReleaseRequest {
			return &WindowReleaseRequest{
				Alias: "default", Priority: PriorityInfo, NotBefore: window,
				MaxDigestItems: 20, MaxDigestBytes: 12000, Limit: 100, Now: releaseNow,
			}
		}
		var nilStore *SQLiteStore
		if _, err := nilStore.ReleaseWindow(ctx, valid()); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Errorf("nil store err = %v, want invalid_argument", err)
		}
		if _, err := s.ReleaseWindow(ctx, nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Errorf("nil req err = %v, want invalid_argument", err)
		}
		cases := []struct {
			name   string
			mutate func(*WindowReleaseRequest)
		}{
			{"empty alias", func(r *WindowReleaseRequest) { r.Alias = "" }},
			{"empty priority", func(r *WindowReleaseRequest) { r.Priority = "" }},
			{"bad priority", func(r *WindowReleaseRequest) { r.Priority = "critical" }},
			{"zero not_before", func(r *WindowReleaseRequest) { r.NotBefore = time.Time{} }},
			{"zero max items", func(r *WindowReleaseRequest) { r.MaxDigestItems = 0 }},
			{"zero max bytes", func(r *WindowReleaseRequest) { r.MaxDigestBytes = 0 }},
			{"zero limit", func(r *WindowReleaseRequest) { r.Limit = 0 }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := valid()
				tc.mutate(req)
				if _, err := s.ReleaseWindow(ctx, req); !fault.HasCode(err, ErrorCodeInvalidArgument) {
					t.Errorf("%s err = %v, want invalid_argument", tc.name, err)
				}
			})
		}
	})
}

func TestReferencedEffectIDsReturnsReferencedIDsAcrossBatches(t *testing.T) {
	var nilStore *SQLiteStore
	if _, err := nilStore.ReferencedEffectIDs(t.Context(), []string{"eff-1"}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("nil store ReferencedEffectIDs err = %v, want invalid_argument", err)
	}

	db, s := mustNewSQLiteStore(t)
	ctx := t.Context()
	if got, err := s.ReferencedEffectIDs(ctx, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty input = (%v, %v), want empty map", got, err)
	}

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES ('sess-b', 'owner-1', 'main', '{}', ?, ?)`,
		now, now,
	); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	for _, effID := range []string{"eff-first", "eff-batched-last"} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO effect_intent (id, session_id, turn_id, tool_call_id, idempotency_key, provider, operation, classification, state, request_digest, request_json, prepared_at, updated_at)
			VALUES (?, 'sess-b', 't1', 'tc1', ?, 'discord', 'send_message', 'effectful', 'succeeded', 'dig', '{}', ?, ?)`,
			effID, "idem-"+effID, now, now,
		); err != nil {
			t.Fatalf("seed effect_intent %s: %v", effID, err)
		}
	}
	for _, row := range []struct {
		id       string
		effectID any
	}{
		{"item-1", "eff-first"},
		{"item-2", "eff-batched-last"},
		{"item-3", nil},
	} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO broadcast_item (id, producer, idempotency_key, content_digest, priority, destination_alias, content_json, state, not_before, attempt_count, effect_id, created_at, updated_at)
			VALUES (?, 'cron', ?, 'cd', 'info', 'default', '{}', 'succeeded', ?, 1, ?, ?, ?)`,
			row.id, "key-"+row.id, now, row.effectID, now, now,
		); err != nil {
			t.Fatalf("seed broadcast_item %s: %v", row.id, err)
		}
	}

	queryIDs := make([]string, 0, digestMemberBatchSize+5)
	queryIDs = append(queryIDs, "eff-first")
	for i := range digestMemberBatchSize + 2 {
		queryIDs = append(queryIDs, "eff-unreferenced-"+string(rune('a'+(i%26)))+time.Duration(i).String())
	}
	queryIDs = append(queryIDs, "eff-batched-last")

	got, err := s.ReferencedEffectIDs(ctx, queryIDs)
	if err != nil {
		t.Fatalf("ReferencedEffectIDs: %v", err)
	}
	if len(got) != 2 || !got["eff-first"] || !got["eff-batched-last"] {
		t.Fatalf("ReferencedEffectIDs = %v, want {eff-first:true, eff-batched-last:true}", got)
	}
}

func TestBroadcastStore_LookupTextByKeys(t *testing.T) {
	_, s := mustNewSQLiteStore(t)
	ctx := t.Context()

	item1 := testBroadcastItem("bcst-look-1", "cron", "cron:occ-1")
	item1.ContentJSON = `{"text":"Daily brief complete"}`
	if _, _, err := s.Insert(ctx, item1); err != nil {
		t.Fatalf("insert item1: %v", err)
	}
	item2 := testBroadcastItem("bcst-look-2", "other", "cron:occ-1")
	item2.ContentJSON = `{"text":"Wrong producer"}`
	if _, _, err := s.Insert(ctx, item2); err != nil {
		t.Fatalf("insert item2: %v", err)
	}

	got, err := s.LookupTextByKeys(ctx, "cron", []string{"cron:occ-1", "cron:missing"})
	if err != nil {
		t.Fatalf("LookupTextByKeys: %v", err)
	}
	if len(got) != 1 || got["cron:occ-1"] != "Daily brief complete" {
		t.Fatalf("LookupTextByKeys = %+v, want cron:occ-1 text only", got)
	}

	empty, err := s.LookupTextByKeys(ctx, "cron", nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty LookupTextByKeys = (%+v, %v), want empty map", empty, err)
	}
	if _, err := s.LookupTextByKeys(ctx, "", []string{"cron:occ-1"}); err == nil {
		t.Fatal("blank producer accepted")
	}
}
