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
	ID              string          `json:"id"`
	OwnerID         string          `json:"owner_id"`
	Name            string          `json:"name"`
	CardURL         string          `json:"card_url"`
	CardDigest      string          `json:"card_digest"`
	CardJSON        json.RawMessage `json:"card_json,omitempty"`
	Status          string          `json:"status"`
	AllowedScopes   []string        `json:"allowed_scopes"`
	AuthType        string          `json:"auth_type"`
	CredentialRef   string          `json:"-"`
	MaxCallsPerHour int             `json:"max_calls_per_hour"`
	VerifiedOrigin  string          `json:"verified_origin,omitempty"`
	PinnedPubKeyAlg string          `json:"pinned_pubkey_alg,omitempty"`
	PinnedPubKeyB64 string          `json:"pinned_pubkey_b64,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

type PeerGrant struct {
	ID              string    `json:"id"`
	OwnerID         string    `json:"owner_id"`
	PeerID          string    `json:"peer_id"`
	VerifiedOrigin  string    `json:"verified_origin"`
	PinnedPubKeyAlg string    `json:"pinned_pubkey_alg"`
	PinnedPubKeyB64 string    `json:"pinned_pubkey_b64"`
	Scopes          []string  `json:"scopes"`
	Sentence        string    `json:"sentence"`
	Depth           int       `json:"depth"`
	ExpiresAt       time.Time `json:"expires_at"`
	RevokedAt       string    `json:"revoked_at,omitempty"`
	RevokedBy       string    `json:"revoked_by,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type Task struct {
	ID             string    `json:"id"`
	OwnerID        string    `json:"owner_id"`
	Direction      string    `json:"direction"`
	PeerID         string    `json:"peer_id,omitempty"`
	PersonaID      string    `json:"persona_id"`
	ExternalTaskID string    `json:"external_task_id,omitempty"`
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	State          string    `json:"state"`
	EffectIntentID string    `json:"effect_intent_id,omitempty"`
	Tainted        bool      `json:"tainted"`
	TaintSource    string    `json:"taint_source,omitempty"`
	Summary        string    `json:"summary,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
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
INSERT INTO a2a_peer (id, owner_id, name, card_url, card_digest, card_json, status, allowed_scopes_json, auth_type, credential_ref, max_calls_per_hour, verified_origin, pinned_pubkey_alg, pinned_pubkey_b64, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.OwnerID, p.Name, p.CardURL, p.CardDigest, string(p.CardJSON), p.Status,
		string(scopesJSON), authType, p.CredentialRef, maxCalls,
		p.VerifiedOrigin, p.PinnedPubKeyAlg, p.PinnedPubKeyB64,
		sqlite.FormatTime(p.CreatedAt), sqlite.FormatTime(p.UpdatedAt))
	if err != nil {
		return classifyStoreErr("create peer", err)
	}
	return nil
}

const peerColumns = `id, owner_id, name, card_url, card_digest, card_json, status, allowed_scopes_json, auth_type, credential_ref, max_calls_per_hour, verified_origin, pinned_pubkey_alg, pinned_pubkey_b64, created_at, updated_at`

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
		&scopesRaw, &p.AuthType, &p.CredentialRef, &p.MaxCallsPerHour,
		&p.VerifiedOrigin, &p.PinnedPubKeyAlg, &p.PinnedPubKeyB64, &created, &updated); err != nil {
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

func (s *Store) CreatePeerGrant(ctx context.Context, g *PeerGrant) error {
	if g == nil {
		return errInvalidArgument("peer grant must not be nil")
	}
	scopesJSON, err := json.Marshal(g.Scopes)
	if err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "marshal peer grant scopes", err)
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO a2a_peer_grant (id, owner_id, peer_id, verified_origin, pinned_pubkey_alg, pinned_pubkey_b64, scopes_json, sentence, depth, expires_at, revoked_at, revoked_by, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, '', '', ?, ?)`,
		g.ID, g.OwnerID, g.PeerID, g.VerifiedOrigin, g.PinnedPubKeyAlg, g.PinnedPubKeyB64,
		string(scopesJSON), g.Sentence,
		sqlite.FormatTime(g.ExpiresAt), sqlite.FormatTime(g.CreatedAt), sqlite.FormatTime(g.UpdatedAt))
	if err != nil {
		return classifyStoreErr("create peer grant", err)
	}
	return nil
}

const peerGrantColumns = `id, owner_id, peer_id, verified_origin, pinned_pubkey_alg, pinned_pubkey_b64, scopes_json, sentence, depth, expires_at, revoked_at, revoked_by, created_at, updated_at`

func scanPeerGrant(row rowScanner) (PeerGrant, error) {
	var g PeerGrant
	var scopesRaw, expiresStr, createdStr, updatedStr string
	if err := row.Scan(&g.ID, &g.OwnerID, &g.PeerID, &g.VerifiedOrigin, &g.PinnedPubKeyAlg, &g.PinnedPubKeyB64, &scopesRaw, &g.Sentence, &g.Depth,
		&expiresStr, &g.RevokedAt, &g.RevokedBy, &createdStr, &updatedStr); err != nil {
		return PeerGrant{}, err
	}
	if err := json.Unmarshal([]byte(scopesRaw), &g.Scopes); err != nil {
		return PeerGrant{}, fmt.Errorf("parse peer grant scopes: %w", err)
	}
	var err error
	if g.ExpiresAt, err = sqlite.ParseTime(expiresStr); err != nil {
		return PeerGrant{}, fmt.Errorf("parse peer grant expires_at: %w", err)
	}
	if g.CreatedAt, err = sqlite.ParseTime(createdStr); err != nil {
		return PeerGrant{}, fmt.Errorf("parse peer grant created_at: %w", err)
	}
	if g.UpdatedAt, err = sqlite.ParseTime(updatedStr); err != nil {
		return PeerGrant{}, fmt.Errorf("parse peer grant updated_at: %w", err)
	}
	return g, nil
}

func (s *Store) GetPeerGrant(ctx context.Context, grantID string) (PeerGrant, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT `+peerGrantColumns+` FROM a2a_peer_grant WHERE id = ?`, grantID)
	g, err := scanPeerGrant(row)
	if errors.Is(err, sql.ErrNoRows) {
		return PeerGrant{}, fault.New(ErrorCodeNotFound, "a2a peer grant not found")
	}
	if err != nil {
		return PeerGrant{}, classifyStoreErr("get peer grant", err)
	}
	return g, nil
}

func (s *Store) ListPeerGrants(ctx context.Context, ownerID, peerID string) ([]PeerGrant, error) {
	query := `SELECT ` + peerGrantColumns + ` FROM a2a_peer_grant WHERE owner_id = ?`
	args := []any{ownerID}
	if strings.TrimSpace(peerID) != "" {
		query += ` AND peer_id = ?`
		args = append(args, strings.TrimSpace(peerID))
	}
	query += ` ORDER BY created_at DESC`
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classifyStoreErr("list peer grants", err)
	}
	defer func() { _ = rows.Close() }()
	var out []PeerGrant
	for rows.Next() {
		g, scanErr := scanPeerGrant(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list peer grants: %w", scanErr)
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStoreErr("list peer grants", err)
	}
	return out, nil
}

func (s *Store) RevokePeerGrant(ctx context.Context, grantID, actor string, at time.Time) (PeerGrant, error) {
	atStr := sqlite.FormatTime(at)
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE a2a_peer_grant
SET revoked_at = CASE WHEN revoked_at = '' THEN ? ELSE revoked_at END,
    revoked_by = CASE WHEN revoked_by = '' THEN ? ELSE revoked_by END,
    updated_at = ?
WHERE id = ?`, atStr, actor, atStr, grantID)
	if err != nil {
		return PeerGrant{}, classifyStoreErr("revoke peer grant", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return PeerGrant{}, fault.New(ErrorCodeNotFound, "a2a peer grant not found")
	}
	return s.GetPeerGrant(ctx, grantID)
}

func (s *Store) RevokeAllPeerGrants(ctx context.Context, peerID, actor string, at time.Time) error {
	atStr := sqlite.FormatTime(at)
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE a2a_peer_grant
SET revoked_at = ?, revoked_by = ?, updated_at = ?
WHERE peer_id = ? AND revoked_at = ''`, atStr, actor, atStr, peerID)
	if err != nil {
		return classifyStoreErr("revoke all peer grants", err)
	}
	return nil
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
