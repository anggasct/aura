package app

import (
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestChildRetentionPortProtectsOpenStaffGroupWithoutChildren(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	oldTime := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	oldText := sqlite.FormatTime(oldTime)

	for _, sessID := range []string{"sess-open-group", "sess-settled-group"} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, ?, 'main', ?, ?)`,
			sessID, principal.OwnerID, oldText, oldText,
		); err != nil {
			t.Fatalf("seed session %s: %v", sessID, err)
		}
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO staff_group (
			id, session_id, parent_agent_id, parent_origin, parent_reply_context_json,
			idempotency_key, request_digest, title, state, round, round_turn_id, wakeup_depth,
			tainted, taint_source, max_cost_micros, deadline_at, check_requested, check_state,
			check_count, check_json, check_private, waiter_id, delivered_to, wakeup_attempts,
			delivered_round, created_at, updated_at
		) VALUES (
			'sg_open_no_child', 'sess-open-group', 'main', 'app', '',
			'idem-open', 'dig-open', 'Open Group', 'working', 1, 'turn-1', 0,
			0, '', 2000000, ?, 0, 'none',
			0, '', 0, '', '', 0,
			0, ?, ?
		)`,
		oldText, oldText, oldText,
	); err != nil {
		t.Fatalf("seed open staff_group: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO staff_group (
			id, session_id, parent_agent_id, parent_origin, parent_reply_context_json,
			idempotency_key, request_digest, title, state, round, round_turn_id, wakeup_depth,
			tainted, taint_source, max_cost_micros, deadline_at, check_requested, check_state,
			check_count, check_json, check_private, waiter_id, delivered_to, wakeup_attempts,
			delivered_round, created_at, updated_at, completed_at
		) VALUES (
			'sg_settled_old', 'sess-settled-group', 'main', 'app', '',
			'idem-settled', 'dig-settled', 'Settled Group', 'done', 1, 'turn-2', 0,
			0, '', 2000000, ?, 0, 'none',
			0, '', 0, '', 'w-1', 0,
			1, ?, ?, ?
		)`,
		oldText, oldText, oldText, oldText,
	); err != nil {
		t.Fatalf("seed settled staff_group: %v", err)
	}

	port := childRetentionPort{db: db}
	cutoff := oldTime.Add(30 * 24 * time.Hour)
	protected, _, err := port.ProtectedSessions(ctx, []string{"sess-open-group", "sess-settled-group"}, cutoff)
	if err != nil {
		t.Fatalf("ProtectedSessions: %v", err)
	}
	if !protected["sess-open-group"] {
		t.Fatal("childRetentionPort must protect a session with an open staff_group even when zero child_run rows exist")
	}
	if protected["sess-settled-group"] {
		t.Fatal("childRetentionPort should not protect an old settled staff_group whose report was delivered")
	}
}

func TestMemorySkipsPrivateLocalOnlyChildSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	nowText := sqlite.FormatTime(now)

	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES (?, ?, 'main', ?, ?, ?)`,
		"sess-priv-child", principal.OwnerID, `{"private":true}`, nowText, nowText,
	); err != nil {
		t.Fatalf("seed private session: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES (?, ?, 'main', ?, ?, ?)`,
		"sess-public-child", principal.OwnerID, `{}`, nowText, nowText,
	); err != nil {
		t.Fatalf("seed public session: %v", err)
	}

	sessions := turnstore.NewSessionService(db)
	store, err := memory.NewSQLiteStore(db, sessions)
	if err != nil {
		t.Fatalf("memory.NewSQLiteStore: %v", err)
	}
	svc, err := memory.NewService(store, nil, &memory.ServiceOptions{
		Sessions: sessions,
	})
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}

	marker := "UNIQUE_PRIVATE_MEMORY_MARKER_7319"
	privEv := &memory.Event{
		ID:        "ev-priv-1",
		SessionID: "sess-priv-child",
		TurnID:    "turn-p1",
		Sequence:  1,
		Kind:      turnstore.EventKindMessage,
		Author:    "model",
		CreatedAt: now,
		Payload:   []byte(`{"content":{"role":"model","parts":[{"text":"Secret finding: ` + marker + `"}]}}`),
	}
	pubEv := &memory.Event{
		ID:        "ev-pub-1",
		SessionID: "sess-public-child",
		TurnID:    "turn-p2",
		Sequence:  1,
		Kind:      turnstore.EventKindMessage,
		Author:    "model",
		CreatedAt: now,
		Payload:   []byte(`{"content":{"role":"model","parts":[{"text":"Public finding: PUBLIC_MEMORY_MARKER_7319"}]}}`),
	}

	if _, indexed, err := svc.ProjectEvent(ctx, principal.OwnerID, privEv); err != nil {
		t.Fatalf("ProjectEvent private: %v", err)
	} else if indexed {
		t.Fatal("private local_only child session event must not be indexed")
	}
	if _, indexed, err := svc.ProjectEvent(ctx, principal.OwnerID, pubEv); err != nil {
		t.Fatalf("ProjectEvent public: %v", err)
	} else if !indexed {
		t.Fatal("expected public session event to be indexed")
	}

	hits, err := store.Search(ctx, &memory.StoredQuery{
		OwnerID: principal.OwnerID,
		Terms:   marker,
		Limit:   10,
	})
	if err != nil {
		t.Fatalf("Search private marker: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("private local_only child session must never be indexed for recall, got %+v", hits)
	}

	pubHits, err := store.Search(ctx, &memory.StoredQuery{
		OwnerID: principal.OwnerID,
		Terms:   "PUBLIC_MEMORY_MARKER_7319",
		Limit:   10,
	})
	if err != nil {
		t.Fatalf("Search public marker: %v", err)
	}
	if len(pubHits) != 1 {
		t.Fatalf("expected public session to be indexed, got %d hits", len(pubHits))
	}
}

func TestStaffPrivacyResolverHasLocalModelRouteAndNilLedgerAdapter(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	cfgUnrelatedLocal := &appconfig.Config{
		Models: model.Config{
			Definitions: map[string]model.Definition{
				"cloud_main": {
					Model:        "gpt-5",
					Capabilities: model.Capabilities{EgressZone: model.EgressZoneCloud},
				},
				"unused_local": {
					Model:        "llama3",
					Capabilities: model.Capabilities{EgressZone: model.EgressZoneLocal},
				},
			},
		},
		ModelRoutes: map[string]model.ModelRoute{
			"primary": model.SingleCandidateRoute("cloud_main"),
		},
	}
	resUnrelated := staffPrivacyResolver{cfg: cfgUnrelatedLocal}
	if resUnrelated.HasLocalModelRoute("main") {
		t.Fatal("HasLocalModelRoute must be false when only an unrelated unused model definition is local")
	}

	cfgEdgeLocal := &appconfig.Config{
		Models: model.Config{
			Definitions: map[string]model.Definition{
				"cloud_main": {
					Model:        "gpt-5",
					Capabilities: model.Capabilities{EgressZone: model.EgressZoneCloud},
				},
				"local_edge": {
					Model:        "qwen-local",
					Capabilities: model.Capabilities{EgressZone: model.EgressZoneLocal},
				},
			},
			Adaptive: &model.AdaptiveConfig{
				EdgeRoute: "local_edge",
			},
		},
		ModelRoutes: map[string]model.ModelRoute{
			"primary": model.SingleCandidateRoute("cloud_main"),
		},
	}
	resEdge := staffPrivacyResolver{cfg: cfgEdgeLocal}
	if !resEdge.HasLocalModelRoute("main") {
		t.Fatal("HasLocalModelRoute must be true when configured adaptive edge_route is local")
	}

	cfgPrimaryLocal := &appconfig.Config{
		Models: model.Config{
			Definitions: map[string]model.Definition{
				"local_primary": {
					Model:        "qwen-local",
					Capabilities: model.Capabilities{EgressZone: model.EgressZoneLocal},
				},
			},
		},
		ModelRoutes: map[string]model.ModelRoute{
			"primary": model.SingleCandidateRoute("local_primary"),
		},
	}
	resPrimary := staffPrivacyResolver{cfg: cfgPrimaryLocal}
	if !resPrimary.HasLocalModelRoute("main") {
		t.Fatal("HasLocalModelRoute must be true when agent primary route is local")
	}

	nilAdapter := staffUsageGroupCapAdapter{ledger: nil}
	if err := nilAdapter.SetGroupCap(ctx, "staff-group:g1", 100); !fault.HasCode(err, staff.ErrorCodeUnavailable) {
		t.Fatalf("nil SetGroupCap err = %v, want %s", err, staff.ErrorCodeUnavailable)
	}
	if _, err := nilAdapter.GroupUsedMicros(ctx, "staff-group:g1"); !fault.HasCode(err, staff.ErrorCodeUnavailable) {
		t.Fatalf("nil GroupUsedMicros err = %v, want %s", err, staff.ErrorCodeUnavailable)
	}
	if _, err := nilAdapter.ListGroupCapKeys(ctx, "staff-group:"); !fault.HasCode(err, staff.ErrorCodeUnavailable) {
		t.Fatalf("nil ListGroupCapKeys err = %v, want %s", err, staff.ErrorCodeUnavailable)
	}
	if _, err := nilAdapter.DeleteGroupCaps(ctx, []string{"staff-group:g1"}); !fault.HasCode(err, staff.ErrorCodeUnavailable) {
		t.Fatalf("nil DeleteGroupCaps err = %v, want %s", err, staff.ErrorCodeUnavailable)
	}
}
