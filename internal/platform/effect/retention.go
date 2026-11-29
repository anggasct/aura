package effect

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	DefaultTerminalRetention = 30 * 24 * time.Hour
	pruneDeleteBatchSize     = 500
	retentionSecondLayout    = "2006-01-02T15:04:05"
)

func ProtectedSessions(ctx context.Context, db *sql.DB, sessionIDs []string, before time.Time) (map[string]bool, error) {
	if db == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "effect: database handle must not be nil", nil)
	}
	if before.IsZero() {
		return nil, codedError(ErrorCodeInvalidArgument, "effect: retention cutoff must not be zero", nil)
	}
	protected := make(map[string]bool)
	if len(sessionIDs) == 0 {
		return protected, nil
	}
	cutoffSecond := before.UTC().Format(retentionSecondLayout)
	for start := 0; start < len(sessionIDs); start += pruneDeleteBatchSize {
		end := min(start+pruneDeleteBatchSize, len(sessionIDs))
		if err := queryProtectedSessionsBatch(ctx, db, sessionIDs[start:end], cutoffSecond, protected); err != nil {
			return nil, err
		}
	}
	return protected, nil
}

func queryProtectedSessionsBatch(ctx context.Context, db *sql.DB, batch []string, cutoffSecond string, out map[string]bool) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("effect: encode protected sessions batch: %w", err)
	}
	rows, err := sqlite.Conn(ctx, db).QueryContext(ctx, `
		SELECT DISTINCT i.session_id
		FROM effect_intent i
		WHERE i.session_id IN (SELECT value FROM json_each(?))
		  AND (
			i.state IN (?, ?, ?)
			OR EXISTS (SELECT 1 FROM effect_approval a WHERE a.intent_id = i.id)
			OR i.finished_at IS NULL
			OR substr(i.finished_at, 1, 19) >= ?
		  )`,
		string(encoded), string(StatePrepared), string(StateStarted), string(StateUnknown), cutoffSecond,
	)
	if err != nil {
		return fmt.Errorf("effect: query protected sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("effect: scan protected session: %w", err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("effect: read protected sessions: %w", err)
	}
	return nil
}

type OwnerRef struct {
	IntentID       string
	SessionID      string
	TurnID         string
	IdempotencyKey string
}

type RetainedOwnerCheck interface {
	RetainedIntentIDs(ctx context.Context, candidates []OwnerRef) (map[string]bool, error)
}

type DurableRunPresence interface {
	RetainedKeys(ctx context.Context, runKeys, turnIDs []string) (retainedRuns, retainedTurns map[string]bool, err error)
}

type DurableOwnerOption func(*durableOwnerCheck)

func WithWorkflowRunKeys(fn func(ctx context.Context, runIDs []string) (map[string]string, error)) DurableOwnerOption {
	return func(c *durableOwnerCheck) {
		c.workflowRunKeys = fn
	}
}

func WithBroadcastDigestMembers(fn func(ctx context.Context, parentIDs []string) (map[string][]string, error)) DurableOwnerOption {
	return func(c *durableOwnerCheck) {
		c.broadcastDigestMembers = fn
	}
}

type durableOwnerCheck struct {
	presence               DurableRunPresence
	workflowRunKeys        func(ctx context.Context, runIDs []string) (map[string]string, error)
	broadcastDigestMembers func(ctx context.Context, parentIDs []string) (map[string][]string, error)
}

func NewDurableOwnerCheck(presence DurableRunPresence, opts ...DurableOwnerOption) (RetainedOwnerCheck, error) {
	if presence == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "effect: durable run presence must not be nil", nil)
	}
	c := &durableOwnerCheck{presence: presence}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c, nil
}

type candidateOwnerKeys struct {
	runKeys        []string
	turnIDs        []string
	workflowRunIDs []string
	broadcastIDs   []string
}

func (c *durableOwnerCheck) RetainedIntentIDs(ctx context.Context, candidates []OwnerRef) (map[string]bool, error) {
	retained := make(map[string]bool)
	if len(candidates) == 0 {
		return retained, nil
	}
	runKeySet := make(map[string]struct{})
	turnIDSet := make(map[string]struct{})
	wfRunIDSet := make(map[string]struct{})
	bcstIDSet := make(map[string]struct{})
	perCandidate := make([]candidateOwnerKeys, len(candidates))
	for i := range candidates {
		ck := ownerDurableKeys(&candidates[i])
		perCandidate[i] = ck
		for _, k := range ck.runKeys {
			runKeySet[k] = struct{}{}
		}
		for _, id := range ck.turnIDs {
			turnIDSet[id] = struct{}{}
		}
		for _, id := range ck.workflowRunIDs {
			wfRunIDSet[id] = struct{}{}
		}
		for _, id := range ck.broadcastIDs {
			bcstIDSet[id] = struct{}{}
		}
	}
	if c.workflowRunKeys != nil && len(wfRunIDSet) > 0 {
		wfIDs := make([]string, 0, len(wfRunIDSet))
		for id := range wfRunIDSet {
			wfIDs = append(wfIDs, id)
		}
		resolved, err := c.workflowRunKeys(ctx, wfIDs)
		if err != nil {
			return nil, err
		}
		for i := range perCandidate {
			for _, id := range perCandidate[i].workflowRunIDs {
				if dk := strings.TrimSpace(resolved[id]); dk != "" {
					perCandidate[i].runKeys = append(perCandidate[i].runKeys, dk)
					runKeySet[dk] = struct{}{}
				}
			}
		}
	}
	if c.broadcastDigestMembers != nil && len(bcstIDSet) > 0 {
		bcstIDs := make([]string, 0, len(bcstIDSet))
		for id := range bcstIDSet {
			bcstIDs = append(bcstIDs, id)
		}
		members, err := c.broadcastDigestMembers(ctx, bcstIDs)
		if err != nil {
			return nil, err
		}
		for i := range perCandidate {
			for _, id := range perCandidate[i].broadcastIDs {
				for _, memberID := range members[id] {
					if trimmed := strings.TrimSpace(memberID); trimmed != "" {
						perCandidate[i].runKeys = append(perCandidate[i].runKeys, trimmed)
						runKeySet[trimmed] = struct{}{}
					}
				}
			}
		}
	}
	runKeys := make([]string, 0, len(runKeySet))
	for k := range runKeySet {
		runKeys = append(runKeys, k)
	}
	turnIDs := make([]string, 0, len(turnIDSet))
	for k := range turnIDSet {
		turnIDs = append(turnIDs, k)
	}
	retainedRuns, retainedTurns, err := c.presence.RetainedKeys(ctx, runKeys, turnIDs)
	if err != nil {
		return nil, err
	}
	for i := range candidates {
		kept := false
		for _, tid := range perCandidate[i].turnIDs {
			if retainedTurns[tid] {
				kept = true
				break
			}
		}
		if !kept {
			for _, k := range perCandidate[i].runKeys {
				if retainedRuns[k] {
					kept = true
					break
				}
			}
		}
		if kept {
			retained[candidates[i].IntentID] = true
		}
	}
	return retained, nil
}

func ownerDurableKeys(ref *OwnerRef) candidateOwnerKeys {
	var out candidateOwnerKeys
	if ref == nil {
		return out
	}
	turnID := strings.TrimSpace(ref.TurnID)
	if turnID != "" {
		out.turnIDs = append(out.turnIDs, turnID)
		out.runKeys = append(out.runKeys, turnID, "child/"+turnID)
		if base, gen, ok := strings.Cut(turnID, ":g"); ok && base != "" && gen != "" {
			out.runKeys = append(out.runKeys, "child/"+base+"/g"+gen)
		}
	}
	sessionID := strings.TrimSpace(ref.SessionID)
	if raw, ok := strings.CutPrefix(sessionID, "wf-"); ok && raw != "" {
		out.workflowRunIDs = append(out.workflowRunIDs, raw)
		out.runKeys = append(out.runKeys, "workflow/"+raw)
		if first, rest, hasDash := strings.Cut(raw, "-"); hasDash && first != "" {
			out.workflowRunIDs = append(out.workflowRunIDs, first)
			if second, _, hasSecond := strings.Cut(rest, "-"); hasSecond && second != "" {
				twoSeg := first + "-" + second
				out.workflowRunIDs = append(out.workflowRunIDs, twoSeg)
				out.runKeys = append(out.runKeys, "workflow/"+twoSeg)
			}
		}
	}
	idemKey := strings.TrimSpace(ref.IdempotencyKey)
	if rest, ok := strings.CutPrefix(idemKey, "wf/"); ok {
		if runID, _, hasStep := strings.Cut(rest, "/"); hasStep && runID != "" {
			out.workflowRunIDs = append(out.workflowRunIDs, runID)
			out.runKeys = append(out.runKeys, "workflow/"+runID)
		}
	}
	if rest, ok := strings.CutPrefix(idemKey, "bcst:"); ok {
		if itemID, _, hasSuffix := strings.Cut(rest, ":"); hasSuffix && itemID != "" {
			out.broadcastIDs = append(out.broadcastIDs, itemID)
			out.runKeys = append(out.runKeys, itemID)
		}
	}
	for _, prefix := range []string{"telegram:", "discord:", "email:"} {
		if rest, ok := strings.CutPrefix(idemKey, prefix); ok {
			if seg, _, hasMore := strings.Cut(rest, ":"); hasMore {
				seg = strings.TrimSpace(seg)
				if seg != "" && seg != "anon" {
					out.turnIDs = append(out.turnIDs, seg)
					out.runKeys = append(out.runKeys, seg)
				}
			}
		}
	}
	return out
}

type RetentionReport struct {
	Deleted           int
	PreservedAudits   int
	PreservedRetained int
}

func (j *Journal) Prune(ctx context.Context, before time.Time) (RetentionReport, error) {
	if before.IsZero() {
		return RetentionReport{}, codedError(ErrorCodeInvalidArgument, "effect: retention cutoff must not be zero", nil)
	}
	var report RetentionReport
	cutoff := fmtTime(before.UTC())
	err := sqlite.RunInTx(ctx, j.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, j.db)
		var preserved int64
		if err := q.QueryRowContext(ctx, `
			SELECT COUNT(*)
			FROM effect_intent i
			WHERE i.state IN (?, ?)
			  AND i.finished_at IS NOT NULL
			  AND i.finished_at < ?
			  AND EXISTS (SELECT 1 FROM effect_approval a WHERE a.intent_id = i.id)`,
			string(StateSucceeded), string(StateFailed), cutoff,
		).Scan(&preserved); err != nil {
			return fmt.Errorf("effect: count retained audits: %w", err)
		}
		if j.retainedOwners == nil {
			result, err := q.ExecContext(ctx, `
				DELETE FROM effect_intent
				WHERE state IN (?, ?)
				  AND finished_at IS NOT NULL
				  AND finished_at < ?
				  AND NOT EXISTS (SELECT 1 FROM effect_approval a WHERE a.intent_id = effect_intent.id)`,
				string(StateSucceeded), string(StateFailed), cutoff,
			)
			if err != nil {
				return fmt.Errorf("effect: prune terminal intents: %w", err)
			}
			deleted, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("effect: read pruned intents: %w", err)
			}
			if deleted > math.MaxInt || preserved > math.MaxInt {
				return errors.New("effect: retention report exceeds host integer range")
			}
			report = RetentionReport{Deleted: int(deleted), PreservedAudits: int(preserved)}
			return nil
		}
		candidates, err := listPruneCandidates(ctx, q, cutoff)
		if err != nil {
			return err
		}
		retained, err := j.retainedOwners.RetainedIntentIDs(ctx, candidates)
		if err != nil {
			return fmt.Errorf("effect: check retained owners: %w", err)
		}
		deleteIDs := make([]string, 0, len(candidates))
		var preservedRetained int64
		for i := range candidates {
			if retained[candidates[i].IntentID] {
				preservedRetained++
				continue
			}
			deleteIDs = append(deleteIDs, candidates[i].IntentID)
		}
		var deleted int64
		for start := 0; start < len(deleteIDs); start += pruneDeleteBatchSize {
			end := min(start+pruneDeleteBatchSize, len(deleteIDs))
			encoded, err := json.Marshal(deleteIDs[start:end])
			if err != nil {
				return fmt.Errorf("effect: encode prune batch: %w", err)
			}
			result, err := q.ExecContext(ctx, `
				DELETE FROM effect_intent
				WHERE id IN (SELECT value FROM json_each(?))
				  AND state IN (?, ?)
				  AND finished_at IS NOT NULL
				  AND finished_at < ?
				  AND NOT EXISTS (SELECT 1 FROM effect_approval a WHERE a.intent_id = effect_intent.id)`,
				string(encoded), string(StateSucceeded), string(StateFailed), cutoff,
			)
			if err != nil {
				return fmt.Errorf("effect: prune terminal intents: %w", err)
			}
			n, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("effect: read pruned intents: %w", err)
			}
			deleted += n
		}
		if deleted > math.MaxInt || preserved > math.MaxInt || preservedRetained > math.MaxInt {
			return errors.New("effect: retention report exceeds host integer range")
		}
		report = RetentionReport{
			Deleted:           int(deleted),
			PreservedAudits:   int(preserved),
			PreservedRetained: int(preservedRetained),
		}
		return nil
	})
	if err != nil {
		return RetentionReport{}, err
	}
	return report, nil
}

func listPruneCandidates(ctx context.Context, q sqlite.Querier, cutoff string) ([]OwnerRef, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, session_id, turn_id, idempotency_key
		FROM effect_intent
		WHERE state IN (?, ?)
		  AND finished_at IS NOT NULL
		  AND finished_at < ?
		  AND NOT EXISTS (SELECT 1 FROM effect_approval a WHERE a.intent_id = effect_intent.id)`,
		string(StateSucceeded), string(StateFailed), cutoff,
	)
	if err != nil {
		return nil, fmt.Errorf("effect: list prune candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var candidates []OwnerRef
	for rows.Next() {
		var ref OwnerRef
		if err := rows.Scan(&ref.IntentID, &ref.SessionID, &ref.TurnID, &ref.IdempotencyKey); err != nil {
			return nil, fmt.Errorf("effect: scan prune candidate: %w", err)
		}
		candidates = append(candidates, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("effect: read prune candidates: %w", err)
	}
	return candidates, nil
}

type Status struct {
	Counts        map[State]int
	OldestByState map[State]time.Time
}

func (j *Journal) Status(ctx context.Context) (Status, error) {
	rows, err := sqlite.Conn(ctx, j.db).QueryContext(ctx, `
		SELECT state, COUNT(*), MIN(updated_at)
		FROM effect_intent
		GROUP BY state`)
	if err != nil {
		return Status{}, fmt.Errorf("effect: query status: %w", err)
	}
	defer func() { _ = rows.Close() }()

	status := Status{Counts: map[State]int{}, OldestByState: map[State]time.Time{}}
	for rows.Next() {
		var rawState, oldest string
		var count int64
		if err := rows.Scan(&rawState, &count, &oldest); err != nil {
			return Status{}, fmt.Errorf("effect: scan status: %w", err)
		}
		if count < 0 || count > math.MaxInt {
			return Status{}, fmt.Errorf("effect: status count %d is out of range", count)
		}
		state := State(rawState)
		if !state.valid() {
			return Status{}, fmt.Errorf("effect: status contains invalid state %q", rawState)
		}
		parsed, err := parseTime(oldest, "status oldest updated_at")
		if err != nil {
			return Status{}, err
		}
		status.Counts[state] = int(count)
		status.OldestByState[state] = parsed
	}
	if err := rows.Err(); err != nil {
		return Status{}, fmt.Errorf("effect: read status rows: %w", err)
	}
	return status, nil
}

func (s Status) Count(state State) int {
	return s.Counts[state]
}
