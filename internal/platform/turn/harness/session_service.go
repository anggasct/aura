package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const maxEventLoad = 1 << 20

var ErrStateKeyNotExist = errors.New("state key does not exist")

type sessionEventSnapshot struct {
	sessionID string
	events    []turn.Event
	decoded   map[uint64]*llm.Event
}

type SessionService struct {
	sessions      SessionPort
	historyAuthor string
	leaveOutTurn  string
	compaction    *sessionCompaction
	preloaded     *sessionEventSnapshot
	current       atomic.Pointer[turnSession]

	errMu   sync.Mutex
	loadErr error
}

type SessionPort interface {
	Create(ctx context.Context, sess *turn.Session) error
	Get(ctx context.Context, sessionID string) (turn.Session, error)
	ListEvents(ctx context.Context, sessionID string, afterSequence uint64, limit int) ([]turn.Event, error)
}

func NewSessionService(sessions SessionPort) (*SessionService, error) {
	if sessions == nil {
		return nil, invalidArgument("session port must not be nil")
	}
	return &SessionService{sessions: sessions}, nil
}

func (s *SessionService) recordEventsError(err error) {
	if s == nil || err == nil {
		return
	}
	s.errMu.Lock()
	defer s.errMu.Unlock()
	if s.loadErr == nil {
		s.loadErr = err
	}
}

func (s *SessionService) clearEventsError() {
	if s == nil {
		return
	}
	s.errMu.Lock()
	defer s.errMu.Unlock()
	s.loadErr = nil
}

func (s *SessionService) eventsError() error {
	if s == nil {
		return invalidArgument("session service must not be nil")
	}
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.loadErr
}

type SessionState interface {
	Get(key string) (any, error)
	Set(key string, value any) error
	All() iter.Seq2[string, any]
}

type SessionEvents interface {
	All() iter.Seq[*llm.Event]
	Len() int
	At(i int) *llm.Event
}

type Session interface {
	ID() string
	UserID() string
	State() SessionState
	Events() SessionEvents
}

type CreateSessionRequest struct {
	UserID    string
	SessionID string
	State     map[string]any
}

type turnSession struct {
	id             string
	userID         string
	metadata       json.RawMessage
	events         func() ([]*llm.Event, error)
	loadRaw        func() ([]turn.Event, map[uint64]*llm.Event, error)
	compact        func(step uint64, prior, current []turn.Event, appended []*llm.Event) (*CompactionResult, error)
	toolTextBytes  func(appended []*llm.Event) int
	highWaterRatio float64
	onEventsError  func(error)
	onAppend       func()

	mu                     sync.Mutex
	appended               []*llm.Event
	view                   []*llm.Event
	viewErr                error
	viewed                 bool
	priorLoaded            bool
	priorRaw               []turn.Event
	priorBySeq             map[uint64]*llm.Event
	compactedBase          []*llm.Event
	hasCompacted           bool
	compactStep            uint64
	lastUsedTokens         int
	lastCompactUsedTokens  int
	lastCompactAppendedLen int
	lastCompactToolBytes   int
	lastEffective          int
	hasBudgetStats         bool
}

func (s *turnSession) lastBudgetStats() (used, effective int, ok bool) {
	if s == nil {
		return 0, 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastUsedTokens, s.lastEffective, s.hasBudgetStats
}

func (s *turnSession) ID() string     { return s.id }
func (s *turnSession) UserID() string { return s.userID }

func (s *turnSession) State() SessionState {
	values := map[string]any{}
	if len(s.metadata) > 0 {
		_ = json.Unmarshal(s.metadata, &values)
	}
	return sessionStateMap{values: values}
}

func (s *turnSession) Events() SessionEvents {
	return &sessionEventsView{load: s.merged, onErr: s.onEventsError}
}

func (s *turnSession) merged() ([]*llm.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.viewed {
		return s.view, s.viewErr
	}
	if s.compact == nil {
		stored, err := s.events()
		if err != nil {
			s.view, s.viewErr, s.viewed = nil, err, true
			return nil, err
		}
		out := mergeEvents(stored, s.appended)
		s.view, s.viewErr, s.viewed = out, nil, true
		return out, nil
	}
	if !s.priorLoaded {
		raw, bySeq, err := s.loadRaw()
		if err != nil {
			s.view, s.viewErr, s.viewed = nil, err, true
			return nil, err
		}
		s.priorRaw = raw
		s.priorBySeq = bySeq
		s.priorLoaded = true
	}
	if !s.hasCompacted && len(s.appended) == 0 {
		out := make([]*llm.Event, 0, len(s.priorRaw))
		for i := range s.priorRaw {
			out = append(out, s.priorBySeq[s.priorRaw[i].Sequence])
		}
		return out, nil
	}
	if s.hasCompacted && hasPendingFunctionCall(s.appended) {
		out := mergeEvents(s.compactedBase, s.appended)
		s.view, s.viewErr, s.viewed = out, nil, true
		return out, nil
	}
	var toolBase []*llm.Event
	if s.hasCompacted {
		toolBase = s.compactedBase
	} else {
		toolBase = make([]*llm.Event, 0, len(s.priorRaw))
		for i := range s.priorRaw {
			toolBase = append(toolBase, s.priorBySeq[s.priorRaw[i].Sequence])
		}
	}
	toolEvents := mergeEvents(toolBase, s.appended)
	curToolBytes := 0
	if s.toolTextBytes != nil {
		curToolBytes = s.toolTextBytes(toolEvents)
	}
	if s.hasCompacted && s.lastEffective > 0 && s.highWaterRatio > 0 && s.highWaterRatio < 1 {
		deltaTokens := 0
		for _, ev := range s.appended[s.lastCompactAppendedLen:] {
			deltaTokens += estimateLLMEventTokens(ev)
		}
		if extraToolBytes := curToolBytes - s.lastCompactToolBytes; extraToolBytes > 0 {
			deltaTokens += extraToolBytes
		}
		estimatedTotal := s.lastCompactUsedTokens + deltaTokens
		threshold := int(float64(s.lastEffective) * s.highWaterRatio)
		if estimatedTotal < threshold {
			s.lastUsedTokens = estimatedTotal
			s.view, s.viewErr, s.viewed = toolEvents, nil, true
			return toolEvents, nil
		}
	}
	currentRows := make([]turn.Event, 0, len(s.appended))
	for _, ev := range s.appended {
		re, err := turnstore.RuntimeEventFromLLM(s.id, "", ev)
		if err != nil {
			s.view, s.viewErr, s.viewed = nil, err, true
			return nil, err
		}
		currentRows = append(currentRows, re)
	}
	s.compactStep++
	res, err := s.compact(s.compactStep, s.priorRaw, currentRows, toolEvents)
	if err != nil {
		s.view, s.viewErr, s.viewed = nil, err, true
		return nil, err
	}
	if res != nil {
		s.lastUsedTokens = res.UsedTokens
		s.lastCompactUsedTokens = res.UsedTokens
		s.lastEffective = res.Effective
		s.lastCompactAppendedLen = len(s.appended)
		s.lastCompactToolBytes = curToolBytes
		s.hasBudgetStats = true
	}
	base, err := materializeCompactedEvents(res, s.priorBySeq)
	if err != nil {
		s.view, s.viewErr, s.viewed = nil, err, true
		return nil, err
	}
	s.compactedBase = base
	s.hasCompacted = true
	out := mergeEvents(base, s.appended)
	s.view, s.viewErr, s.viewed = out, nil, true
	return out, nil
}

func mergeEvents(stored, extra []*llm.Event) []*llm.Event {
	if len(extra) == 0 {
		return stored
	}
	seen := make(map[string]struct{}, len(stored)+len(extra))
	for _, ev := range stored {
		if ev != nil {
			seen[ev.ID] = struct{}{}
		}
	}
	out := make([]*llm.Event, 0, len(stored)+len(extra))
	out = append(out, stored...)
	for _, ev := range extra {
		if ev == nil {
			continue
		}
		if _, ok := seen[ev.ID]; ok {
			continue
		}
		seen[ev.ID] = struct{}{}
		out = append(out, ev)
	}
	return out
}

func (s *turnSession) appendInMemory(ev *llm.Event) {
	if s == nil || ev == nil || ev.Partial {
		return
	}
	s.mu.Lock()
	s.appended = append(s.appended, ev)
	s.view, s.viewErr, s.viewed = nil, nil, false
	onAppend := s.onAppend
	s.mu.Unlock()
	if onAppend != nil {
		onAppend()
	}
}

type sessionStateMap struct {
	values map[string]any
}

func (s sessionStateMap) Get(key string) (any, error) {
	v, ok := s.values[key]
	if !ok {
		return nil, ErrStateKeyNotExist
	}
	return v, nil
}

func (s sessionStateMap) Set(key string, value any) error {
	return errors.New("session state is read-only; state delta belongs in the event")
}

func (s sessionStateMap) All() iter.Seq2[string, any] {
	return func(yield func(string, any) bool) {
		for k, v := range s.values {
			if !yield(k, v) {
				return
			}
		}
	}
}

type sessionEventsView struct {
	load  func() ([]*llm.Event, error)
	onErr func(error)
	cache []*llm.Event
	err   error
}

func (e *sessionEventsView) loadOnce() {
	if e.cache != nil || e.err != nil {
		return
	}
	e.cache, e.err = e.load()
	if e.err != nil && e.onErr != nil {
		e.onErr(e.err)
	}
}

func (e *sessionEventsView) All() iter.Seq[*llm.Event] {
	return func(yield func(*llm.Event) bool) {
		e.loadOnce()
		if e.err != nil {
			return
		}
		for _, ev := range e.cache {
			if !yield(ev) {
				return
			}
		}
	}
}

func (e *sessionEventsView) Len() int {
	e.loadOnce()
	return len(e.cache)
}

func (e *sessionEventsView) At(i int) *llm.Event {
	e.loadOnce()
	if i < 0 || i >= len(e.cache) {
		return nil
	}
	return e.cache[i]
}

func (s *SessionService) Create(ctx context.Context, req *CreateSessionRequest) (Session, error) {
	if s == nil {
		return nil, invalidArgument("session service must not be nil")
	}
	if req == nil {
		return nil, invalidArgument("create request must not be nil")
	}
	if req.UserID == "" {
		return nil, invalidArgument("user id must not be empty")
	}
	id := req.SessionID
	if id == "" {
		id = runtimeengine.NewTurnID()
	}
	state := req.State
	if state == nil {
		state = map[string]any{}
	}
	metadata, err := json.Marshal(state)
	if err != nil {
		return nil, fmt.Errorf("marshal session state: %w", err)
	}
	now := time.Now().UTC()
	stored := &turn.Session{
		ID:        id,
		OwnerID:   req.UserID,
		Metadata:  metadata,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.sessions.Create(ctx, stored); err != nil {
		return nil, err
	}
	return &turnSession{
		id:            id,
		userID:        req.UserID,
		metadata:      metadata,
		events:        func() ([]*llm.Event, error) { return []*llm.Event{}, nil },
		onEventsError: s.recordEventsError,
		onAppend:      s.clearEventsError,
	}, nil
}

func (s *SessionService) Get(ctx context.Context, sessionID string) (Session, error) {
	return s.open(ctx, sessionID)
}

func (s *SessionService) open(ctx context.Context, sessionID string) (*turnSession, error) {
	if s == nil {
		return nil, invalidArgument("session service must not be nil")
	}
	stored, err := s.sessions.Get(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	loaded := &turnSession{
		id:            stored.ID,
		userID:        stored.OwnerID,
		metadata:      stored.Metadata,
		events:        func() ([]*llm.Event, error) { return s.loadEvents(ctx, stored.ID) },
		onEventsError: s.recordEventsError,
		onAppend:      s.clearEventsError,
	}
	if s.compaction != nil {
		cfg := s.compaction
		ratio := cfg.highWaterRatio
		if !(ratio > 0 && ratio < 1) {
			ratio = defaultContextHighWaterRatio
		}
		loaded.highWaterRatio = ratio
		loaded.toolTextBytes = func(appended []*llm.Event) int {
			return len(toolDefinitionsText(cfg.coreTools, cfg.operationPlan, cfg.operationBinding, appended))
		}
		loaded.loadRaw = func() ([]turn.Event, map[uint64]*llm.Event, error) {
			return s.loadRawAndEvents(ctx, stored.ID)
		}
		loaded.compact = func(step uint64, prior, current []turn.Event, appended []*llm.Event) (*CompactionResult, error) {
			return compactWithJournal(ctx, cfg, stored.ID, step, prior, current, appended)
		}
	}
	s.clearEventsError()
	s.current.Store(loaded)
	return loaded, nil
}

func (s *SessionService) lastBudgetStats() (used, effective int, ok bool) {
	if s == nil {
		return 0, 0, false
	}
	return s.current.Load().lastBudgetStats()
}

func (s *SessionService) CurrentEvents(sessionID string) ([]*llm.Event, error) {
	if s == nil {
		return nil, invalidArgument("session service must not be nil")
	}
	current := s.current.Load()
	if current == nil || current.ID() != sessionID {
		return nil, invalidArgument("the session has not been opened for this turn")
	}
	return current.merged()
}

func (s *SessionService) AppendEvent(_ context.Context, cur Session, ev *llm.Event) error {
	if s == nil {
		return invalidArgument("session service must not be nil")
	}
	if cur == nil {
		return invalidArgument("session must not be nil")
	}
	if ev == nil {
		return invalidArgument("event must not be nil")
	}
	if _, err := turnstore.RuntimeEventFromLLM(cur.ID(), "", ev); err != nil {
		return err
	}
	if inner, ok := cur.(*turnSession); ok {
		inner.appendInMemory(ev)
	}
	return nil
}

func (s *SessionService) loadEvents(ctx context.Context, sessionID string) ([]*llm.Event, error) {
	raw, bySeq, err := s.loadRawAndEvents(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	events := make([]*llm.Event, 0, len(raw))
	for i := range raw {
		events = append(events, bySeq[raw[i].Sequence])
	}
	return events, nil
}

func (s *SessionService) loadRawAndEvents(ctx context.Context, sessionID string) ([]turn.Event, map[uint64]*llm.Event, error) {
	var (
		stored  []turn.Event
		decoded map[uint64]*llm.Event
	)
	if s.preloaded != nil && s.preloaded.sessionID == sessionID {
		stored = s.preloaded.events
		decoded = s.preloaded.decoded
	} else {
		var err error
		stored, err = s.sessions.ListEvents(ctx, sessionID, 0, maxEventLoad)
		if err != nil {
			return nil, nil, err
		}
	}
	raw := make([]turn.Event, 0, len(stored))
	bySeq := make(map[uint64]*llm.Event, len(stored))
	for i := range stored {
		if stored[i].Kind != turnstore.EventKindMessage {
			continue
		}
		if s.leaveOutTurn != "" && stored[i].TurnID == s.leaveOutTurn {
			continue
		}
		var ev *llm.Event
		if cached, ok := decoded[stored[i].Sequence]; ok && cached != nil {
			copied := *cached
			ev = &copied
		} else {
			var err error
			ev, err = turnstore.RuntimeEventToLLM(&stored[i])
			if err != nil {
				return nil, nil, err
			}
		}
		if s.historyAuthor != "" && ev.Author != userAuthor {
			ev.Author = s.historyAuthor
		}
		raw = append(raw, stored[i])
		bySeq[stored[i].Sequence] = ev
	}
	return raw, bySeq, nil
}
