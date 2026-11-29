package workflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	retentionSecondLayout = "2006-01-02T15:04:05"
	retentionBatchSize    = 500
)

type RetentionSessionPort interface {
	WorkflowRunSessionIDs(ctx context.Context, runIDs []string) (map[string][]string, error)
	FilterSessions(ctx context.Context, ownerID string, ids []string) ([]string, error)
	SessionsWithRecentEvents(ctx context.Context, sessionIDs []string, before time.Time) (map[string]bool, error)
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

type RetentionWorkspaceTaintPort interface {
	NullSessionIDs(ctx context.Context, sessionIDs []string) (int64, error)
}

type RetentionOptions struct {
	Sessions       RetentionSessionPort
	Durable        RetentionDurablePort
	Effects        RetentionEffectPort
	Children       RetentionChildPort
	WorkspaceTaint RetentionWorkspaceTaintPort
}

type RetentionReport struct {
	DeletedRuns     int
	DeletedSessions int
}

func ProtectedProposalSessions(ctx context.Context, db *sql.DB, sessionIDs []string) (map[string]bool, error) {
	if db == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "database must not be nil")
	}
	protected := make(map[string]bool)
	if len(sessionIDs) == 0 {
		return protected, nil
	}
	for start := 0; start < len(sessionIDs); start += retentionBatchSize {
		end := min(start+retentionBatchSize, len(sessionIDs))
		if err := queryProtectedProposalSessionsBatch(ctx, db, sessionIDs[start:end], protected); err != nil {
			return nil, err
		}
	}
	return protected, nil
}

func queryProtectedProposalSessionsBatch(ctx context.Context, db *sql.DB, batch []string, out map[string]bool) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("workflow: encode proposal session ids: %w", err)
	}
	rows, err := sqlite.Conn(ctx, db).QueryContext(ctx,
		`SELECT DISTINCT session_id FROM workflow_proposal WHERE session_id IN (SELECT value FROM json_each(?))`,
		string(encoded),
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("workflow: query protected proposal sessions: %w", err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return sqlite.Classify(fmt.Errorf("workflow: scan protected proposal session: %w", err))
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return sqlite.Classify(fmt.Errorf("workflow: read protected proposal sessions: %w", err))
	}
	return nil
}

type retentionRootCursor struct {
	id        string
	updatedAt string
}

type retentionTreeNode struct {
	rootID        string
	id            string
	status        string
	updatedSecond string
	durableKey    string
	depth         int
}

func PruneEndedRuns(ctx context.Context, db *sql.DB, opts *RetentionOptions, before time.Time, batch int) (RetentionReport, error) {
	if db == nil {
		return RetentionReport{}, codedError(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if opts == nil || opts.Sessions == nil || opts.Durable == nil || opts.Effects == nil {
		return RetentionReport{}, codedError(ErrorCodeInvalidArgument, "workflow retention requires sessions, durable, and effects ports")
	}
	if before.IsZero() {
		return RetentionReport{}, codedError(ErrorCodeInvalidArgument, "retention cutoff must not be zero")
	}
	if batch <= 0 {
		return RetentionReport{}, codedError(ErrorCodeInvalidArgument, "retention batch must be positive")
	}
	cutoffSecond := before.UTC().Format(retentionSecondLayout)
	var total RetentionReport
	var afterAt, afterID string
	for ctx.Err() == nil {
		var scanned int
		var batchReport RetentionReport
		err := sqlite.RunInTx(ctx, db, func(txCtx context.Context) error {
			roots, err := listExpiredRootRuns(txCtx, db, cutoffSecond, afterAt, afterID, batch)
			if err != nil {
				return err
			}
			scanned = len(roots)
			if scanned == 0 {
				return nil
			}
			last := roots[len(roots)-1]
			afterAt, afterID = last.updatedAt, last.id
			batchReport, err = pruneRootBatchInTx(txCtx, db, opts, roots, before, cutoffSecond)
			return err
		})
		if err != nil {
			return total, err
		}
		total.DeletedRuns += batchReport.DeletedRuns
		total.DeletedSessions += batchReport.DeletedSessions
		if scanned < batch {
			return total, nil
		}
	}
	return total, ctx.Err()
}

func listExpiredRootRuns(ctx context.Context, db *sql.DB, cutoffSecond, afterAt, afterID string, limit int) ([]retentionRootCursor, error) {
	query := `
		SELECT id, substr(updated_at, 1, 19)
		FROM workflow_run
		WHERE parent_run_id IS NULL
		  AND status IN (?, ?, ?)
		  AND substr(updated_at, 1, 19) < ?
		  AND (origin_session_id IS NULL OR completion_notified_at IS NOT NULL)`
	args := []any{string(RunSucceeded), string(RunFailed), string(RunCancelled), cutoffSecond}
	if afterAt != "" || afterID != "" {
		query += ` AND (substr(updated_at, 1, 19) > ? OR (substr(updated_at, 1, 19) = ? AND id > ?))`
		args = append(args, afterAt, afterAt, afterID)
	}
	query += ` ORDER BY substr(updated_at, 1, 19) ASC, id ASC LIMIT ?`
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("workflow: list expired root runs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []retentionRootCursor
	for rows.Next() {
		var item retentionRootCursor
		if err := rows.Scan(&item.id, &item.updatedAt); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("workflow: scan expired root run: %w", err))
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("workflow: read expired root runs: %w", err))
	}
	return out, nil
}

func loadRunTrees(ctx context.Context, db *sql.DB, rootIDs []string) ([]retentionTreeNode, error) {
	encoded, err := json.Marshal(rootIDs)
	if err != nil {
		return nil, fmt.Errorf("workflow: encode root run ids: %w", err)
	}
	rows, err := sqlite.Conn(ctx, db).QueryContext(ctx, `
		WITH RECURSIVE tree(root_id, id, status, updated_second, durable_key, depth) AS (
			SELECT id, id, status, substr(updated_at, 1, 19), COALESCE(durable_key, ''), 0
			FROM workflow_run
			WHERE id IN (SELECT value FROM json_each(?))
			UNION ALL
			SELECT t.root_id, c.id, c.status, substr(c.updated_at, 1, 19), COALESCE(c.durable_key, ''), t.depth + 1
			FROM workflow_run c
			JOIN tree t ON c.parent_run_id = t.id
		)
		SELECT root_id, id, status, updated_second, durable_key, depth
		FROM tree
		ORDER BY depth DESC, id ASC`,
		string(encoded),
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("workflow: load run trees: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var nodes []retentionTreeNode
	for rows.Next() {
		var n retentionTreeNode
		if err := rows.Scan(&n.rootID, &n.id, &n.status, &n.updatedSecond, &n.durableKey, &n.depth); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("workflow: scan run tree node: %w", err))
		}
		nodes = append(nodes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("workflow: read run trees: %w", err))
	}
	return nodes, nil
}

func legacyStepSessionCandidatesForRuns(ctx context.Context, db *sql.DB, runIDs []string) (byRun map[string][]string, all []string, err error) {
	byRun = make(map[string][]string)
	if len(runIDs) == 0 {
		return byRun, nil, nil
	}
	encoded, err := json.Marshal(runIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("workflow: encode tree run ids: %w", err)
	}
	rows, err := sqlite.Conn(ctx, db).QueryContext(ctx,
		`SELECT run_id, step_id FROM workflow_step_run WHERE run_id IN (SELECT value FROM json_each(?))`,
		string(encoded),
	)
	if err != nil {
		return nil, nil, sqlite.Classify(fmt.Errorf("workflow: read step runs for retention: %w", err))
	}
	defer func() { _ = rows.Close() }()
	seen := make(map[string]struct{})
	for rows.Next() {
		var runID, stepID string
		if err := rows.Scan(&runID, &stepID); err != nil {
			return nil, nil, sqlite.Classify(fmt.Errorf("workflow: scan step run for retention: %w", err))
		}
		sid := legacyStepSessionID(runID, stepID)
		byRun[runID] = append(byRun[runID], sid)
		if _, ok := seen[sid]; !ok {
			seen[sid] = struct{}{}
			all = append(all, sid)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, sqlite.Classify(fmt.Errorf("workflow: read step runs for retention: %w", err))
	}
	return byRun, all, nil
}

func isTerminalWorkflowStatus(status string) bool {
	return status == string(RunSucceeded) || status == string(RunFailed) || status == string(RunCancelled)
}

func pruneRootBatchInTx(ctx context.Context, db *sql.DB, opts *RetentionOptions, roots []retentionRootCursor, before time.Time, cutoffSecond string) (RetentionReport, error) {
	rootIDs := make([]string, 0, len(roots))
	for _, r := range roots {
		rootIDs = append(rootIDs, r.id)
	}
	nodes, err := loadRunTrees(ctx, db, rootIDs)
	if err != nil {
		return RetentionReport{}, err
	}
	treeNodes := make(map[string][]retentionTreeNode, len(roots))
	disqualified := make(map[string]bool)
	for _, n := range nodes {
		treeNodes[n.rootID] = append(treeNodes[n.rootID], n)
		if !isTerminalWorkflowStatus(n.status) || n.updatedSecond >= cutoffSecond {
			disqualified[n.rootID] = true
		}
	}
	var candidateRunIDs []string
	for _, r := range roots {
		if disqualified[r.id] {
			continue
		}
		for _, n := range treeNodes[r.id] {
			candidateRunIDs = append(candidateRunIDs, n.id)
		}
	}
	if len(candidateRunIDs) == 0 {
		return RetentionReport{}, nil
	}

	wfSessionsByRun, err := opts.Sessions.WorkflowRunSessionIDs(ctx, candidateRunIDs)
	if err != nil {
		return RetentionReport{}, err
	}
	legacyByRun, allLegacyCandidates, err := legacyStepSessionCandidatesForRuns(ctx, db, candidateRunIDs)
	if err != nil {
		return RetentionReport{}, err
	}
	existingLegacySet := make(map[string]bool)
	if len(allLegacyCandidates) > 0 {
		foundLegacy, err := opts.Sessions.FilterSessions(ctx, legacyStepSessionOwner, allLegacyCandidates)
		if err != nil {
			return RetentionReport{}, err
		}
		for _, sid := range foundLegacy {
			existingLegacySet[sid] = true
		}
	}

	treeSessions := make(map[string][]string, len(roots))
	allSessionSet := make(map[string]struct{})
	for _, r := range roots {
		if disqualified[r.id] {
			continue
		}
		seenTreeSess := make(map[string]struct{})
		for _, n := range treeNodes[r.id] {
			for _, sid := range wfSessionsByRun[n.id] {
				if _, ok := seenTreeSess[sid]; !ok {
					seenTreeSess[sid] = struct{}{}
					treeSessions[r.id] = append(treeSessions[r.id], sid)
					allSessionSet[sid] = struct{}{}
				}
			}
			for _, sid := range legacyByRun[n.id] {
				if !existingLegacySet[sid] {
					continue
				}
				if _, ok := seenTreeSess[sid]; !ok {
					seenTreeSess[sid] = struct{}{}
					treeSessions[r.id] = append(treeSessions[r.id], sid)
					allSessionSet[sid] = struct{}{}
				}
			}
		}
	}
	allSessionIDs := make([]string, 0, len(allSessionSet))
	for sid := range allSessionSet {
		allSessionIDs = append(allSessionIDs, sid)
	}

	recentEvents, err := opts.Sessions.SessionsWithRecentEvents(ctx, allSessionIDs, before)
	if err != nil {
		return RetentionReport{}, err
	}
	activeTurns, err := opts.Durable.ActiveTurnSessions(ctx, allSessionIDs)
	if err != nil {
		return RetentionReport{}, err
	}
	protectedEffects, err := opts.Effects.ProtectedSessions(ctx, allSessionIDs, before)
	if err != nil {
		return RetentionReport{}, err
	}
	protectedProposals, err := ProtectedProposalSessions(ctx, db, allSessionIDs)
	if err != nil {
		return RetentionReport{}, err
	}
	var childProtected map[string]bool
	var childDurableKeys map[string][]string
	if opts.Children != nil {
		childProtected, childDurableKeys, err = opts.Children.ProtectedSessions(ctx, allSessionIDs, before)
		if err != nil {
			return RetentionReport{}, err
		}
	}

	durableKeySet := make(map[string]struct{})
	for _, r := range roots {
		if disqualified[r.id] {
			continue
		}
		for _, n := range treeNodes[r.id] {
			if dk := strings.TrimSpace(n.durableKey); dk != "" {
				durableKeySet[dk] = struct{}{}
			}
		}
		for _, sid := range treeSessions[r.id] {
			for _, dk := range childDurableKeys[sid] {
				durableKeySet[dk] = struct{}{}
			}
		}
	}
	allDurableKeys := make([]string, 0, len(durableKeySet))
	for dk := range durableKeySet {
		allDurableKeys = append(allDurableKeys, dk)
	}
	existingRuns, err := opts.Durable.ExistingRunKeys(ctx, allDurableKeys)
	if err != nil {
		return RetentionReport{}, err
	}

	var runsToDelete []retentionTreeNode
	var sessionsToDelete []string
	for _, r := range roots {
		if disqualified[r.id] {
			continue
		}
		blocked := false
		for _, n := range treeNodes[r.id] {
			if dk := strings.TrimSpace(n.durableKey); dk != "" && existingRuns[dk] {
				blocked = true
				break
			}
		}
		if !blocked {
			for _, sid := range treeSessions[r.id] {
				if recentEvents[sid] || activeTurns[sid] || protectedEffects[sid] || protectedProposals[sid] || childProtected[sid] {
					blocked = true
					break
				}
				for _, dk := range childDurableKeys[sid] {
					if existingRuns[dk] {
						blocked = true
						break
					}
				}
				if blocked {
					break
				}
			}
		}
		if blocked {
			continue
		}
		runsToDelete = append(runsToDelete, treeNodes[r.id]...)
		sessionsToDelete = append(sessionsToDelete, treeSessions[r.id]...)
	}
	if len(runsToDelete) == 0 {
		return RetentionReport{}, nil
	}
	if len(sessionsToDelete) > 0 && opts.WorkspaceTaint != nil {
		if _, err := opts.WorkspaceTaint.NullSessionIDs(ctx, sessionsToDelete); err != nil {
			return RetentionReport{}, err
		}
	}
	deletedRuns, err := deleteWorkflowRunsBottomUp(ctx, db, runsToDelete)
	if err != nil {
		return RetentionReport{}, err
	}
	deletedSessions, err := opts.Sessions.DeleteSessionsByIDs(ctx, sessionsToDelete)
	if err != nil {
		return RetentionReport{}, err
	}
	return RetentionReport{DeletedRuns: deletedRuns, DeletedSessions: deletedSessions}, nil
}

func deleteWorkflowRunsBottomUp(ctx context.Context, db *sql.DB, nodes []retentionTreeNode) (int, error) {
	byDepth := make(map[int][]string)
	var depths []int
	for _, n := range nodes {
		if _, ok := byDepth[n.depth]; !ok {
			depths = append(depths, n.depth)
		}
		byDepth[n.depth] = append(byDepth[n.depth], n.id)
	}
	slices.SortFunc(depths, func(a, b int) int { return b - a })
	total := 0
	for _, depth := range depths {
		ids := byDepth[depth]
		for start := 0; start < len(ids); start += retentionBatchSize {
			end := min(start+retentionBatchSize, len(ids))
			encoded, err := json.Marshal(ids[start:end])
			if err != nil {
				return total, fmt.Errorf("workflow: encode run delete batch: %w", err)
			}
			res, err := sqlite.Conn(ctx, db).ExecContext(ctx,
				`DELETE FROM workflow_run WHERE id IN (SELECT value FROM json_each(?))`,
				string(encoded),
			)
			if err != nil {
				return total, sqlite.Classify(fmt.Errorf("workflow: delete expired runs: %w", err))
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return total, sqlite.Classify(fmt.Errorf("workflow: read deleted runs: %w", err))
			}
			total += int(affected)
		}
	}
	return total, nil
}

var _ RetentionSessionPort = (*turnstore.TurnStore)(nil)
