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

type LineagePrefixRequest struct {
	SourceSessionID string
	SourceSequence  uint64
	TargetTurnID    string
	CallerOwnerID   string
	ExpectedDigest  string
	MaxEvents       int
}

type LineagePrefix struct {
	Session           turn.Session
	SourceSequence    uint64
	SourceEventDigest string
	PrefixEvents      []turn.Event
	TurnEvents        []turn.Event
	Tainted           bool
	TaintMark         turn.TaintMark
}

func ReadLineagePrefix(ctx context.Context, db *sql.DB, req *LineagePrefixRequest) (*LineagePrefix, error) {
	if db == nil {
		return nil, errNilArgument("db")
	}
	if req == nil {
		return nil, errNilArgument("request")
	}
	if req.CallerOwnerID == "" {
		return nil, errorf(ErrorCodePolicyDenied, "caller owner id is required")
	}
	if req.SourceSessionID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "source_session_id must not be empty")
	}
	q := sqlite.Conn(ctx, db)
	source, err := loadSessionInTx(ctx, q, req.SourceSessionID)
	if err != nil {
		return nil, err
	}
	if source.OwnerID != req.CallerOwnerID {
		return nil, errorf(ErrorCodePolicyDenied, "session access denied")
	}
	if isRunSessionID(source.ID) {
		return nil, errorf(ErrorCodeInvalidArgument, "run sessions cannot be captured")
	}

	segments, err := resolveLineage(ctx, q, source.ID)
	if err != nil {
		return nil, err
	}
	ancestorEvents, parentCutoff, err := verifyAncestorPrefix(ctx, q, segments)
	if err != nil {
		return nil, err
	}

	maxEvents := req.MaxEvents
	if maxEvents <= 0 {
		maxEvents = DefaultForkMaxEvents
	}

	allLeaf, err := listSingleSessionEvents(ctx, q, source.ID, parentCutoff, maxEvents+1)
	if err != nil {
		return nil, err
	}
	combined := make([]turn.Event, 0, len(ancestorEvents)+len(allLeaf))
	combined = append(combined, ancestorEvents...)
	combined = append(combined, allLeaf...)

	sourceSeq := req.SourceSequence
	var turnEvents []turn.Event
	if req.TargetTurnID != "" {
		firstIdx := -1
		for i := range combined {
			if combined[i].TurnID == req.TargetTurnID {
				if firstIdx == -1 {
					firstIdx = i
				}
				turnEvents = append(turnEvents, combined[i])
			}
		}
		if firstIdx == -1 {
			return nil, errorf(ErrorCodeEventBoundaryInvalid, "target turn does not exist on source session lineage")
		}
		if firstIdx > 0 {
			sourceSeq = combined[firstIdx-1].Sequence
		} else {
			sourceSeq = 0
		}
	} else {
		if sourceSeq == 0 {
			return nil, errorf(ErrorCodeEventBoundaryInvalid, "source_sequence must be positive")
		}
		foundBoundary := false
		for i := range combined {
			if combined[i].Sequence == sourceSeq {
				foundBoundary = true
				break
			}
		}
		if !foundBoundary {
			return nil, errorf(ErrorCodeEventBoundaryInvalid, "source_sequence does not exist on source session lineage")
		}
		var nextTurnID string
		for i := range combined {
			if combined[i].Sequence <= sourceSeq {
				continue
			}
			if nextTurnID == "" {
				nextTurnID = combined[i].TurnID
			}
			if nextTurnID != "" && combined[i].TurnID == nextTurnID {
				turnEvents = append(turnEvents, combined[i])
			} else if nextTurnID != "" {
				break
			}
		}
	}

	prefixEvents := make([]turn.Event, 0, len(combined))
	for i := range combined {
		if combined[i].Sequence <= sourceSeq {
			prefixEvents = append(prefixEvents, combined[i])
		}
	}
	if len(prefixEvents) > maxEvents {
		return nil, errorf(ErrorCodeReplayTooLarge, "source lineage prefix exceeds max_events")
	}

	var sourceDigest string
	if len(prefixEvents) > 0 {
		sourceDigest, err = ComputeEventRangeDigest(prefixEvents)
		if err != nil {
			return nil, err
		}
	}
	if req.ExpectedDigest != "" && req.ExpectedDigest != sourceDigest {
		return nil, errorf(ErrorCodeReplaySourceChanged, "source session event digest does not match expected digest")
	}

	taintSeq := sourceSeq
	if len(turnEvents) > 0 && turnEvents[len(turnEvents)-1].Sequence > taintSeq {
		taintSeq = turnEvents[len(turnEvents)-1].Sequence
	}
	var taintMark turn.TaintMark
	var tainted bool
	if taintSeq > 0 {
		taintMark, tainted, err = resolveLineageTaint(ctx, q, segments, taintSeq, source.OwnerID)
		if err != nil {
			return nil, err
		}
	}

	return &LineagePrefix{
		Session:           source,
		SourceSequence:    sourceSeq,
		SourceEventDigest: sourceDigest,
		PrefixEvents:      prefixEvents,
		TurnEvents:        turnEvents,
		Tainted:           tainted,
		TaintMark:         taintMark,
	}, nil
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

func querySegmentEvents(ctx context.Context, q sqlite.Querier, sessionID string, afterSeq, maxSeq uint64) ([]turn.Event, error) {
	afterDB, err := sequenceToDB(afterSeq)
	if err != nil {
		return nil, err
	}
	maxDB, err := sequenceToDB(maxSeq)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx,
		`SELECT `+selectRuntimeEventColumns+`
		 FROM runtime_event
		 WHERE session_id = ? AND sequence > ? AND sequence <= ?
		 ORDER BY sequence ASC`,
		sessionID, afterDB, maxDB,
	)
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
			segEvents, err := querySegmentEvents(ctx, q, seg.SessionID, lastCutoff, seg.MaxSequence)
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
