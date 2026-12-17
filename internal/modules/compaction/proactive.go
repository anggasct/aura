package compaction

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"sync"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	proactiveEventPageSize = 512
	maxProactiveEventLoad  = 1 << 20
)

type Progress struct {
	Phase           string
	TotalChunks     int
	CompletedChunks int
	CachedChunks    int
	FailedChunks    int
	BeforeTokens    int
	AfterTokens     int
}

type ProactiveCompactRequest struct {
	SessionID       string
	ExcludeTurnID   string
	KeepRecentTurns int
	OnlyFullChunks  bool
	MinChunkTokens  int
	OnProgress      func(Progress)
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

type plannedSpan struct {
	chunks      [][]Event
	skippedRaw  int
	entryOffset int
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

	release, err := m.acquireSessionLock(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	defer release()

	emitProgress := func(p Progress) {
		if req.OnProgress != nil {
			req.OnProgress(p)
		}
	}
	emitProgress(Progress{Phase: "scanning"})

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
		if row.Kind != turnstore.EventKindMessage {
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

	var counter TokenCounter = ConservativeEstimator{}
	if m.counter != nil {
		counter = m.counter
	}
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

	minChunkTokens := req.MinChunkTokens
	if minChunkTokens <= 0 {
		minChunkTokens = m.cfg.Summary.MaxSourceTokens
	}

	afterTokens := 0
	var spans []plannedSpan
	var allChunks [][]Event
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
		spanEvents := RangeEvents(span, groups)
		if len(spanEvents) == 0 {
			continue
		}
		split, serr := splitEventsByTokens(spanEvents, counter, m.cfg.Summary.MaxSourceTokens, true)
		if serr != nil {
			return nil, serr
		}
		ps := plannedSpan{entryOffset: len(allChunks)}
		for chunkIdx, chunk := range split {
			if req.OnlyFullChunks && chunkIdx == len(split)-1 {
				chunkTokens, cerr := sumCounts(counter, eventTexts(chunk))
				if cerr != nil {
					return nil, cerr
				}
				if chunkTokens < minChunkTokens {
					rawSkipped, rerr := rawRangeTokens(rawGroups, chunk[0].Sequence, chunk[len(chunk)-1].Sequence, counter)
					if rerr != nil {
						return nil, rerr
					}
					ps.skippedRaw, err = checkedAdd(ps.skippedRaw, rawSkipped)
					if err != nil {
						return nil, err
					}
					continue
				}
			}
			ps.chunks = append(ps.chunks, chunk)
			allChunks = append(allChunks, chunk)
		}
		spans = append(spans, ps)
	}

	if len(allChunks) == 0 {
		reason := "nothing_to_compact"
		if req.OnlyFullChunks {
			reason = "below_threshold"
		}
		return &ProactiveCompactResult{
			SessionID:    sessionID,
			Compacted:    false,
			BeforeTokens: beforeTokens,
			AfterTokens:  beforeTokens,
			Reason:       reason,
		}, nil
	}

	cache, cacheErr := loadSummaryCache(ctx, m.store, sessionID)
	if cacheErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		cache = &summaryCacheIndex{}
	}

	cachedCount := 0
	for _, chunk := range allChunks {
		startSeq := chunk[0].Sequence
		endSeq := chunk[len(chunk)-1].Sequence
		digest := sourceDigest(chunk)
		if _, found := cache.lookup(sessionID, startSeq, endSeq, digest, activeSummaryPromptVersion, m.promptDigest, m.cfg.Summary.MaxOutputTokens); found {
			cachedCount++
		}
	}

	totalChunks := len(allChunks)
	completedChunks := cachedCount
	failedChunks := 0
	var (
		progressMu sync.Mutex
		emitMu     sync.Mutex
		lastSent   = -1
	)
	emitMonotonic := func(p Progress) {
		emitMu.Lock()
		defer emitMu.Unlock()
		if p.Phase == "summarizing" && p.CompletedChunks < lastSent {
			return
		}
		if p.Phase == "summarizing" {
			lastSent = p.CompletedChunks
		}
		emitProgress(p)
	}

	if cachedCount < totalChunks {
		emitMonotonic(Progress{
			Phase:           "summarizing",
			TotalChunks:     totalChunks,
			CompletedChunks: completedChunks,
			CachedChunks:    cachedCount,
			BeforeTokens:    beforeTokens,
		})
	}

	allEntries, rerr := m.resolveChunksParallel(ctx, sessionID, allChunks, counter, cache, func(entry resolvedSummaryEntry) {
		progressMu.Lock()
		completedChunks++
		if entry.Degraded {
			failedChunks++
		}
		snapshot := Progress{
			Phase:           "summarizing",
			TotalChunks:     totalChunks,
			CompletedChunks: completedChunks,
			CachedChunks:    cachedCount,
			FailedChunks:    failedChunks,
			BeforeTokens:    beforeTokens,
		}
		progressMu.Unlock()
		emitMonotonic(snapshot)
	})
	if rerr != nil {
		return nil, rerr
	}

	summariesWritten := 0
	durableSummaries := 0
	var coveredThrough uint64
	degraded := false

	for _, ps := range spans {
		afterTokens, err = checkedAdd(afterTokens, ps.skippedRaw)
		if err != nil {
			return nil, err
		}
		if len(ps.chunks) == 0 {
			continue
		}
		spanEntries := coalesceUnavailableEntries(allEntries[ps.entryOffset:ps.entryOffset+len(ps.chunks)], counter)
		for k := range spanEntries {
			entry := &spanEntries[k]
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

	emitProgress(Progress{
		Phase:           "done",
		TotalChunks:     totalChunks,
		CompletedChunks: totalChunks,
		CachedChunks:    cachedCount,
		FailedChunks:    failedChunks,
		BeforeTokens:    beforeTokens,
		AfterTokens:     afterTokens,
	})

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
