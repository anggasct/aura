package telephony

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
)

type SQLiteStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewSQLiteStore(db *sql.DB, now func() time.Time) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "telephony store database handle must not be nil")
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &SQLiteStore{db: db, now: now}, nil
}

func (s *SQLiteStore) GetPreference(ctx context.Context, ownerID string, cfg *Config) (Preference, error) {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return Preference{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	var (
		pref             Preference
		pstnFallback     int
		quietHoursBypass int
		recordingMode    string
		recordingConsent string
		updatedAtRaw     string
	)
	conn := sqlite.Conn(ctx, s.db)
	err := conn.QueryRowContext(ctx, `
		SELECT owner_id, owner_phone_e164, app_call_ring_timeout_sec, pstn_fallback_enabled,
		       quiet_hours_bypass_urgent, default_provider_id, caller_id_e164, disclosure_name,
		       recording_mode, recording_consent, max_call_duration_sec, max_call_usd_micros,
		       monthly_budget_usd_micros, updated_at
		FROM telephony_preference
		WHERE owner_id = ?`, ownerID).Scan(
		&pref.OwnerID,
		&pref.OwnerPhoneE164,
		&pref.AppCallRingTimeoutSec,
		&pstnFallback,
		&quietHoursBypass,
		&pref.DefaultProviderID,
		&pref.CallerIDE164,
		&pref.DisclosureName,
		&recordingMode,
		&recordingConsent,
		&pref.MaxCallDurationSec,
		&pref.MaxCallUSDMicros,
		&pref.MonthlyBudgetUSDMicros,
		&updatedAtRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultPreference(ownerID, cfg), nil
	}
	if err != nil {
		return Preference{}, classifyStoreErr("read telephony preference", err)
	}
	pref.PSTNFallbackEnabled = pstnFallback == 1
	pref.QuietHoursBypassUrgent = quietHoursBypass == 1
	pref.RecordingMode = RecordingMode(recordingMode)
	pref.RecordingConsent = RecordingConsent(recordingConsent)
	if ts, perr := time.Parse(time.RFC3339Nano, updatedAtRaw); perr == nil {
		pref.UpdatedAt = ts.UTC()
	}
	return pref, nil
}

func (s *SQLiteStore) UpsertPreference(ctx context.Context, pref *Preference) error {
	if pref == nil || strings.TrimSpace(pref.OwnerID) == "" {
		return errorf(ErrorCodeInvalidArgument, "preference and owner_id are required")
	}
	now := s.now().UTC()
	pref.UpdatedAt = now
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		INSERT INTO telephony_preference (
			owner_id, owner_phone_e164, app_call_ring_timeout_sec, pstn_fallback_enabled,
			quiet_hours_bypass_urgent, default_provider_id, caller_id_e164, disclosure_name,
			recording_mode, recording_consent, max_call_duration_sec, max_call_usd_micros,
			monthly_budget_usd_micros, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(owner_id) DO UPDATE SET
			owner_phone_e164 = excluded.owner_phone_e164,
			app_call_ring_timeout_sec = excluded.app_call_ring_timeout_sec,
			pstn_fallback_enabled = excluded.pstn_fallback_enabled,
			quiet_hours_bypass_urgent = excluded.quiet_hours_bypass_urgent,
			default_provider_id = excluded.default_provider_id,
			caller_id_e164 = excluded.caller_id_e164,
			disclosure_name = excluded.disclosure_name,
			recording_mode = excluded.recording_mode,
			recording_consent = excluded.recording_consent,
			max_call_duration_sec = excluded.max_call_duration_sec,
			max_call_usd_micros = excluded.max_call_usd_micros,
			monthly_budget_usd_micros = excluded.monthly_budget_usd_micros,
			updated_at = excluded.updated_at`,
		pref.OwnerID,
		pref.OwnerPhoneE164,
		pref.AppCallRingTimeoutSec,
		boolToInt(pref.PSTNFallbackEnabled),
		boolToInt(pref.QuietHoursBypassUrgent),
		pref.DefaultProviderID,
		pref.CallerIDE164,
		pref.DisclosureName,
		string(pref.RecordingMode),
		string(pref.RecordingConsent),
		pref.MaxCallDurationSec,
		pref.MaxCallUSDMicros,
		pref.MonthlyBudgetUSDMicros,
		now.Format(time.RFC3339Nano),
	)
	if err != nil {
		return classifyStoreErr("upsert telephony preference", err)
	}
	return nil
}

func (s *SQLiteStore) CreateCall(ctx context.Context, rec *CallRecord) error {
	if rec == nil || strings.TrimSpace(rec.ID) == "" || strings.TrimSpace(rec.OwnerID) == "" {
		return errorf(ErrorCodeInvalidArgument, "call record id and owner_id are required")
	}
	now := s.now().UTC()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	if rec.BriefJSON == "" {
		rec.BriefJSON = "{}"
	}
	if rec.FollowUpsJSON == "" {
		rec.FollowUpsJSON = "[]"
	}
	if rec.RecordingMode == "" {
		rec.RecordingMode = RecordingOff
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		INSERT INTO telephony_call (
			id, owner_id, direction, transport, provider_id, provider_call_sid, session_id,
			callee_name, callee_number_e164, brief_json, brief_sha256, approval_grant_id,
			effect_intent_id, state, disclosure_played_at, recording_mode, recording_consent_given,
			recording_blob_ref, started_at, answered_at, ended_at, duration_seconds, cost_micros,
			termination_reason, summary_text, followups_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID,
		rec.OwnerID,
		string(rec.Direction),
		string(rec.Transport),
		rec.ProviderID,
		rec.ProviderCallSID,
		rec.SessionID,
		rec.CalleeName,
		rec.CalleeNumberE164,
		rec.BriefJSON,
		rec.BriefSHA256,
		rec.ApprovalGrantID,
		rec.EffectIntentID,
		string(rec.State),
		rec.DisclosurePlayedAt,
		string(rec.RecordingMode),
		boolToInt(rec.RecordingConsentGiven),
		rec.RecordingBlobRef,
		rec.StartedAt,
		rec.AnsweredAt,
		rec.EndedAt,
		rec.DurationSeconds,
		rec.CostMicros,
		rec.TerminationReason,
		rec.SummaryText,
		rec.FollowUpsJSON,
		rec.CreatedAt.UTC().Format(time.RFC3339Nano),
		rec.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return classifyStoreErr("create telephony call", err)
	}
	return nil
}

func (s *SQLiteStore) UpdateCall(ctx context.Context, rec *CallRecord) error {
	if rec == nil || strings.TrimSpace(rec.ID) == "" {
		return errorf(ErrorCodeInvalidArgument, "call record id is required")
	}
	rec.UpdatedAt = s.now().UTC()
	if rec.BriefJSON == "" {
		rec.BriefJSON = "{}"
	}
	if rec.FollowUpsJSON == "" {
		rec.FollowUpsJSON = "[]"
	}
	if rec.RecordingMode == "" {
		rec.RecordingMode = RecordingOff
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
		UPDATE telephony_call SET
			transport = ?,
			provider_id = ?,
			provider_call_sid = ?,
			session_id = ?,
			state = ?,
			disclosure_played_at = ?,
			recording_mode = ?,
			recording_consent_given = ?,
			recording_blob_ref = ?,
			started_at = ?,
			answered_at = ?,
			ended_at = ?,
			duration_seconds = ?,
			cost_micros = ?,
			termination_reason = ?,
			summary_text = ?,
			followups_json = ?,
			updated_at = ?
		WHERE id = ?`,
		string(rec.Transport),
		rec.ProviderID,
		rec.ProviderCallSID,
		rec.SessionID,
		string(rec.State),
		rec.DisclosurePlayedAt,
		string(rec.RecordingMode),
		boolToInt(rec.RecordingConsentGiven),
		rec.RecordingBlobRef,
		rec.StartedAt,
		rec.AnsweredAt,
		rec.EndedAt,
		rec.DurationSeconds,
		rec.CostMicros,
		rec.TerminationReason,
		rec.SummaryText,
		rec.FollowUpsJSON,
		rec.UpdatedAt.UTC().Format(time.RFC3339Nano),
		rec.ID,
	)
	if err != nil {
		return classifyStoreErr("update telephony call", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return classifyStoreErr("update telephony call rows affected", err)
	}
	if affected == 0 {
		return errorf(ErrorCodeNotFound, "telephony call %q not found", rec.ID)
	}
	return nil
}

func (s *SQLiteStore) GetCall(ctx context.Context, callID string) (CallRecord, error) {
	callID = strings.TrimSpace(callID)
	if callID == "" {
		return CallRecord{}, errorf(ErrorCodeInvalidArgument, "call_id must not be empty")
	}
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `
		SELECT id, owner_id, direction, transport, provider_id, provider_call_sid, session_id,
		       callee_name, callee_number_e164, brief_json, brief_sha256, approval_grant_id,
		       effect_intent_id, state, disclosure_played_at, recording_mode, recording_consent_given,
		       recording_blob_ref, started_at, answered_at, ended_at, duration_seconds, cost_micros,
		       termination_reason, summary_text, followups_json, created_at, updated_at
		FROM telephony_call
		WHERE id = ?`, callID)
	return scanCallRecord(row)
}

func (s *SQLiteStore) GetCallByProviderSID(ctx context.Context, providerID, providerSID string) (CallRecord, error) {
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `
		SELECT id, owner_id, direction, transport, provider_id, provider_call_sid, session_id,
		       callee_name, callee_number_e164, brief_json, brief_sha256, approval_grant_id,
		       effect_intent_id, state, disclosure_played_at, recording_mode, recording_consent_given,
		       recording_blob_ref, started_at, answered_at, ended_at, duration_seconds, cost_micros,
		       termination_reason, summary_text, followups_json, created_at, updated_at
		FROM telephony_call
		WHERE provider_id = ? AND provider_call_sid = ?`, providerID, providerSID)
	return scanCallRecord(row)
}

func (s *SQLiteStore) ListCalls(ctx context.Context, ownerID string, limit int) ([]CallRecord, error) {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	if limit <= 0 {
		limit = 25
	}
	if limit > 200 {
		limit = 200
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT id, owner_id, direction, transport, provider_id, provider_call_sid, session_id,
		       callee_name, callee_number_e164, brief_json, brief_sha256, approval_grant_id,
		       effect_intent_id, state, disclosure_played_at, recording_mode, recording_consent_given,
		       recording_blob_ref, started_at, answered_at, ended_at, duration_seconds, cost_micros,
		       termination_reason, summary_text, followups_json, created_at, updated_at
		FROM telephony_call
		WHERE owner_id = ?
		ORDER BY created_at DESC
		LIMIT ?`, ownerID, limit)
	if err != nil {
		return nil, classifyStoreErr("list telephony calls", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]CallRecord, 0, min(limit, 32))
	for rows.Next() {
		rec, serr := scanCallRecord(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStoreErr("iterate telephony calls", err)
	}
	return out, nil
}

func (s *SQLiteStore) LastOwnerCallAt(ctx context.Context, ownerID string) (time.Time, bool, error) {
	conn := sqlite.Conn(ctx, s.db)
	var createdRaw string
	err := conn.QueryRowContext(ctx, `
		SELECT created_at
		FROM telephony_call
		WHERE owner_id = ? AND direction = ?
		ORDER BY created_at DESC
		LIMIT 1`, ownerID, string(platformtelephony.DirectionToOwner)).Scan(&createdRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, classifyStoreErr("read last owner call", err)
	}
	ts, err := time.Parse(time.RFC3339Nano, createdRaw)
	if err != nil {
		return time.Time{}, false, classifyStoreErr("parse last owner call timestamp", err)
	}
	return ts.UTC(), true, nil
}

func (s *SQLiteStore) AppendTranscriptTurn(ctx context.Context, turnRec *TranscriptTurn) error {
	if turnRec == nil || strings.TrimSpace(turnRec.ID) == "" || strings.TrimSpace(turnRec.CallID) == "" {
		return errorf(ErrorCodeInvalidArgument, "transcript turn id and call_id are required")
	}
	if turnRec.OccurredAt.IsZero() {
		turnRec.OccurredAt = s.now().UTC()
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		INSERT INTO telephony_transcript_turn (id, call_id, seq, speaker, text, tainted, occurred_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		turnRec.ID,
		turnRec.CallID,
		turnRec.Seq,
		string(turnRec.Speaker),
		turnRec.Text,
		boolToInt(turnRec.Tainted),
		turnRec.OccurredAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return classifyStoreErr("append transcript turn", err)
	}
	return nil
}

func (s *SQLiteStore) ListTranscript(ctx context.Context, callID string) ([]TranscriptTurn, error) {
	callID = strings.TrimSpace(callID)
	if callID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "call_id must not be empty")
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT id, call_id, seq, speaker, text, tainted, occurred_at
		FROM telephony_transcript_turn
		WHERE call_id = ?
		ORDER BY seq ASC`, callID)
	if err != nil {
		return nil, classifyStoreErr("list telephony transcript", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]TranscriptTurn, 0, 16)
	for rows.Next() {
		var (
			t          TranscriptTurn
			speaker    string
			taintedInt int
			occRaw     string
		)
		if err := rows.Scan(&t.ID, &t.CallID, &t.Seq, &speaker, &t.Text, &taintedInt, &occRaw); err != nil {
			return nil, classifyStoreErr("scan telephony transcript", err)
		}
		t.Speaker = SpeakerRole(speaker)
		t.Tainted = taintedInt == 1
		if ts, perr := time.Parse(time.RFC3339Nano, occRaw); perr == nil {
			t.OccurredAt = ts.UTC()
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStoreErr("iterate telephony transcript", err)
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanCallRecord(row rowScanner) (CallRecord, error) {
	var (
		rec           CallRecord
		direction     string
		transport     string
		state         string
		recordingMode string
		consentInt    int
		createdAtRaw  string
		updatedAtRaw  string
	)
	err := row.Scan(
		&rec.ID,
		&rec.OwnerID,
		&direction,
		&transport,
		&rec.ProviderID,
		&rec.ProviderCallSID,
		&rec.SessionID,
		&rec.CalleeName,
		&rec.CalleeNumberE164,
		&rec.BriefJSON,
		&rec.BriefSHA256,
		&rec.ApprovalGrantID,
		&rec.EffectIntentID,
		&state,
		&rec.DisclosurePlayedAt,
		&recordingMode,
		&consentInt,
		&rec.RecordingBlobRef,
		&rec.StartedAt,
		&rec.AnsweredAt,
		&rec.EndedAt,
		&rec.DurationSeconds,
		&rec.CostMicros,
		&rec.TerminationReason,
		&rec.SummaryText,
		&rec.FollowUpsJSON,
		&createdAtRaw,
		&updatedAtRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return CallRecord{}, errorf(ErrorCodeNotFound, "telephony call not found")
	}
	if err != nil {
		return CallRecord{}, classifyStoreErr("scan telephony call", err)
	}
	rec.Direction = platformtelephony.CallDirection(direction)
	rec.Transport = TransportKind(transport)
	rec.State = CallState(state)
	rec.RecordingMode = RecordingMode(recordingMode)
	rec.RecordingConsentGiven = consentInt == 1
	if ts, perr := time.Parse(time.RFC3339Nano, createdAtRaw); perr == nil {
		rec.CreatedAt = ts.UTC()
	}
	if ts, perr := time.Parse(time.RFC3339Nano, updatedAtRaw); perr == nil {
		rec.UpdatedAt = ts.UTC()
	}
	return rec, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func classifyStoreErr(op string, err error) error {
	classified := sqlite.Classify(err)
	if fault.HasCode(classified, sqlite.ErrorCodeConstraint) {
		return codedError(ErrorCodeInvalidArgument, fmt.Sprintf("telephony: %s constraint violation", op), classified)
	}
	return codedError(ErrorCodeStorage, "telephony: "+op, classified)
}
