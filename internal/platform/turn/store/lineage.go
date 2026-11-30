package turnstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	MaxForkDepth            = 16
	ContextSummaryEventKind = "context.summary.v1"
)

type LineageSegment struct {
	SessionID         string
	MaxSequence       uint64
	SourceEventDigest string
	ForkID            string
}

func ResolveLineage(ctx context.Context, db *sql.DB, sessionID string) ([]LineageSegment, error) {
	if db == nil {
		return nil, errNilArgument("db")
	}
	return resolveLineage(ctx, sqlite.Conn(ctx, db), sessionID)
}

func resolveLineage(ctx context.Context, q sqlite.Querier, sessionID string) ([]LineageSegment, error) {
	if sessionID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "session id must not be empty")
	}
	var reverse []LineageSegment
	visited := map[string]bool{sessionID: true}
	current := sessionID
	reverse = append(reverse, LineageSegment{SessionID: current})

	depth := 0
	for {
		var forkID, sourceID, digest string
		var sourceSeq int64
		err := q.QueryRowContext(ctx,
			`SELECT id, source_session_id, source_sequence, source_event_digest
			 FROM session_fork
			 WHERE child_session_id = ?`,
			current,
		).Scan(&forkID, &sourceID, &sourceSeq, &digest)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return nil, classify(fmt.Errorf("resolve fork lineage for session %s: %w", current, err))
		}
		seq, err := sequenceFromDB(sourceSeq)
		if err != nil {
			return nil, errorf(ErrorCodeReplayEventInvalid, "invalid source_sequence in session_fork")
		}
		depth++
		if depth > MaxForkDepth {
			return nil, errorf(ErrorCodeReplayTooLarge, "fork lineage depth exceeds maximum")
		}
		if visited[sourceID] {
			return nil, errorf(ErrorCodeReplayEventInvalid, "fork lineage cycle detected")
		}
		visited[sourceID] = true
		reverse = append(reverse, LineageSegment{
			SessionID:         sourceID,
			MaxSequence:       seq,
			SourceEventDigest: digest,
			ForkID:            forkID,
		})
		current = sourceID
	}
	slices.Reverse(reverse)
	return reverse, nil
}

func querySegmentEvents(ctx context.Context, q sqlite.Querier, sessionID string, afterSeq, maxSeq uint64, bounded bool) ([]turn.Event, error) {
	afterDB, err := sequenceToDB(afterSeq)
	if err != nil {
		return nil, err
	}
	var rows *sql.Rows
	if bounded {
		var maxDB int64
		maxDB, err = sequenceToDB(maxSeq)
		if err != nil {
			return nil, err
		}
		rows, err = q.QueryContext(ctx,
			`SELECT `+selectRuntimeEventColumns+`
			 FROM runtime_event
			 WHERE session_id = ? AND sequence > ? AND sequence <= ?
			 ORDER BY sequence ASC`,
			sessionID, afterDB, maxDB,
		)
	} else {
		rows, err = q.QueryContext(ctx,
			`SELECT `+selectRuntimeEventColumns+`
			 FROM runtime_event
			 WHERE session_id = ? AND sequence > ?
			 ORDER BY sequence ASC`,
			sessionID, afterDB,
		)
	}
	if err != nil {
		return nil, classify(fmt.Errorf("query lineage events for session %s: %w", sessionID, err))
	}
	defer func() { _ = rows.Close() }()

	var events []turn.Event
	for rows.Next() {
		ev, err := scanRuntimeEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("scan lineage event for session %s: %w", sessionID, err)
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("iterate lineage events for session %s: %w", sessionID, err))
	}
	return events, nil
}

func verifyAncestorPrefix(ctx context.Context, q sqlite.Querier, segments []LineageSegment) (prefix []turn.Event, lastCutoff uint64, err error) {
	if len(segments) <= 1 {
		return nil, 0, nil
	}
	for i := range len(segments) - 1 {
		seg := segments[i]
		if seg.MaxSequence < lastCutoff {
			trimmed := prefix[:0]
			for j := range prefix {
				if prefix[j].Sequence <= seg.MaxSequence {
					trimmed = append(trimmed, prefix[j])
				}
			}
			prefix = trimmed
		} else {
			segEvents, err := querySegmentEvents(ctx, q, seg.SessionID, lastCutoff, seg.MaxSequence, true)
			if err != nil {
				return nil, 0, err
			}
			prefix = append(prefix, segEvents...)
		}
		gotDigest, err := ComputeEventRangeDigest(prefix)
		if err != nil {
			return nil, 0, err
		}
		if gotDigest != seg.SourceEventDigest {
			return nil, 0, errorf(ErrorCodeReplaySourceChanged, "ancestor session history digest mismatch")
		}
		lastCutoff = seg.MaxSequence
	}
	return prefix, lastCutoff, nil
}

func listLineageEvents(ctx context.Context, q sqlite.Querier, sessionID string, afterSequence uint64, limit int) ([]turn.Event, error) {
	segments, err := resolveLineage(ctx, q, sessionID)
	if err != nil {
		return nil, err
	}
	if len(segments) == 1 {
		return listSingleSessionEvents(ctx, q, sessionID, afterSequence, limit)
	}
	ancestorEvents, parentCutoff, err := verifyAncestorPrefix(ctx, q, segments)
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		return nil, nil
	}
	var result []turn.Event
	for i := range ancestorEvents {
		if ancestorEvents[i].Sequence > afterSequence {
			result = append(result, ancestorEvents[i])
			if len(result) == limit {
				return result, nil
			}
		}
	}
	leafAfter := max(afterSequence, parentCutoff)
	remaining := limit - len(result)
	leafEvents, err := listSingleSessionEvents(ctx, q, sessionID, leafAfter, remaining)
	if err != nil {
		return nil, err
	}
	result = append(result, leafEvents...)
	return result, nil
}

func listSingleSessionEvents(ctx context.Context, q sqlite.Querier, sessionID string, afterSequence uint64, limit int) ([]turn.Event, error) {
	after, err := sequenceToDB(afterSequence)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx,
		`SELECT `+selectRuntimeEventColumns+`
		 FROM runtime_event
		 WHERE session_id = ? AND sequence > ?
		 ORDER BY sequence ASC
		 LIMIT ?`,
		sessionID, after, limit,
	)
	if err != nil {
		return nil, classify(fmt.Errorf("list events for session %s: %w", sessionID, err))
	}
	defer func() { _ = rows.Close() }()

	var events []turn.Event
	for rows.Next() {
		e, err := scanRuntimeEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("list events for session %s: %w", sessionID, err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("list events for session %s: %w", sessionID, err))
	}
	return events, nil
}

func latestContextSummariesWithLineage(ctx context.Context, q sqlite.Querier, sessionID string, limit int) ([]turn.Event, error) {
	segments, err := resolveLineage(ctx, q, sessionID)
	if err != nil {
		return nil, err
	}
	if len(segments) == 1 {
		return latestSingleSessionByKind(ctx, q, sessionID, ContextSummaryEventKind, limit)
	}
	ancestorEvents, parentCutoff, err := verifyAncestorPrefix(ctx, q, segments)
	if err != nil {
		return nil, err
	}
	var matched []turn.Event
	for i := range ancestorEvents {
		if ancestorEvents[i].Kind == ContextSummaryEventKind {
			matched = append(matched, ancestorEvents[i])
		}
	}
	leafAfterDB, err := sequenceToDB(parentCutoff)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx,
		`SELECT `+selectRuntimeEventColumns+`
		 FROM runtime_event
		 WHERE session_id = ? AND kind = ? AND sequence > ?
		 ORDER BY sequence ASC`,
		sessionID, ContextSummaryEventKind, leafAfterDB,
	)
	if err != nil {
		return nil, classify(fmt.Errorf("list %s events for session %s: %w", ContextSummaryEventKind, sessionID, err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		ev, err := scanRuntimeEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("list %s events for session %s: %w", ContextSummaryEventKind, sessionID, err)
		}
		matched = append(matched, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("list %s events for session %s: %w", ContextSummaryEventKind, sessionID, err))
	}
	slices.Reverse(matched)
	if len(matched) > limit {
		matched = matched[:limit]
	}
	return matched, nil
}
