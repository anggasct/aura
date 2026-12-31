package constitution

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type EstatePersonRecord struct {
	ID                string
	OwnerID           string
	DisplayName       string
	DeliveryKind      string
	DeliveryTarget    string
	ShareIndex        int
	ConfirmCodeSHA256 string
	ConfirmedAt       string
	LastNotifiedAt    string
	CreatedAt         string
}

const estatePolicyColumns = `owner_id, constitution_version, threshold_k, total_n, dead_man_window_days,
	dead_man_state, last_checkin_at, grace_started_at, challenge_nonce,
	preserve_circles_json, shred_circles_json, keep_json, key_check_tag_b64,
	post_mortem_simulation, keep_home_safety_rules, owner_notice_text,
	away_until, challenge_attempts_sent, next_challenge_at, stopped_at, open_requested_at, shred_due_at,
	notifier_health_status, notifier_checked_at, notifier_error,
	policy_sha256, sig_alg, signer_key_id, signature_b64, updated_at`

// ReplaceEstate writes a new policy and its people in one transaction.
func (s *SQLiteStore) ReplaceEstate(ctx context.Context, rec *EstatePolicyRecord, people []EstatePersonRecord) error {
	preserve, err := json.Marshal(rec.PreserveCircles)
	if err != nil {
		return wrapError(ErrorCodeInternal, "marshal preserve_circles", err)
	}
	shred, err := json.Marshal(rec.ShredCircles)
	if err != nil {
		return wrapError(ErrorCodeInternal, "marshal shred_circles", err)
	}
	keep, err := json.Marshal(rec.Keep)
	if err != nil {
		return wrapError(ErrorCodeInternal, "marshal keep", err)
	}
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if _, err := conn.ExecContext(txCtx, `DELETE FROM estate_policy WHERE owner_id = ?`, rec.OwnerID); err != nil {
			return classifyStorageError(err, "replace estate policy")
		}
		if _, err := conn.ExecContext(txCtx, `DELETE FROM estate_person WHERE owner_id = ?`, rec.OwnerID); err != nil {
			return classifyStorageError(err, "replace estate people")
		}
		if _, err := conn.ExecContext(txCtx, `INSERT INTO estate_policy (`+estatePolicyColumns+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			rec.OwnerID, rec.ConstitutionVersion, rec.ThresholdK, rec.TotalN, rec.DeadManWindowDays,
			rec.DeadManState, rec.LastCheckinAt, rec.GraceStartedAt, rec.ChallengeNonce,
			string(preserve), string(shred), string(keep), rec.KeyCheckTagB64,
			rec.PostMortemSimulation, rec.KeepHomeSafetyRules, rec.OwnerNoticeText,
			rec.AwayUntil, rec.ChallengeAttempts, rec.NextChallengeAt, rec.StoppedAt, rec.OpenRequestedAt, rec.ShredDueAt,
			rec.NotifierStatus, rec.NotifierCheckedAt, rec.NotifierError,
			rec.PolicySHA256, rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, rec.UpdatedAt); err != nil {
			return classifyStorageError(err, "insert estate policy")
		}
		for i := range people {
			p := &people[i]
			if _, err := conn.ExecContext(txCtx, `INSERT INTO estate_person (
					id, owner_id, policy_sha256, display_name, delivery_kind, delivery_target,
					share_index, confirm_code_sha256, confirmed_at, last_notified_at, created_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				p.ID, p.OwnerID, rec.PolicySHA256, p.DisplayName, p.DeliveryKind, p.DeliveryTarget,
				p.ShareIndex, p.ConfirmCodeSHA256, p.ConfirmedAt, p.LastNotifiedAt, p.CreatedAt); err != nil {
				return classifyStorageError(err, "insert estate person")
			}
		}
		return nil
	})
}

func (s *SQLiteStore) GetEstatePolicy(ctx context.Context, ownerID string) (EstatePolicyRecord, bool, error) {
	var rec EstatePolicyRecord
	var preserve, shred, keep string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+estatePolicyColumns+` FROM estate_policy WHERE owner_id = ?`, ownerID).Scan(
		&rec.OwnerID, &rec.ConstitutionVersion, &rec.ThresholdK, &rec.TotalN, &rec.DeadManWindowDays,
		&rec.DeadManState, &rec.LastCheckinAt, &rec.GraceStartedAt, &rec.ChallengeNonce,
		&preserve, &shred, &keep, &rec.KeyCheckTagB64,
		&rec.PostMortemSimulation, &rec.KeepHomeSafetyRules, &rec.OwnerNoticeText,
		&rec.AwayUntil, &rec.ChallengeAttempts, &rec.NextChallengeAt, &rec.StoppedAt, &rec.OpenRequestedAt, &rec.ShredDueAt,
		&rec.NotifierStatus, &rec.NotifierCheckedAt, &rec.NotifierError,
		&rec.PolicySHA256, &rec.SigAlg, &rec.SignerKeyID, &rec.SignatureB64, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return EstatePolicyRecord{}, false, nil
	}
	if err != nil {
		return EstatePolicyRecord{}, false, wrapError(ErrorCodeInternal, "get estate policy", err)
	}
	for _, field := range []struct {
		raw string
		out any
	}{{preserve, &rec.PreserveCircles}, {shred, &rec.ShredCircles}, {keep, &rec.Keep}} {
		if err := json.Unmarshal([]byte(field.raw), field.out); err != nil {
			return EstatePolicyRecord{}, false, wrapError(ErrorCodeInternal, "decode estate policy", err)
		}
	}
	return rec, true, nil
}

func (s *SQLiteStore) ListEstatePeople(ctx context.Context, ownerID string) (_ []EstatePersonRecord, retErr error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT id, owner_id, display_name, delivery_kind, delivery_target,
		share_index, confirm_code_sha256, confirmed_at, last_notified_at, created_at
		FROM estate_person WHERE owner_id = ? ORDER BY share_index`, ownerID)
	if err != nil {
		return nil, wrapError(ErrorCodeInternal, "list estate people", err)
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	var out []EstatePersonRecord
	for rows.Next() {
		var p EstatePersonRecord
		if err := rows.Scan(&p.ID, &p.OwnerID, &p.DisplayName, &p.DeliveryKind, &p.DeliveryTarget,
			&p.ShareIndex, &p.ConfirmCodeSHA256, &p.ConfirmedAt, &p.LastNotifiedAt, &p.CreatedAt); err != nil {
			return nil, wrapError(ErrorCodeInternal, "scan estate person", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// TransitionEstate writes the running state of the estate only while it is
// still in the state the caller decided from.
func (s *SQLiteStore) TransitionEstate(ctx context.Context, rec *EstatePolicyRecord, from string) (bool, error) {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `UPDATE estate_policy SET
		dead_man_state = ?, last_checkin_at = ?, grace_started_at = ?, challenge_nonce = ?,
		away_until = ?, challenge_attempts_sent = ?, next_challenge_at = ?, stopped_at = ?,
		open_requested_at = ?, shred_due_at = ?, updated_at = ?
		WHERE owner_id = ? AND dead_man_state = ?`,
		rec.DeadManState, rec.LastCheckinAt, rec.GraceStartedAt, rec.ChallengeNonce,
		rec.AwayUntil, rec.ChallengeAttempts, rec.NextChallengeAt, rec.StoppedAt,
		rec.OpenRequestedAt, rec.ShredDueAt, rec.UpdatedAt,
		rec.OwnerID, from)
	if err != nil {
		return false, classifyStorageError(err, "update estate state")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, wrapError(ErrorCodeInternal, "count estate update", err)
	}
	return n == 1, nil
}

// ResetEstateAfterResume ends any countdown once the owner started Aura again.
func (s *SQLiteStore) ResetEstateAfterResume(ctx context.Context, ownerID, now string) error {
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `UPDATE estate_policy SET
		dead_man_state = 'idle', last_checkin_at = ?, grace_started_at = '', challenge_nonce = '',
		challenge_attempts_sent = 0, next_challenge_at = '', stopped_at = '',
		open_requested_at = '', shred_due_at = '', updated_at = ?
		WHERE owner_id = ? AND dead_man_state IN ('challenge_pending','halted_awaiting_quorum','open_pending_shred')`,
		now, now, ownerID)
	if err != nil {
		return classifyStorageError(err, "reset estate after resume")
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if _, err := conn.ExecContext(ctx, `UPDATE estate_person SET last_notified_at = '' WHERE owner_id = ?`, ownerID); err != nil {
		return classifyStorageError(err, "reset estate notices")
	}
	return nil
}

func (s *SQLiteStore) TouchEstateCheckin(ctx context.Context, ownerID, now, olderThan string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `UPDATE estate_policy SET last_checkin_at = ?, updated_at = ?
		WHERE owner_id = ? AND dead_man_state = 'idle' AND last_checkin_at < ?`, now, now, ownerID, olderThan)
	if err != nil {
		return classifyStorageError(err, "record owner activity")
	}
	return nil
}

func (s *SQLiteStore) MarkEstatePersonConfirmed(ctx context.Context, ownerID, personID, at string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE estate_person SET confirmed_at = ? WHERE owner_id = ? AND id = ?`, at, ownerID, personID)
	if err != nil {
		return classifyStorageError(err, "confirm estate person")
	}
	return nil
}

func (s *SQLiteStore) MarkEstatePersonNotified(ctx context.Context, ownerID, personID, at string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE estate_person SET last_notified_at = ? WHERE owner_id = ? AND id = ?`, at, ownerID, personID)
	if err != nil {
		return classifyStorageError(err, "record estate notice")
	}
	return nil
}

func (s *SQLiteStore) SetEstateNotifierHealth(ctx context.Context, ownerID, status, checkedAt, detail string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `UPDATE estate_policy
		SET notifier_health_status = ?, notifier_checked_at = ?, notifier_error = ? WHERE owner_id = ?`,
		status, checkedAt, detail, ownerID)
	if err != nil {
		return classifyStorageError(err, "record estate notifier health")
	}
	return nil
}
