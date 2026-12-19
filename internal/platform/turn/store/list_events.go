package turnstore

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type ListEventsFilter struct {
	SessionID string
	AfterSeq  uint64
	HasAfter  bool
	BeforeSeq uint64
	HasBefore bool
	Tail      bool
	Limit     int
}

type ListEventsPage struct {
	Events        []turn.Event
	HasMoreBefore bool
	OldestSeq     uint64
	LatestSeq     uint64
}

func (s *TurnStore) ListEventsPage(ctx context.Context, filter ListEventsFilter) (ListEventsPage, error) {
	if s == nil || s.db == nil {
		return ListEventsPage{}, errNilArgument("db")
	}
	sessionID := strings.TrimSpace(filter.SessionID)
	if sessionID == "" {
		return ListEventsPage{}, fault.New(ErrorCodeInvalidArgument, "session_id is required")
	}
	if filter.Limit < 0 {
		return ListEventsPage{}, fault.New(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if (filter.HasAfter && filter.HasBefore) || (filter.HasAfter && filter.Tail) || (filter.HasBefore && filter.Tail) {
		return ListEventsPage{}, fault.New(ErrorCodeInvalidArgument, "after_seq, before_seq, and tail are mutually exclusive")
	}

	q := sqlite.Conn(ctx, s.db)
	segments, err := resolveLineage(ctx, q, sessionID)
	if err != nil {
		return ListEventsPage{}, err
	}

	latestSeq, err := latestSequenceForLineage(ctx, q, sessionID, segments)
	if err != nil {
		return ListEventsPage{}, err
	}
	if filter.Limit == 0 {
		return ListEventsPage{
			Events:    []turn.Event{},
			LatestSeq: latestSeq,
		}, nil
	}

	if len(segments) == 1 {
		return listSingleSessionEventsPage(ctx, q, sessionID, filter, latestSeq)
	}
	return listForkedSessionEventsPage(ctx, q, sessionID, segments, filter, latestSeq)
}

func latestSequenceForLineage(ctx context.Context, q sqlite.Querier, sessionID string, segments []LineageSegment) (uint64, error) {
	var maxSeq uint64
	if len(segments) > 1 {
		maxSeq = segments[len(segments)-2].MaxSequence
	}
	var ownMax sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT MAX(sequence) FROM runtime_event WHERE session_id = ?`, sessionID).Scan(&ownMax); err != nil {
		return 0, classify(fmt.Errorf("read latest sequence for session %s: %w", sessionID, err))
	}
	if ownMax.Valid && ownMax.Int64 > 0 {
		seq, err := sequenceFromDB(ownMax.Int64)
		if err != nil {
			return 0, err
		}
		if seq > maxSeq {
			maxSeq = seq
		}
	}
	return maxSeq, nil
}

func listSingleSessionEventsPage(ctx context.Context, q sqlite.Querier, sessionID string, filter ListEventsFilter, latestSeq uint64) (ListEventsPage, error) {
	switch {
	case filter.Tail:
		events, err := querySingleSessionEventsDesc(ctx, q, sessionID, 0, false, 0, false, filter.Limit+1)
		if err != nil {
			return ListEventsPage{}, err
		}
		hasMoreBefore := len(events) > filter.Limit
		if hasMoreBefore {
			events = events[:filter.Limit]
		}
		slices.Reverse(events)
		if events == nil {
			events = []turn.Event{}
		}
		var oldestSeq uint64
		if len(events) > 0 {
			oldestSeq = events[0].Sequence
		}
		return ListEventsPage{
			Events:        events,
			HasMoreBefore: hasMoreBefore,
			OldestSeq:     oldestSeq,
			LatestSeq:     latestSeq,
		}, nil

	case filter.HasBefore:
		if filter.BeforeSeq == 0 {
			return ListEventsPage{
				Events:    []turn.Event{},
				LatestSeq: latestSeq,
			}, nil
		}
		events, err := querySingleSessionEventsDesc(ctx, q, sessionID, 0, false, filter.BeforeSeq, true, filter.Limit+1)
		if err != nil {
			return ListEventsPage{}, err
		}
		hasMoreBefore := len(events) > filter.Limit
		if hasMoreBefore {
			events = events[:filter.Limit]
		}
		slices.Reverse(events)
		if events == nil {
			events = []turn.Event{}
		}
		var oldestSeq uint64
		if len(events) > 0 {
			oldestSeq = events[0].Sequence
		}
		return ListEventsPage{
			Events:        events,
			HasMoreBefore: hasMoreBefore,
			OldestSeq:     oldestSeq,
			LatestSeq:     latestSeq,
		}, nil

	default:
		events, err := listSingleSessionEvents(ctx, q, sessionID, filter.AfterSeq, filter.Limit)
		if err != nil {
			return ListEventsPage{}, err
		}
		if events == nil {
			events = []turn.Event{}
		}
		var oldestSeq uint64
		if len(events) > 0 {
			oldestSeq = events[0].Sequence
		}
		hasMoreBefore := false
		if filter.AfterSeq > 0 {
			bound := filter.AfterSeq
			if oldestSeq > 0 {
				bound = oldestSeq - 1
			}
			boundDB, err := sequenceToDB(bound)
			if err != nil {
				return ListEventsPage{}, err
			}
			hasMoreBefore = rowExists(ctx, q, `SELECT 1 FROM runtime_event WHERE session_id = ? AND sequence <= ? LIMIT 1`, sessionID, boundDB)
		}
		return ListEventsPage{
			Events:        events,
			HasMoreBefore: hasMoreBefore,
			OldestSeq:     oldestSeq,
			LatestSeq:     latestSeq,
		}, nil
	}
}

func listForkedSessionEventsPage(ctx context.Context, q sqlite.Querier, sessionID string, segments []LineageSegment, filter ListEventsFilter, latestSeq uint64) (ListEventsPage, error) {
	ancestorEvents, parentCutoff, err := verifyAncestorPrefix(ctx, q, segments)
	if err != nil {
		return ListEventsPage{}, err
	}

	switch {
	case filter.Tail:
		leafDesc, err := querySingleSessionEventsDesc(ctx, q, sessionID, parentCutoff, true, 0, false, filter.Limit+1)
		if err != nil {
			return ListEventsPage{}, err
		}
		if len(leafDesc) > filter.Limit {
			leafDesc = leafDesc[:filter.Limit]
			slices.Reverse(leafDesc)
			return ListEventsPage{
				Events:        leafDesc,
				HasMoreBefore: true,
				OldestSeq:     leafDesc[0].Sequence,
				LatestSeq:     latestSeq,
			}, nil
		}
		slices.Reverse(leafDesc)
		need := filter.Limit - len(leafDesc)
		hasMoreBefore := len(ancestorEvents) > need
		var combined []turn.Event
		if need > 0 && len(ancestorEvents) > 0 {
			start := max(0, len(ancestorEvents)-need)
			combined = make([]turn.Event, 0, (len(ancestorEvents)-start)+len(leafDesc))
			combined = append(combined, ancestorEvents[start:]...)
			combined = append(combined, leafDesc...)
		} else {
			combined = leafDesc
		}
		if combined == nil {
			combined = []turn.Event{}
		}
		var oldestSeq uint64
		if len(combined) > 0 {
			oldestSeq = combined[0].Sequence
		}
		return ListEventsPage{
			Events:        combined,
			HasMoreBefore: hasMoreBefore,
			OldestSeq:     oldestSeq,
			LatestSeq:     latestSeq,
		}, nil

	case filter.HasBefore:
		if filter.BeforeSeq == 0 {
			return ListEventsPage{
				Events:    []turn.Event{},
				LatestSeq: latestSeq,
			}, nil
		}
		var leafDesc []turn.Event
		if filter.BeforeSeq > parentCutoff+1 {
			leafDesc, err = querySingleSessionEventsDesc(ctx, q, sessionID, parentCutoff, true, filter.BeforeSeq, true, filter.Limit+1)
			if err != nil {
				return ListEventsPage{}, err
			}
		}
		if len(leafDesc) > filter.Limit {
			leafDesc = leafDesc[:filter.Limit]
			slices.Reverse(leafDesc)
			return ListEventsPage{
				Events:        leafDesc,
				HasMoreBefore: true,
				OldestSeq:     leafDesc[0].Sequence,
				LatestSeq:     latestSeq,
			}, nil
		}
		slices.Reverse(leafDesc)
		var eligibleAncestors []turn.Event
		for i := range ancestorEvents {
			if ancestorEvents[i].Sequence < filter.BeforeSeq {
				eligibleAncestors = append(eligibleAncestors, ancestorEvents[i])
			}
		}
		need := filter.Limit - len(leafDesc)
		hasMoreBefore := len(eligibleAncestors) > need
		var combined []turn.Event
		if need > 0 && len(eligibleAncestors) > 0 {
			start := max(0, len(eligibleAncestors)-need)
			combined = make([]turn.Event, 0, (len(eligibleAncestors)-start)+len(leafDesc))
			combined = append(combined, eligibleAncestors[start:]...)
			combined = append(combined, leafDesc...)
		} else {
			combined = leafDesc
		}
		if combined == nil {
			combined = []turn.Event{}
		}
		var oldestSeq uint64
		if len(combined) > 0 {
			oldestSeq = combined[0].Sequence
		}
		return ListEventsPage{
			Events:        combined,
			HasMoreBefore: hasMoreBefore,
			OldestSeq:     oldestSeq,
			LatestSeq:     latestSeq,
		}, nil

	default:
		var result []turn.Event
		for i := range ancestorEvents {
			if ancestorEvents[i].Sequence > filter.AfterSeq {
				result = append(result, ancestorEvents[i])
				if len(result) == filter.Limit {
					break
				}
			}
		}
		if len(result) < filter.Limit {
			leafAfter := max(filter.AfterSeq, parentCutoff)
			remaining := filter.Limit - len(result)
			leafEvents, err := listSingleSessionEvents(ctx, q, sessionID, leafAfter, remaining)
			if err != nil {
				return ListEventsPage{}, err
			}
			result = append(result, leafEvents...)
		}
		if result == nil {
			result = []turn.Event{}
		}
		var oldestSeq uint64
		if len(result) > 0 {
			oldestSeq = result[0].Sequence
		}
		hasMoreBefore := false
		if filter.AfterSeq > 0 {
			bound := filter.AfterSeq
			if oldestSeq > 0 {
				bound = oldestSeq - 1
			}
			for i := range ancestorEvents {
				if ancestorEvents[i].Sequence <= bound {
					hasMoreBefore = true
					break
				}
			}
			if !hasMoreBefore && bound > parentCutoff {
				parentDB, err := sequenceToDB(parentCutoff)
				if err != nil {
					return ListEventsPage{}, err
				}
				boundDB, err := sequenceToDB(bound)
				if err != nil {
					return ListEventsPage{}, err
				}
				hasMoreBefore = rowExists(ctx, q, `SELECT 1 FROM runtime_event WHERE session_id = ? AND sequence > ? AND sequence <= ? LIMIT 1`, sessionID, parentDB, boundDB)
			}
		}
		return ListEventsPage{
			Events:        result,
			HasMoreBefore: hasMoreBefore,
			OldestSeq:     oldestSeq,
			LatestSeq:     latestSeq,
		}, nil
	}
}

func querySingleSessionEventsDesc(
	ctx context.Context,
	q sqlite.Querier,
	sessionID string,
	afterSeq uint64,
	hasAfter bool,
	beforeSeq uint64,
	hasBefore bool,
	limit int,
) ([]turn.Event, error) {
	query := `SELECT ` + selectRuntimeEventColumns + ` FROM runtime_event WHERE session_id = ?`
	args := []any{sessionID}
	if hasAfter {
		afterDB, err := sequenceToDB(afterSeq)
		if err != nil {
			return nil, err
		}
		query += ` AND sequence > ?`
		args = append(args, afterDB)
	}
	if hasBefore {
		beforeDB, err := sequenceToDB(beforeSeq)
		if err != nil {
			return nil, err
		}
		query += ` AND sequence < ?`
		args = append(args, beforeDB)
	}
	query += ` ORDER BY sequence DESC LIMIT ?`
	args = append(args, limit)

	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classify(fmt.Errorf("list events desc for session %s: %w", sessionID, err))
	}
	defer func() { _ = rows.Close() }()

	var events []turn.Event
	for rows.Next() {
		e, err := scanRuntimeEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("list events desc for session %s: %w", sessionID, err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("list events desc for session %s: %w", sessionID, err))
	}
	return events, nil
}
