package configcontrol

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

type Revision struct {
	Revision             int64     `json:"revision"`
	ParentRevision       int64     `json:"parent_revision"`
	MeshScope            string    `json:"mesh_scope"`
	PatchJSON            string    `json:"patch_json"`
	SnapshotJSON         string    `json:"snapshot_json"`
	SnapshotSHA256       string    `json:"snapshot_sha256"`
	TierApplied          int       `json:"tier_applied"`
	RestartRequired      bool      `json:"restart_required"`
	BiometricVerified    bool      `json:"biometric_verified"`
	Reason               string    `json:"reason"`
	ActorPrincipalID     string    `json:"actor_principal_id"`
	ActorDeviceID        string    `json:"actor_device_id"`
	RollbackFromRevision int64     `json:"rollback_from_revision"`
	HLCTS                string    `json:"hlc_ts,omitempty"`
	OwnerSigAlg          string    `json:"owner_sig_alg,omitempty"`
	OwnerSigB64          string    `json:"owner_sig_b64,omitempty"`
	CreatedAt            time.Time `json:"created_at"`
}

type ActiveState struct {
	ActiveRevision       int64     `json:"active_revision"`
	GlobalRevision       int64     `json:"global_revision"`
	NodeLocalRevision    int64     `json:"node_local_revision"`
	PendingRestart       bool      `json:"pending_restart"`
	PendingRestartFields []string  `json:"pending_restart_fields"`
	UpdatedAt            time.Time `json:"updated_at"`
}

type CommitRequest struct {
	BaseRevision         int64
	MeshScope            string
	PatchJSON            string
	SnapshotJSON         string
	TierApplied          int
	RestartRequired      bool
	RestartFields        []string
	BiometricVerified    bool
	Reason               string
	ActorPrincipalID     string
	ActorDeviceID        string
	RollbackFromRevision int64
	HLCTS                string
	OwnerSigAlg          string
	OwnerSigB64          string

	UnlockDevice        *appdevice.Device
	UnlockActionKind    string
	UnlockBaseRevision  *int64
	UnlockPayloadSHA256 string
	UnlockProof         *UnlockProof
}

type Store struct {
	db                       *sql.DB
	clock                    func() time.Time
	webauthnRPID             string
	webauthnOrigins          []string
	webauthnRegs             *webAuthnRegStore
	hlc                      *HLCGenerator
	envelopeSigner           EnvelopeSigner
	countActiveMobileDevices func(ctx context.Context, ownerID string) (int, error)
}

type WebAuthnOptions struct {
	RPID    string
	Origins []string
}

type StoreOptions struct {
	Clock                    func() time.Time
	WebAuthn                 *WebAuthnOptions
	NodeID                   string
	EnvelopeSigner           EnvelopeSigner
	CountActiveMobileDevices func(ctx context.Context, ownerID string) (int, error)
}

func NewStore(db *sql.DB, opts StoreOptions) (*Store, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "database handle is required")
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	var rpID string
	var origins []string
	if opts.WebAuthn != nil {
		rpID = strings.TrimSpace(opts.WebAuthn.RPID)
		origins = append([]string(nil), opts.WebAuthn.Origins...)
	}
	return &Store{
		db:                       db,
		clock:                    clock,
		webauthnRPID:             rpID,
		webauthnOrigins:          origins,
		webauthnRegs:             newWebAuthnRegStore(),
		hlc:                      NewHLCGenerator(opts.NodeID),
		envelopeSigner:           opts.EnvelopeSigner,
		countActiveMobileDevices: opts.CountActiveMobileDevices,
	}, nil
}

func (s *Store) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func (s *Store) nowUTC() time.Time {
	return s.clock().UTC()
}

func (s *Store) Active(ctx context.Context) (ActiveState, *Revision, error) {
	if s == nil || s.db == nil {
		return ActiveState{}, nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	conn := dbsqlite.Conn(ctx, s.db)
	state, err := loadActiveState(ctx, conn)
	if err != nil {
		return ActiveState{}, nil, err
	}
	if state.ActiveRevision == 0 {
		return state, nil, nil
	}
	rev, err := loadRevision(ctx, conn, state.ActiveRevision)
	if err != nil {
		return ActiveState{}, nil, err
	}
	return state, rev, nil
}

func (s *Store) GetRevision(ctx context.Context, revision int64) (*Revision, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if revision <= 0 {
		return nil, errorf(ErrorCodeRevisionNotFound, "revision %d not found", revision)
	}
	return loadRevision(ctx, dbsqlite.Conn(ctx, s.db), revision)
}

func (s *Store) ListRevisions(ctx context.Context, limit int, beforeRevision int64) ([]Revision, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	conn := dbsqlite.Conn(ctx, s.db)
	if beforeRevision > 0 {
		rows, err = conn.QueryContext(ctx, `
			SELECT revision, parent_revision, mesh_scope, patch_json, snapshot_json, snapshot_sha256,
				tier_applied, restart_required, biometric_verified, reason, actor_principal_id,
				actor_device_id, rollback_from_revision, hlc_ts, owner_sig_alg, owner_sig_b64, created_at
			FROM config_revision
			WHERE revision < ?
			ORDER BY revision DESC
			LIMIT ?`, beforeRevision, limit)
	} else {
		rows, err = conn.QueryContext(ctx, `
			SELECT revision, parent_revision, mesh_scope, patch_json, snapshot_json, snapshot_sha256,
				tier_applied, restart_required, biometric_verified, reason, actor_principal_id,
				actor_device_id, rollback_from_revision, hlc_ts, owner_sig_alg, owner_sig_b64, created_at
			FROM config_revision
			ORDER BY revision DESC
			LIMIT ?`, limit)
	}
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "list config revisions", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Revision, 0)
	for rows.Next() {
		rev, scanErr := scanRevision(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *rev)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "iterate config revisions", err)
	}
	return out, nil
}

func (s *Store) CommitRevision(ctx context.Context, req *CommitRequest) (*Revision, ActiveState, error) {
	if s == nil || s.db == nil {
		return nil, ActiveState{}, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if req == nil {
		return nil, ActiveState{}, errorf(ErrorCodeInvalidArgument, "commit request is required")
	}
	if req.MeshScope == "" {
		req.MeshScope = MeshScopeGlobal
	}
	if req.MeshScope != MeshScopeGlobal && req.MeshScope != MeshScopeNodeLocal {
		return nil, ActiveState{}, errorf(ErrorCodeInvalidArgument, "invalid mesh_scope %q", req.MeshScope)
	}
	if req.TierApplied != 1 && req.TierApplied != 2 {
		return nil, ActiveState{}, errorf(ErrorCodeInvalidArgument, "tier_applied must be 1 or 2")
	}
	if strings.TrimSpace(req.ActorPrincipalID) == "" {
		return nil, ActiveState{}, errorf(ErrorCodeInvalidArgument, "actor_principal_id is required")
	}
	if strings.TrimSpace(req.PatchJSON) == "" {
		req.PatchJSON = "{}"
	}
	if strings.TrimSpace(req.SnapshotJSON) == "" {
		req.SnapshotJSON = "{}"
	}

	snapSum := sha256.Sum256([]byte(req.SnapshotJSON))
	snapSHA := hex.EncodeToString(snapSum[:])

	var committed *Revision
	var nextState ActiveState
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		current, err := loadActiveState(txCtx, conn)
		if err != nil {
			return err
		}
		if current.ActiveRevision != req.BaseRevision {
			return errorf(ErrorCodeRevisionConflict, "base_revision %d does not match active revision %d", req.BaseRevision, current.ActiveRevision)
		}

		if req.UnlockProof != nil {
			unlockBaseRev := req.BaseRevision
			if req.UnlockBaseRevision != nil {
				unlockBaseRev = *req.UnlockBaseRevision
			}
			if err := s.verifyAndConsumeChallengeConn(txCtx, conn, req.UnlockDevice, req.UnlockActionKind, unlockBaseRev, req.UnlockPayloadSHA256, req.UnlockProof); err != nil {
				return err
			}
			req.BiometricVerified = true
		}

		now := s.nowUTC()
		nowStr := formatUTCNano(now)
		hlcTS := strings.TrimSpace(req.HLCTS)
		if req.MeshScope == MeshScopeGlobal && hlcTS == "" && s.hlc != nil {
			hlcTS = s.hlc.Next(now)
		}
		ownerSigAlg := strings.TrimSpace(req.OwnerSigAlg)
		ownerSigB64 := strings.TrimSpace(req.OwnerSigB64)
		restartInt := 0
		if req.RestartRequired {
			restartInt = 1
		}
		bioInt := 0
		if req.BiometricVerified {
			bioInt = 1
		}

		res, err := conn.ExecContext(txCtx, `
			INSERT INTO config_revision (
				parent_revision, mesh_scope, patch_json, snapshot_json, snapshot_sha256,
				tier_applied, restart_required, biometric_verified, reason, actor_principal_id,
				actor_device_id, rollback_from_revision, hlc_ts, owner_sig_alg, owner_sig_b64, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			current.ActiveRevision, req.MeshScope, req.PatchJSON, req.SnapshotJSON, snapSHA,
			req.TierApplied, restartInt, bioInt, req.Reason, req.ActorPrincipalID,
			req.ActorDeviceID, req.RollbackFromRevision, hlcTS, ownerSigAlg, ownerSigB64, nowStr,
		)
		if err != nil {
			return wrapError(ErrorCodeUnavailable, "insert config_revision", err)
		}
		newRevID, err := res.LastInsertId()
		if err != nil {
			return wrapError(ErrorCodeUnavailable, "read inserted revision id", err)
		}

		if req.MeshScope == MeshScopeGlobal && ownerSigB64 == "" && s.envelopeSigner != nil {
			env := &GlobalRevisionEnvelope{
				StreamKind:     StreamKindConfigGlobal,
				Revision:       newRevID,
				ParentRevision: current.ActiveRevision,
				MeshScope:      req.MeshScope,
				HLCTS:          hlcTS,
				PatchJSON:      req.PatchJSON,
				SnapshotSHA256: snapSHA,
				ActorPrincipal: req.ActorPrincipalID,
				ActorDeviceID:  req.ActorDeviceID,
			}
			if signErr := SignGlobalEnvelope(env, s.envelopeSigner); signErr != nil {
				return signErr
			}
			ownerSigAlg = env.OwnerSigAlg
			ownerSigB64 = env.OwnerSigB64
			if _, updErr := conn.ExecContext(txCtx, `
				UPDATE config_revision
				SET owner_sig_alg = ?, owner_sig_b64 = ?
				WHERE revision = ?`, ownerSigAlg, ownerSigB64, newRevID); updErr != nil {
				return wrapError(ErrorCodeUnavailable, "persist global envelope signature", updErr)
			}
		}

		globalRev := current.GlobalRevision
		nodeLocalRev := current.NodeLocalRevision
		if req.MeshScope == MeshScopeGlobal {
			globalRev = newRevID
		} else {
			nodeLocalRev = newRevID
		}
		pendingRestart := current.PendingRestart || req.RestartRequired
		pendingFields := mergeStringSet(current.PendingRestartFields, req.RestartFields)
		pendingFieldsJSON, err := json.Marshal(pendingFields)
		if err != nil {
			return wrapError(ErrorCodeUnavailable, "marshal pending restart fields", err)
		}
		pendingInt := 0
		if pendingRestart {
			pendingInt = 1
		}

		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO config_active (id, active_revision, global_revision, node_local_revision, pending_restart, pending_restart_fields_json, updated_at)
			VALUES (1, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				active_revision = excluded.active_revision,
				global_revision = excluded.global_revision,
				node_local_revision = excluded.node_local_revision,
				pending_restart = excluded.pending_restart,
				pending_restart_fields_json = excluded.pending_restart_fields_json,
				updated_at = excluded.updated_at`,
			newRevID, globalRev, nodeLocalRev, pendingInt, string(pendingFieldsJSON), nowStr,
		); err != nil {
			return wrapError(ErrorCodeUnavailable, "upsert config_active", err)
		}

		committed = &Revision{
			Revision:             newRevID,
			ParentRevision:       current.ActiveRevision,
			MeshScope:            req.MeshScope,
			PatchJSON:            req.PatchJSON,
			SnapshotJSON:         req.SnapshotJSON,
			SnapshotSHA256:       snapSHA,
			TierApplied:          req.TierApplied,
			RestartRequired:      req.RestartRequired,
			BiometricVerified:    req.BiometricVerified,
			Reason:               req.Reason,
			ActorPrincipalID:     req.ActorPrincipalID,
			ActorDeviceID:        req.ActorDeviceID,
			RollbackFromRevision: req.RollbackFromRevision,
			HLCTS:                hlcTS,
			OwnerSigAlg:          ownerSigAlg,
			OwnerSigB64:          ownerSigB64,
			CreatedAt:            now,
		}
		nextState = ActiveState{
			ActiveRevision:       newRevID,
			GlobalRevision:       globalRev,
			NodeLocalRevision:    nodeLocalRev,
			PendingRestart:       pendingRestart,
			PendingRestartFields: pendingFields,
			UpdatedAt:            now,
		}
		return nil
	})
	if err != nil {
		return nil, ActiveState{}, err
	}
	return committed, nextState, nil
}

func (s *Store) ListRevisionsUpTo(ctx context.Context, maxRevision int64) ([]Revision, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if maxRevision <= 0 {
		return nil, nil
	}
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		WITH RECURSIVE lineage(revision, parent_revision) AS (
			SELECT revision, parent_revision
			FROM config_revision
			WHERE revision = ?
			UNION ALL
			SELECT r.revision, r.parent_revision
			FROM config_revision r
			JOIN lineage l ON r.revision = l.parent_revision
			WHERE l.parent_revision > 0 AND r.revision < l.revision
		)
		SELECT r.revision, r.parent_revision, r.mesh_scope, r.patch_json, r.snapshot_json, r.snapshot_sha256,
			r.tier_applied, r.restart_required, r.biometric_verified, r.reason, r.actor_principal_id,
			r.actor_device_id, r.rollback_from_revision, r.hlc_ts, r.owner_sig_alg, r.owner_sig_b64, r.created_at
		FROM config_revision r
		JOIN lineage l ON r.revision = l.revision
		ORDER BY r.revision ASC`, maxRevision)
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "list config revisions up to active", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Revision, 0)
	for rows.Next() {
		rev, scanErr := scanRevision(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *rev)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "iterate config revisions up to active", err)
	}
	return out, nil
}

func (s *Store) ClearPendingRestart(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE config_active
		SET pending_restart = 0, pending_restart_fields_json = '[]', updated_at = ?
		WHERE id = 1`, formatUTCNano(s.nowUTC()))
	if err != nil {
		return wrapError(ErrorCodeUnavailable, "clear pending restart", err)
	}
	return nil
}

func (s *Store) RevertActive(ctx context.Context, prev *ActiveState) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if prev == nil {
		return nil
	}
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		if prev.ActiveRevision == 0 {
			_, err := conn.ExecContext(txCtx, `DELETE FROM config_active WHERE id = 1`)
			if err != nil {
				return wrapError(ErrorCodeUnavailable, "revert config_active delete", err)
			}
			return nil
		}
		fields := prev.PendingRestartFields
		if fields == nil {
			fields = []string{}
		}
		fieldsJSON, err := json.Marshal(fields)
		if err != nil {
			return wrapError(ErrorCodeUnavailable, "marshal revert pending restart fields", err)
		}
		pendingInt := 0
		if prev.PendingRestart {
			pendingInt = 1
		}
		_, err = conn.ExecContext(txCtx, `
			UPDATE config_active
			SET active_revision = ?, global_revision = ?, node_local_revision = ?,
				pending_restart = ?, pending_restart_fields_json = ?, updated_at = ?
			WHERE id = 1`,
			prev.ActiveRevision, prev.GlobalRevision, prev.NodeLocalRevision,
			pendingInt, string(fieldsJSON), formatUTCNano(s.nowUTC()),
		)
		if err != nil {
			return wrapError(ErrorCodeUnavailable, "revert config_active", err)
		}
		return nil
	})
}

func loadActiveState(ctx context.Context, conn dbsqlite.Querier) (ActiveState, error) {
	var state ActiveState
	var pendingInt int
	var fieldsRaw, updatedRaw string
	err := conn.QueryRowContext(ctx, `
		SELECT active_revision, global_revision, node_local_revision, pending_restart, pending_restart_fields_json, updated_at
		FROM config_active
		WHERE id = 1`,
	).Scan(&state.ActiveRevision, &state.GlobalRevision, &state.NodeLocalRevision, &pendingInt, &fieldsRaw, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return ActiveState{PendingRestartFields: []string{}}, nil
	}
	if err != nil {
		return ActiveState{}, wrapError(ErrorCodeUnavailable, "read config_active", err)
	}
	state.PendingRestart = pendingInt == 1
	if err := json.Unmarshal([]byte(fieldsRaw), &state.PendingRestartFields); err != nil {
		state.PendingRestartFields = []string{}
	}
	if state.PendingRestartFields == nil {
		state.PendingRestartFields = []string{}
	}
	if parsed, parseErr := time.Parse(utcNanoLayout, updatedRaw); parseErr == nil {
		state.UpdatedAt = parsed
	}
	return state, nil
}

func loadRevision(ctx context.Context, conn dbsqlite.Querier, revision int64) (*Revision, error) {
	row := conn.QueryRowContext(ctx, `
		SELECT revision, parent_revision, mesh_scope, patch_json, snapshot_json, snapshot_sha256,
			tier_applied, restart_required, biometric_verified, reason, actor_principal_id,
			actor_device_id, rollback_from_revision, hlc_ts, owner_sig_alg, owner_sig_b64, created_at
		FROM config_revision
		WHERE revision = ?`, revision)
	rev, err := scanRevision(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeRevisionNotFound, "revision %d not found", revision)
	}
	return rev, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanRevision(row rowScanner) (*Revision, error) {
	var rev Revision
	var restartInt, bioInt int
	var createdRaw string
	err := row.Scan(
		&rev.Revision, &rev.ParentRevision, &rev.MeshScope, &rev.PatchJSON, &rev.SnapshotJSON, &rev.SnapshotSHA256,
		&rev.TierApplied, &restartInt, &bioInt, &rev.Reason, &rev.ActorPrincipalID,
		&rev.ActorDeviceID, &rev.RollbackFromRevision, &rev.HLCTS, &rev.OwnerSigAlg, &rev.OwnerSigB64, &createdRaw,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return nil, wrapError(ErrorCodeUnavailable, "scan config_revision", err)
	}
	rev.RestartRequired = restartInt == 1
	rev.BiometricVerified = bioInt == 1
	if parsed, parseErr := time.Parse(utcNanoLayout, createdRaw); parseErr == nil {
		rev.CreatedAt = parsed
	}
	return &rev, nil
}

func mergeStringSet(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, item := range a {
		if item != "" && !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	for _, item := range b {
		if item != "" && !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	slices.Sort(out)
	return out
}
