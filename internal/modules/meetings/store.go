package meetings

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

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

func parseUTCNano(raw string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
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
	var endedAt sql.NullString
	if m.EndedAt != nil {
		endedAt = sql.NullString{String: formatUTCNano(*m.EndedAt), Valid: true}
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err = conn.ExecContext(ctx, `
		INSERT INTO meeting (
			id, owner_id, agent_id, title, status, capture_mode,
			device_id, bot_adapter_id, meeting_url_redacted,
			calendar_provider, calendar_event_ref, agenda, attendees_json,
			confidential, retain_audio, audio_artifact_id,
			jurisdiction_mode, participants_notified, all_party_confirmed,
			disclosure_method, consent_attested_by, consent_attested_at,
			stop_reason, tainted, started_at, ended_at, expires_at,
			created_at, updated_at
		) VALUES (
			?, ?, ?, ?, ?, ?,
			?, ?, ?,
			?, ?, ?, ?,
			?, ?, ?,
			?, ?, ?,
			?, ?, ?,
			?, 1, ?, ?, ?,
			?, ?
		)`,
		m.ID, m.OwnerID, m.AgentID, m.Title, string(m.Status), string(m.CaptureMode),
		m.DeviceID, m.BotAdapterID, m.MeetingURLRedacted,
		m.CalendarProvider, m.CalendarEventRef, m.Agenda, string(attendeesJSON),
		boolToInt(m.Confidential), boolToInt(m.RetainAudio), m.AudioArtifactID,
		m.Consent.JurisdictionMode, boolToInt(m.Consent.ParticipantsNotified), boolToInt(m.Consent.AllPartyConfirmed),
		m.Consent.DisclosureMethod, m.Consent.AttestedBy, formatUTCNano(m.Consent.AttestedAt),
		m.StopReason, formatUTCNano(m.StartedAt), endedAt, formatUTCNano(m.ExpiresAt),
		formatUTCNano(m.CreatedAt), formatUTCNano(m.UpdatedAt),
	)
	return classifyDBErr("insert meeting", err)
}

func (s *Store) GetMeeting(ctx context.Context, ownerID, meetingID string) (Meeting, error) {
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `
		SELECT
			id, owner_id, agent_id, title, status, capture_mode,
			device_id, bot_adapter_id, meeting_url_redacted,
			calendar_provider, calendar_event_ref, agenda, attendees_json,
			confidential, retain_audio, audio_artifact_id,
			jurisdiction_mode, participants_notified, all_party_confirmed,
			disclosure_method, consent_attested_by, consent_attested_at,
			stop_reason, tainted, started_at, ended_at, expires_at,
			created_at, updated_at
		FROM meeting
		WHERE id = ? AND owner_id = ?`,
		meetingID, ownerID,
	)
	return scanMeeting(row)
}

func (s *Store) ListMeetings(ctx context.Context, ownerID string, limit int) ([]Meeting, error) {
	if limit < 0 {
		return nil, newErr(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT
			id, owner_id, agent_id, title, status, capture_mode,
			device_id, bot_adapter_id, meeting_url_redacted,
			calendar_provider, calendar_event_ref, agenda, attendees_json,
			confidential, retain_audio, audio_artifact_id,
			jurisdiction_mode, participants_notified, all_party_confirmed,
			disclosure_method, consent_attested_by, consent_attested_at,
			stop_reason, tainted, started_at, ended_at, expires_at,
			created_at, updated_at
		FROM meeting
		WHERE owner_id = ?
		ORDER BY started_at DESC, id DESC
		LIMIT ?`,
		ownerID, limit,
	)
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

func (s *Store) UpdateMeetingStatus(ctx context.Context, ownerID, meetingID string, status MeetingStatus, stopReason string, endedAt *time.Time, updatedAt time.Time) error {
	var ended sql.NullString
	if endedAt != nil {
		ended = sql.NullString{String: formatUTCNano(*endedAt), Valid: true}
	}
	conn := sqlite.Conn(ctx, s.db)
	res, err := conn.ExecContext(ctx, `
		UPDATE meeting
		SET status = ?, stop_reason = ?, ended_at = COALESCE(?, ended_at), updated_at = ?
		WHERE id = ? AND owner_id = ?`,
		string(status), stopReason, ended, formatUTCNano(updatedAt), meetingID, ownerID,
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

func (s *Store) RenameSpeaker(ctx context.Context, ownerID, meetingID, speakerLabel, displayName string, now time.Time) (Speaker, error) {
	if _, err := s.GetMeeting(ctx, ownerID, meetingID); err != nil {
		return Speaker{}, err
	}
	conn := sqlite.Conn(ctx, s.db)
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
	var sp Speaker
	var isOwner int
	var updatedRaw string
	err = conn.QueryRowContext(ctx, `
		SELECT meeting_id, speaker_label, display_name, is_owner, updated_at
		FROM meeting_speaker
		WHERE meeting_id = ? AND speaker_label = ?`,
		meetingID, speakerLabel,
	).Scan(&sp.MeetingID, &sp.SpeakerLabel, &sp.DisplayName, &isOwner, &updatedRaw)
	if err != nil {
		return Speaker{}, classifyDBErr("read renamed speaker", err)
	}
	sp.IsOwner = isOwner == 1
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
	var synthAt sql.NullString
	if note.SynthesizedAt != nil {
		synthAt = sql.NullString{String: formatUTCNano(*note.SynthesizedAt), Valid: true}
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
		string(unclearJSON), note.SynthesisModel, synthAt, formatUTCNano(note.UpdatedAt),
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
	if synthAt.Valid {
		if ts, parseErr := parseUTCNano(synthAt.String); parseErr == nil {
			note.SynthesizedAt = &ts
		}
	}
	note.UpdatedAt, _ = parseUTCNano(updatedRaw)
	return &note, true, nil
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
	conn := sqlite.Conn(ctx, s.db)
	_, err = conn.ExecContext(ctx, `
		INSERT INTO meeting_followup_draft (
			id, meeting_id, kind, is_external_sink, status, title,
			recipients_json, payload_json, approval_token_id, effect_intent_id,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		draft.ID, draft.MeetingID, string(draft.Kind), boolToInt(draft.IsExternalSink),
		string(draft.Status), draft.Title, string(recJSON), string(payload),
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
		       d.recipients_json, d.payload_json, d.approval_token_id, d.effect_intent_id,
		       d.created_at, d.updated_at
		FROM meeting_followup_draft d
		JOIN meeting m ON m.id = d.meeting_id
		WHERE d.id = ? AND d.meeting_id = ? AND m.owner_id = ?`,
		draftID, meetingID, ownerID,
	).Scan(
		&d.ID, &d.MeetingID, &kindRaw, &isSink, &statusRaw, &d.Title,
		&recRaw, &payloadRaw, &d.ApprovalTokenID, &d.EffectIntentID,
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
	d.CreatedAt, _ = parseUTCNano(createdRaw)
	d.UpdatedAt, _ = parseUTCNano(updatedRaw)
	return d, nil
}

func (s *Store) ListFollowUpDrafts(ctx context.Context, meetingID string) ([]FollowUpDraft, error) {
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT id, meeting_id, kind, is_external_sink, status, title,
		       recipients_json, payload_json, approval_token_id, effect_intent_id,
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
			&recRaw, &payloadRaw, &d.ApprovalTokenID, &d.EffectIntentID,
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
		d.CreatedAt, _ = parseUTCNano(createdRaw)
		d.UpdatedAt, _ = parseUTCNano(updatedRaw)
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate followup drafts", err)
	}
	return out, nil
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

func (s *Store) DeleteMeeting(ctx context.Context, ownerID, meetingID string) (audioArtifactID string, deleted bool, err error) {
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		err := conn.QueryRowContext(txCtx, `
			SELECT audio_artifact_id FROM meeting WHERE id = ? AND owner_id = ?`,
			meetingID, ownerID,
		).Scan(&audioArtifactID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return classifyDBErr("lookup meeting for delete", err)
		}
		if _, err := conn.ExecContext(txCtx, `DELETE FROM meeting WHERE id = ? AND owner_id = ?`, meetingID, ownerID); err != nil {
			return classifyDBErr("delete meeting", err)
		}
		deleted = true
		return nil
	})
	return audioArtifactID, deleted, err
}

type ExpiredMeetingRef struct {
	ID              string
	OwnerID         string
	AudioArtifactID string
}

func (s *Store) ListExpiredMeetings(ctx context.Context, before time.Time, limit int) ([]ExpiredMeetingRef, error) {
	if limit <= 0 {
		limit = 100
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT id, owner_id, audio_artifact_id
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
		if err := rows.Scan(&ref.ID, &ref.OwnerID, &ref.AudioArtifactID); err != nil {
			return nil, classifyDBErr("scan expired meeting", err)
		}
		out = append(out, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate expired meetings", err)
	}
	return out, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanMeeting(s scanner) (Meeting, error) {
	var m Meeting
	var statusRaw, modeRaw, attendeesRaw string
	var confidential, retainAudio, participantsNotified, allPartyConfirmed, tainted int
	var consentAtRaw, startedRaw, expiresRaw, createdRaw, updatedRaw string
	var endedRaw sql.NullString
	err := s.Scan(
		&m.ID, &m.OwnerID, &m.AgentID, &m.Title, &statusRaw, &modeRaw,
		&m.DeviceID, &m.BotAdapterID, &m.MeetingURLRedacted,
		&m.CalendarProvider, &m.CalendarEventRef, &m.Agenda, &attendeesRaw,
		&confidential, &retainAudio, &m.AudioArtifactID,
		&m.Consent.JurisdictionMode, &participantsNotified, &allPartyConfirmed,
		&m.Consent.DisclosureMethod, &m.Consent.AttestedBy, &consentAtRaw,
		&m.StopReason, &tainted, &startedRaw, &endedRaw, &expiresRaw,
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
	m.Tainted = tainted == 1
	if err := json.Unmarshal([]byte(attendeesRaw), &m.Attendees); err != nil {
		return Meeting{}, wrapError(ErrorCodeStorageFailed, "unmarshal attendees", err)
	}
	m.Consent.AttestedAt, _ = parseUTCNano(consentAtRaw)
	m.StartedAt, _ = parseUTCNano(startedRaw)
	m.ExpiresAt, _ = parseUTCNano(expiresRaw)
	m.CreatedAt, _ = parseUTCNano(createdRaw)
	m.UpdatedAt, _ = parseUTCNano(updatedRaw)
	if endedRaw.Valid {
		if ts, parseErr := parseUTCNano(endedRaw.String); parseErr == nil {
			m.EndedAt = &ts
		}
	}
	return m, nil
}
