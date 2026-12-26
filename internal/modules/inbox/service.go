package inbox

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
)

type Service struct {
	sources       []InboxSource
	doneSources   []DoneSource
	updateSources []InboxSource
	standingRules StandingRulesReader
	reviewerStats ReviewerStatsReader
	sessions      SessionLookup
	rewinds       RewindLookup
	clock         func() time.Time

	subMu     sync.Mutex
	subSeq    uint64
	subs      map[uint64]func(ownerID string)
	sourceUns []func()
	closeOnce sync.Once
}

func NewService(deps *Deps) *Service {
	if deps == nil {
		deps = &Deps{}
	}
	clock := deps.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	s := &Service{
		sources:       slices.Clone(deps.Sources),
		doneSources:   slices.Clone(deps.DoneSources),
		updateSources: slices.Clone(deps.UpdateSources),
		standingRules: deps.StandingRules,
		reviewerStats: deps.ReviewerStats,
		sessions:      deps.Sessions,
		rewinds:       deps.Rewinds,
		clock:         clock,
		subs:          make(map[uint64]func(ownerID string)),
	}
	for _, src := range s.sources {
		if src == nil {
			continue
		}
		unsub := src.Subscribe(func(ownerID string) {
			s.Notify(ownerID)
		})
		s.sourceUns = append(s.sourceUns, unsub)
	}
	for _, src := range s.updateSources {
		if src == nil {
			continue
		}
		unsub := src.Subscribe(func(ownerID string) {
			s.Notify(ownerID)
		})
		s.sourceUns = append(s.sourceUns, unsub)
	}
	return s
}

func (s *Service) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		for _, fn := range s.sourceUns {
			if fn != nil {
				fn()
			}
		}
	})
}

func (s *Service) Subscribe(fn func(ownerID string)) func() {
	if s == nil || fn == nil {
		return func() {}
	}
	s.subMu.Lock()
	s.subSeq++
	id := s.subSeq
	s.subs[id] = fn
	s.subMu.Unlock()
	return func() {
		s.subMu.Lock()
		delete(s.subs, id)
		s.subMu.Unlock()
	}
}

func (s *Service) Notify(ownerID string) {
	if s == nil {
		return
	}
	s.subMu.Lock()
	fns := make([]func(string), 0, len(s.subs))
	for _, fn := range s.subs {
		fns = append(fns, fn)
	}
	s.subMu.Unlock()
	for _, fn := range fns {
		fn(ownerID)
	}
}

func normalizeView(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", ViewNeeds, "needs_you":
		return ViewNeeds, nil
	case ViewDone:
		return ViewDone, nil
	case ViewUpdates:
		return ViewUpdates, nil
	default:
		return "", errorf(ErrorCodeInvalidArgument, "view must be needs, done, or updates")
	}
}

func normalizeLimit(limit int) int {
	if limit <= 0 {
		return DefaultPageLimit
	}
	if limit > MaxPageLimit {
		return MaxPageLimit
	}
	return limit
}

func (s *Service) now(override time.Time) time.Time {
	if !override.IsZero() {
		return override.UTC()
	}
	if s != nil && s.clock != nil {
		return s.clock().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) Open(ctx context.Context, req *ListRequest) (ListResult, error) {
	if s == nil {
		return ListResult{}, errorf(ErrorCodeUnavailable, "inbox service is unavailable")
	}
	if req == nil {
		return ListResult{}, errorf(ErrorCodeInvalidArgument, "request is required")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	if ownerID == "" {
		return ListResult{}, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	view, err := normalizeView(req.View)
	if err != nil {
		return ListResult{}, err
	}
	limit := normalizeLimit(req.Limit)
	now := s.now(req.Now)

	switch view {
	case ViewUpdates:
		if strings.TrimSpace(req.Cursor) != "" {
			if _, err := decodeDoneCursor(req.Cursor); err != nil {
				return ListResult{}, err
			}
		}
		counts, _ := s.Count(ctx, ownerID)
		items := make([]Item, 0)
		for _, src := range s.updateSources {
			if src == nil {
				continue
			}
			got, sErr := src.Open(ctx, ownerID)
			if sErr != nil {
				continue
			}
			items = append(items, got...)
		}
		slices.SortFunc(items, func(a, b Item) int {
			if b.CreatedAt.After(a.CreatedAt) {
				return 1
			}
			if a.CreatedAt.After(b.CreatedAt) {
				return -1
			}
			return strings.Compare(b.ID, a.ID)
		})
		if len(items) > limit {
			items = items[:limit]
		}
		return ListResult{
			View:          ViewUpdates,
			Needs:         counts.Needs,
			UpdatesUnseen: counts.UpdatesUnseen,
			Items:         items,
			Unavailable:   counts.Unavailable,
		}, nil
	case ViewDone:
		return s.listDone(ctx, ownerID, strings.TrimSpace(req.SessionID), strings.TrimSpace(req.Cursor), limit, now)
	default:
		return s.listNeeds(ctx, ownerID, strings.TrimSpace(req.SessionID), strings.TrimSpace(req.Cursor), limit)
	}
}

func (s *Service) Count(ctx context.Context, ownerID string) (Counts, error) {
	if s == nil {
		return Counts{}, errorf(ErrorCodeUnavailable, "inbox service is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return Counts{}, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	total := 0
	var unavailable []string
	for _, src := range s.sources {
		if src == nil {
			continue
		}
		n, err := src.Count(ctx, ownerID)
		if err != nil {
			unavailable = append(unavailable, src.Name())
			continue
		}
		total += n
	}
	updatesUnseen := 0
	for _, src := range s.updateSources {
		if src == nil {
			continue
		}
		n, err := src.Count(ctx, ownerID)
		if err != nil {
			continue
		}
		updatesUnseen += n
	}
	return Counts{
		Needs:         total,
		UpdatesUnseen: updatesUnseen,
		Unavailable:   unavailable,
	}, nil
}

func (s *Service) SessionNeedsCounts(ctx context.Context, ownerID string) (map[string]int, error) {
	if s == nil {
		return nil, errorf(ErrorCodeUnavailable, "inbox service is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	items, _ := s.collectOpenItems(ctx, ownerID)
	counts := make(map[string]int)
	for i := range items {
		sid := strings.TrimSpace(items[i].SessionID)
		if sid == "" {
			continue
		}
		counts[sid]++
	}
	return counts, nil
}

func (s *Service) listNeeds(ctx context.Context, ownerID, sessionFilter, cursor string, limit int) (ListResult, error) {
	var afterKey *openCursorPayload
	if cursor != "" {
		parsed, err := decodeOpenCursor(cursor)
		if err != nil {
			return ListResult{}, err
		}
		afterKey = &parsed
	}

	collected, unavailable := s.collectOpenItems(ctx, ownerID)
	needsTotal := len(collected)

	if sessionFilter != "" {
		filtered := make([]Item, 0, len(collected))
		for i := range collected {
			if collected[i].SessionID == sessionFilter {
				filtered = append(filtered, collected[i])
			}
		}
		collected = filtered
	}

	slices.SortFunc(collected, func(a, b Item) int {
		return compareOpenItems(&a, &b)
	})

	if afterKey != nil {
		start := len(collected)
		for i := range collected {
			if compareOpenKey(openKeyFor(&collected[i]), *afterKey) > 0 {
				start = i
				break
			}
		}
		collected = collected[start:]
	}

	var nextCursor string
	if len(collected) > limit {
		collected = collected[:limit]
		last := collected[len(collected)-1]
		nextCursor = encodeOpenCursor(&last)
	}
	if collected == nil {
		collected = []Item{}
	}
	s.enrichSessions(ctx, ownerID, collected)
	return ListResult{
		View:          ViewNeeds,
		Needs:         needsTotal,
		UpdatesUnseen: 0,
		Items:         collected,
		NextCursor:    nextCursor,
		Unavailable:   unavailable,
	}, nil
}

func (s *Service) listDone(ctx context.Context, ownerID, sessionFilter, cursor string, limit int, now time.Time) (ListResult, error) {
	var afterKey *doneCursorPayload
	if cursor != "" {
		parsed, err := decodeDoneCursor(cursor)
		if err != nil {
			return ListResult{}, err
		}
		afterKey = &parsed
	}

	since := now.Add(-DoneRetention)
	counts, _ := s.Count(ctx, ownerID)
	unavailable := slices.Clone(counts.Unavailable)

	var settled []Item
	for _, src := range s.doneSources {
		if src == nil {
			continue
		}
		items, err := src.SettledSince(ctx, ownerID, since)
		if err != nil {
			unavailable = append(unavailable, src.Name())
			continue
		}
		for i := range items {
			if sessionFilter != "" && items[i].SessionID != sessionFilter {
				continue
			}
			settled = append(settled, items[i])
		}
	}

	slices.SortFunc(settled, func(a, b Item) int {
		return compareDoneItems(&a, &b)
	})

	if afterKey != nil {
		start := len(settled)
		for i := range settled {
			if compareDoneKey(doneKeyFor(&settled[i]), *afterKey) > 0 {
				start = i
				break
			}
		}
		settled = settled[start:]
	}

	var nextCursor string
	if len(settled) > limit {
		settled = settled[:limit]
		last := settled[len(settled)-1]
		nextCursor = encodeDoneCursor(&last)
	}
	if settled == nil {
		settled = []Item{}
	}

	s.enrichSessions(ctx, ownerID, settled)
	s.enrichRewinds(ctx, settled)

	summary := &DoneSummary{StandingRules: []StandingRule{}}
	if s.standingRules != nil {
		rules, err := s.standingRules.ListStandingRules(ctx, ownerID, now)
		if err != nil {
			unavailable = append(unavailable, "standing_rules")
		} else if len(rules) > 0 {
			summary.StandingRules = rules
		}
	}
	if s.reviewerStats != nil {
		n, err := s.reviewerStats.CountApprovedSince(ctx, ownerID, since)
		if err != nil {
			unavailable = append(unavailable, "reviewer")
		} else {
			summary.ReviewerDecisions30d = n
		}
	}

	return ListResult{
		View:          ViewDone,
		Needs:         counts.Needs,
		UpdatesUnseen: 0,
		Items:         settled,
		NextCursor:    nextCursor,
		Unavailable:   dedupeStrings(unavailable),
		DoneSummary:   summary,
	}, nil
}

func (s *Service) Get(ctx context.Context, ownerID, kind, id string) (GetResult, error) {
	if s == nil {
		return GetResult{}, errorf(ErrorCodeUnavailable, "inbox service is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	kind = strings.TrimSpace(kind)
	id = strings.TrimSpace(id)
	if ownerID == "" || kind == "" || id == "" {
		return GetResult{}, errorf(ErrorCodeInvalidArgument, "owner_id, kind, and id are required")
	}
	now := s.now(time.Time{})

	openItems, _ := s.collectOpenItems(ctx, ownerID)
	for i := range openItems {
		if openItems[i].Kind == kind && openItems[i].ID == id {
			single := []Item{openItems[i]}
			s.enrichSessions(ctx, ownerID, single)
			return GetResult{Item: &single[0], Settled: false}, nil
		}
	}

	since := now.Add(-DoneRetention)
	for _, src := range s.doneSources {
		if src == nil {
			continue
		}
		items, err := src.SettledSince(ctx, ownerID, since)
		if err != nil {
			continue
		}
		for i := range items {
			if items[i].Kind == kind && items[i].ID == id {
				single := []Item{items[i]}
				s.enrichSessions(ctx, ownerID, single)
				s.enrichRewinds(ctx, single)
				return GetResult{Item: &single[0], Settled: true}, nil
			}
		}
	}

	return GetResult{}, errorf(ErrorCodeNotFound, "inbox item not found")
}

func (s *Service) collectOpenItems(ctx context.Context, ownerID string) (collected []Item, unavailable []string) {
	seenImprovementTokens := make(map[string]struct{})

	for _, src := range s.sources {
		if src == nil {
			continue
		}
		items, err := src.Open(ctx, ownerID)
		if err != nil {
			unavailable = append(unavailable, src.Name())
			continue
		}
		for i := range items {
			it := items[i]
			if it.Kind == KindImprovement && it.TokenID != "" {
				if _, dup := seenImprovementTokens[it.TokenID]; dup {
					continue
				}
				seenImprovementTokens[it.TokenID] = struct{}{}
			}
			collected = append(collected, it)
		}
	}
	return collected, unavailable
}

func (s *Service) enrichSessions(ctx context.Context, ownerID string, items []Item) {
	if s.sessions == nil || len(items) == 0 {
		return
	}
	seen := make(map[string]struct{})
	var ids []string
	for i := range items {
		sid := strings.TrimSpace(items[i].SessionID)
		if sid == "" || turn.IsReservedSessionID(sid) {
			continue
		}
		if _, ok := seen[sid]; !ok {
			seen[sid] = struct{}{}
			ids = append(ids, sid)
		}
	}
	if len(ids) == 0 {
		return
	}
	metaByID, err := s.sessions.LookupSessions(ctx, ownerID, ids)
	if err != nil {
		return
	}
	for i := range items {
		sid := strings.TrimSpace(items[i].SessionID)
		if sid == "" || turn.IsReservedSessionID(sid) {
			continue
		}
		meta, ok := metaByID[sid]
		if !ok || !meta.Exists {
			items[i].SessionMissing = true
			continue
		}
		if items[i].SessionTitle == "" {
			items[i].SessionTitle = meta.Title
		}
		if items[i].ProjectID == "" {
			items[i].ProjectID = meta.ProjectID
		}
		if items[i].ProjectName == "" {
			items[i].ProjectName = meta.ProjectName
		}
	}
}

func (s *Service) enrichRewinds(ctx context.Context, items []Item) {
	if s.rewinds == nil || len(items) == 0 {
		return
	}
	for i := range items {
		it := &items[i]
		if it.SessionMissing || it.SessionID == "" || it.TurnID == "" || turn.IsReservedSessionID(it.SessionID) {
			continue
		}
		if it.Kind != KindPermission && it.Kind != KindPurchase && it.Kind != KindQuestion {
			continue
		}
		info, err := s.rewinds.LookupRewind(ctx, it.SessionID, it.TurnID)
		if err == nil && info != nil {
			it.Rewind = info
		}
	}
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
