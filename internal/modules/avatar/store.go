package avatar

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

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

func (s *SQLiteStore) GetProfile(ctx context.Context, ownerID, agentID string) (Profile, bool, error) {
	if s == nil || s.db == nil {
		return Profile{}, false, errorf(ErrorCodeUnavailable, "avatar store is unavailable")
	}
	conn := dbsqlite.Conn(ctx, s.db)
	var (
		p            Profile
		manifestJSON string
		updatedAtRaw string
	)
	err := conn.QueryRowContext(ctx, `
		SELECT owner_id, agent_id, preset_id, display_scope, render_quality,
		       accent_token, likeness_class, consent_id, rig_manifest_json, version, updated_at
		FROM avatar_persona_profile
		WHERE owner_id = ? AND agent_id = ?`,
		ownerID, agentID,
	).Scan(
		&p.OwnerID,
		&p.AgentID,
		&p.PresetID,
		&p.DisplayScope,
		&p.RenderQuality,
		&p.AccentToken,
		&p.LikenessClass,
		&p.ConsentID,
		&manifestJSON,
		&p.Version,
		&updatedAtRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultProfile(ownerID, agentID), false, nil
	}
	if err != nil {
		return Profile{}, false, classifyDBErr("load avatar profile", err)
	}
	p.UpdatedAt = parseTime(updatedAtRaw)
	p.RigManifest = decodeStoredManifest(manifestJSON, p.PresetID, p.AccentToken)
	return p, true, nil
}

func (s *SQLiteStore) ListProfiles(ctx context.Context, ownerID string) ([]Profile, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "avatar store is unavailable")
	}
	conn := dbsqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT owner_id, agent_id, preset_id, display_scope, render_quality,
		       accent_token, likeness_class, consent_id, rig_manifest_json, version, updated_at
		FROM avatar_persona_profile
		WHERE owner_id = ?
		ORDER BY agent_id ASC`,
		ownerID,
	)
	if err != nil {
		return nil, classifyDBErr("list avatar profiles", err)
	}
	defer func() { _ = rows.Close() }()

	out := []Profile{}
	for rows.Next() {
		var (
			p            Profile
			manifestJSON string
			updatedAtRaw string
		)
		if scanErr := rows.Scan(
			&p.OwnerID,
			&p.AgentID,
			&p.PresetID,
			&p.DisplayScope,
			&p.RenderQuality,
			&p.AccentToken,
			&p.LikenessClass,
			&p.ConsentID,
			&manifestJSON,
			&p.Version,
			&updatedAtRaw,
		); scanErr != nil {
			return nil, classifyDBErr("scan avatar profile", scanErr)
		}
		p.UpdatedAt = parseTime(updatedAtRaw)
		p.RigManifest = decodeStoredManifest(manifestJSON, p.PresetID, p.AccentToken)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate avatar profiles", err)
	}
	return out, nil
}

func (s *SQLiteStore) UpsertProfile(ctx context.Context, profile *Profile) (Profile, error) {
	if s == nil || s.db == nil {
		return Profile{}, errorf(ErrorCodeUnavailable, "avatar store is unavailable")
	}
	if profile == nil {
		return Profile{}, errorf(ErrorCodeInvalidArgument, "profile must not be nil")
	}
	manifestBytes, err := json.Marshal(profile.RigManifest)
	if err != nil {
		return Profile{}, wrapErr(ErrorCodeInvalidManifest, "marshal avatar rig manifest", err)
	}
	now := s.now().UTC()
	updatedAt := formatTime(now)
	var saved Profile
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		if profile.LikenessClass == LikenessRealPerson {
			if strings.TrimSpace(profile.ConsentID) == "" {
				return errorf(ErrorCodeLikenessConsentRequired, "active signed consent record is required for real-person likeness")
			}
			rec, cErr := s.GetConsent(txCtx, profile.OwnerID, profile.ConsentID)
			if cErr != nil {
				if fault.HasCode(cErr, ErrorCodeNotFound) {
					return errorf(ErrorCodeLikenessConsentRequired, "active signed consent record is required for real-person likeness")
				}
				return cErr
			}
			if !rec.RevokedAt.IsZero() {
				return errorf(ErrorCodeConsentRevoked, "avatar likeness consent record has been revoked")
			}
			if !rec.BiometricVerified {
				return errorf(ErrorCodeLikenessConsentRequired, "consent record lacks biometric verification")
			}
		}
		conn := dbsqlite.Conn(txCtx, s.db)
		var existingVersion int64
		qErr := conn.QueryRowContext(txCtx, `
			SELECT version FROM avatar_persona_profile
			WHERE owner_id = ? AND agent_id = ?`,
			profile.OwnerID, profile.AgentID,
		).Scan(&existingVersion)
		if qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
			return classifyDBErr("check existing avatar profile", qErr)
		}
		nextVersion := existingVersion + 1
		if _, execErr := conn.ExecContext(txCtx, `
			INSERT INTO avatar_persona_profile (
				owner_id, agent_id, preset_id, display_scope, render_quality,
				accent_token, likeness_class, consent_id, rig_manifest_json, version, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(owner_id, agent_id) DO UPDATE SET
				preset_id = excluded.preset_id,
				display_scope = excluded.display_scope,
				render_quality = excluded.render_quality,
				accent_token = excluded.accent_token,
				likeness_class = excluded.likeness_class,
				consent_id = excluded.consent_id,
				rig_manifest_json = excluded.rig_manifest_json,
				version = excluded.version,
				updated_at = excluded.updated_at`,
			profile.OwnerID,
			profile.AgentID,
			profile.PresetID,
			profile.DisplayScope,
			profile.RenderQuality,
			profile.AccentToken,
			profile.LikenessClass,
			profile.ConsentID,
			string(manifestBytes),
			nextVersion,
			updatedAt,
		); execErr != nil {
			return classifyDBErr("upsert avatar profile", execErr)
		}
		saved = *profile
		saved.Version = nextVersion
		saved.UpdatedAt = now
		return nil
	})
	if err != nil {
		return Profile{}, err
	}
	return saved, nil
}

func (s *SQLiteStore) CreateConsent(ctx context.Context, rec *ConsentRecord) (ConsentRecord, error) {
	if s == nil || s.db == nil {
		return ConsentRecord{}, errorf(ErrorCodeUnavailable, "avatar store is unavailable")
	}
	if rec == nil {
		return ConsentRecord{}, errorf(ErrorCodeInvalidArgument, "consent record must not be nil")
	}
	now := s.now().UTC()
	saved := *rec
	if saved.GrantedAt.IsZero() {
		saved.GrantedAt = now
	}
	bio := 0
	if saved.BiometricVerified {
		bio = 1
	}
	conn := dbsqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO avatar_consent_record (
			id, owner_id, subject_type, subject_label, consent_statement_sha256,
			owner_device_id, owner_signature_alg, owner_signature_b64,
			biometric_verified, granted_at, revoked_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')`,
		saved.ID,
		saved.OwnerID,
		saved.SubjectType,
		saved.SubjectLabel,
		saved.ConsentStatementSHA256,
		saved.OwnerDeviceID,
		saved.OwnerSignatureAlg,
		saved.OwnerSignatureB64,
		bio,
		formatTime(saved.GrantedAt),
	); err != nil {
		return ConsentRecord{}, classifyDBErr("insert avatar consent record", err)
	}
	return saved, nil
}

func (s *SQLiteStore) GetConsent(ctx context.Context, ownerID, consentID string) (ConsentRecord, error) {
	if s == nil || s.db == nil {
		return ConsentRecord{}, errorf(ErrorCodeUnavailable, "avatar store is unavailable")
	}
	conn := dbsqlite.Conn(ctx, s.db)
	var (
		rec        ConsentRecord
		bioInt     int
		grantedRaw string
		revokedRaw string
	)
	err := conn.QueryRowContext(ctx, `
		SELECT id, owner_id, subject_type, subject_label, consent_statement_sha256,
		       owner_device_id, owner_signature_alg, owner_signature_b64,
		       biometric_verified, granted_at, revoked_at
		FROM avatar_consent_record
		WHERE owner_id = ? AND id = ?`,
		ownerID, consentID,
	).Scan(
		&rec.ID,
		&rec.OwnerID,
		&rec.SubjectType,
		&rec.SubjectLabel,
		&rec.ConsentStatementSHA256,
		&rec.OwnerDeviceID,
		&rec.OwnerSignatureAlg,
		&rec.OwnerSignatureB64,
		&bioInt,
		&grantedRaw,
		&revokedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ConsentRecord{}, errorf(ErrorCodeNotFound, "avatar consent record not found")
	}
	if err != nil {
		return ConsentRecord{}, classifyDBErr("load avatar consent record", err)
	}
	rec.BiometricVerified = bioInt == 1
	rec.GrantedAt = parseTime(grantedRaw)
	rec.RevokedAt = parseTime(revokedRaw)
	return rec, nil
}

func (s *SQLiteStore) RevokeConsentAndResetProfiles(ctx context.Context, ownerID, consentID string) (ConsentRecord, []Profile, error) {
	if s == nil || s.db == nil {
		return ConsentRecord{}, nil, errorf(ErrorCodeUnavailable, "avatar store is unavailable")
	}
	now := s.now().UTC()
	nowStr := formatTime(now)
	defaultRig := DefaultRigManifest(PresetObsidianOrb, AccentElectricCyan)
	defaultRigBytes, err := json.Marshal(defaultRig)
	if err != nil {
		return ConsentRecord{}, nil, wrapErr(ErrorCodeStorage, "marshal default avatar rig", err)
	}

	var (
		revoked  ConsentRecord
		affected []Profile
	)
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		rec, getErr := s.GetConsent(txCtx, ownerID, consentID)
		if getErr != nil {
			return getErr
		}
		conn := dbsqlite.Conn(txCtx, s.db)
		if rec.RevokedAt.IsZero() {
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE avatar_consent_record
				SET revoked_at = ?
				WHERE owner_id = ? AND id = ?`,
				nowStr, ownerID, consentID,
			); execErr != nil {
				return classifyDBErr("revoke avatar consent record", execErr)
			}
			rec.RevokedAt = now
		}
		revoked = rec

		deps, depErr := listDependentProfiles(txCtx, conn, ownerID, consentID)
		if depErr != nil {
			return depErr
		}

		for _, d := range deps {
			nextVer := d.version + 1
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE avatar_persona_profile
				SET preset_id = ?,
				    accent_token = ?,
				    likeness_class = ?,
				    consent_id = '',
				    rig_manifest_json = ?,
				    version = ?,
				    updated_at = ?
				WHERE owner_id = ? AND agent_id = ?`,
				PresetObsidianOrb,
				AccentElectricCyan,
				LikenessSyntheticAI,
				string(defaultRigBytes),
				nextVer,
				nowStr,
				ownerID,
				d.agentID,
			); execErr != nil {
				return classifyDBErr("reset dependent avatar profile", execErr)
			}
			affected = append(affected, Profile{
				OwnerID:       ownerID,
				AgentID:       d.agentID,
				PresetID:      PresetObsidianOrb,
				DisplayScope:  d.displayScope,
				RenderQuality: d.renderQuality,
				AccentToken:   AccentElectricCyan,
				LikenessClass: LikenessSyntheticAI,
				ConsentID:     "",
				RigManifest:   defaultRig,
				Version:       nextVer,
				UpdatedAt:     now,
			})
		}
		return nil
	})
	if err != nil {
		return ConsentRecord{}, nil, err
	}
	return revoked, affected, nil
}

type dependentProfile struct {
	agentID       string
	displayScope  string
	renderQuality string
	version       int64
}

func listDependentProfiles(ctx context.Context, conn dbsqlite.Querier, ownerID, consentID string) ([]dependentProfile, error) {
	rows, err := conn.QueryContext(ctx, `
		SELECT agent_id, display_scope, render_quality, version
		FROM avatar_persona_profile
		WHERE owner_id = ? AND consent_id = ?
		ORDER BY agent_id ASC`,
		ownerID, consentID,
	)
	if err != nil {
		return nil, classifyDBErr("query dependent avatar profiles", err)
	}
	defer func() { _ = rows.Close() }()

	var deps []dependentProfile
	for rows.Next() {
		var d dependentProfile
		if scanErr := rows.Scan(&d.agentID, &d.displayScope, &d.renderQuality, &d.version); scanErr != nil {
			return nil, classifyDBErr("scan dependent avatar profile", scanErr)
		}
		deps = append(deps, d)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, classifyDBErr("iterate dependent avatar profiles", rowsErr)
	}
	return deps, nil
}

func decodeStoredManifest(raw, presetID, accentToken string) RigManifest {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return DefaultRigManifest(presetID, accentToken)
	}
	m, err := ParseAndValidateManifest(json.RawMessage(trimmed))
	if err != nil {
		return DefaultRigManifest(presetID, accentToken)
	}
	return m
}

func classifyDBErr(op string, err error) error {
	classified := dbsqlite.Classify(err)
	if fault.HasCode(classified, dbsqlite.ErrorCodeConstraint) {
		return wrapErr(ErrorCodeInvalidArgument, op+" violated constraint", classified)
	}
	return wrapErr(ErrorCodeStorage, op+" failed", classified)
}
