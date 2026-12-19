package federation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	PeerStatusQuarantined = "quarantined"
	PeerStatusApproved    = "approved"
	PeerStatusRevoked     = "revoked"

	AuthTypeNone   = "none"
	AuthTypeBearer = "bearer"
	AuthTypeHeader = "header"

	DirectionInbound  = "inbound"
	DirectionOutbound = "outbound"

	TaskStateSubmitted     = "submitted"
	TaskStateWorking       = "working"
	TaskStateInputRequired = "input_required"
	TaskStateCompleted     = "completed"
	TaskStateFailed        = "failed"
	TaskStateCanceled      = "canceled"
)

type Peer struct {
	ID              string
	OwnerID         string
	Name            string
	CardURL         string
	CardDigest      string
	CardJSON        json.RawMessage
	Status          string
	AllowedScopes   []string
	AuthType        string
	CredentialRef   string
	MaxCallsPerHour int
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type Task struct {
	ID             string
	OwnerID        string
	Direction      string
	PeerID         string
	PersonaID      string
	ExternalTaskID string
	IdempotencyKey string
	State          string
	EffectIntentID string
	Tainted        bool
	TaintSource    string
	Summary        string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, errInvalidArgument("federation store requires a database")
	}
	return &Store{db: db}, nil
}

func (s *Store) CreatePeer(ctx context.Context, p *Peer) error {
	if p == nil {
		return errInvalidArgument("peer must not be nil")
	}
	scopes := p.AllowedScopes
	if scopes == nil {
		scopes = []string{}
	}
	scopesJSON, err := json.Marshal(scopes)
	if err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "marshal peer allowed scopes", err)
	}
	authType := p.AuthType
	if authType == "" {
		authType = AuthTypeNone
	}
	maxCalls := p.MaxCallsPerHour
	if maxCalls == 0 {
		maxCalls = 30
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO a2a_peer (id, owner_id, name, card_url, card_digest, card_json, status, allowed_scopes_json, auth_type, credential_ref, max_calls_per_hour, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.OwnerID, p.Name, p.CardURL, p.CardDigest, string(p.CardJSON), p.Status,
		string(scopesJSON), authType, p.CredentialRef, maxCalls,
		sqlite.FormatTime(p.CreatedAt), sqlite.FormatTime(p.UpdatedAt))
	if err != nil {
		return classifyStoreErr("create peer", err)
	}
	return nil
}

const peerColumns = `id, owner_id, name, card_url, card_digest, card_json, status, allowed_scopes_json, auth_type, credential_ref, max_calls_per_hour, created_at, updated_at`

func (s *Store) GetPeerByName(ctx context.Context, ownerID, name string) (Peer, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+peerColumns+` FROM a2a_peer WHERE owner_id = ? AND name = ?`, ownerID, name)
	peer, err := scanPeer(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Peer{}, fault.New(ErrorCodeNotFound, "a2a peer not found")
	}
	if err != nil {
		return Peer{}, classifyStoreErr("get peer by name", err)
	}
	return peer, nil
}

func (s *Store) GetPeerByID(ctx context.Context, id string) (Peer, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+peerColumns+` FROM a2a_peer WHERE id = ?`, id)
	peer, err := scanPeer(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Peer{}, fault.New(ErrorCodeNotFound, "a2a peer not found")
	}
	if err != nil {
		return Peer{}, classifyStoreErr("get peer by id", err)
	}
	return peer, nil
}

func (s *Store) ListPeers(ctx context.Context, ownerID string) ([]Peer, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT `+peerColumns+` FROM a2a_peer WHERE owner_id = ? ORDER BY name`, ownerID)
	if err != nil {
		return nil, classifyStoreErr("list peers", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Peer
	for rows.Next() {
		p, err := scanPeer(rows)
		if err != nil {
			return nil, fmt.Errorf("list peers: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStoreErr("list peers", err)
	}
	return out, nil
}

func (s *Store) UpdatePeerStatus(ctx context.Context, id, status string, at time.Time) error {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `UPDATE a2a_peer SET status = ?, updated_at = ? WHERE id = ?`, status, sqlite.FormatTime(at), id)
	if err != nil {
		return classifyStoreErr("update peer status", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return classifyStoreErr("update peer status", err)
	}
	if n == 0 {
		return fault.New(ErrorCodeNotFound, "a2a peer not found")
	}
	return nil
}

func (s *Store) ApprovePeer(ctx context.Context, id string, scopes []string, at time.Time) error {
	if scopes == nil {
		scopes = []string{}
	}
	raw, err := json.Marshal(scopes)
	if err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "marshal allowed scopes", err)
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `UPDATE a2a_peer SET status = ?, allowed_scopes_json = ?, updated_at = ? WHERE id = ?`,
		PeerStatusApproved, string(raw), sqlite.FormatTime(at), id)
	if err != nil {
		return classifyStoreErr("approve peer", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return classifyStoreErr("approve peer", err)
	}
	if n == 0 {
		return fault.New(ErrorCodeNotFound, "a2a peer not found")
	}
	return nil
}

const taskColumns = `id, owner_id, direction, COALESCE(peer_id, ''), persona_id, external_task_id, idempotency_key, state, effect_intent_id, tainted, taint_source, summary, created_at, updated_at`

func (s *Store) CreateTask(ctx context.Context, t *Task) error {
	if t == nil {
		return errInvalidArgument("task must not be nil")
	}
	var peerID any
	if strings.TrimSpace(t.PeerID) != "" {
		peerID = t.PeerID
	}
	tainted := 0
	if t.Tainted {
		tainted = 1
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO a2a_task (id, owner_id, direction, peer_id, persona_id, external_task_id, idempotency_key, state, effect_intent_id, tainted, taint_source, summary, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.OwnerID, t.Direction, peerID, t.PersonaID, t.ExternalTaskID, t.IdempotencyKey,
		t.State, t.EffectIntentID, tainted, t.TaintSource, t.Summary,
		sqlite.FormatTime(t.CreatedAt), sqlite.FormatTime(t.UpdatedAt))
	if err != nil {
		return classifyStoreErr("create task", err)
	}
	return nil
}

func (s *Store) GetTaskByID(ctx context.Context, id string) (Task, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+taskColumns+` FROM a2a_task WHERE id = ?`, id)
	task, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, fault.New(ErrorCodeNotFound, "a2a task not found")
	}
	if err != nil {
		return Task{}, classifyStoreErr("get task by id", err)
	}
	return task, nil
}

func (s *Store) GetTaskByIdempotencyKey(ctx context.Context, ownerID, key string) (Task, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+taskColumns+` FROM a2a_task WHERE owner_id = ? AND idempotency_key = ?`, ownerID, key)
	task, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, fault.New(ErrorCodeNotFound, "a2a task not found")
	}
	if err != nil {
		return Task{}, classifyStoreErr("get task by idempotency key", err)
	}
	return task, nil
}

func (s *Store) GetTaskByEffectIntentID(ctx context.Context, effectIntentID string) (Task, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+taskColumns+` FROM a2a_task WHERE effect_intent_id = ? LIMIT 1`, effectIntentID)
	task, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, fault.New(ErrorCodeNotFound, "a2a task not found")
	}
	if err != nil {
		return Task{}, classifyStoreErr("get task by effect intent id", err)
	}
	return task, nil
}

func (s *Store) GetTaskByIdempotencyKeyAnyOwner(ctx context.Context, key string) (Task, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+taskColumns+` FROM a2a_task WHERE idempotency_key = ? LIMIT 1`, key)
	task, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, fault.New(ErrorCodeNotFound, "a2a task not found")
	}
	if err != nil {
		return Task{}, classifyStoreErr("get task by idempotency key", err)
	}
	return task, nil
}

func (s *Store) CountRecentOutboundTasks(ctx context.Context, peerID string, since time.Time) (int, error) {
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT COUNT(*) FROM a2a_task
WHERE peer_id = ? AND direction = 'outbound' AND created_at >= ?`, peerID, sqlite.FormatTime(since)).Scan(&count)
	if err != nil {
		return 0, classifyStoreErr("count recent outbound tasks", err)
	}
	return count, nil
}

func (s *Store) UpdateTaskState(ctx context.Context, id, state, externalID, summary string, at time.Time) error {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE a2a_task
SET state = ?, external_task_id = CASE WHEN ? <> '' THEN ? ELSE external_task_id END,
    summary = CASE WHEN ? <> '' THEN ? ELSE summary END,
    updated_at = ?
WHERE id = ?`, state, externalID, externalID, summary, summary, sqlite.FormatTime(at), id)
	if err != nil {
		return classifyStoreErr("update task state", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return classifyStoreErr("update task state", err)
	}
	if n == 0 {
		return fault.New(ErrorCodeNotFound, "a2a task not found")
	}
	return nil
}

func (s *Store) ListTasks(ctx context.Context, ownerID string, limit int) ([]Task, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT `+taskColumns+` FROM a2a_task WHERE owner_id = ? ORDER BY updated_at DESC LIMIT ?`, ownerID, limit)
	if err != nil {
		return nil, classifyStoreErr("list tasks", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("list tasks: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStoreErr("list tasks", err)
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanPeer(row rowScanner) (Peer, error) {
	var p Peer
	var cardRaw, scopesRaw, created, updated string
	if err := row.Scan(&p.ID, &p.OwnerID, &p.Name, &p.CardURL, &p.CardDigest, &cardRaw, &p.Status,
		&scopesRaw, &p.AuthType, &p.CredentialRef, &p.MaxCallsPerHour, &created, &updated); err != nil {
		return Peer{}, err
	}
	p.CardJSON = json.RawMessage(cardRaw)
	if err := json.Unmarshal([]byte(scopesRaw), &p.AllowedScopes); err != nil {
		return Peer{}, fmt.Errorf("parse peer scopes: %w", err)
	}
	var err error
	if p.CreatedAt, err = sqlite.ParseTime(created); err != nil {
		return Peer{}, fmt.Errorf("parse peer created_at: %w", err)
	}
	if p.UpdatedAt, err = sqlite.ParseTime(updated); err != nil {
		return Peer{}, fmt.Errorf("parse peer updated_at: %w", err)
	}
	return p, nil
}

func scanTask(row rowScanner) (Task, error) {
	var t Task
	var tainted int
	var created, updated string
	if err := row.Scan(&t.ID, &t.OwnerID, &t.Direction, &t.PeerID, &t.PersonaID, &t.ExternalTaskID,
		&t.IdempotencyKey, &t.State, &t.EffectIntentID, &tainted, &t.TaintSource, &t.Summary,
		&created, &updated); err != nil {
		return Task{}, err
	}
	t.Tainted = tainted != 0
	var err error
	if t.CreatedAt, err = sqlite.ParseTime(created); err != nil {
		return Task{}, fmt.Errorf("parse task created_at: %w", err)
	}
	if t.UpdatedAt, err = sqlite.ParseTime(updated); err != nil {
		return Task{}, fmt.Errorf("parse task updated_at: %w", err)
	}
	return t, nil
}

func classifyStoreErr(op string, err error) error {
	classified := sqlite.Classify(err)
	switch {
	case fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique),
		fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey):
		return fault.Wrap(ErrorCodeConflict, op+": duplicate record", err)
	case fault.HasCode(classified, sqlite.ErrorCodeConstraintCheck),
		fault.HasCode(classified, sqlite.ErrorCodeConstraintNotNull),
		fault.HasCode(classified, sqlite.ErrorCodeConstraintForeignKey):
		return fault.Wrap(ErrorCodeInvalidArgument, op+": constraint violation", err)
	default:
		return fault.Wrap(ErrorCodeStorage, op, err)
	}
}
