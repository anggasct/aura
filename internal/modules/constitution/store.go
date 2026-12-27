package constitution

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type VersionRecord struct {
	OwnerID           string `json:"owner_id"`
	Version           int    `json:"version"`
	PrevVersionSHA256 string `json:"prev_version_sha256"`
	DocumentJSON      string `json:"document_json"`
	DocumentSHA256    string `json:"document_sha256"`
	SigAlg            string `json:"sig_alg"`
	SignerKeyID       string `json:"signer_key_id"`
	SignatureB64      string `json:"signature_b64"`
	CreatedAt         string `json:"created_at"`
}

type HaltEventRecord struct {
	ID             string `json:"id"`
	OwnerID        string `json:"owner_id"`
	Seq            int64  `json:"seq"`
	EventKind      string `json:"event_kind"`
	HaltEventID    string `json:"halt_event_id"`
	ChallengeNonce string `json:"challenge_nonce"`
	Reason         string `json:"reason"`
	SigAlg         string `json:"sig_alg"`
	SignerKeyID    string `json:"signer_key_id"`
	SignatureB64   string `json:"signature_b64"`
	CreatedAt      string `json:"created_at"`
}

type TrustStateRecord struct {
	OwnerID             string `json:"owner_id"`
	OperationClass      string `json:"operation_class"`
	Level               string `json:"level"`
	ConstitutionVersion int    `json:"constitution_version"`
	CleanRuns           int    `json:"clean_runs"`
	ViolationCount      int    `json:"violation_count"`
	PromotedAt          string `json:"promoted_at"`
	SigAlg              string `json:"sig_alg"`
	SignerKeyID         string `json:"signer_key_id"`
	SignatureB64        string `json:"signature_b64"`
	LastEvaluatedAt     string `json:"last_evaluated_at"`
	UpdatedAt           string `json:"updated_at"`
}

type AccessCircleRecord struct {
	ID                string `json:"id"`
	OwnerID           string `json:"owner_id"`
	Circle            string `json:"circle"`
	MemberPrincipalID string `json:"member_principal_id"`
	GrantedByVersion  int    `json:"granted_by_version"`
	CreatedAt         string `json:"created_at"`
}

type ResourceBindingRecord struct {
	OwnerID        string `json:"owner_id"`
	ResourceKind   string `json:"resource_kind"`
	ResourceID     string `json:"resource_id"`
	Circle         string `json:"circle"`
	BoundByVersion int    `json:"bound_by_version"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

type EstatePolicyRecord struct {
	OwnerID              string   `json:"owner_id"`
	ConstitutionVersion  int      `json:"constitution_version"`
	ThresholdK           int      `json:"threshold_k"`
	TotalN               int      `json:"total_n"`
	DeadManWindowDays    int      `json:"dead_man_window_days"`
	DeadManState         string   `json:"dead_man_state"`
	LastCheckinAt        string   `json:"last_checkin_at"`
	GraceStartedAt       string   `json:"grace_started_at"`
	ChallengeNonce       string   `json:"challenge_nonce"`
	PreserveCircles      []string `json:"preserve_circles"`
	ShredCircles         []string `json:"shred_circles"`
	KeyCheckTagB64       string   `json:"key_check_tag_b64"`
	PostMortemSimulation string   `json:"post_mortem_simulation"`
	PolicySHA256         string   `json:"policy_sha256"`
	SigAlg               string   `json:"sig_alg"`
	SignerKeyID          string   `json:"signer_key_id"`
	SignatureB64         string   `json:"signature_b64"`
	UpdatedAt            string   `json:"updated_at"`
}

const (
	PendingStatusPending    = "pending"
	PendingStatusPromoted   = "promoted"
	PendingStatusCancelled  = "cancelled"
	PendingStatusSuperseded = "superseded"
)

type PendingChangeRecord struct {
	ID               string `json:"id"`
	OwnerID          string `json:"owner_id"`
	BaseVersion      int    `json:"base_version"`
	ProposedJSON     string `json:"proposed_json"`
	ProposedSHA256   string `json:"proposed_sha256"`
	ChangeKind       string `json:"change_kind"`
	Summary          string `json:"summary"`
	SigAlg           string `json:"sig_alg"`
	SignerKeyID      string `json:"signer_key_id"`
	SignatureB64     string `json:"signature_b64"`
	EffectiveAt      string `json:"effective_at"`
	Status           string `json:"status"`
	CancelledBy      string `json:"cancelled_by,omitempty"`
	CancelledAt      string `json:"cancelled_at,omitempty"`
	PromotedVersion  int    `json:"promoted_version,omitempty"`
	SupersededReason string `json:"superseded_reason,omitempty"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

type SQLiteStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewSQLiteStore(db *sql.DB, now func() time.Time) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &SQLiteStore{db: db, now: now}, nil
}

func (s *SQLiteStore) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func classifyStorageError(err error, msg string) error {
	if err == nil {
		return nil
	}
	classified := sqlite.Classify(err)
	if fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey) {
		return wrapError(ErrorCodeConflict, msg, classified)
	}
	if fault.HasCode(classified, sqlite.ErrorCodeConstraint) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintCheck) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintNotNull) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintForeignKey) {
		return wrapError(ErrorCodeInvalidArgument, msg, classified)
	}
	if fault.HasCode(classified, sqlite.ErrorCodeBusy) {
		return wrapError(ErrorCodeUnavailable, msg, classified)
	}
	return wrapError(ErrorCodeInternal, msg, classified)
}

func (s *SQLiteStore) LatestVersion(ctx context.Context, ownerID string) (VersionRecord, bool, error) {
	var rec VersionRecord
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT owner_id, version, prev_version_sha256, document_json, document_sha256,
		       sig_alg, signer_key_id, signature_b64, created_at
		FROM constitution_version
		WHERE owner_id = ?
		ORDER BY version DESC
		LIMIT 1
	`, ownerID).Scan(
		&rec.OwnerID, &rec.Version, &rec.PrevVersionSHA256, &rec.DocumentJSON, &rec.DocumentSHA256,
		&rec.SigAlg, &rec.SignerKeyID, &rec.SignatureB64, &rec.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return VersionRecord{}, false, nil
	}
	if err != nil {
		return VersionRecord{}, false, classifyStorageError(err, "read latest constitution version")
	}
	return rec, true, nil
}

func (s *SQLiteStore) ListVersions(ctx context.Context, ownerID string) ([]VersionRecord, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT owner_id, version, prev_version_sha256, document_json, document_sha256,
		       sig_alg, signer_key_id, signature_b64, created_at
		FROM constitution_version
		WHERE owner_id = ?
		ORDER BY version ASC
	`, ownerID)
	if err != nil {
		return nil, classifyStorageError(err, "list constitution versions")
	}
	defer func() { _ = rows.Close() }()
	var out []VersionRecord
	for rows.Next() {
		var rec VersionRecord
		if err := rows.Scan(
			&rec.OwnerID, &rec.Version, &rec.PrevVersionSHA256, &rec.DocumentJSON, &rec.DocumentSHA256,
			&rec.SigAlg, &rec.SignerKeyID, &rec.SignatureB64, &rec.CreatedAt,
		); err != nil {
			return nil, wrapError(ErrorCodeInternal, "scan constitution version", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeInternal, "iterate constitution versions", err)
	}
	return out, nil
}

func (s *SQLiteStore) InsertVersion(ctx context.Context, rec *VersionRecord) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO constitution_version (
			owner_id, version, prev_version_sha256, document_json, document_sha256,
			sig_alg, signer_key_id, signature_b64, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.OwnerID, rec.Version, rec.PrevVersionSHA256, rec.DocumentJSON, rec.DocumentSHA256,
		rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, rec.CreatedAt)
	if err != nil {
		return classifyStorageError(err, "insert constitution version")
	}
	return nil
}

func (s *SQLiteStore) LatestHaltEvent(ctx context.Context, ownerID string) (HaltEventRecord, bool, error) {
	var rec HaltEventRecord
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, owner_id, seq, event_kind, halt_event_id, challenge_nonce, reason,
		       sig_alg, signer_key_id, signature_b64, created_at
		FROM constitution_halt_event
		WHERE owner_id = ?
		ORDER BY seq DESC
		LIMIT 1
	`, ownerID).Scan(
		&rec.ID, &rec.OwnerID, &rec.Seq, &rec.EventKind, &rec.HaltEventID, &rec.ChallengeNonce, &rec.Reason,
		&rec.SigAlg, &rec.SignerKeyID, &rec.SignatureB64, &rec.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return HaltEventRecord{}, false, nil
	}
	if err != nil {
		return HaltEventRecord{}, false, classifyStorageError(err, "read latest halt event")
	}
	return rec, true, nil
}

func (s *SQLiteStore) ListHaltEvents(ctx context.Context, ownerID string) ([]HaltEventRecord, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, seq, event_kind, halt_event_id, challenge_nonce, reason,
		       sig_alg, signer_key_id, signature_b64, created_at
		FROM constitution_halt_event
		WHERE owner_id = ?
		ORDER BY seq ASC
	`, ownerID)
	if err != nil {
		return nil, classifyStorageError(err, "list halt events")
	}
	defer func() { _ = rows.Close() }()
	var out []HaltEventRecord
	for rows.Next() {
		var rec HaltEventRecord
		if err := rows.Scan(
			&rec.ID, &rec.OwnerID, &rec.Seq, &rec.EventKind, &rec.HaltEventID, &rec.ChallengeNonce, &rec.Reason,
			&rec.SigAlg, &rec.SignerKeyID, &rec.SignatureB64, &rec.CreatedAt,
		); err != nil {
			return nil, classifyStorageError(err, "scan halt event")
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStorageError(err, "iterate halt events")
	}
	return out, nil
}

func (s *SQLiteStore) AppendHaltEvent(ctx context.Context, rec *HaltEventRecord) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO constitution_halt_event (
			id, owner_id, seq, event_kind, halt_event_id, challenge_nonce, reason,
			sig_alg, signer_key_id, signature_b64, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.OwnerID, rec.Seq, rec.EventKind, rec.HaltEventID, rec.ChallengeNonce, rec.Reason,
		rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, rec.CreatedAt)
	if err != nil {
		return classifyStorageError(err, "append halt event")
	}
	return nil
}

func (s *SQLiteStore) GetTrustState(ctx context.Context, ownerID, opClass string) (TrustStateRecord, bool, error) {
	var rec TrustStateRecord
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT owner_id, operation_class, level, constitution_version, clean_runs, violation_count,
		       promoted_at, sig_alg, signer_key_id, signature_b64, last_evaluated_at, updated_at
		FROM trust_ladder_state
		WHERE owner_id = ? AND operation_class = ?
	`, ownerID, opClass).Scan(
		&rec.OwnerID, &rec.OperationClass, &rec.Level, &rec.ConstitutionVersion, &rec.CleanRuns, &rec.ViolationCount,
		&rec.PromotedAt, &rec.SigAlg, &rec.SignerKeyID, &rec.SignatureB64, &rec.LastEvaluatedAt, &rec.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return TrustStateRecord{}, false, nil
	}
	if err != nil {
		return TrustStateRecord{}, false, wrapError(ErrorCodeInternal, "get trust ladder state", err)
	}
	return rec, true, nil
}

func (s *SQLiteStore) ListTrustStates(ctx context.Context, ownerID string) ([]TrustStateRecord, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT owner_id, operation_class, level, constitution_version, clean_runs, violation_count,
		       promoted_at, sig_alg, signer_key_id, signature_b64, last_evaluated_at, updated_at
		FROM trust_ladder_state
		WHERE owner_id = ?
		ORDER BY operation_class ASC
	`, ownerID)
	if err != nil {
		return nil, wrapError(ErrorCodeInternal, "list trust ladder states", err)
	}
	defer func() { _ = rows.Close() }()
	var out []TrustStateRecord
	for rows.Next() {
		var rec TrustStateRecord
		if err := rows.Scan(
			&rec.OwnerID, &rec.OperationClass, &rec.Level, &rec.ConstitutionVersion, &rec.CleanRuns, &rec.ViolationCount,
			&rec.PromotedAt, &rec.SigAlg, &rec.SignerKeyID, &rec.SignatureB64, &rec.LastEvaluatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, wrapError(ErrorCodeInternal, "scan trust ladder state", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeInternal, "iterate trust ladder states", err)
	}
	return out, nil
}

func (s *SQLiteStore) UpsertTrustState(ctx context.Context, rec *TrustStateRecord) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO trust_ladder_state (
			owner_id, operation_class, level, constitution_version, clean_runs, violation_count,
			promoted_at, sig_alg, signer_key_id, signature_b64, last_evaluated_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(owner_id, operation_class) DO UPDATE SET
			level = excluded.level,
			constitution_version = excluded.constitution_version,
			clean_runs = excluded.clean_runs,
			violation_count = excluded.violation_count,
			promoted_at = excluded.promoted_at,
			sig_alg = excluded.sig_alg,
			signer_key_id = excluded.signer_key_id,
			signature_b64 = excluded.signature_b64,
			last_evaluated_at = excluded.last_evaluated_at,
			updated_at = excluded.updated_at
	`, rec.OwnerID, rec.OperationClass, rec.Level, rec.ConstitutionVersion, rec.CleanRuns, rec.ViolationCount,
		rec.PromotedAt, rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, rec.LastEvaluatedAt, rec.UpdatedAt)
	if err != nil {
		return classifyStorageError(err, "upsert trust ladder state")
	}
	return nil
}

func (s *SQLiteStore) ReplaceAccessCircles(ctx context.Context, ownerID string, version int, circles []CircleRule) error {
	conn := sqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(ctx, `DELETE FROM access_circle WHERE owner_id = ?`, ownerID); err != nil {
		return wrapError(ErrorCodeInternal, "clear access circles", err)
	}
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	for _, cr := range circles {
		if !ValidCircle(cr.Circle) {
			return errorf(ErrorCodeInvalidArgument, "invalid access circle %q", cr.Circle)
		}
		for _, member := range cr.Members {
			member = strings.TrimSpace(member)
			if member == "" {
				continue
			}
			id := "ac-" + randomHex(8)
			_, err := conn.ExecContext(ctx, `
				INSERT INTO access_circle (id, owner_id, circle, member_principal_id, granted_by_version, created_at)
				VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT(owner_id, circle, member_principal_id) DO UPDATE SET
					granted_by_version = excluded.granted_by_version
			`, id, ownerID, cr.Circle, member, version, nowStr)
			if err != nil {
				return classifyStorageError(err, "insert access circle member")
			}
		}
	}
	return nil
}

func (s *SQLiteStore) IsMemberOfCircle(ctx context.Context, ownerID, circle, principalID string) (bool, error) {
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COUNT(1)
		FROM access_circle
		WHERE owner_id = ? AND circle = ? AND member_principal_id = ?
	`, ownerID, circle, principalID).Scan(&count)
	if err != nil {
		return false, wrapError(ErrorCodeInternal, "query access circle membership", err)
	}
	return count > 0, nil
}

func (s *SQLiteStore) UpsertResourceBinding(ctx context.Context, rec *ResourceBindingRecord) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO circle_resource_binding (
			owner_id, resource_kind, resource_id, circle, bound_by_version, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(owner_id, resource_kind, resource_id) DO UPDATE SET
			circle = excluded.circle,
			bound_by_version = excluded.bound_by_version,
			updated_at = excluded.updated_at
	`, rec.OwnerID, rec.ResourceKind, rec.ResourceID, rec.Circle, rec.BoundByVersion, rec.CreatedAt, rec.UpdatedAt)
	if err != nil {
		return classifyStorageError(err, "upsert circle resource binding")
	}
	return nil
}

func (s *SQLiteStore) GetResourceBinding(ctx context.Context, ownerID, kind, resourceID string) (ResourceBindingRecord, bool, error) {
	var rec ResourceBindingRecord
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT owner_id, resource_kind, resource_id, circle, bound_by_version, created_at, updated_at
		FROM circle_resource_binding
		WHERE owner_id = ? AND resource_kind = ? AND resource_id = ?
	`, ownerID, kind, resourceID).Scan(
		&rec.OwnerID, &rec.ResourceKind, &rec.ResourceID, &rec.Circle, &rec.BoundByVersion, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ResourceBindingRecord{}, false, nil
	}
	if err != nil {
		return ResourceBindingRecord{}, false, wrapError(ErrorCodeInternal, "get circle resource binding", err)
	}
	return rec, true, nil
}

func (s *SQLiteStore) ListResourceBindingsByCircle(ctx context.Context, ownerID, circle string) ([]ResourceBindingRecord, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT owner_id, resource_kind, resource_id, circle, bound_by_version, created_at, updated_at
		FROM circle_resource_binding
		WHERE owner_id = ? AND circle = ?
		ORDER BY resource_kind ASC, resource_id ASC
	`, ownerID, circle)
	if err != nil {
		return nil, wrapError(ErrorCodeInternal, "list circle resource bindings", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ResourceBindingRecord
	for rows.Next() {
		var rec ResourceBindingRecord
		if err := rows.Scan(
			&rec.OwnerID, &rec.ResourceKind, &rec.ResourceID, &rec.Circle, &rec.BoundByVersion, &rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, wrapError(ErrorCodeInternal, "scan circle resource binding", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeInternal, "iterate circle resource bindings", err)
	}
	return out, nil
}

func (s *SQLiteStore) UpsertEstatePolicy(ctx context.Context, rec *EstatePolicyRecord) error {
	preserveJSON, err := json.Marshal(rec.PreserveCircles)
	if err != nil {
		return wrapError(ErrorCodeInternal, "marshal preserve_circles", err)
	}
	shredJSON, err := json.Marshal(rec.ShredCircles)
	if err != nil {
		return wrapError(ErrorCodeInternal, "marshal shred_circles", err)
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO estate_policy (
			owner_id, constitution_version, threshold_k, total_n, dead_man_window_days,
			dead_man_state, last_checkin_at, grace_started_at, challenge_nonce,
			preserve_circles_json, shred_circles_json, key_check_tag_b64,
			post_mortem_simulation, policy_sha256, sig_alg, signer_key_id, signature_b64, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(owner_id) DO UPDATE SET
			constitution_version = excluded.constitution_version,
			threshold_k = excluded.threshold_k,
			total_n = excluded.total_n,
			dead_man_window_days = excluded.dead_man_window_days,
			dead_man_state = excluded.dead_man_state,
			last_checkin_at = excluded.last_checkin_at,
			grace_started_at = excluded.grace_started_at,
			challenge_nonce = excluded.challenge_nonce,
			preserve_circles_json = excluded.preserve_circles_json,
			shred_circles_json = excluded.shred_circles_json,
			key_check_tag_b64 = excluded.key_check_tag_b64,
			post_mortem_simulation = excluded.post_mortem_simulation,
			policy_sha256 = excluded.policy_sha256,
			sig_alg = excluded.sig_alg,
			signer_key_id = excluded.signer_key_id,
			signature_b64 = excluded.signature_b64,
			updated_at = excluded.updated_at
	`, rec.OwnerID, rec.ConstitutionVersion, rec.ThresholdK, rec.TotalN, rec.DeadManWindowDays,
		rec.DeadManState, rec.LastCheckinAt, rec.GraceStartedAt, rec.ChallengeNonce,
		string(preserveJSON), string(shredJSON), rec.KeyCheckTagB64,
		rec.PostMortemSimulation, rec.PolicySHA256, rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, rec.UpdatedAt)
	if err != nil {
		return classifyStorageError(err, "upsert estate policy")
	}
	return nil
}

func (s *SQLiteStore) GetEstatePolicy(ctx context.Context, ownerID string) (EstatePolicyRecord, bool, error) {
	var rec EstatePolicyRecord
	var preserveRaw, shredRaw string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT owner_id, constitution_version, threshold_k, total_n, dead_man_window_days,
		       dead_man_state, last_checkin_at, grace_started_at, challenge_nonce,
		       preserve_circles_json, shred_circles_json, key_check_tag_b64,
		       post_mortem_simulation, policy_sha256, sig_alg, signer_key_id, signature_b64, updated_at
		FROM estate_policy
		WHERE owner_id = ?
	`, ownerID).Scan(
		&rec.OwnerID, &rec.ConstitutionVersion, &rec.ThresholdK, &rec.TotalN, &rec.DeadManWindowDays,
		&rec.DeadManState, &rec.LastCheckinAt, &rec.GraceStartedAt, &rec.ChallengeNonce,
		&preserveRaw, &shredRaw, &rec.KeyCheckTagB64,
		&rec.PostMortemSimulation, &rec.PolicySHA256, &rec.SigAlg, &rec.SignerKeyID, &rec.SignatureB64, &rec.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return EstatePolicyRecord{}, false, nil
	}
	if err != nil {
		return EstatePolicyRecord{}, false, wrapError(ErrorCodeInternal, "get estate policy", err)
	}
	if err := json.Unmarshal([]byte(preserveRaw), &rec.PreserveCircles); err != nil {
		return EstatePolicyRecord{}, false, wrapError(ErrorCodeInternal, "decode preserve_circles_json", err)
	}
	if err := json.Unmarshal([]byte(shredRaw), &rec.ShredCircles); err != nil {
		return EstatePolicyRecord{}, false, wrapError(ErrorCodeInternal, "decode shred_circles_json", err)
	}
	return rec, true, nil
}

func (s *SQLiteStore) UpdateEstateDeadManState(ctx context.Context, ownerID, state, lastCheckin, graceStarted, challengeNonce, updatedAt string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE estate_policy
		SET dead_man_state = ?, last_checkin_at = ?, grace_started_at = ?, challenge_nonce = ?, updated_at = ?
		WHERE owner_id = ?
	`, state, lastCheckin, graceStarted, challengeNonce, updatedAt, ownerID)
	if err != nil {
		return classifyStorageError(err, "update estate dead-man state")
	}
	return nil
}

func (s *SQLiteStore) InsertPendingChange(ctx context.Context, rec *PendingChangeRecord) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO constitution_pending_change (
			id, owner_id, base_version, proposed_json, proposed_sha256, change_kind,
			summary, sig_alg, signer_key_id, signature_b64, effective_at,
			status, cancelled_by, cancelled_at, promoted_version, superseded_reason, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.OwnerID, rec.BaseVersion, rec.ProposedJSON, rec.ProposedSHA256, rec.ChangeKind,
		rec.Summary, rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, rec.EffectiveAt,
		rec.Status, rec.CancelledBy, rec.CancelledAt, rec.PromotedVersion, rec.SupersededReason, rec.CreatedAt, rec.UpdatedAt)
	if err != nil {
		return classifyStorageError(err, "insert pending constitution change")
	}
	return nil
}

func scanPendingChange(scanner interface{ Scan(dest ...any) error }) (PendingChangeRecord, error) {
	var rec PendingChangeRecord
	err := scanner.Scan(
		&rec.ID, &rec.OwnerID, &rec.BaseVersion, &rec.ProposedJSON, &rec.ProposedSHA256, &rec.ChangeKind,
		&rec.Summary, &rec.SigAlg, &rec.SignerKeyID, &rec.SignatureB64, &rec.EffectiveAt,
		&rec.Status, &rec.CancelledBy, &rec.CancelledAt, &rec.PromotedVersion, &rec.SupersededReason, &rec.CreatedAt, &rec.UpdatedAt,
	)
	return rec, err
}

func (s *SQLiteStore) GetPendingChange(ctx context.Context, id string) (PendingChangeRecord, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, owner_id, base_version, proposed_json, proposed_sha256, change_kind,
		       summary, sig_alg, signer_key_id, signature_b64, effective_at,
		       status, cancelled_by, cancelled_at, promoted_version, superseded_reason, created_at, updated_at
		FROM constitution_pending_change
		WHERE id = ?
	`, id)
	rec, err := scanPendingChange(row)
	if errors.Is(err, sql.ErrNoRows) {
		return PendingChangeRecord{}, false, nil
	}
	if err != nil {
		return PendingChangeRecord{}, false, classifyStorageError(err, "get pending constitution change")
	}
	return rec, true, nil
}

func (s *SQLiteStore) GetActivePendingChange(ctx context.Context, ownerID string) (PendingChangeRecord, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, owner_id, base_version, proposed_json, proposed_sha256, change_kind,
		       summary, sig_alg, signer_key_id, signature_b64, effective_at,
		       status, cancelled_by, cancelled_at, promoted_version, superseded_reason, created_at, updated_at
		FROM constitution_pending_change
		WHERE owner_id = ? AND status = 'pending'
		ORDER BY created_at DESC
		LIMIT 1
	`, ownerID)
	rec, err := scanPendingChange(row)
	if errors.Is(err, sql.ErrNoRows) {
		return PendingChangeRecord{}, false, nil
	}
	if err != nil {
		return PendingChangeRecord{}, false, classifyStorageError(err, "get active pending constitution change")
	}
	return rec, true, nil
}

func (s *SQLiteStore) ListPendingChanges(ctx context.Context, ownerID string) ([]PendingChangeRecord, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, base_version, proposed_json, proposed_sha256, change_kind,
		       summary, sig_alg, signer_key_id, signature_b64, effective_at,
		       status, cancelled_by, cancelled_at, promoted_version, superseded_reason, created_at, updated_at
		FROM constitution_pending_change
		WHERE owner_id = ?
		ORDER BY created_at DESC
		LIMIT 50
	`, ownerID)
	if err != nil {
		return nil, classifyStorageError(err, "list pending constitution changes")
	}
	defer func() { _ = rows.Close() }()
	var out []PendingChangeRecord
	for rows.Next() {
		rec, scanErr := scanPendingChange(rows)
		if scanErr != nil {
			return nil, classifyStorageError(scanErr, "scan pending constitution change")
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStorageError(err, "iterate pending constitution changes")
	}
	return out, nil
}

func (s *SQLiteStore) ListPendingOwners(ctx context.Context) ([]string, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT DISTINCT owner_id FROM constitution_pending_change WHERE status = 'pending'
	`)
	if err != nil {
		return nil, classifyStorageError(err, "list pending constitution owners")
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var ownerID string
		if err := rows.Scan(&ownerID); err != nil {
			return nil, classifyStorageError(err, "scan pending constitution owner")
		}
		out = append(out, ownerID)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStorageError(err, "iterate pending constitution owners")
	}
	return out, nil
}

func (s *SQLiteStore) MarkPendingCancelled(ctx context.Context, id, cancelledBy, cancelledAt string) error {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE constitution_pending_change
		SET status = 'cancelled', cancelled_by = ?, cancelled_at = ?, updated_at = ?
		WHERE id = ? AND status = 'pending'
	`, cancelledBy, cancelledAt, cancelledAt, id)
	if err != nil {
		return classifyStorageError(err, "cancel pending constitution change")
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errorf(ErrorCodeConflict, "pending change %q is no longer pending", id)
	}
	return nil
}

func (s *SQLiteStore) MarkPendingPromoted(ctx context.Context, id string, promotedVersion int, updatedAt string) error {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE constitution_pending_change
		SET status = 'promoted', promoted_version = ?, updated_at = ?
		WHERE id = ? AND status = 'pending'
	`, promotedVersion, updatedAt, id)
	if err != nil {
		return classifyStorageError(err, "mark pending constitution change promoted")
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errorf(ErrorCodeConflict, "pending change %q is no longer pending", id)
	}
	return nil
}

func (s *SQLiteStore) MarkPendingSuperseded(ctx context.Context, id, reason, updatedAt string) error {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE constitution_pending_change
		SET status = 'superseded', superseded_reason = ?, updated_at = ?
		WHERE id = ? AND status = 'pending'
	`, reason, updatedAt, id)
	if err != nil {
		return classifyStorageError(err, "mark pending constitution change superseded")
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errorf(ErrorCodeConflict, "pending change %q is no longer pending", id)
	}
	return nil
}

func (s *SQLiteStore) ReplaceSentences(ctx context.Context, ownerID string, version int, sentences []SentenceEntry, createdAt string) error {
	conn := sqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(ctx, `
		DELETE FROM constitution_sentence WHERE owner_id = ? AND constitution_version = ?
	`, ownerID, version); err != nil {
		return classifyStorageError(err, "clear constitution sentences")
	}
	for _, entry := range sentences {
		key := strings.TrimSpace(entry.RuleKey)
		sent := strings.TrimSpace(entry.Sentence)
		if key == "" || sent == "" {
			continue
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO constitution_sentence (owner_id, constitution_version, rule_key, sentence, created_at)
			VALUES (?, ?, ?, ?, ?)
		`, ownerID, version, key, sent, createdAt); err != nil {
			return classifyStorageError(err, "insert constitution sentence")
		}
	}
	return nil
}

func (s *SQLiteStore) ListSentences(ctx context.Context, ownerID string, version int) ([]SentenceEntry, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT rule_key, sentence
		FROM constitution_sentence
		WHERE owner_id = ? AND constitution_version = ?
		ORDER BY rule_key ASC
	`, ownerID, version)
	if err != nil {
		return nil, classifyStorageError(err, "list constitution sentences")
	}
	defer func() { _ = rows.Close() }()
	var out []SentenceEntry
	for rows.Next() {
		var entry SentenceEntry
		if err := rows.Scan(&entry.RuleKey, &entry.Sentence); err != nil {
			return nil, classifyStorageError(err, "scan constitution sentence")
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStorageError(err, "iterate constitution sentences")
	}
	return out, nil
}
