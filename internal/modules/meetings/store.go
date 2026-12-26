package meetings

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const meetingSelectCols = `
	id, owner_id, agent_id, project_id, title, status, capture_mode,
	device_id, listener_device_id, listener_kind, bot_adapter_id, meeting_url_redacted,
	calendar_provider, calendar_event_ref, series_key, agenda, attendees_json,
	confidential, retain_audio, jurisdiction_mode, participants_notified,
	all_party_confirmed, disclosure_method, disclosure_text, disclosure_locale,
	egress_providers_json, consent_attested_by, consent_attested_at,
	late_joiner_reconfirmed_at, cost_micros, deadline_at, extension_count,
	paused_at, paused_until, pause_reason, last_chunk_seq, last_audio_at, gaps_json,
	stop_reason, tainted, started_at, ended_at, expires_at, expiry_notified_at,
	created_at, updated_at`

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "meetings store requires database")
	}
	return &Store{db: db}, nil
}

func newID(prefix string) string {
	return prefix + "_" + rand.Text()
}

func formatUTCNano(t time.Time) string {
	return t.UTC().Format(utcNanoLayout)
}

func formatNullableUTCNano(t *time.Time) sql.NullString {
	if t == nil || t.IsZero() {
		return sql.NullString{}
	}
	return sql.NullString{String: formatUTCNano(*t), Valid: true}
}

func parseUTCNano(raw string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
}

func parseNullableUTCNano(ns sql.NullString) *time.Time {
	if !ns.Valid || strings.TrimSpace(ns.String) == "" {
		return nil
	}
	ts, err := parseUTCNano(ns.String)
	if err != nil {
		return nil
	}
	return &ts
}

func classifyDBErr(detail string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return wrapError(ErrorCodeNotFound, detail, err)
	}
	classified := sqlite.Classify(err)
	if fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) || fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey) {
		return wrapError(ErrorCodeConflict, detail, classified)
	}
	if fault.HasCode(classified, sqlite.ErrorCodeConstraintCheck) || fault.HasCode(classified, sqlite.ErrorCodeConstraintNotNull) || fault.HasCode(classified, sqlite.ErrorCodeConstraintForeignKey) {
		return wrapError(ErrorCodeInvalidArgument, detail, classified)
	}
	return wrapError(ErrorCodeStorageFailed, detail, classified)
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *Store) CreateMeeting(ctx context.Context, m *Meeting) error {
	if m == nil {
		return newErr(ErrorCodeInvalidArgument, "meeting must not be nil")
	}
	attendees := m.Attendees
	if attendees == nil {
		attendees = []Attendee{}
	}
	attendeesJSON, err := json.Marshal(attendees)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "marshal attendees", err)
	}
	egressProviders := m.EgressProviders
	if egressProviders == nil {
		egressProviders = []EgressProviderInfo{}
	}
	egressJSON, err := json.Marshal(egressProviders)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "marshal egress providers", err)
	}
	gaps := m.Gaps
	if gaps == nil {
		gaps = []MeetingGap{}
	}
	gapsJSON, err := json.Marshal(gaps)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "marshal gaps", err)
	}
	deadlineRaw := ""
	if m.DeadlineAt != nil && !m.DeadlineAt.IsZero() {
		deadlineRaw = formatUTCNano(*m.DeadlineAt)
	}
	disclosureLocale := strings.TrimSpace(m.DisclosureLocale)
	if disclosureLocale == "" {
		disclosureLocale = "en"
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err = conn.ExecContext(ctx, `
		INSERT INTO meeting (
			id, owner_id, agent_id, project_id, title, status, capture_mode,
			device_id, listener_device_id, listener_kind, bot_adapter_id, meeting_url_redacted,
			calendar_provider, calendar_event_ref, series_key, agenda, attendees_json,
			confidential, retain_audio, jurisdiction_mode, participants_notified,
			all_party_confirmed, disclosure_method, disclosure_text, disclosure_locale,
			egress_providers_json, consent_attested_by, consent_attested_at,
			late_joiner_reconfirmed_at, cost_micros, deadline_at, extension_count,
			paused_at, paused_until, pause_reason, last_chunk_seq, last_audio_at, gaps_json,
			stop_reason, tainted, started_at, ended_at, expires_at, expiry_notified_at,
			created_at, updated_at
		) VALUES (
			?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?, ?,
			?, ?, ?, ?,
			?, ?, ?,
			?, ?, ?, ?,
			?, ?, ?, ?, ?, ?,
			?, 1, ?, ?, ?, ?,
			?, ?
		)`,
		m.ID, m.OwnerID, m.AgentID, m.ProjectID, m.Title, string(m.Status), string(m.CaptureMode),
		m.DeviceID, m.ListenerDeviceID, m.ListenerKind, m.BotAdapterID, m.MeetingURLRedacted,
		m.CalendarProvider, m.CalendarEventRef, m.SeriesKey, m.Agenda, string(attendeesJSON),
		boolToInt(m.Confidential), boolToInt(m.RetainAudio), m.Consent.JurisdictionMode, boolToInt(m.Consent.ParticipantsNotified),
		boolToInt(m.Consent.AllPartyConfirmed), m.Consent.DisclosureMethod, m.DisclosureText, disclosureLocale,
		string(egressJSON), m.Consent.AttestedBy, formatUTCNano(m.Consent.AttestedAt),
		formatNullableUTCNano(m.LateJoinerReconfirmedAt), m.CostMicros, deadlineRaw, m.ExtensionCount,
		formatNullableUTCNano(m.PausedAt), formatNullableUTCNano(m.PausedUntil), m.PauseReason, m.LastChunkSeq, formatNullableUTCNano(m.LastAudioAt), string(gapsJSON),
		m.StopReason, formatUTCNano(m.StartedAt), formatNullableUTCNano(m.EndedAt), formatUTCNano(m.ExpiresAt), formatNullableUTCNano(m.ExpiryNotifiedAt),
		formatUTCNano(m.CreatedAt), formatUTCNano(m.UpdatedAt),
	)
	return classifyDBErr("insert meeting", err)
}

func (s *Store) GetMeeting(ctx context.Context, ownerID, meetingID string) (Meeting, error) {
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `SELECT `+meetingSelectCols+` FROM meeting WHERE id = ? AND owner_id = ?`, meetingID, ownerID)
	return scanMeeting(row)
}

func (s *Store) GetMeetingByID(ctx context.Context, meetingID string) (Meeting, error) {
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `SELECT `+meetingSelectCols+` FROM meeting WHERE id = ?`, meetingID)
	return scanMeeting(row)
}

func (s *Store) ListMeetings(ctx context.Context, ownerID string, limit int) ([]Meeting, error) {
	return s.ListMeetingsFiltered(ctx, ownerID, limit, "", "")
}

func (s *Store) ListMeetingsFiltered(ctx context.Context, ownerID string, limit int, projectID, query string) ([]Meeting, error) {
	if limit < 0 {
		return nil, newErr(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	projectID = strings.TrimSpace(projectID)
	q := strings.TrimSpace(query)
	ftsQ := sanitizeFTSQuery(q)

	conn := sqlite.Conn(ctx, s.db)
	var sqlText strings.Builder
	args := make([]any, 0, 5)
	sqlText.WriteString(`SELECT ` + meetingSelectCols + ` FROM meeting WHERE owner_id = ?`)
	args = append(args, ownerID)
	if projectID != "" {
		sqlText.WriteString(` AND project_id = ?`)
		args = append(args, projectID)
	}
	if q != "" {
		likePattern := "%" + strings.ToLower(q) + "%"
		if ftsQ != "" {
			sqlText.WriteString(` AND (lower(title) LIKE ? OR id IN (SELECT seg.meeting_id FROM meeting_segment_fts fts JOIN meeting_segment seg ON seg.rowid = fts.rowid WHERE meeting_segment_fts MATCH ?))`)
			args = append(args, likePattern, ftsQ)
		} else {
			sqlText.WriteString(` AND lower(title) LIKE ?`)
			args = append(args, likePattern)
		}
	}
	sqlText.WriteString(` ORDER BY started_at DESC, id DESC LIMIT ?`)
	args = append(args, limit)

	rows, err := conn.QueryContext(ctx, sqlText.String(), args...)
	if err != nil {
		return nil, classifyDBErr("list meetings", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Meeting, 0)
	for rows.Next() {
		m, err := scanMeeting(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate meetings", err)
	}
	return out, nil
}

func (s *Store) ListMeetingsByStatuses(ctx context.Context, statuses ...MeetingStatus) ([]Meeting, error) {
	if len(statuses) == 0 {
		return []Meeting{}, nil
	}
	placeholders := make([]string, len(statuses))
	args := make([]any, len(statuses))
	for i, st := range statuses {
		placeholders[i] = "?"
		args[i] = string(st)
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `SELECT `+meetingSelectCols+` FROM meeting WHERE status IN (`+strings.Join(placeholders, ",")+`) ORDER BY started_at ASC`, args...)
	if err != nil {
		return nil, classifyDBErr("list meetings by statuses", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Meeting, 0)
	for rows.Next() {
		m, err := scanMeeting(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate meetings by statuses", err)
	}
	return out, nil
}

func (s *Store) UpdateMeetingStatus(ctx context.Context, ownerID, meetingID string, status MeetingStatus, stopReason string, endedAt *time.Time, updatedAt time.Time) error {
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
		UPDATE meeting
		SET status = ?, stop_reason = ?, ended_at = COALESCE(?, ended_at), updated_at = ?
		WHERE id = ? AND owner_id = ?`,
		string(status), stopReason, formatNullableUTCNano(endedAt), formatUTCNano(updatedAt), meetingID, ownerID,
	)
	if err != nil {
		return classifyDBErr("update meeting status", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return classifyDBErr("meeting status rows affected", err)
	}
	if n == 0 {
		return newErr(ErrorCodeNotFound, "meeting not found")
	}
	return nil
}

func (s *Store) UpdateMeetingFields(ctx context.Context, ownerID, meetingID, title, projectID string, expiresAt time.Time, clearExpiryNotified bool, updatedAt time.Time) error {
	conn := sqlite.Conn(ctx, s.db)
	var query string
	if clearExpiryNotified {
		query = `
			UPDATE meeting
			SET title = ?, project_id = ?, expires_at = ?, expiry_notified_at = NULL, updated_at = ?
			WHERE id = ? AND owner_id = ?`
	} else {
		query = `
			UPDATE meeting
			SET title = ?, project_id = ?, expires_at = ?, updated_at = ?
			WHERE id = ? AND owner_id = ?`
	}
	res, err := conn.ExecContext(ctx, query, title, projectID, formatUTCNano(expiresAt), formatUTCNano(updatedAt), meetingID, ownerID)
	if err != nil {
		return classifyDBErr("update meeting fields", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return classifyDBErr("update meeting rows affected", err)
	}
	if n == 0 {
		return newErr(ErrorCodeNotFound, "meeting not found")
	}
	return nil
}

func (s *Store) UpdatePauseState(ctx context.Context, ownerID, meetingID string, status MeetingStatus, pauseReason string, pausedAt, lateJoinerReconfirmedAt *time.Time, updatedAt time.Time) error {
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
		UPDATE meeting
		SET status = ?,
		    pause_reason = ?,
		    paused_at = ?,
		    late_joiner_reconfirmed_at = COALESCE(?, late_joiner_reconfirmed_at),
		    updated_at = ?
		WHERE id = ? AND owner_id = ?`,
		string(status),
		pauseReason,
		formatNullableUTCNano(pausedAt),
		formatNullableUTCNano(lateJoinerReconfirmedAt),
		formatUTCNano(updatedAt),
		meetingID, ownerID,
	)
	if err != nil {
		return classifyDBErr("update meeting pause state", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return classifyDBErr("pause state rows affected", err)
	}
	if n == 0 {
		return newErr(ErrorCodeNotFound, "meeting not found")
	}
	return nil
}

func (s *Store) UpdateExtension(ctx context.Context, ownerID, meetingID string, deadlineAt time.Time, extensionCount int, updatedAt time.Time) error {
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
		UPDATE meeting
		SET deadline_at = ?, extension_count = ?, updated_at = ?
		WHERE id = ? AND owner_id = ?`,
		formatUTCNano(deadlineAt), extensionCount, formatUTCNano(updatedAt), meetingID, ownerID,
	)
	if err != nil {
		return classifyDBErr("update meeting extension", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return classifyDBErr("extension rows affected", err)
	}
	if n == 0 {
		return newErr(ErrorCodeNotFound, "meeting not found")
	}
	return nil
}

func (s *Store) UpdateCaptureProgress(ctx context.Context, ownerID, meetingID string, lastChunkSeq int64, lastAudioAt time.Time, costMicros int64, updatedAt time.Time) error {
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
		UPDATE meeting
		SET last_chunk_seq = MAX(last_chunk_seq, ?),
		    last_audio_at = ?,
		    cost_micros = ?,
		    updated_at = ?
		WHERE id = ? AND owner_id = ?`,
		lastChunkSeq, formatUTCNano(lastAudioAt), max(costMicros, int64(0)), formatUTCNano(updatedAt), meetingID, ownerID,
	)
	if err != nil {
		return classifyDBErr("update capture progress", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return classifyDBErr("capture progress rows affected", err)
	}
	if n == 0 {
		return newErr(ErrorCodeNotFound, "meeting not found")
	}
	return nil
}

func (s *Store) UpdateCostMicros(ctx context.Context, ownerID, meetingID string, costMicros int64, updatedAt time.Time) error {
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		UPDATE meeting
		SET cost_micros = ?, updated_at = ?
		WHERE id = ? AND owner_id = ?`,
		max(costMicros, int64(0)), formatUTCNano(updatedAt), meetingID, ownerID,
	)
	return classifyDBErr("update meeting cost", err)
}

func (s *Store) AppendGap(ctx context.Context, ownerID, meetingID string, gap MeetingGap, updatedAt time.Time) ([]MeetingGap, error) {
	var updatedGaps []MeetingGap
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var gapsRaw string
		if err := conn.QueryRowContext(txCtx, `SELECT gaps_json FROM meeting WHERE id = ? AND owner_id = ?`, meetingID, ownerID).Scan(&gapsRaw); err != nil {
			return classifyDBErr("read meeting gaps", err)
		}
		gaps := make([]MeetingGap, 0, 1)
		if err := json.Unmarshal([]byte(gapsRaw), &gaps); err != nil {
			return wrapError(ErrorCodeStorageFailed, "unmarshal gaps", err)
		}
		gaps = append(gaps, gap)
		encoded, err := json.Marshal(gaps)
		if err != nil {
			return wrapError(ErrorCodeInvalidArgument, "marshal gaps", err)
		}
		if _, err := conn.ExecContext(txCtx, `UPDATE meeting SET gaps_json = ?, updated_at = ? WHERE id = ? AND owner_id = ?`, string(encoded), formatUTCNano(updatedAt), meetingID, ownerID); err != nil {
			return classifyDBErr("update meeting gaps", err)
		}
		updatedGaps = gaps
		return nil
	})
	return updatedGaps, err
}

func (s *Store) UpsertSpeaker(ctx context.Context, sp *Speaker) error {
	if sp == nil {
		return newErr(ErrorCodeInvalidArgument, "speaker must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		INSERT INTO meeting_speaker (meeting_id, speaker_label, display_name, is_owner, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(meeting_id, speaker_label) DO UPDATE SET
			display_name = CASE WHEN meeting_speaker.display_name <> '' THEN meeting_speaker.display_name ELSE excluded.display_name END,
			is_owner = CASE WHEN excluded.is_owner = 1 THEN 1 ELSE meeting_speaker.is_owner END,
			updated_at = excluded.updated_at`,
		sp.MeetingID, sp.SpeakerLabel, sp.DisplayName, boolToInt(sp.IsOwner), formatUTCNano(sp.UpdatedAt),
	)
	return classifyDBErr("upsert speaker", err)
}

func (s *Store) RenameSpeaker(ctx context.Context, ownerID, meetingID, speakerLabel, displayName string, isOwner *bool, now time.Time) (Speaker, error) {
	if _, err := s.GetMeeting(ctx, ownerID, meetingID); err != nil {
		return Speaker{}, err
	}
	conn := sqlite.Conn(ctx, s.db)
	if isOwner != nil {
		_, err := conn.ExecContext(ctx, `
			INSERT INTO meeting_speaker (meeting_id, speaker_label, display_name, is_owner, updated_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(meeting_id, speaker_label) DO UPDATE SET
				display_name = excluded.display_name,
				is_owner = excluded.is_owner,
				updated_at = excluded.updated_at`,
			meetingID, speakerLabel, displayName, boolToInt(*isOwner), formatUTCNano(now),
		)
		if err != nil {
			return Speaker{}, classifyDBErr("rename speaker", err)
		}
	} else {
		_, err := conn.ExecContext(ctx, `
			INSERT INTO meeting_speaker (meeting_id, speaker_label, display_name, is_owner, updated_at)
			VALUES (?, ?, ?, 0, ?)
			ON CONFLICT(meeting_id, speaker_label) DO UPDATE SET
				display_name = excluded.display_name,
				updated_at = excluded.updated_at`,
			meetingID, speakerLabel, displayName, formatUTCNano(now),
		)
		if err != nil {
			return Speaker{}, classifyDBErr("rename speaker", err)
		}
	}
	var sp Speaker
	var isOwnerInt int
	var updatedRaw string
	err := conn.QueryRowContext(ctx, `
		SELECT meeting_id, speaker_label, display_name, is_owner, updated_at
		FROM meeting_speaker
		WHERE meeting_id = ? AND speaker_label = ?`,
		meetingID, speakerLabel,
	).Scan(&sp.MeetingID, &sp.SpeakerLabel, &sp.DisplayName, &isOwnerInt, &updatedRaw)
	if err != nil {
		return Speaker{}, classifyDBErr("read renamed speaker", err)
	}
	sp.IsOwner = isOwnerInt == 1
	sp.UpdatedAt, _ = parseUTCNano(updatedRaw)
	return sp, nil
}

func (s *Store) ListSpeakers(ctx context.Context, meetingID string) ([]Speaker, error) {
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT meeting_id, speaker_label, display_name, is_owner, updated_at
		FROM meeting_speaker
		WHERE meeting_id = ?
		ORDER BY is_owner DESC, speaker_label ASC`,
		meetingID,
	)
	if err != nil {
		return nil, classifyDBErr("list speakers", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Speaker, 0)
	for rows.Next() {
		var sp Speaker
		var isOwner int
		var updatedRaw string
		if err := rows.Scan(&sp.MeetingID, &sp.SpeakerLabel, &sp.DisplayName, &isOwner, &updatedRaw); err != nil {
			return nil, classifyDBErr("scan speaker", err)
		}
		sp.IsOwner = isOwner == 1
		sp.UpdatedAt, _ = parseUTCNano(updatedRaw)
		out = append(out, sp)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate speakers", err)
	}
	return out, nil
}

func (s *Store) InsertSegment(ctx context.Context, seg *TranscriptSegment) error {
	if seg == nil {
		return newErr(ErrorCodeInvalidArgument, "segment must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		INSERT INTO meeting_segment (
			id, meeting_id, seq, speaker_label, start_ms, end_ms,
			text, confidence, unclear, stt_provider, egress_zone, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		seg.ID, seg.MeetingID, seg.Seq, seg.SpeakerLabel, seg.StartMS, seg.EndMS,
		seg.Text, seg.Confidence, boolToInt(seg.Unclear), seg.STTProvider, seg.EgressZone, formatUTCNano(seg.CreatedAt),
	)
	return classifyDBErr("insert segment", err)
}

func (s *Store) InsertNextSegment(ctx context.Context, seg *TranscriptSegment) error {
	if seg == nil {
		return newErr(ErrorCodeInvalidArgument, "segment must not be nil")
	}
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		nextSeq, err := s.NextSegmentSeq(txCtx, seg.MeetingID)
		if err != nil {
			return err
		}
		seg.Seq = nextSeq
		return s.InsertSegment(txCtx, seg)
	})
}

func (s *Store) NextSegmentSeq(ctx context.Context, meetingID string) (int64, error) {
	conn := sqlite.Conn(ctx, s.db)
	var maxSeq int64
	err := conn.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(seq), 0) FROM meeting_segment WHERE meeting_id = ?`,
		meetingID,
	).Scan(&maxSeq)
	if err != nil {
		return 0, classifyDBErr("next segment seq", err)
	}
	return maxSeq + 1, nil
}

func (s *Store) ListSegments(ctx context.Context, ownerID, meetingID string, fromSeq int64, limit int) ([]TranscriptSegment, error) {
	if fromSeq < 0 {
		return nil, newErr(ErrorCodeInvalidArgument, "from_seq must not be negative")
	}
	if limit < 0 {
		return nil, newErr(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	if _, err := s.GetMeeting(ctx, ownerID, meetingID); err != nil {
		return nil, err
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT id, meeting_id, seq, speaker_label, start_ms, end_ms,
		       text, confidence, unclear, stt_provider, egress_zone, created_at
		FROM meeting_segment
		WHERE meeting_id = ? AND seq >= ?
		ORDER BY seq ASC
		LIMIT ?`,
		meetingID, fromSeq, limit,
	)
	if err != nil {
		return nil, classifyDBErr("list segments", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]TranscriptSegment, 0)
	for rows.Next() {
		var seg TranscriptSegment
		var unclear int
		var createdRaw string
		if err := rows.Scan(
			&seg.ID, &seg.MeetingID, &seg.Seq, &seg.SpeakerLabel, &seg.StartMS, &seg.EndMS,
			&seg.Text, &seg.Confidence, &unclear, &seg.STTProvider, &seg.EgressZone, &createdRaw,
		); err != nil {
			return nil, classifyDBErr("scan segment", err)
		}
		seg.Unclear = unclear == 1
		seg.CreatedAt, _ = parseUTCNano(createdRaw)
		out = append(out, seg)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate segments", err)
	}
	return out, nil
}

func (s *Store) SearchSegments(ctx context.Context, ownerID, query string, limit int) ([]SearchHit, error) {
	if limit < 0 {
		return nil, newErr(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	q := sanitizeFTSQuery(query)
	if q == "" {
		return []SearchHit{}, nil
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT m.id, m.title, seg.id, seg.seq, seg.speaker_label, seg.start_ms, seg.end_ms, seg.text, seg.unclear
		FROM meeting_segment_fts fts
		JOIN meeting_segment seg ON seg.rowid = fts.rowid
		JOIN meeting m ON m.id = seg.meeting_id
		WHERE m.owner_id = ? AND meeting_segment_fts MATCH ?
		ORDER BY bm25(meeting_segment_fts), m.started_at DESC, seg.seq ASC
		LIMIT ?`,
		ownerID, q, limit,
	)
	if err != nil {
		return nil, classifyDBErr("search segments", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]SearchHit, 0)
	for rows.Next() {
		var hit SearchHit
		var unclear int
		if err := rows.Scan(
			&hit.MeetingID, &hit.MeetingTitle, &hit.SegmentID, &hit.Seq,
			&hit.SpeakerLabel, &hit.StartMS, &hit.EndMS, &hit.Text, &unclear,
		); err != nil {
			return nil, classifyDBErr("scan search hit", err)
		}
		hit.Unclear = unclear == 1
		out = append(out, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate search hits", err)
	}
	return out, nil
}

func sanitizeFTSQuery(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return ""
	}
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		cleaned := strings.ReplaceAll(f, `"`, "")
		cleaned = strings.TrimSpace(cleaned)
		if cleaned != "" {
			parts = append(parts, `"`+cleaned+`"`)
		}
	}
	return strings.Join(parts, " ")
}

func (s *Store) UpsertNote(ctx context.Context, note *MeetingNote) error {
	if note == nil {
		return newErr(ErrorCodeInvalidArgument, "note must not be nil")
	}
	decisions := note.Decisions
	if decisions == nil {
		decisions = []DecisionItem{}
	}
	openQ := note.OpenQuestions
	if openQ == nil {
		openQ = []OpenQuestion{}
	}
	actions := note.ActionItems
	if actions == nil {
		actions = []ActionItem{}
	}
	unclear := note.UnclearPassages
	if unclear == nil {
		unclear = []UnclearPassage{}
	}
	decisionsJSON, err := json.Marshal(decisions)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "marshal decisions", err)
	}
	openQJSON, err := json.Marshal(openQ)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "marshal open_questions", err)
	}
	actionsJSON, err := json.Marshal(actions)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "marshal action_items", err)
	}
	unclearJSON, err := json.Marshal(unclear)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "marshal unclear_passages", err)
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err = conn.ExecContext(ctx, `
		INSERT INTO meeting_note (
			meeting_id, rolling_notes_md, executive_summary,
			decisions_json, open_questions_json, action_items_json,
			unclear_passages_json, synthesis_model, synthesized_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(meeting_id) DO UPDATE SET
			rolling_notes_md = excluded.rolling_notes_md,
			executive_summary = excluded.executive_summary,
			decisions_json = excluded.decisions_json,
			open_questions_json = excluded.open_questions_json,
			action_items_json = excluded.action_items_json,
			unclear_passages_json = excluded.unclear_passages_json,
			synthesis_model = excluded.synthesis_model,
			synthesized_at = excluded.synthesized_at,
			updated_at = excluded.updated_at`,
		note.MeetingID, note.RollingNotesMD, note.ExecutiveSummary,
		string(decisionsJSON), string(openQJSON), string(actionsJSON),
		string(unclearJSON), note.SynthesisModel, formatNullableUTCNano(note.SynthesizedAt), formatUTCNano(note.UpdatedAt),
	)
	return classifyDBErr("upsert meeting note", err)
}

func (s *Store) GetNote(ctx context.Context, meetingID string) (*MeetingNote, bool, error) {
	conn := sqlite.Conn(ctx, s.db)
	var note MeetingNote
	var decisionsRaw, openQRaw, actionsRaw, unclearRaw string
	var synthAt sql.NullString
	var updatedRaw string
	err := conn.QueryRowContext(ctx, `
		SELECT meeting_id, rolling_notes_md, executive_summary,
		       decisions_json, open_questions_json, action_items_json,
		       unclear_passages_json, synthesis_model, synthesized_at, updated_at
		FROM meeting_note
		WHERE meeting_id = ?`,
		meetingID,
	).Scan(
		&note.MeetingID, &note.RollingNotesMD, &note.ExecutiveSummary,
		&decisionsRaw, &openQRaw, &actionsRaw,
		&unclearRaw, &note.SynthesisModel, &synthAt, &updatedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, classifyDBErr("get meeting note", err)
	}
	if err := json.Unmarshal([]byte(decisionsRaw), &note.Decisions); err != nil {
		return nil, false, wrapError(ErrorCodeStorageFailed, "unmarshal decisions", err)
	}
	if err := json.Unmarshal([]byte(openQRaw), &note.OpenQuestions); err != nil {
		return nil, false, wrapError(ErrorCodeStorageFailed, "unmarshal open_questions", err)
	}
	if err := json.Unmarshal([]byte(actionsRaw), &note.ActionItems); err != nil {
		return nil, false, wrapError(ErrorCodeStorageFailed, "unmarshal action_items", err)
	}
	if err := json.Unmarshal([]byte(unclearRaw), &note.UnclearPassages); err != nil {
		return nil, false, wrapError(ErrorCodeStorageFailed, "unmarshal unclear_passages", err)
	}
	note.SynthesizedAt = parseNullableUTCNano(synthAt)
	note.UpdatedAt, _ = parseUTCNano(updatedRaw)
	return &note, true, nil
}

func (s *Store) InsertNoteItem(ctx context.Context, item *MeetingNoteItem) error {
	if item == nil {
		return newErr(ErrorCodeInvalidArgument, "note item must not be nil")
	}
	if !ValidNoteItemKind(item.Kind) {
		return errorf(ErrorCodeInvalidArgument, "invalid note item kind %q", item.Kind)
	}
	if strings.TrimSpace(item.Text) == "" {
		return newErr(ErrorCodeInvalidArgument, "note item text must not be empty")
	}
	if item.Revision < 1 {
		item.Revision = 1
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		INSERT INTO meeting_note_item (
			id, meeting_id, kind, text, owner_label, due_date,
			segment_seq, timestamp_ms, uncertain, by_owner, deleted,
			revision, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.ID, item.MeetingID, string(item.Kind), strings.TrimSpace(item.Text),
		strings.TrimSpace(item.OwnerLabel), strings.TrimSpace(item.DueDate),
		max(item.SegmentSeq, int64(0)), max(item.TimestampMS, int64(0)),
		boolToInt(item.Uncertain), boolToInt(item.ByOwner), boolToInt(item.Deleted),
		item.Revision, formatUTCNano(item.UpdatedAt),
	)
	return classifyDBErr("insert note item", err)
}

func (s *Store) ListNoteItems(ctx context.Context, meetingID string, includeDeleted bool) ([]MeetingNoteItem, error) {
	conn := sqlite.Conn(ctx, s.db)
	query := `
		SELECT id, meeting_id, kind, text, owner_label, due_date,
		       segment_seq, timestamp_ms, uncertain, by_owner, deleted,
		       revision, updated_at
		FROM meeting_note_item
		WHERE meeting_id = ?`
	if !includeDeleted {
		query += ` AND deleted = 0`
	}
	query += ` ORDER BY timestamp_ms ASC, updated_at ASC, id ASC`
	rows, err := conn.QueryContext(ctx, query, meetingID)
	if err != nil {
		return nil, classifyDBErr("list note items", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]MeetingNoteItem, 0)
	for rows.Next() {
		item, err := scanNoteItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate note items", err)
	}
	return out, nil
}

func (s *Store) UpdateNoteItem(ctx context.Context, ownerID, meetingID, itemID string, req *UpdateNoteItemRequest, now time.Time) (MeetingNoteItem, error) {
	if req == nil {
		return MeetingNoteItem{}, newErr(ErrorCodeInvalidArgument, "update note item request is required")
	}
	if req.ExpectedRevision < 1 {
		return MeetingNoteItem{}, newErr(ErrorCodeInvalidArgument, "expected_revision must be >= 1")
	}
	if _, err := s.GetMeeting(ctx, ownerID, meetingID); err != nil {
		return MeetingNoteItem{}, err
	}
	var updated MeetingNoteItem
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		cur, err := scanNoteItem(conn.QueryRowContext(txCtx, `
			SELECT id, meeting_id, kind, text, owner_label, due_date,
			       segment_seq, timestamp_ms, uncertain, by_owner, deleted,
			       revision, updated_at
			FROM meeting_note_item
			WHERE id = ? AND meeting_id = ?`, itemID, meetingID))
		if err != nil {
			return err
		}
		if cur.Deleted {
			return newErr(ErrorCodeNotFound, "note item not found")
		}
		if cur.Revision != req.ExpectedRevision {
			return newErr(ErrorCodeNoteRevisionConflict, "note item has been modified; reload and retry")
		}
		if req.Text != nil {
			trimmed := strings.TrimSpace(*req.Text)
			if trimmed == "" {
				return newErr(ErrorCodeInvalidArgument, "note item text must not be empty")
			}
			cur.Text = trimmed
		}
		if req.OwnerLabel != nil {
			cur.OwnerLabel = strings.TrimSpace(*req.OwnerLabel)
		}
		if req.DueDate != nil {
			cur.DueDate = strings.TrimSpace(*req.DueDate)
		}
		cur.ByOwner = true
		cur.Revision++
		cur.UpdatedAt = now
		res, err := conn.ExecContext(txCtx, `
			UPDATE meeting_note_item
			SET text = ?, owner_label = ?, due_date = ?, by_owner = 1, revision = ?, updated_at = ?
			WHERE id = ? AND meeting_id = ? AND revision = ? AND deleted = 0`,
			cur.Text, cur.OwnerLabel, cur.DueDate, cur.Revision, formatUTCNano(now),
			itemID, meetingID, req.ExpectedRevision,
		)
		if err != nil {
			return classifyDBErr("update note item", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return classifyDBErr("note item rows affected", err)
		}
		if n == 0 {
			return newErr(ErrorCodeNoteRevisionConflict, "note item has been modified; reload and retry")
		}
		updated = cur
		return nil
	})
	return updated, err
}

func (s *Store) SoftDeleteNoteItem(ctx context.Context, ownerID, meetingID, itemID string, now time.Time) error {
	if _, err := s.GetMeeting(ctx, ownerID, meetingID); err != nil {
		return err
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
		UPDATE meeting_note_item
		SET deleted = 1, by_owner = 1, revision = revision + 1, updated_at = ?
		WHERE id = ? AND meeting_id = ?`,
		formatUTCNano(now), itemID, meetingID,
	)
	if err != nil {
		return classifyDBErr("soft delete note item", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return classifyDBErr("soft delete note item rows affected", err)
	}
	if n == 0 {
		return newErr(ErrorCodeNotFound, "note item not found")
	}
	return nil
}

func (s *Store) ReplaceAISynthesizedNoteItems(ctx context.Context, meetingID string, aiItems []MeetingNoteItem, now time.Time) error {
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		existing, err := s.ListNoteItems(txCtx, meetingID, true)
		if err != nil {
			return err
		}
		protected := make(map[string]struct{})
		protectedSeqKind := make(map[string]struct{})
		for i := range existing {
			it := &existing[i]
			if !it.ByOwner && !it.Deleted {
				continue
			}
			key := string(it.Kind) + "|" + strings.ToLower(strings.TrimSpace(it.Text))
			protected[key] = struct{}{}
			if it.SegmentSeq > 0 {
				seqKey := string(it.Kind) + "|" + strconv.FormatInt(it.SegmentSeq, 10)
				protectedSeqKind[seqKey] = struct{}{}
			}
		}

		if _, err := conn.ExecContext(txCtx, `DELETE FROM meeting_note_item WHERE meeting_id = ? AND by_owner = 0 AND deleted = 0`, meetingID); err != nil {
			return classifyDBErr("delete stale ai note items", err)
		}

		for i := range aiItems {
			it := aiItems[i]
			it.MeetingID = meetingID
			it.ByOwner = false
			it.Deleted = false
			if it.ID == "" {
				it.ID = newID("mni")
			}
			if it.UpdatedAt.IsZero() {
				it.UpdatedAt = now
			}
			key := string(it.Kind) + "|" + strings.ToLower(strings.TrimSpace(it.Text))
			if _, skip := protected[key]; skip {
				continue
			}
			if it.SegmentSeq > 0 {
				seqKey := string(it.Kind) + "|" + strconv.FormatInt(it.SegmentSeq, 10)
				if _, skip := protectedSeqKind[seqKey]; skip {
					continue
				}
			}
			if err := s.InsertNoteItem(txCtx, &it); err != nil {
				return err
			}
		}
		return nil
	})
}

func scanNoteItem(s scanner) (MeetingNoteItem, error) {
	var item MeetingNoteItem
	var kindRaw, updatedRaw string
	var uncertain, byOwner, deleted int
	if err := s.Scan(
		&item.ID, &item.MeetingID, &kindRaw, &item.Text, &item.OwnerLabel, &item.DueDate,
		&item.SegmentSeq, &item.TimestampMS, &uncertain, &byOwner, &deleted,
		&item.Revision, &updatedRaw,
	); err != nil {
		return MeetingNoteItem{}, classifyDBErr("scan note item", err)
	}
	item.Kind = NoteItemKind(kindRaw)
	item.Uncertain = uncertain == 1
	item.ByOwner = byOwner == 1
	item.Deleted = deleted == 1
	item.UpdatedAt, _ = parseUTCNano(updatedRaw)
	return item, nil
}

func (s *Store) InsertIgnore(ctx context.Context, ig *MeetingIgnore) error {
	if ig == nil {
		return newErr(ErrorCodeInvalidArgument, "meeting ignore must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		INSERT INTO meeting_ignore (id, owner_id, scope, event_ref, series_key, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		ig.ID, ig.OwnerID, ig.Scope, strings.TrimSpace(ig.EventRef), strings.TrimSpace(ig.SeriesKey), formatUTCNano(ig.CreatedAt),
	)
	return classifyDBErr("insert meeting ignore", err)
}

func (s *Store) ListIgnores(ctx context.Context, ownerID string) ([]MeetingIgnore, error) {
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT id, owner_id, scope, event_ref, series_key, created_at
		FROM meeting_ignore
		WHERE owner_id = ?`,
		ownerID,
	)
	if err != nil {
		return nil, classifyDBErr("list meeting ignores", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]MeetingIgnore, 0)
	for rows.Next() {
		var ig MeetingIgnore
		var createdRaw string
		if err := rows.Scan(&ig.ID, &ig.OwnerID, &ig.Scope, &ig.EventRef, &ig.SeriesKey, &createdRaw); err != nil {
			return nil, classifyDBErr("scan meeting ignore", err)
		}
		ig.CreatedAt, _ = parseUTCNano(createdRaw)
		out = append(out, ig)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate meeting ignores", err)
	}
	return out, nil
}

func (s *Store) InsertMemoryLink(ctx context.Context, link *MeetingMemoryLink) error {
	if link == nil {
		return newErr(ErrorCodeInvalidArgument, "memory link must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err := conn.ExecContext(ctx, `
		INSERT OR IGNORE INTO meeting_memory_link (meeting_id, target_kind, target_id, created_at)
		VALUES (?, ?, ?, ?)`,
		link.MeetingID, link.TargetKind, strings.TrimSpace(link.TargetID), formatUTCNano(link.CreatedAt),
	)
	return classifyDBErr("insert memory link", err)
}

func (s *Store) ListMemoryLinks(ctx context.Context, meetingID string) ([]MeetingMemoryLink, error) {
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT meeting_id, target_kind, target_id, created_at
		FROM meeting_memory_link
		WHERE meeting_id = ?
		ORDER BY created_at ASC, target_kind ASC, target_id ASC`,
		meetingID,
	)
	if err != nil {
		return nil, classifyDBErr("list memory links", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]MeetingMemoryLink, 0)
	for rows.Next() {
		var l MeetingMemoryLink
		var createdRaw string
		if err := rows.Scan(&l.MeetingID, &l.TargetKind, &l.TargetID, &createdRaw); err != nil {
			return nil, classifyDBErr("scan memory link", err)
		}
		l.CreatedAt, _ = parseUTCNano(createdRaw)
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate memory links", err)
	}
	return out, nil
}

func (s *Store) InsertFollowUpDraft(ctx context.Context, draft *FollowUpDraft) error {
	if draft == nil {
		return newErr(ErrorCodeInvalidArgument, "draft must not be nil")
	}
	recipients := draft.Recipients
	if recipients == nil {
		recipients = []string{}
	}
	recJSON, err := json.Marshal(recipients)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "marshal recipients", err)
	}
	payload := draft.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	if !json.Valid(payload) {
		return newErr(ErrorCodeInvalidArgument, "draft payload must be valid JSON")
	}
	payloadHash := strings.TrimSpace(draft.PayloadSHA256)
	if payloadHash == "" {
		payloadHash = ComputeDraftPayloadSHA256(draft.Kind, draft.Title, recipients, payload)
		draft.PayloadSHA256 = payloadHash
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err = conn.ExecContext(ctx, `
		INSERT INTO meeting_followup_draft (
			id, meeting_id, kind, is_external_sink, status, title,
			recipients_json, payload_json, payload_sha256, approval_token_id, effect_intent_id,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		draft.ID, draft.MeetingID, string(draft.Kind), boolToInt(draft.IsExternalSink),
		string(draft.Status), draft.Title, string(recJSON), string(payload), payloadHash,
		draft.ApprovalTokenID, draft.EffectIntentID,
		formatUTCNano(draft.CreatedAt), formatUTCNano(draft.UpdatedAt),
	)
	return classifyDBErr("insert followup draft", err)
}

func (s *Store) GetFollowUpDraft(ctx context.Context, ownerID, meetingID, draftID string) (FollowUpDraft, error) {
	conn := sqlite.Conn(ctx, s.db)
	var d FollowUpDraft
	var kindRaw, statusRaw, recRaw, payloadRaw, createdRaw, updatedRaw string
	var isSink int
	err := conn.QueryRowContext(ctx, `
		SELECT d.id, d.meeting_id, d.kind, d.is_external_sink, d.status, d.title,
		       d.recipients_json, d.payload_json, d.payload_sha256, d.approval_token_id, d.effect_intent_id,
		       d.created_at, d.updated_at
		FROM meeting_followup_draft d
		JOIN meeting m ON m.id = d.meeting_id
		WHERE d.id = ? AND d.meeting_id = ? AND m.owner_id = ?`,
		draftID, meetingID, ownerID,
	).Scan(
		&d.ID, &d.MeetingID, &kindRaw, &isSink, &statusRaw, &d.Title,
		&recRaw, &payloadRaw, &d.PayloadSHA256, &d.ApprovalTokenID, &d.EffectIntentID,
		&createdRaw, &updatedRaw,
	)
	if err != nil {
		return FollowUpDraft{}, classifyDBErr("get followup draft", err)
	}
	d.Kind = FollowUpKind(kindRaw)
	d.IsExternalSink = isSink == 1
	d.Status = FollowUpStatus(statusRaw)
	d.Payload = json.RawMessage(payloadRaw)
	if err := json.Unmarshal([]byte(recRaw), &d.Recipients); err != nil {
		return FollowUpDraft{}, wrapError(ErrorCodeStorageFailed, "unmarshal draft recipients", err)
	}
	if d.PayloadSHA256 == "" {
		d.PayloadSHA256 = ComputeDraftPayloadSHA256(d.Kind, d.Title, d.Recipients, d.Payload)
	}
	d.CreatedAt, _ = parseUTCNano(createdRaw)
	d.UpdatedAt, _ = parseUTCNano(updatedRaw)
	return d, nil
}

func (s *Store) ListFollowUpDrafts(ctx context.Context, meetingID string) ([]FollowUpDraft, error) {
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT id, meeting_id, kind, is_external_sink, status, title,
		       recipients_json, payload_json, payload_sha256, approval_token_id, effect_intent_id,
		       created_at, updated_at
		FROM meeting_followup_draft
		WHERE meeting_id = ?
		ORDER BY created_at ASC, id ASC`,
		meetingID,
	)
	if err != nil {
		return nil, classifyDBErr("list followup drafts", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]FollowUpDraft, 0)
	for rows.Next() {
		var d FollowUpDraft
		var kindRaw, statusRaw, recRaw, payloadRaw, createdRaw, updatedRaw string
		var isSink int
		if err := rows.Scan(
			&d.ID, &d.MeetingID, &kindRaw, &isSink, &statusRaw, &d.Title,
			&recRaw, &payloadRaw, &d.PayloadSHA256, &d.ApprovalTokenID, &d.EffectIntentID,
			&createdRaw, &updatedRaw,
		); err != nil {
			return nil, classifyDBErr("scan followup draft", err)
		}
		d.Kind = FollowUpKind(kindRaw)
		d.IsExternalSink = isSink == 1
		d.Status = FollowUpStatus(statusRaw)
		d.Payload = json.RawMessage(payloadRaw)
		if err := json.Unmarshal([]byte(recRaw), &d.Recipients); err != nil {
			return nil, wrapError(ErrorCodeStorageFailed, "unmarshal draft recipients", err)
		}
		if d.PayloadSHA256 == "" {
			d.PayloadSHA256 = ComputeDraftPayloadSHA256(d.Kind, d.Title, d.Recipients, d.Payload)
		}
		d.CreatedAt, _ = parseUTCNano(createdRaw)
		d.UpdatedAt, _ = parseUTCNano(updatedRaw)
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate followup drafts", err)
	}
	return out, nil
}

func (s *Store) EditFollowUpDraft(ctx context.Context, ownerID, meetingID, draftID, title string, recipients []string, payload json.RawMessage, payloadSHA256 string, now time.Time) (FollowUpDraft, string, error) {
	if recipients == nil {
		recipients = []string{}
	}
	recJSON, err := json.Marshal(recipients)
	if err != nil {
		return FollowUpDraft{}, "", wrapError(ErrorCodeInvalidArgument, "marshal recipients", err)
	}
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	if !json.Valid(payload) {
		return FollowUpDraft{}, "", newErr(ErrorCodeInvalidArgument, "draft payload must be valid JSON")
	}
	var updated FollowUpDraft
	var prevToken string
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		cur, err := s.GetFollowUpDraft(txCtx, ownerID, meetingID, draftID)
		if err != nil {
			return err
		}
		if cur.Status == FollowUpStatusApplied || cur.Status == FollowUpStatusDismissed {
			return errorf(ErrorCodeConflict, "follow-up draft is already %s", cur.Status)
		}
		prevToken = cur.ApprovalTokenID
		conn := sqlite.Conn(txCtx, s.db)
		res, err := conn.ExecContext(txCtx, `
			UPDATE meeting_followup_draft
			SET title = ?,
			    recipients_json = ?,
			    payload_json = ?,
			    payload_sha256 = ?,
			    approval_token_id = '',
			    status = 'draft',
			    updated_at = ?
			WHERE id = ? AND meeting_id = ?`,
			strings.TrimSpace(title), string(recJSON), string(payload), payloadSHA256, formatUTCNano(now), draftID, meetingID,
		)
		if err != nil {
			return classifyDBErr("edit followup draft", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return classifyDBErr("edit followup draft rows affected", err)
		}
		if n == 0 {
			return newErr(ErrorCodeNotFound, "followup draft not found")
		}
		cur.Title = strings.TrimSpace(title)
		cur.Recipients = recipients
		cur.Payload = payload
		cur.PayloadSHA256 = payloadSHA256
		cur.ApprovalTokenID = ""
		cur.Status = FollowUpStatusDraft
		cur.UpdatedAt = now
		updated = cur
		return nil
	})
	return updated, prevToken, err
}

func (s *Store) UpdateFollowUpDraft(ctx context.Context, draftID string, status FollowUpStatus, approvalTokenID, effectIntentID string, updatedAt time.Time) error {
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
		UPDATE meeting_followup_draft
		SET status = ?,
		    approval_token_id = CASE WHEN ? <> '' THEN ? ELSE approval_token_id END,
		    effect_intent_id = CASE WHEN ? <> '' THEN ? ELSE effect_intent_id END,
		    updated_at = ?
		WHERE id = ?`,
		string(status),
		approvalTokenID, approvalTokenID,
		effectIntentID, effectIntentID,
		formatUTCNano(updatedAt), draftID,
	)
	if err != nil {
		return classifyDBErr("update followup draft", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return classifyDBErr("followup draft rows affected", err)
	}
	if n == 0 {
		return newErr(ErrorCodeNotFound, "followup draft not found")
	}
	return nil
}

func (s *Store) GetDeleteCounts(ctx context.Context, meetingID string) (segments, noteItems, drafts, speakers int, err error) {
	conn := sqlite.Conn(ctx, s.db)
	if err = conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM meeting_segment WHERE meeting_id = ?`, meetingID).Scan(&segments); err != nil {
		return 0, 0, 0, 0, classifyDBErr("count segments", err)
	}
	if err = conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM meeting_note_item WHERE meeting_id = ? AND deleted = 0`, meetingID).Scan(&noteItems); err != nil {
		return 0, 0, 0, 0, classifyDBErr("count note items", err)
	}
	if err = conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM meeting_followup_draft WHERE meeting_id = ?`, meetingID).Scan(&drafts); err != nil {
		return 0, 0, 0, 0, classifyDBErr("count drafts", err)
	}
	if err = conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM meeting_speaker WHERE meeting_id = ?`, meetingID).Scan(&speakers); err != nil {
		return 0, 0, 0, 0, classifyDBErr("count speakers", err)
	}
	return segments, noteItems, drafts, speakers, nil
}

func (s *Store) DeleteMeeting(ctx context.Context, ownerID, meetingID string) (deleted bool, err error) {
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		res, err := conn.ExecContext(txCtx, `DELETE FROM meeting WHERE id = ? AND owner_id = ?`, meetingID, ownerID)
		if err != nil {
			return classifyDBErr("delete meeting", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return classifyDBErr("delete meeting rows affected", err)
		}
		deleted = n > 0
		return nil
	})
	return deleted, err
}

type ExpiredMeetingRef struct {
	ID      string
	OwnerID string
}

func (s *Store) ListExpiredMeetings(ctx context.Context, before time.Time, limit int) ([]ExpiredMeetingRef, error) {
	if limit <= 0 {
		limit = 100
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT id, owner_id
		FROM meeting
		WHERE expires_at <= ?
		ORDER BY expires_at ASC
		LIMIT ?`,
		formatUTCNano(before), limit,
	)
	if err != nil {
		return nil, classifyDBErr("list expired meetings", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]ExpiredMeetingRef, 0)
	for rows.Next() {
		var ref ExpiredMeetingRef
		if err := rows.Scan(&ref.ID, &ref.OwnerID); err != nil {
			return nil, classifyDBErr("scan expired meeting", err)
		}
		out = append(out, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate expired meetings", err)
	}
	return out, nil
}

func (s *Store) ListExpiringSoonUnnotified(ctx context.Context, now, horizon time.Time, limit int) ([]Meeting, error) {
	if limit <= 0 {
		limit = 100
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT `+meetingSelectCols+`
		FROM meeting
		WHERE expires_at > ? AND expires_at <= ? AND expiry_notified_at IS NULL
		ORDER BY expires_at ASC
		LIMIT ?`,
		formatUTCNano(now), formatUTCNano(horizon), limit,
	)
	if err != nil {
		return nil, classifyDBErr("list expiring unnotified meetings", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Meeting, 0)
	for rows.Next() {
		m, err := scanMeeting(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate expiring unnotified meetings", err)
	}
	return out, nil
}

func (s *Store) MarkExpiryNotified(ctx context.Context, meetingID string, now time.Time) (bool, error) {
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
		UPDATE meeting
		SET expiry_notified_at = ?, updated_at = ?
		WHERE id = ? AND expiry_notified_at IS NULL`,
		formatUTCNano(now), formatUTCNano(now), meetingID,
	)
	if err != nil {
		return false, classifyDBErr("mark expiry notified", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, classifyDBErr("mark expiry notified rows affected", err)
	}
	return n > 0, nil
}

func (s *Store) ListNotifiedExpiringMeetings(ctx context.Context, ownerID string, now time.Time, limit int) ([]Meeting, error) {
	if limit <= 0 {
		limit = 50
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT `+meetingSelectCols+`
		FROM meeting
		WHERE owner_id = ? AND expiry_notified_at IS NOT NULL AND expires_at > ?
		ORDER BY expiry_notified_at DESC, id DESC
		LIMIT ?`,
		ownerID, formatUTCNano(now), limit,
	)
	if err != nil {
		return nil, classifyDBErr("list notified expiring meetings", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Meeting, 0)
	for rows.Next() {
		m, err := scanMeeting(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate notified expiring meetings", err)
	}
	return out, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanMeeting(s scanner) (Meeting, error) {
	var m Meeting
	var statusRaw, modeRaw, attendeesRaw, egressRaw, gapsRaw string
	var confidential, retainAudio, participantsNotified, allPartyConfirmed, tainted int
	var consentAtRaw, deadlineRaw, startedRaw, expiresRaw, createdRaw, updatedRaw string
	var lateJoinerRaw, pausedAtRaw, pausedUntilRaw, lastAudioRaw, endedRaw, expiryNotifiedRaw sql.NullString
	err := s.Scan(
		&m.ID, &m.OwnerID, &m.AgentID, &m.ProjectID, &m.Title, &statusRaw, &modeRaw,
		&m.DeviceID, &m.ListenerDeviceID, &m.ListenerKind, &m.BotAdapterID, &m.MeetingURLRedacted,
		&m.CalendarProvider, &m.CalendarEventRef, &m.SeriesKey, &m.Agenda, &attendeesRaw,
		&confidential, &retainAudio, &m.Consent.JurisdictionMode, &participantsNotified,
		&allPartyConfirmed, &m.Consent.DisclosureMethod, &m.DisclosureText, &m.DisclosureLocale,
		&egressRaw, &m.Consent.AttestedBy, &consentAtRaw,
		&lateJoinerRaw, &m.CostMicros, &deadlineRaw, &m.ExtensionCount,
		&pausedAtRaw, &pausedUntilRaw, &m.PauseReason, &m.LastChunkSeq, &lastAudioRaw, &gapsRaw,
		&m.StopReason, &tainted, &startedRaw, &endedRaw, &expiresRaw, &expiryNotifiedRaw,
		&createdRaw, &updatedRaw,
	)
	if err != nil {
		return Meeting{}, classifyDBErr("scan meeting", err)
	}
	m.Status = MeetingStatus(statusRaw)
	m.CaptureMode = CaptureMode(modeRaw)
	m.Confidential = confidential == 1
	m.RetainAudio = retainAudio == 1
	m.Consent.ParticipantsNotified = participantsNotified == 1
	m.Consent.AllPartyConfirmed = allPartyConfirmed == 1
	m.Consent.DisclosureLocale = m.DisclosureLocale
	if m.DisclosureText != "" {
		m.Consent.DisclosureHash = computeDisclosureHash(m.DisclosureText)
	}
	m.Tainted = tainted == 1
	if err := json.Unmarshal([]byte(attendeesRaw), &m.Attendees); err != nil {
		return Meeting{}, wrapError(ErrorCodeStorageFailed, "unmarshal attendees", err)
	}
	if err := json.Unmarshal([]byte(egressRaw), &m.EgressProviders); err != nil {
		return Meeting{}, wrapError(ErrorCodeStorageFailed, "unmarshal egress providers", err)
	}
	if err := json.Unmarshal([]byte(gapsRaw), &m.Gaps); err != nil {
		return Meeting{}, wrapError(ErrorCodeStorageFailed, "unmarshal gaps", err)
	}
	m.Consent.AttestedAt, _ = parseUTCNano(consentAtRaw)
	m.StartedAt, _ = parseUTCNano(startedRaw)
	m.ExpiresAt, _ = parseUTCNano(expiresRaw)
	m.CreatedAt, _ = parseUTCNano(createdRaw)
	m.UpdatedAt, _ = parseUTCNano(updatedRaw)
	if strings.TrimSpace(deadlineRaw) != "" {
		if ts, parseErr := parseUTCNano(deadlineRaw); parseErr == nil {
			m.DeadlineAt = &ts
		}
	}
	m.LateJoinerReconfirmedAt = parseNullableUTCNano(lateJoinerRaw)
	m.PausedAt = parseNullableUTCNano(pausedAtRaw)
	m.PausedUntil = parseNullableUTCNano(pausedUntilRaw)
	m.LastAudioAt = parseNullableUTCNano(lastAudioRaw)
	m.EndedAt = parseNullableUTCNano(endedRaw)
	m.ExpiryNotifiedAt = parseNullableUTCNano(expiryNotifiedRaw)
	return m, nil
}
