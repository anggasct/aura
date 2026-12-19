package federation_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestFederationSchemaMigrationAndConstraints(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "federation-migration.db")

	migrations, err := sqlite.History(
		sqlite.StaticSchema{Name: "seed", SQL: `CREATE TABLE seed_marker (id TEXT PRIMARY KEY);`},
		federation.Schema(),
	)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()
	if err := sqlite.Migrate(ctx, db, migrations); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	store, err := federation.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	cardJSON := json.RawMessage(`{"name":"travel","url":"https://agent.example.com/a2a"}`)
	digest := federation.CardDigest(cardJSON)
	peer := &federation.Peer{
		ID:              "peer_1",
		OwnerID:         "owner",
		Name:            "travel",
		CardURL:         "https://agent.example.com/.well-known/agent-card.json",
		CardDigest:      digest,
		CardJSON:        cardJSON,
		Status:          federation.PeerStatusQuarantined,
		AllowedScopes:   []string{"flights:search"},
		AuthType:        federation.AuthTypeBearer,
		CredentialRef:   "env://TRAVEL_KEY",
		MaxCallsPerHour: 30,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := store.CreatePeer(ctx, peer); err != nil {
		t.Fatalf("create peer: %v", err)
	}

	t.Run("unique owner_id + name constraint", func(t *testing.T) {
		dup := *peer
		dup.ID = "peer_2"
		if err := store.CreatePeer(ctx, &dup); !fault.HasCode(err, federation.ErrorCodeConflict) {
			t.Fatalf("expected conflict on duplicate (owner_id, name), got %v", err)
		}
	})

	t.Run("card_digest, json_valid, and status CHECK constraints", func(t *testing.T) {
		badDigest := *peer
		badDigest.ID = "peer_bad_digest"
		badDigest.Name = "bad-digest"
		badDigest.CardDigest = "md5:1234"
		if err := store.CreatePeer(ctx, &badDigest); !fault.HasCode(err, federation.ErrorCodeInvalidArgument) {
			t.Fatalf("expected invalid_argument for bad card_digest, got %v", err)
		}

		badShortDigest := *peer
		badShortDigest.ID = "peer_short_digest"
		badShortDigest.Name = "short-digest"
		badShortDigest.CardDigest = "sha256:" + strings.Repeat("a", 10)
		if err := store.CreatePeer(ctx, &badShortDigest); !fault.HasCode(err, federation.ErrorCodeInvalidArgument) {
			t.Fatalf("expected invalid_argument for short card_digest, got %v", err)
		}

		badJSON := *peer
		badJSON.ID = "peer_bad_json"
		badJSON.Name = "bad-json"
		badJSON.CardJSON = json.RawMessage(`{invalid`)
		if err := store.CreatePeer(ctx, &badJSON); !fault.HasCode(err, federation.ErrorCodeInvalidArgument) {
			t.Fatalf("expected invalid_argument for invalid card_json, got %v", err)
		}

		badStatus := *peer
		badStatus.ID = "peer_bad_status"
		badStatus.Name = "bad-status"
		badStatus.Status = "trusted_forever"
		if err := store.CreatePeer(ctx, &badStatus); !fault.HasCode(err, federation.ErrorCodeInvalidArgument) {
			t.Fatalf("expected invalid_argument for invalid status, got %v", err)
		}
	})

	t.Run("task state CHECK and unique idempotency index", func(t *testing.T) {
		task := &federation.Task{
			ID:             "task_1",
			OwnerID:        "owner",
			Direction:      federation.DirectionOutbound,
			PeerID:         peer.ID,
			PersonaID:      "main",
			ExternalTaskID: "ext_1",
			IdempotencyKey: "idem-1",
			State:          federation.TaskStateSubmitted,
			Tainted:        true,
			TaintSource:    "a2a_peer_response",
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		if err := store.CreateTask(ctx, task); err != nil {
			t.Fatalf("create task: %v", err)
		}

		dupIdem := *task
		dupIdem.ID = "task_2"
		if err := store.CreateTask(ctx, &dupIdem); !fault.HasCode(err, federation.ErrorCodeConflict) {
			t.Fatalf("expected conflict on duplicate (owner_id, idempotency_key), got %v", err)
		}

		badState := *task
		badState.ID = "task_bad_state"
		badState.IdempotencyKey = "idem-bad-state"
		badState.State = "unknown_state"
		if err := store.CreateTask(ctx, &badState); !fault.HasCode(err, federation.ErrorCodeInvalidArgument) {
			t.Fatalf("expected invalid_argument for invalid task state, got %v", err)
		}
	})
}
