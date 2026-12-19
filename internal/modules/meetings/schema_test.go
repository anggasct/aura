package meetings

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestMeetingMigrationsAndCheckConstraints(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())

	now := formatUTCNano(time.Now().UTC())
	exp := formatUTCNano(time.Now().UTC().Add(24 * time.Hour))

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO meeting (
			id, owner_id, agent_id, title, status, capture_mode,
			confidential, retain_audio, jurisdiction_mode, participants_notified,
			all_party_confirmed, disclosure_method, consent_attested_by, consent_attested_at,
			tainted, started_at, expires_at, created_at, updated_at
		) VALUES (
			'mtg_no_notify', 'owner-1', 'main', 'Bad Notify', 'capturing', 'local_device',
			0, 0, 'one_party', 0,
			0, 'verbal_room', 'owner-1', ?,
			1, ?, ?, ?, ?
		)`, now, now, exp, now, now); err == nil {
		t.Fatalf("expected CHECK failure when participants_notified = 0")
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO meeting (
			id, owner_id, agent_id, title, status, capture_mode,
			confidential, retain_audio, jurisdiction_mode, participants_notified,
			all_party_confirmed, disclosure_method, consent_attested_by, consent_attested_at,
			tainted, started_at, expires_at, created_at, updated_at
		) VALUES (
			'mtg_no_allparty', 'owner-1', 'main', 'Bad AllParty', 'capturing', 'local_device',
			0, 0, 'all_party', 1,
			0, 'verbal_room', 'owner-1', ?,
			1, ?, ?, ?, ?
		)`, now, now, exp, now, now); err == nil {
		t.Fatalf("expected CHECK failure when jurisdiction_mode = all_party and all_party_confirmed = 0")
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO meeting (
			id, owner_id, agent_id, title, status, capture_mode,
			confidential, retain_audio, jurisdiction_mode, participants_notified,
			all_party_confirmed, disclosure_method, consent_attested_by, consent_attested_at,
			tainted, started_at, expires_at, created_at, updated_at
		) VALUES (
			'mtg_conf_audio', 'owner-1', 'main', 'Bad Conf', 'capturing', 'local_device',
			1, 1, 'all_party', 1,
			1, 'verbal_room', 'owner-1', ?,
			1, ?, ?, ?, ?
		)`, now, now, exp, now, now); err == nil {
		t.Fatalf("expected CHECK failure when confidential = 1 and retain_audio = 1")
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO meeting (
			id, owner_id, agent_id, title, status, capture_mode,
			confidential, retain_audio, jurisdiction_mode, participants_notified,
			all_party_confirmed, disclosure_method, consent_attested_by, consent_attested_at,
			tainted, started_at, expires_at, created_at, updated_at
		) VALUES (
			'mtg_untainted', 'owner-1', 'main', 'Bad Taint', 'capturing', 'local_device',
			0, 0, 'all_party', 1,
			1, 'verbal_room', 'owner-1', ?,
			0, ?, ?, ?, ?
		)`, now, now, exp, now, now); err == nil {
		t.Fatalf("expected CHECK failure when tainted = 0")
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO meeting (
			id, owner_id, agent_id, title, status, capture_mode,
			confidential, retain_audio, jurisdiction_mode, participants_notified,
			all_party_confirmed, disclosure_method, consent_attested_by, consent_attested_at,
			tainted, started_at, expires_at, created_at, updated_at
		) VALUES (
			'mtg_ok', 'owner-1', 'main', 'Weekly Sync', 'capturing', 'local_device',
			0, 0, 'all_party', 1,
			1, 'verbal_room', 'owner-1', ?,
			1, ?, ?, ?, ?
		)`, now, now, exp, now, now); err != nil {
		t.Fatalf("valid meeting insert failed: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO meeting_followup_draft (
			id, meeting_id, kind, is_external_sink, status, title,
			recipients_json, payload_json, created_at, updated_at
		) VALUES (
			'mfd_bad', 'mtg_ok', 'email', 0, 'draft', 'Send email',
			'["alice@example.com"]', '{}', ?, ?
		)`, now, now); err == nil {
		t.Fatalf("expected CHECK failure when email draft has is_external_sink = 0")
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO meeting_segment (
			id, meeting_id, seq, speaker_label, start_ms, end_ms,
			text, confidence, unclear, stt_provider, egress_zone, created_at
		) VALUES ('seg_1', 'mtg_ok', 1, 'Owner', 0, 1500, 'Let us ship on Friday', 0.95, 0, 'whisper-local', 'local', ?)`,
		now); err != nil {
		t.Fatalf("insert segment: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO meeting_note (meeting_id, rolling_notes_md, updated_at) VALUES ('mtg_ok', '- Ship Friday', ?)`,
		now); err != nil {
		t.Fatalf("insert note: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO meeting_followup_draft (
			id, meeting_id, kind, is_external_sink, status, title,
			recipients_json, payload_json, created_at, updated_at
		) VALUES ('mfd_ok', 'mtg_ok', 'email', 1, 'draft', 'Follow up', '["a@b.com"]', '{}', ?, ?)`,
		now, now); err != nil {
		t.Fatalf("insert followup draft: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `DELETE FROM meeting WHERE id = 'mtg_ok'`); err != nil {
		t.Fatalf("delete meeting: %v", err)
	}

	for _, table := range []string{"meeting_segment", "meeting_note", "meeting_followup_draft", "meeting_speaker"} {
		var count int
		if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table+" WHERE meeting_id = 'mtg_ok'").Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("expected ON DELETE CASCADE to clear %s, found %d", table, count)
		}
	}
}
