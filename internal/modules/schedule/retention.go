package schedule

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	retentionSecondLayout = "2006-01-02T15:04:05"
	TestSessionPrefix     = "cron:test:"
	TestSessionRetention  = 7 * 24 * time.Hour
)

type RetentionTestSessionPort interface {
	ExpiredCronTestSessions(ctx context.Context, before time.Time, afterAt, afterID string, limit int) ([]turnstore.SessionCursor, error)
}

type RetentionSessionPort interface {
	ExpiredCronSessions(ctx context.Context, before time.Time, afterAt, afterID string, limit int) ([]turnstore.SessionCursor, error)
	SessionTurnIDs(ctx context.Context, sessionIDs []string) (map[string][]string, error)
	DeleteSessionsByIDs(ctx context.Context, ids []string) (int, error)
}

type RetentionDurablePort interface {
	ExistingRunKeys(ctx context.Context, keys []string) (map[string]bool, error)
	ActiveTurnSessions(ctx context.Context, sessionIDs []string) (map[string]bool, error)
}

type RetentionEffectPort interface {
	ProtectedSessions(ctx context.Context, sessionIDs []string, before time.Time) (map[string]bool, error)
}

type RetentionChildPort interface {
	ProtectedSessions(ctx context.Context, sessionIDs []string, before time.Time) (protected map[string]bool, durableKeysBySession map[string][]string, err error)
}

type RetentionProposalPort interface {
	ProtectedProposalSessions(ctx context.Context, sessionIDs []string) (map[string]bool, error)
}

type RetentionWorkspaceTaintPort interface {
	NullSessionIDs(ctx context.Context, sessionIDs []string) (int64, error)
}

type SessionRetentionOptions struct {
	Store          *SQLiteStore
	Sessions       RetentionSessionPort
	Durable        RetentionDurablePort
	Effects        RetentionEffectPort
	Children       RetentionChildPort
	Proposals      RetentionProposalPort
	WorkspaceTaint RetentionWorkspaceTaintPort
}

type SessionRetentionReport struct {
	DeletedSessions int
}

func SessionFireKey(sessionID string) (jobID, durableFireKey string, isPerFire bool) {
	if strings.HasPrefix(sessionID, TestSessionPrefix) {
		return "", "", false
	}
	rest, ok := strings.CutPrefix(sessionID, "cron:")
	if !ok || rest == "" {
		return "", "", false
	}
	idx := strings.LastIndexByte(rest, ':')
	if idx > 0 {
		fireStr := rest[idx+1:]
		if parsed, err := time.Parse(sessionFireLayout, fireStr); err == nil && parsed.UTC().Format(sessionFireLayout) == fireStr {
			jobID = rest[:idx]
			return jobID, fireKey(jobID, parsed), true
		}
	}
	return rest, "", false
}

func (s *SQLiteStore) ActiveFireSessions(ctx context.Context) (exact, activeJobs map[string]bool, err error) {
	if s == nil || s.db == nil {
		return nil, nil, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT job_id, scheduled_for_utc FROM scheduled_occurrence WHERE state = ?`,
		OccurrenceFired,
	)
	if err != nil {
		return nil, nil, fault.Wrap(ErrorCodeUnavailable, "list active fire sessions", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	exact = make(map[string]bool)
	activeJobs = make(map[string]bool)
	for rows.Next() {
		var jobID, fireRaw string
		if err := rows.Scan(&jobID, &fireRaw); err != nil {
			return nil, nil, fault.Wrap(ErrorCodeUnavailable, "scan active fire session", sqlite.Classify(err))
		}
		activeJobs[jobID] = true
		parsed, parseErr := sqlite.ParseTime(fireRaw)
		if parseErr != nil {
			return nil, nil, fault.Wrap(ErrorCodeUnavailable, "parse active fire time", parseErr)
		}
		exact[sessionKey(jobID, parsed)] = true
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fault.Wrap(ErrorCodeUnavailable, "read active fire sessions", sqlite.Classify(err))
	}
	return exact, activeJobs, nil
}

func (s *SQLiteStore) PruneAllTerminalOccurrences(ctx context.Context, before time.Time, batch int) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if before.IsZero() {
		return 0, fault.New(ErrorCodeInvalidArgument, "retention cutoff must not be zero")
	}
	if batch <= 0 {
		return 0, fault.New(ErrorCodeInvalidArgument, "prune batch must be positive")
	}
	cutoffSecond := before.UTC().Format(retentionSecondLayout)
	total := 0
	for ctx.Err() == nil {
		result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`DELETE FROM scheduled_occurrence WHERE id IN (
				SELECT id FROM scheduled_occurrence
				WHERE state IN ('completed','failed','expired','skipped_overlap','cancelled','noop','script_failed','missed','skipped_limit','reminded')
				  AND substr(updated_at, 1, 19) < ?
				ORDER BY substr(updated_at, 1, 19), id
				LIMIT ?
			)`,
			cutoffSecond, batch,
		)
		if err != nil {
			return total, fault.Wrap(ErrorCodeUnavailable, "prune terminal occurrences", sqlite.Classify(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return total, fault.Wrap(ErrorCodeUnavailable, "read pruned occurrences", sqlite.Classify(err))
		}
		total += int(affected)
		if int(affected) < batch {
			return total, nil
		}
	}
	return total, ctx.Err()
}

func PruneRunSessions(ctx context.Context, db *sql.DB, opts *SessionRetentionOptions, before time.Time, batch int) (SessionRetentionReport, error) {
	if db == nil {
		return SessionRetentionReport{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if opts == nil || opts.Store == nil || opts.Sessions == nil || opts.Durable == nil || opts.Effects == nil {
		return SessionRetentionReport{}, fault.New(ErrorCodeInvalidArgument, "schedule session retention requires store, sessions, durable, and effects ports")
	}
	if before.IsZero() {
		return SessionRetentionReport{}, fault.New(ErrorCodeInvalidArgument, "retention cutoff must not be zero")
	}
	if batch <= 0 {
		return SessionRetentionReport{}, fault.New(ErrorCodeInvalidArgument, "retention batch must be positive")
	}
	var total SessionRetentionReport
	var afterAt, afterID string
	for ctx.Err() == nil {
		var scanned int
		var deleted int
		err := sqlite.RunInTx(ctx, db, func(txCtx context.Context) error {
			candidates, err := opts.Sessions.ExpiredCronSessions(txCtx, before, afterAt, afterID, batch)
			if err != nil {
				return err
			}
			scanned = len(candidates)
			if scanned == 0 {
				return nil
			}
			last := candidates[len(candidates)-1]
			afterAt, afterID = last.UpdatedAt, last.ID
			deleted, err = pruneCronBatchInTx(txCtx, opts, candidates, before)
			return err
		})
		if err != nil {
			return total, err
		}
		total.DeletedSessions += deleted
		if scanned < batch {
			return total, nil
		}
	}
	return total, ctx.Err()
}

func pruneCronBatchInTx(ctx context.Context, opts *SessionRetentionOptions, candidates []turnstore.SessionCursor, before time.Time) (int, error) {
	sessionIDs := make([]string, 0, len(candidates))
	for _, c := range candidates {
		sessionIDs = append(sessionIDs, c.ID)
	}
	exactFires, activeJobs, err := opts.Store.ActiveFireSessions(ctx)
	if err != nil {
		return 0, err
	}
	turnIDsBySession, err := opts.Sessions.SessionTurnIDs(ctx, sessionIDs)
	if err != nil {
		return 0, err
	}
	activeTurns, err := opts.Durable.ActiveTurnSessions(ctx, sessionIDs)
	if err != nil {
		return 0, err
	}
	protectedEffects, err := opts.Effects.ProtectedSessions(ctx, sessionIDs, before)
	if err != nil {
		return 0, err
	}
	var protectedProposals map[string]bool
	if opts.Proposals != nil {
		protectedProposals, err = opts.Proposals.ProtectedProposalSessions(ctx, sessionIDs)
		if err != nil {
			return 0, err
		}
	}
	var childProtected map[string]bool
	var childDurableKeys map[string][]string
	if opts.Children != nil {
		childProtected, childDurableKeys, err = opts.Children.ProtectedSessions(ctx, sessionIDs, before)
		if err != nil {
			return 0, err
		}
	}

	durableKeySet := make(map[string]struct{})
	fireKeyBySession := make(map[string]string, len(sessionIDs))
	jobIDBySession := make(map[string]string, len(sessionIDs))
	perFireBySession := make(map[string]bool, len(sessionIDs))
	for _, sid := range sessionIDs {
		jobID, fireKey, isPerFire := SessionFireKey(sid)
		jobIDBySession[sid] = jobID
		perFireBySession[sid] = isPerFire
		if isPerFire && fireKey != "" {
			fireKeyBySession[sid] = fireKey
			durableKeySet[fireKey] = struct{}{}
		}
		for _, tid := range turnIDsBySession[sid] {
			durableKeySet[tid] = struct{}{}
		}
		for _, dk := range childDurableKeys[sid] {
			durableKeySet[dk] = struct{}{}
		}
	}
	allDurableKeys := make([]string, 0, len(durableKeySet))
	for dk := range durableKeySet {
		allDurableKeys = append(allDurableKeys, dk)
	}
	existingRuns, err := opts.Durable.ExistingRunKeys(ctx, allDurableKeys)
	if err != nil {
		return 0, err
	}

	var eligible []string
	for _, sid := range sessionIDs {
		if activeTurns[sid] || protectedEffects[sid] || protectedProposals[sid] || childProtected[sid] {
			continue
		}
		if perFireBySession[sid] {
			if exactFires[sid] {
				continue
			}
			if fk := fireKeyBySession[sid]; fk != "" && existingRuns[fk] {
				continue
			}
		} else if jobID := jobIDBySession[sid]; jobID != "" && activeJobs[jobID] {
			continue
		}
		blocked := false
		for _, tid := range turnIDsBySession[sid] {
			if existingRuns[tid] {
				blocked = true
				break
			}
		}
		if !blocked {
			for _, dk := range childDurableKeys[sid] {
				if existingRuns[dk] {
					blocked = true
					break
				}
			}
		}
		if blocked {
			continue
		}
		eligible = append(eligible, sid)
	}
	if len(eligible) == 0 {
		return 0, nil
	}
	if opts.WorkspaceTaint != nil {
		if _, err := opts.WorkspaceTaint.NullSessionIDs(ctx, eligible); err != nil {
			return 0, fmt.Errorf("schedule: null workspace taint sessions: %w", err)
		}
	}
	return opts.Sessions.DeleteSessionsByIDs(ctx, eligible)
}

func PruneTestSessions(ctx context.Context, db *sql.DB, opts *SessionRetentionOptions, before time.Time, batch int) (SessionRetentionReport, error) {
	if db == nil {
		return SessionRetentionReport{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if opts == nil || opts.Store == nil || opts.Sessions == nil || opts.Durable == nil || opts.Effects == nil {
		return SessionRetentionReport{}, fault.New(ErrorCodeInvalidArgument, "schedule test session retention requires store, sessions, durable, and effects ports")
	}
	if before.IsZero() {
		return SessionRetentionReport{}, fault.New(ErrorCodeInvalidArgument, "retention cutoff must not be zero")
	}
	if batch <= 0 {
		return SessionRetentionReport{}, fault.New(ErrorCodeInvalidArgument, "retention batch must be positive")
	}
	testPort, ok := opts.Sessions.(RetentionTestSessionPort)
	if !ok {
		return SessionRetentionReport{}, nil
	}
	var total SessionRetentionReport
	var afterAt, afterID string
	for ctx.Err() == nil {
		var scanned int
		var deleted int
		err := sqlite.RunInTx(ctx, db, func(txCtx context.Context) error {
			candidates, err := testPort.ExpiredCronTestSessions(txCtx, before, afterAt, afterID, batch)
			if err != nil {
				return err
			}
			scanned = len(candidates)
			if scanned == 0 {
				return nil
			}
			last := candidates[len(candidates)-1]
			afterAt, afterID = last.UpdatedAt, last.ID
			deleted, err = pruneCronBatchInTx(txCtx, opts, candidates, before)
			return err
		})
		if err != nil {
			return total, err
		}
		total.DeletedSessions += deleted
		if scanned < batch {
			return total, nil
		}
	}
	return total, ctx.Err()
}

var _ RetentionSessionPort = (*turnstore.TurnStore)(nil)
