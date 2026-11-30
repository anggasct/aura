package limitation

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	CategoryMissingCapability = "missing_capability"
	CategoryToolFailure       = "tool_failure"
	CategoryUnsupportedSource = "unsupported_source"
	CategoryPolicyBlock       = "policy_block"
	CategoryBudgetLimit       = "budget_limit"
	CategoryApprovalFriction  = "approval_friction"
	CategoryOwnerCorrection   = "owner_correction"
	CategoryOther             = "other"

	SignalCapabilityUnavailable  = "capability_unavailable"
	SignalToolError              = "tool_error"
	SignalUnsupportedSource      = "unsupported_source"
	SignalPolicyDenied           = "policy_denied"
	SignalApprovalDenied         = "approval_denied"
	SignalApprovalFriction       = "approval_friction"
	SignalBudgetExceeded         = "budget_exceeded"
	SignalTurnFailed             = "turn_failed"
	SignalRepeatedRequest        = "repeated_request"
	SignalAgentSelfReport        = "agent_self_report"
	SignalAgentSelfReportTainted = "agent_self_report_tainted"
	SignalOwnerManual            = "owner_manual"

	OriginObserved   = "observed"
	OriginSelfReport = "self_report"
	OriginOwner      = "owner"

	StatusOpen        = "open"
	StatusWanted      = "wanted"
	StatusByDesign    = "by_design"
	StatusResolved    = "resolved"
	StatusNotAProblem = "not_a_problem"
	StatusDoNotPursue = "do_not_pursue"

	SeverityLow      = "low"
	SeverityMedium   = "medium"
	SeverityHigh     = "high"
	SeverityCritical = "critical"

	timeFormat          = "2006-01-02T15:04:05.000000000Z"
	selfReportExemptAge = time.Hour
)

type Entry struct {
	ID                  string  `json:"id"`
	Fingerprint         string  `json:"fingerprint"`
	Category            string  `json:"category"`
	CapabilityGroup     string  `json:"capability_group"`
	SignalKind          string  `json:"signal_kind"`
	SubjectKey          string  `json:"subject_key"`
	Origin              string  `json:"origin"`
	Status              string  `json:"status"`
	Severity            string  `json:"severity"`
	Summary             string  `json:"summary"`
	Detail              string  `json:"detail"`
	Tainted             bool    `json:"tainted"`
	TaintSource         string  `json:"taint_source"`
	OccurrenceCount     int64   `json:"count"`
	DistinctSessions    int64   `json:"distinct_sessions"`
	OwnerOccurrences    int64   `json:"owner_occurrences"`
	NonOwnerOccurrences int64   `json:"non_owner_occurrences"`
	EvalCaseID          string  `json:"eval_case_id"`
	TriageNote          string  `json:"triage_note"`
	TriagedAt           string  `json:"triaged_at,omitempty"`
	FirstSeenAt         string  `json:"first_seen_at"`
	LastSeenAt          string  `json:"last_seen_at"`
	UpdatedAt           string  `json:"updated_at"`
	RankScore           float64 `json:"rank_score"`
}

type Occurrence struct {
	ID             string `json:"id"`
	EntryID        string `json:"entry_id"`
	Source         string `json:"source"`
	PrincipalClass string `json:"principal_class"`
	AgentID        string `json:"agent_id"`
	Origin         string `json:"origin"`
	SessionID      string `json:"session_id"`
	TurnID         string `json:"turn_id"`
	ToolName       string `json:"tool_name"`
	ErrorCode      string `json:"error_code"`
	Excerpt        string `json:"excerpt"`
	Tainted        bool   `json:"tainted"`
	TaintSource    string `json:"taint_source"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	CreatedAt      string `json:"created_at"`
}

type EntryDetail struct {
	Entry
	RecentOccurrences []Occurrence `json:"recent_occurrences"`
}

type RecordInput struct {
	Category          string
	CapabilityGroup   string
	SignalKind        string
	SubjectKey        string
	Origin            string
	Status            string
	Severity          string
	Summary           string
	Detail            string
	EntryTainted      bool
	EntryTaintSource  string
	OccurrenceTainted bool
	OccurrenceTaint   string
	PrincipalClass    principal.Class
	AgentID           string
	TurnOrigin        string
	SessionID         string
	TurnID            string
	ToolName          string
	ErrorCode         string
	Excerpt           string
	IdempotencyKey    string
	MaxOccurrences    int
}

type RecordResult struct {
	ID              string
	Created         bool
	Deduplicated    bool
	Status          string
	Severity        string
	OccurrenceCount int64
	Tainted         bool
}

type ApprovalInput struct {
	AgentID        string
	ToolName       string
	OperationID    string
	IdempotencyKey string
	Threshold      int
	Window         time.Duration
	MaxOccurrences int
}

type ListFilter struct {
	Status          string
	Category        string
	CapabilityGroup string
	Source          string
	IncludeTainted  bool
	Sort            string
	Limit           int
}

type SummaryReport struct {
	Window                  string           `json:"window"`
	CountsByStatus          map[string]int64 `json:"counts_by_status"`
	CountsByCategory        map[string]int64 `json:"counts_by_category"`
	QuarantinedTaintedCount int64            `json:"quarantined_tainted_count"`
	TopOpen                 []Entry          `json:"top_open"`
	RecentlyResolved        []Entry          `json:"recently_resolved"`
}

type TriageInput struct {
	ID              string
	Surface         string
	Status          string
	Severity        string
	CapabilityGroup string
	Note            string
}

type TriageResult struct {
	ID             string `json:"id"`
	FromStatus     string `json:"from_status"`
	ToStatus       string `json:"to_status"`
	Severity       string `json:"severity"`
	TaintedCleared bool   `json:"tainted_cleared"`
}

type SQLiteStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewSQLiteStore(db *sql.DB, now func() time.Time) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "limitation store requires a database")
	}
	if now == nil {
		now = time.Now
	}
	return &SQLiteStore{db: db, now: now}, nil
}

func (s *SQLiteStore) formatTime(t time.Time) string {
	return t.UTC().Format(timeFormat)
}

func parseTime(raw string) time.Time {
	t, err := time.Parse(timeFormat, raw)
	if err != nil {
		t, _ = time.Parse(time.RFC3339Nano, raw)
	}
	return t
}

func newID(prefix string) (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", storageErr(err, "generate limitation id")
	}
	return prefix + hex.EncodeToString(raw[:]), nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *SQLiteStore) withTx(ctx context.Context, fn func(context.Context, sqlite.Querier) error) error {
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		return fn(txCtx, sqlite.Conn(txCtx, s.db))
	})
}

func (s *SQLiteStore) Record(ctx context.Context, in *RecordInput) (RecordResult, error) {
	if in == nil {
		return RecordResult{}, errorf(ErrorCodeInvalidArgument, "record input is required")
	}
	var out RecordResult
	err := s.withTx(ctx, func(txCtx context.Context, conn sqlite.Querier) error {
		res, err := s.recordInConn(txCtx, conn, in)
		if err != nil {
			return err
		}
		out = res
		return nil
	})
	return out, err
}

func (s *SQLiteStore) recordInConn(ctx context.Context, conn sqlite.Querier, in *RecordInput) (RecordResult, error) {
	now := s.now().UTC()
	nowStr := s.formatTime(now)
	fp := Fingerprint(in.Category, in.CapabilityGroup, in.SignalKind, in.SubjectKey)

	pClass := in.PrincipalClass
	if pClass == "" {
		pClass = principal.ClassOwner
	}
	sessionID := sanitizeMetaString(in.SessionID, 128)
	turnID := sanitizeMetaString(in.TurnID, 128)
	detail := in.Detail
	excerpt := in.Excerpt
	if pClass != principal.ClassOwner {
		sessionID = ""
		turnID = ""
		excerpt = ""
		detail = ""
	}
	if in.Origin == OriginObserved && (in.OccurrenceTainted || in.Category == CategoryPolicyBlock) {
		detail = ""
		excerpt = ""
	}
	maxOcc := in.MaxOccurrences
	if maxOcc <= 0 {
		maxOcc = DefaultMaxOccurrencesPerEntry
	}

	var (
		existingID    string
		existingStat  string
		existingSev   string
		existingTaint int
		occCount      int64
		distSess      int64
		ownerOcc      int64
		nonOwnerOcc   int64
	)
	err := conn.QueryRowContext(ctx, `
		SELECT id, status, severity, tainted, occurrence_count, distinct_sessions, owner_occurrences, non_owner_occurrences
		FROM limitation_entry
		WHERE fingerprint = ?`, fp).Scan(
		&existingID, &existingStat, &existingSev, &existingTaint,
		&occCount, &distSess, &ownerOcc, &nonOwnerOcc,
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RecordResult{}, storageErr(err, "lookup limitation entry")
	}

	if err == nil {
		if in.IdempotencyKey != "" {
			var dup int
			dupErr := conn.QueryRowContext(ctx, `
				SELECT 1 FROM limitation_occurrence
				WHERE entry_id = ? AND idempotency_key = ? LIMIT 1`,
				existingID, in.IdempotencyKey).Scan(&dup)
			if dupErr == nil {
				return RecordResult{
					ID:              existingID,
					Created:         false,
					Deduplicated:    true,
					Status:          existingStat,
					Severity:        existingSev,
					OccurrenceCount: occCount,
					Tainted:         existingTaint == 1,
				}, nil
			}
			if !errors.Is(dupErr, sql.ErrNoRows) {
				return RecordResult{}, storageErr(dupErr, "check occurrence dedupe")
			}
		}

		if math.MaxInt64-occCount < 1 {
			return RecordResult{}, errorf(ErrorCodeStorageFailed, "occurrence_count overflow")
		}
		occCount++
		if pClass == principal.ClassOwner {
			if math.MaxInt64-ownerOcc < 1 {
				return RecordResult{}, errorf(ErrorCodeStorageFailed, "owner_occurrences overflow")
			}
			ownerOcc++
			if sessionID != "" {
				var seen int
				seenErr := conn.QueryRowContext(ctx, `
					SELECT 1 FROM limitation_occurrence
					WHERE entry_id = ? AND session_id = ? LIMIT 1`,
					existingID, sessionID).Scan(&seen)
				if errors.Is(seenErr, sql.ErrNoRows) {
					if math.MaxInt64-distSess < 1 {
						return RecordResult{}, errorf(ErrorCodeStorageFailed, "distinct_sessions overflow")
					}
					distSess++
				} else if seenErr != nil {
					return RecordResult{}, storageErr(seenErr, "check session sighting")
				}
			}
		} else {
			if math.MaxInt64-nonOwnerOcc < 1 {
				return RecordResult{}, errorf(ErrorCodeStorageFailed, "non_owner_occurrences overflow")
			}
			nonOwnerOcc++
		}

		newSev := existingSev
		if in.SignalKind == SignalToolError && existingSev == SeverityLow && distSess >= 3 {
			newSev = SeverityMedium
		}

		backfillDetail := ""
		if pClass == principal.ClassOwner && !in.OccurrenceTainted && detail != "" && (in.Origin != OriginObserved || diagnosticCategoryAllowed(in.Category)) {
			backfillDetail = detail
		}
		if _, err := conn.ExecContext(ctx, `
			UPDATE limitation_entry
			SET occurrence_count = ?, distinct_sessions = ?, owner_occurrences = ?, non_owner_occurrences = ?,
			    severity = ?, detail = CASE WHEN detail = '' THEN ? ELSE detail END, last_seen_at = ?, updated_at = ?
			WHERE id = ?`,
			occCount, distSess, ownerOcc, nonOwnerOcc, newSev, backfillDetail, nowStr, nowStr, existingID); err != nil {
			return RecordResult{}, storageErr(err, "update limitation entry")
		}

		if err := s.insertOccurrence(ctx, conn, existingID, in, pClass, sessionID, turnID, excerpt, nowStr); err != nil {
			return RecordResult{}, err
		}
		if err := s.pruneEntryOccurrences(ctx, conn, existingID, maxOcc, now); err != nil {
			return RecordResult{}, err
		}
		return RecordResult{
			ID:              existingID,
			Created:         false,
			Deduplicated:    false,
			Status:          existingStat,
			Severity:        newSev,
			OccurrenceCount: occCount,
			Tainted:         existingTaint == 1,
		}, nil
	}

	entryID, err := newID("lim_")
	if err != nil {
		return RecordResult{}, err
	}
	var initOwner, initNonOwner, initDistinct int64
	if pClass == principal.ClassOwner {
		initOwner = 1
		if sessionID != "" {
			initDistinct = 1
		}
	} else {
		initNonOwner = 1
	}

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO limitation_entry (
			id, fingerprint, category, capability_group, signal_kind, subject_key,
			origin, status, severity, summary, detail, tainted, taint_source,
			occurrence_count, distinct_sessions, owner_occurrences, non_owner_occurrences,
			eval_case_id, triage_note, triaged_at, first_seen_at, last_seen_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, '', '', NULL, ?, ?, ?)`,
		entryID, fp, in.Category, in.CapabilityGroup, in.SignalKind, in.SubjectKey,
		in.Origin, in.Status, in.Severity, in.Summary, detail, boolToInt(in.EntryTainted), in.EntryTaintSource,
		initDistinct, initOwner, initNonOwner, nowStr, nowStr, nowStr); err != nil {
		return RecordResult{}, storageErr(err, "insert limitation entry")
	}

	if err := s.insertOccurrence(ctx, conn, entryID, in, pClass, sessionID, turnID, excerpt, nowStr); err != nil {
		return RecordResult{}, err
	}
	return RecordResult{
		ID:              entryID,
		Created:         true,
		Deduplicated:    false,
		Status:          in.Status,
		Severity:        in.Severity,
		OccurrenceCount: 1,
		Tainted:         in.EntryTainted,
	}, nil
}

func (s *SQLiteStore) insertOccurrence(
	ctx context.Context,
	conn sqlite.Querier,
	entryID string,
	in *RecordInput,
	pClass principal.Class,
	sessionID, turnID, excerpt, nowStr string,
) error {
	occID, err := newID("loc_")
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `
		INSERT INTO limitation_occurrence (
			id, entry_id, source, principal_class, agent_id, origin,
			session_id, turn_id, tool_name, error_code, excerpt,
			tainted, taint_source, idempotency_key, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		occID, entryID, in.Origin, string(pClass), in.AgentID, in.TurnOrigin,
		sessionID, turnID, in.ToolName, in.ErrorCode, excerpt,
		boolToInt(in.OccurrenceTainted), in.OccurrenceTaint, in.IdempotencyKey, nowStr)
	if err != nil {
		return storageErr(err, "insert limitation occurrence")
	}
	return nil
}

func (s *SQLiteStore) pruneEntryOccurrences(ctx context.Context, conn sqlite.Querier, entryID string, maxOcc int, now time.Time) error {
	exemptCutoff := s.formatTime(now.Add(-selfReportExemptAge))
	_, err := conn.ExecContext(ctx, `
		DELETE FROM limitation_occurrence
		WHERE entry_id = ?
		  AND NOT (source = 'self_report' AND created_at >= ?)
		  AND id NOT IN (
			SELECT id FROM limitation_occurrence
			WHERE entry_id = ?
			ORDER BY created_at DESC, id DESC
			LIMIT ?
		  )`,
		entryID, exemptCutoff, entryID, maxOcc)
	if err != nil {
		return storageErr(err, "prune excess occurrences")
	}
	return nil
}

func (s *SQLiteStore) RecordApproval(ctx context.Context, in *ApprovalInput) (bool, error) {
	if in == nil {
		return false, errorf(ErrorCodeInvalidArgument, "approval input is required")
	}
	if in.AgentID == "" || in.ToolName == "" {
		return false, nil
	}
	threshold := in.Threshold
	if threshold <= 0 {
		threshold = DefaultApprovalFrictionThreshold
	}
	window := in.Window
	if window <= 0 {
		window = DefaultApprovalFrictionWindow
	}
	recordedFriction := false
	err := s.withTx(ctx, func(txCtx context.Context, conn sqlite.Querier) error {
		now := s.now().UTC()
		nowStr := s.formatTime(now)
		rowID, err := newID("law_")
		if err != nil {
			return err
		}
		res, err := conn.ExecContext(txCtx, `
			INSERT OR IGNORE INTO limitation_approval_window (id, agent_id, tool_name, operation_id, idempotency_key, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			rowID, in.AgentID, in.ToolName, in.OperationID, in.IdempotencyKey, nowStr)
		if err != nil {
			return storageErr(err, "insert approval window row")
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return storageErr(err, "approval window rows affected")
		}
		if affected == 0 {
			return nil
		}
		cutoff := s.formatTime(now.Add(-window))
		var count int
		if err := conn.QueryRowContext(txCtx, `
			SELECT COUNT(*) FROM limitation_approval_window
			WHERE agent_id = ? AND tool_name = ? AND created_at >= ?`,
			in.AgentID, in.ToolName, cutoff).Scan(&count); err != nil {
			return storageErr(err, "count approval window")
		}
		if count >= threshold && count%threshold == 0 {
			group := inferCapabilityGroup(in.OperationID, in.ToolName)
			subject := sanitizeMetaString(in.AgentID+":"+in.ToolName, MaxSubjectKeyBytes)
			summary := sanitizeMetaString(fmt.Sprintf("Repeated manual approvals required for %s on agent %s", in.ToolName, in.AgentID), MaxSummaryBytes)
			windowSecs := max(int64(window/time.Second), 1)
			bucket := now.Unix() / windowSecs
			dedupeKey := fmt.Sprintf("friction:%s:%s:%d:%d", in.AgentID, in.ToolName, bucket, count/threshold)
			recRes, err := s.recordInConn(txCtx, conn, &RecordInput{
				Category:        CategoryApprovalFriction,
				CapabilityGroup: group,
				SignalKind:      SignalApprovalFriction,
				SubjectKey:      subject,
				Origin:          OriginObserved,
				Status:          StatusOpen,
				Severity:        SeverityLow,
				Summary:         summary,
				PrincipalClass:  principal.ClassOwner,
				AgentID:         in.AgentID,
				ToolName:        in.ToolName,
				IdempotencyKey:  dedupeKey,
				MaxOccurrences:  in.MaxOccurrences,
			})
			if err != nil {
				return err
			}
			recordedFriction = !recRes.Deduplicated
		}
		return nil
	})
	return recordedFriction, err
}

func (s *SQLiteStore) HasSelfReportKey(ctx context.Context, idempotencyKey string) (bool, error) {
	if idempotencyKey == "" {
		return false, nil
	}
	conn := sqlite.Conn(ctx, s.db)
	var found int
	err := conn.QueryRowContext(ctx, `
		SELECT 1 FROM limitation_occurrence
		WHERE source = 'self_report' AND idempotency_key = ? LIMIT 1`,
		idempotencyKey).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, storageErr(err, "check self-report idempotency key")
	}
	return true, nil
}

func (s *SQLiteStore) CountSelfReportsSince(ctx context.Context, sessionID string, since time.Time) (sessionCount, globalCount int, err error) {
	conn := sqlite.Conn(ctx, s.db)
	sinceStr := s.formatTime(since)
	if err = conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM limitation_occurrence
		WHERE source = 'self_report' AND created_at >= ?`,
		sinceStr).Scan(&globalCount); err != nil {
		return 0, 0, storageErr(err, "count global self-reports")
	}
	if sessionID != "" {
		if err = conn.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM limitation_occurrence
			WHERE source = 'self_report' AND session_id = ? AND created_at >= ?`,
			sessionID, sinceStr).Scan(&sessionCount); err != nil {
			return 0, 0, storageErr(err, "count session self-reports")
		}
	}
	return sessionCount, globalCount, nil
}

func (s *SQLiteStore) List(ctx context.Context, filter *ListFilter) ([]Entry, error) {
	if filter == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "list filter is required")
	}
	if filter.Limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	conn := sqlite.Conn(ctx, s.db)
	query := `
		SELECT id, fingerprint, category, capability_group, signal_kind, subject_key,
		       origin, status, severity, summary, detail, tainted, taint_source,
		       occurrence_count, distinct_sessions, owner_occurrences, non_owner_occurrences,
		       eval_case_id, triage_note, COALESCE(triaged_at, ''), first_seen_at, last_seen_at, updated_at
		FROM limitation_entry
		WHERE 1 = 1`
	var args []any
	if filter.Status != "" && filter.Status != "all" {
		query += ` AND status = ?`
		args = append(args, filter.Status)
	}
	if filter.Category != "" {
		query += ` AND category = ?`
		args = append(args, filter.Category)
	}
	if filter.CapabilityGroup != "" {
		query += ` AND capability_group = ?`
		args = append(args, filter.CapabilityGroup)
	}
	if filter.Source != "" && filter.Source != "all" {
		query += ` AND origin = ?`
		args = append(args, filter.Source)
	}
	if !filter.IncludeTainted {
		query += ` AND tainted = 0`
	}

	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, storageErr(err, "list limitation entries")
	}
	defer func() { _ = rows.Close() }()

	now := s.now().UTC()
	var entries []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, storageErr(err, "scan limitation entry")
		}
		e.RankScore = RankScore(e.Status, e.Severity, e.OccurrenceCount, e.DistinctSessions, e.Tainted, parseTime(e.LastSeenAt), now)
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr(err, "iterate limitation entries")
	}

	sortEntries(entries, filter.Sort)
	limit := filter.Limit
	if limit == 0 {
		limit = 20
	}
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries, nil
}

func severityRank(sev string) int {
	switch sev {
	case SeverityCritical:
		return 4
	case SeverityHigh:
		return 3
	case SeverityMedium:
		return 2
	default:
		return 1
	}
}

func sortEntries(entries []Entry, sortBy string) {
	slices.SortFunc(entries, func(a, b Entry) int {
		switch sortBy {
		case "frequency":
			if c := cmp.Compare(b.OccurrenceCount, a.OccurrenceCount); c != 0 {
				return c
			}
		case "recent":
			if c := cmp.Compare(b.LastSeenAt, a.LastSeenAt); c != 0 {
				return c
			}
		case "severity":
			if c := cmp.Compare(severityRank(b.Severity), severityRank(a.Severity)); c != 0 {
				return c
			}
		default:
			if c := cmp.Compare(b.RankScore, a.RankScore); c != 0 {
				return c
			}
		}
		if c := cmp.Compare(b.LastSeenAt, a.LastSeenAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func (s *SQLiteStore) Show(ctx context.Context, id string, occLimit int) (*EntryDetail, error) {
	if occLimit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "occurrence limit must not be negative")
	}
	conn := sqlite.Conn(ctx, s.db)
	row := conn.QueryRowContext(ctx, `
		SELECT id, fingerprint, category, capability_group, signal_kind, subject_key,
		       origin, status, severity, summary, detail, tainted, taint_source,
		       occurrence_count, distinct_sessions, owner_occurrences, non_owner_occurrences,
		       eval_case_id, triage_note, COALESCE(triaged_at, ''), first_seen_at, last_seen_at, updated_at
		FROM limitation_entry
		WHERE id = ?`, id)
	entry, err := scanEntry(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeNotFound, "limitation %q not found", id)
	}
	if err != nil {
		return nil, storageErr(err, "show limitation entry")
	}
	entry.RankScore = RankScore(entry.Status, entry.Severity, entry.OccurrenceCount, entry.DistinctSessions, entry.Tainted, parseTime(entry.LastSeenAt), s.now().UTC())

	detail := &EntryDetail{Entry: entry, RecentOccurrences: []Occurrence{}}
	if occLimit <= 0 {
		return detail, nil
	}
	rows, err := conn.QueryContext(ctx, `
		SELECT id, entry_id, source, principal_class, agent_id, origin,
		       session_id, turn_id, tool_name, error_code, excerpt,
		       tainted, taint_source, idempotency_key, created_at
		FROM limitation_occurrence
		WHERE entry_id = ?
		ORDER BY created_at DESC, id DESC
		LIMIT ?`, id, occLimit)
	if err != nil {
		return nil, storageErr(err, "query limitation occurrences")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var occ Occurrence
		var tainted int
		if err := rows.Scan(
			&occ.ID, &occ.EntryID, &occ.Source, &occ.PrincipalClass, &occ.AgentID, &occ.Origin,
			&occ.SessionID, &occ.TurnID, &occ.ToolName, &occ.ErrorCode, &occ.Excerpt,
			&tainted, &occ.TaintSource, &occ.IdempotencyKey, &occ.CreatedAt,
		); err != nil {
			return nil, storageErr(err, "scan limitation occurrence")
		}
		occ.Tainted = tainted == 1
		detail.RecentOccurrences = append(detail.RecentOccurrences, occ)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr(err, "iterate limitation occurrences")
	}
	return detail, nil
}

func (s *SQLiteStore) Summary(ctx context.Context, since time.Duration, limit int) (*SummaryReport, error) {
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 5
	}
	now := s.now().UTC()
	cutoffStr := s.formatTime(now.Add(-since))
	conn := sqlite.Conn(ctx, s.db)

	report := &SummaryReport{
		Window:           since.String(),
		CountsByStatus:   map[string]int64{},
		CountsByCategory: map[string]int64{},
		TopOpen:          []Entry{},
		RecentlyResolved: []Entry{},
	}

	rows, err := conn.QueryContext(ctx, `
		SELECT id, fingerprint, category, capability_group, signal_kind, subject_key,
		       origin, status, severity, summary, detail, tainted, taint_source,
		       occurrence_count, distinct_sessions, owner_occurrences, non_owner_occurrences,
		       eval_case_id, triage_note, COALESCE(triaged_at, ''), first_seen_at, last_seen_at, updated_at
		FROM limitation_entry
		WHERE last_seen_at >= ? OR updated_at >= ?`, cutoffStr, cutoffStr)
	if err != nil {
		return nil, storageErr(err, "query limitation summary")
	}
	defer func() { _ = rows.Close() }()

	var openCandidates, resolvedCandidates []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, storageErr(err, "scan limitation summary row")
		}
		if e.Tainted {
			report.QuarantinedTaintedCount++
			continue
		}
		report.CountsByStatus[e.Status]++
		report.CountsByCategory[e.Category]++
		e.RankScore = RankScore(e.Status, e.Severity, e.OccurrenceCount, e.DistinctSessions, e.Tainted, parseTime(e.LastSeenAt), now)
		switch e.Status {
		case StatusOpen, StatusWanted:
			openCandidates = append(openCandidates, e)
		case StatusResolved:
			resolvedCandidates = append(resolvedCandidates, e)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr(err, "iterate limitation summary")
	}

	sortEntries(openCandidates, "rank")
	if len(openCandidates) > limit {
		openCandidates = openCandidates[:limit]
	}
	report.TopOpen = openCandidates

	sortEntries(resolvedCandidates, "recent")
	if len(resolvedCandidates) > limit {
		resolvedCandidates = resolvedCandidates[:limit]
	}
	report.RecentlyResolved = resolvedCandidates
	return report, nil
}

func (s *SQLiteStore) Triage(ctx context.Context, in *TriageInput) (*TriageResult, error) {
	if in == nil || in.ID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "limitation id is required")
	}
	var out *TriageResult
	err := s.withTx(ctx, func(txCtx context.Context, conn sqlite.Querier) error {
		var fromStatus, fromSev, curGroup, curNote, evalCaseID string
		var curTainted int
		err := conn.QueryRowContext(txCtx, `
			SELECT status, severity, capability_group, triage_note, eval_case_id, tainted
			FROM limitation_entry
			WHERE id = ?`, in.ID).Scan(&fromStatus, &fromSev, &curGroup, &curNote, &evalCaseID, &curTainted)
		if errors.Is(err, sql.ErrNoRows) {
			return errorf(ErrorCodeNotFound, "limitation %q not found", in.ID)
		}
		if err != nil {
			return storageErr(err, "load limitation for triage")
		}

		toSev := fromSev
		if in.Severity != "" {
			toSev = in.Severity
		}
		toGroup := curGroup
		if in.CapabilityGroup != "" {
			toGroup = in.CapabilityGroup
		}
		toNote := curNote
		if in.Note != "" {
			toNote = in.Note
		}
		nowStr := s.formatTime(s.now().UTC())
		if _, err := conn.ExecContext(txCtx, `
			UPDATE limitation_entry
			SET status = ?, severity = ?, capability_group = ?, triage_note = ?,
			    tainted = 0, taint_source = '', triaged_at = ?, updated_at = ?
			WHERE id = ?`,
			in.Status, toSev, toGroup, toNote, nowStr, nowStr, in.ID); err != nil {
			return storageErr(err, "update limitation triage")
		}
		evID, err := newID("ltg_")
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO limitation_triage_event (
				id, entry_id, surface, from_status, to_status,
				from_severity, to_severity, eval_case_id, note, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			evID, in.ID, in.Surface, fromStatus, in.Status,
			fromSev, toSev, evalCaseID, in.Note, nowStr); err != nil {
			return storageErr(err, "insert limitation triage event")
		}
		out = &TriageResult{
			ID:             in.ID,
			FromStatus:     fromStatus,
			ToStatus:       in.Status,
			Severity:       toSev,
			TaintedCleared: curTainted == 1,
		}
		return nil
	})
	return out, err
}

func (s *SQLiteStore) LinkEvalCase(ctx context.Context, limitationID, evalCaseID, surface string) error {
	if limitationID == "" || evalCaseID == "" {
		return errorf(ErrorCodeInvalidArgument, "limitation id and eval case id are required")
	}
	return s.withTx(ctx, func(txCtx context.Context, conn sqlite.Querier) error {
		var status, severity string
		err := conn.QueryRowContext(txCtx, `
			SELECT status, severity FROM limitation_entry WHERE id = ?`, limitationID).Scan(&status, &severity)
		if errors.Is(err, sql.ErrNoRows) {
			return errorf(ErrorCodeNotFound, "limitation %q not found", limitationID)
		}
		if err != nil {
			return storageErr(err, "load limitation for eval link")
		}
		nowStr := s.formatTime(s.now().UTC())
		if _, err := conn.ExecContext(txCtx, `
			UPDATE limitation_entry
			SET eval_case_id = ?, tainted = 0, taint_source = '', updated_at = ?
			WHERE id = ?`, evalCaseID, nowStr, limitationID); err != nil {
			return storageErr(err, "link eval case to limitation")
		}
		evID, err := newID("ltg_")
		if err != nil {
			return err
		}
		if surface != "cli" && surface != "chat" {
			surface = "cli"
		}
		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO limitation_triage_event (
				id, entry_id, surface, from_status, to_status,
				from_severity, to_severity, eval_case_id, note, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			evID, limitationID, surface, status, status,
			severity, severity, evalCaseID, "promoted to capability eval case", nowStr); err != nil {
			return storageErr(err, "insert promote-eval triage event")
		}
		return nil
	})
}

func (s *SQLiteStore) PruneOccurrences(ctx context.Context, cutoff time.Time) (int64, error) {
	var deleted int64
	err := s.withTx(ctx, func(txCtx context.Context, conn sqlite.Querier) error {
		res, err := conn.ExecContext(txCtx, `DELETE FROM limitation_occurrence WHERE created_at < ?`, s.formatTime(cutoff))
		if err != nil {
			return storageErr(err, "prune limitation occurrences")
		}
		n, err := res.RowsAffected()
		if err != nil {
			return storageErr(err, "prune limitation occurrences rows affected")
		}
		deleted = n
		return nil
	})
	return deleted, err
}

func (s *SQLiteStore) PruneApprovalWindow(ctx context.Context, cutoff time.Time) (int64, error) {
	var deleted int64
	err := s.withTx(ctx, func(txCtx context.Context, conn sqlite.Querier) error {
		res, err := conn.ExecContext(txCtx, `DELETE FROM limitation_approval_window WHERE created_at < ?`, s.formatTime(cutoff))
		if err != nil {
			return storageErr(err, "prune limitation approval window")
		}
		n, err := res.RowsAffected()
		if err != nil {
			return storageErr(err, "prune limitation approval window rows affected")
		}
		deleted = n
		return nil
	})
	return deleted, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanEntry(r rowScanner) (Entry, error) {
	var e Entry
	var tainted int
	err := r.Scan(
		&e.ID, &e.Fingerprint, &e.Category, &e.CapabilityGroup, &e.SignalKind, &e.SubjectKey,
		&e.Origin, &e.Status, &e.Severity, &e.Summary, &e.Detail, &tainted, &e.TaintSource,
		&e.OccurrenceCount, &e.DistinctSessions, &e.OwnerOccurrences, &e.NonOwnerOccurrences,
		&e.EvalCaseID, &e.TriageNote, &e.TriagedAt, &e.FirstSeenAt, &e.LastSeenAt, &e.UpdatedAt,
	)
	if err != nil {
		return Entry{}, err
	}
	e.Tainted = tainted == 1
	return e, nil
}
