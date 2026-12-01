package compaction

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	proactiveEventPageSize = 512
	maxProactiveEventLoad  = 1 << 20
)

type ProactiveCompactRequest struct {
	SessionID       string
	ExcludeTurnID   string
	KeepRecentTurns int
}

type ProactiveCompactResult struct {
	SessionID              string
	Compacted              bool
	BeforeTokens           int
	AfterTokens            int
	SummariesWritten       int
	CoveredThroughSequence uint64
	Degraded               bool
	Reason                 string
}

type sessionGetter interface {
	Get(ctx context.Context, sessionID string) (turn.Session, error)
}

func (m *Module) CompactSession(ctx context.Context, req ProactiveCompactRequest) (*ProactiveCompactResult, error) {
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "session id must not be empty")
	}
	if req.KeepRecentTurns < 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "keep_recent_turns must not be negative")
	}
	if m == nil || !m.cfg.Enabled {
		return &ProactiveCompactResult{
			SessionID: sessionID,
			Compacted: false,
			Reason:    "compaction_disabled",
		}, nil
	}
	if m.events == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "event lister is not configured")
	}
	if getter, ok := m.events.(sessionGetter); ok {
		if _, err := getter.Get(ctx, sessionID); err != nil {
			if errors.Is(err, sql.ErrNoRows) || fault.HasCode(err, turnstore.ErrorCodeSessionNotFound) {
				return nil, fault.New(ErrorCodeSessionNotFound, "session not found")
			}
			return nil, err
		}
	}

	rawRows, err := listAllSessionEvents(ctx, m.events, sessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || fault.HasCode(err, turnstore.ErrorCodeSessionNotFound) {
			return nil, fault.New(ErrorCodeSessionNotFound, "session not found")
		}
		return nil, err
	}

	excludeTurnID := strings.TrimSpace(req.ExcludeTurnID)
	mapped := make([]Event, 0, len(rawRows))
	for i := range rawRows {
		row := &rawRows[i]
		if row.Kind != turnstore.EventKindADK {
			continue
		}
		if excludeTurnID != "" && row.TurnID == excludeTurnID {
			continue
		}
		ev := MapEvent(row)
		if ev.Sequence == 0 {
			return nil, fault.New(ErrorCodeInvalidArgument, "session event carries no sequence")
		}
		if strings.TrimSpace(ev.TurnID) == "" {
			ev.TurnID = "seq-" + strconv.FormatUint(ev.Sequence, 10)
		}
		mapped = append(mapped, ev)
	}
	if len(mapped) == 0 {
		return &ProactiveCompactResult{
			SessionID: sessionID,
			Compacted: false,
			Reason:    "nothing_to_compact",
		}, nil
	}

	counter := CounterForTokenizer("", m.counter)
	groups, err := GroupEvents(mapped, counter, "")
	if err != nil {
		return nil, err
	}
	beforeTokens := 0
	for i := range groups {
		beforeTokens, err = checkedAdd(beforeTokens, groups[i].Tokens)
		if err != nil {
			return nil, err
		}
	}

	keepRecent := m.cfg.RecentCompleteTurns
	if req.KeepRecentTurns > 0 {
		keepRecent = req.KeepRecentTurns
	}
	protected := markProtected(groups, keepRecent)

	hasUnprotected := false
	for i := range groups {
		if !protected[i] {
			hasUnprotected = true
			break
		}
	}
	if !hasUnprotected {
		return &ProactiveCompactResult{
			SessionID:    sessionID,
			Compacted:    false,
			BeforeTokens: beforeTokens,
			AfterTokens:  beforeTokens,
			Reason:       "nothing_to_compact",
		}, nil
	}

	rawGroups := copyGroups(groups)
	if _, err := projectOversizedToolResults(groups, protected, m.cfg.MaxToolExcerptBytes, counter); err != nil {
		return nil, err
	}

	afterTokens := 0
	summariesWritten := 0
	durableSummaries := 0
	var coveredThrough uint64
	degraded := false

	for i := range groups {
		if protected[i] {
			afterTokens, err = checkedAdd(afterTokens, rawGroups[i].Tokens)
			if err != nil {
				return nil, err
			}
			continue
		}
		if i > 0 && !protected[i-1] {
			continue
		}
		end := i
		for end+1 < len(groups) && !protected[end+1] {
			end++
		}
		span := SummaryRange{StartSequence: groups[i].Events[0].Sequence}
		for j := i; j <= end; j++ {
			group := &groups[j]
			span.EndSequence = group.Events[len(group.Events)-1].Sequence
			span.Groups = append(span.Groups, GroupRef{Kind: group.Kind, ID: group.ID})
			span.EventCount += len(group.Events)
			span.Tokens += group.Tokens
		}
		entries, rerr := m.resolveRangeEntries(ctx, sessionID, span, groups, counter)
		if rerr != nil {
			return nil, rerr
		}
		for k := range entries {
			entry := &entries[k]
			if entry.Degraded {
				degraded = true
				uncompacted, uerr := rawRangeTokens(rawGroups, entry.StartSeq, entry.EndSeq, counter)
				if uerr != nil {
					return nil, uerr
				}
				afterTokens, err = checkedAdd(afterTokens, uncompacted)
				if err != nil {
					return nil, err
				}
				continue
			}
			durableSummaries++
			afterTokens, err = checkedAdd(afterTokens, entry.Tokens)
			if err != nil {
				return nil, err
			}
			if entry.EndSeq > coveredThrough {
				coveredThrough = entry.EndSeq
			}
			if !entry.Cached {
				summariesWritten++
			}
		}
	}

	compacted := durableSummaries > 0
	reason := "compacted"
	if degraded {
		reason = "degraded"
	} else if summariesWritten == 0 {
		reason = "already_compacted"
	}
	return &ProactiveCompactResult{
		SessionID:              sessionID,
		Compacted:              compacted,
		BeforeTokens:           beforeTokens,
		AfterTokens:            afterTokens,
		SummariesWritten:       summariesWritten,
		CoveredThroughSequence: coveredThrough,
		Degraded:               degraded,
		Reason:                 reason,
	}, nil
}

func rawRangeTokens(groups []Group, startSeq, endSeq uint64, counter TokenCounter) (int, error) {
	var texts []string
	for i := range groups {
		for j := range groups[i].Events {
			ev := &groups[i].Events[j]
			if ev.Sequence >= startSeq && ev.Sequence <= endSeq {
				texts = append(texts, ev.Text)
			}
		}
	}
	return sumCounts(counter, texts)
}

func listAllSessionEvents(ctx context.Context, lister EventLister, sessionID string) ([]turn.Event, error) {
	var all []turn.Event
	var after uint64
	for len(all) < maxProactiveEventLoad {
		limit := min(proactiveEventPageSize, maxProactiveEventLoad-len(all))
		rows, err := lister.ListEvents(ctx, sessionID, after, limit)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			break
		}
		all = append(all, rows...)
		after = rows[len(rows)-1].Sequence
		if len(rows) < limit {
			break
		}
	}
	return all, nil
}
