package schedule

import (
	"testing"
	"time"
)

func TestSessionFireKey(t *testing.T) {
	cases := []struct {
		name        string
		sessionID   string
		wantJobID   string
		wantFireKey string
		wantPerFire bool
	}{
		{
			name:        "per-fire session",
			sessionID:   "cron:job-1:20260812T090000.000000000",
			wantJobID:   "job-1",
			wantFireKey: "schedule/job-1/20260812T090000.000000000Z",
			wantPerFire: true,
		},
		{
			name:        "per-fire session with colon in job id",
			sessionID:   "cron:ns:job-2:20260812T090000.123456789",
			wantJobID:   "ns:job-2",
			wantFireKey: "schedule/ns:job-2/20260812T090000.123456789Z",
			wantPerFire: true,
		},
		{
			name:        "non-canonical fractional digits rejected",
			sessionID:   "cron:job-1:20260812T090000.123",
			wantJobID:   "job-1:20260812T090000.123",
			wantFireKey: "",
			wantPerFire: false,
		},
		{
			name:        "legacy shared session",
			sessionID:   "cron:job-legacy",
			wantJobID:   "job-legacy",
			wantFireKey: "",
			wantPerFire: false,
		},
		{
			name:        "non-cron session",
			sessionID:   "wf-run-1",
			wantJobID:   "",
			wantFireKey: "",
			wantPerFire: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotJob, gotKey, gotPerFire := SessionFireKey(tc.sessionID)
			if gotJob != tc.wantJobID || gotKey != tc.wantFireKey || gotPerFire != tc.wantPerFire {
				t.Fatalf("SessionFireKey(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.sessionID, gotJob, gotKey, gotPerFire, tc.wantJobID, tc.wantFireKey, tc.wantPerFire)
			}
		})
	}
}

func TestPruneAllTerminalOccurrencesRespectsBatchAndStates(t *testing.T) {
	store := mustNewSQLiteStore(t)
	db := store.db
	ctx := t.Context()
	base := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	baseStr := base.Format(time.RFC3339Nano)
	for _, job := range []struct {
		id    string
		state string
	}{
		{id: "job-paused", state: "paused"},
		{id: "job-deleted", state: "deleted"},
	} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO scheduled_job (id, name, cron_expression, timezone, prompt, origin_channel, origin_destination, overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at)
			 VALUES (?, ?, '0 * * * *', 'UTC', 'run', 'terminal', 'local', 'skip', 60, ?, 1, ?, ?)`,
			job.id, job.id, job.state, baseStr, baseStr,
		); err != nil {
			t.Fatalf("insert job %s: %v", job.id, err)
		}
	}
	for _, occ := range []struct {
		id    string
		jobID string
		state string
		at    time.Time
	}{
		{id: "occ-1", jobID: "job-paused", state: "completed", at: base},
		{id: "occ-2", jobID: "job-deleted", state: "failed", at: base.Add(time.Second)},
		{id: "occ-3", jobID: "job-deleted", state: "cancelled", at: base.Add(2 * time.Second)},
		{id: "occ-fired", jobID: "job-paused", state: "fired", at: base.Add(3 * time.Second)},
		{id: "occ-recent", jobID: "job-paused", state: "completed", at: base.Add(48 * time.Hour)},
	} {
		atStr := occ.at.Format(time.RFC3339Nano)
		if _, err := db.ExecContext(ctx,
			`INSERT INTO scheduled_occurrence (id, job_id, job_version, scheduled_for_utc, state, created_at, updated_at)
			 VALUES (?, ?, 1, ?, ?, ?, ?)`,
			occ.id, occ.jobID, atStr, occ.state, atStr, atStr,
		); err != nil {
			t.Fatalf("insert occurrence %s: %v", occ.id, err)
		}
	}

	deleted, err := store.PruneAllTerminalOccurrences(ctx, base.Add(24*time.Hour), 2)
	if err != nil {
		t.Fatalf("PruneAllTerminalOccurrences: %v", err)
	}
	if deleted != 3 {
		t.Fatalf("deleted = %d, want 3", deleted)
	}
	var remaining int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_occurrence`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining: %v", err)
	}
	if remaining != 2 {
		t.Fatalf("remaining occurrences = %d, want 2 (fired + recent)", remaining)
	}
}

func TestActiveFireSessionsFailsClosedOnMalformedTimestamp(t *testing.T) {
	store := mustNewSQLiteStore(t)
	db := store.db
	ctx := t.Context()
	nowStr := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO scheduled_job (id, name, cron_expression, timezone, prompt, origin_channel, origin_destination, overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at)
		 VALUES ('job-bad', 'Bad', '0 * * * *', 'UTC', 'run', 'terminal', 'local', 'skip', 60, 'active', 1, ?, ?)`,
		nowStr, nowStr,
	); err != nil {
		t.Fatalf("insert job: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO scheduled_occurrence (id, job_id, job_version, scheduled_for_utc, state, created_at, updated_at)
		 VALUES ('occ-bad', 'job-bad', 1, 'not-a-timestamp', 'fired', ?, ?)`,
		nowStr, nowStr,
	); err != nil {
		t.Fatalf("insert occurrence: %v", err)
	}
	if _, _, err := store.ActiveFireSessions(ctx); err == nil {
		t.Fatal("ActiveFireSessions() = nil, want error for malformed scheduled_for_utc")
	}
}
