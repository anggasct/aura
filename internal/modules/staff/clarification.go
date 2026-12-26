package staff

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	maxStaffWakeupDepth    = 2
	maxQuestionRunes       = 1200
	maxContextSummaryRunes = 800
	maxAnswerRunes         = 4000
)

type ClarificationBus struct {
	mu            sync.RWMutex
	nextID        uint64
	subscribers   map[uint64]func(string)
	lifecycleSubs map[uint64]func(*ClarificationRecord)
	waiters       map[string]int
}

func NewClarificationBus() *ClarificationBus {
	return &ClarificationBus{
		subscribers:   make(map[uint64]func(string)),
		lifecycleSubs: make(map[uint64]func(*ClarificationRecord)),
		waiters:       make(map[string]int),
	}
}

func (b *ClarificationBus) TrackWaiters(childIDs []string) func() {
	if b == nil || len(childIDs) == 0 {
		return func() {}
	}
	tracked := make([]string, 0, len(childIDs))
	b.mu.Lock()
	if b.waiters == nil {
		b.waiters = make(map[string]int)
	}
	for _, id := range childIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			b.waiters[trimmed]++
			tracked = append(tracked, trimmed)
		}
	}
	b.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			for _, id := range tracked {
				if n := b.waiters[id]; n <= 1 {
					delete(b.waiters, id)
				} else {
					b.waiters[id] = n - 1
				}
			}
			b.mu.Unlock()
		})
	}
}

func (b *ClarificationBus) HasWaiter(childID string) bool {
	if b == nil || strings.TrimSpace(childID) == "" {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.waiters[strings.TrimSpace(childID)] > 0
}

func (b *ClarificationBus) ActiveWaiters() []string {
	if b == nil {
		return nil
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.waiters) == 0 {
		return nil
	}
	out := make([]string, 0, len(b.waiters))
	for id := range b.waiters {
		out = append(out, id)
	}
	return out
}

func (b *ClarificationBus) Subscribe(fn func(childID string)) func() {
	if b == nil || fn == nil {
		return func() {}
	}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	if b.subscribers == nil {
		b.subscribers = make(map[uint64]func(string))
	}
	b.subscribers[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.subscribers, id)
		b.mu.Unlock()
	}
}

func (b *ClarificationBus) SubscribeLifecycle(fn func(*ClarificationRecord)) func() {
	if b == nil || fn == nil {
		return func() {}
	}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	if b.lifecycleSubs == nil {
		b.lifecycleSubs = make(map[uint64]func(*ClarificationRecord))
	}
	b.lifecycleSubs[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.lifecycleSubs, id)
		b.mu.Unlock()
	}
}

func (b *ClarificationBus) NotifyLifecycle(rec *ClarificationRecord) {
	if b == nil || rec == nil || rec.TokenID == "" {
		return
	}
	cp := *rec
	b.mu.RLock()
	listeners := make([]func(*ClarificationRecord), 0, len(b.lifecycleSubs))
	for _, fn := range b.lifecycleSubs {
		listeners = append(listeners, fn)
	}
	b.mu.RUnlock()
	for _, fn := range listeners {
		fn(&cp)
	}
}

func (b *ClarificationBus) Notify(childID string) {
	if b == nil || childID == "" {
		return
	}
	b.mu.RLock()
	listeners := make([]func(string), 0, len(b.subscribers))
	for _, fn := range b.subscribers {
		listeners = append(listeners, fn)
	}
	b.mu.RUnlock()
	for _, fn := range listeners {
		fn(childID)
	}
}

type ClarificationSignalPayload struct {
	Status     string `json:"status"`
	Answer     string `json:"answer,omitempty"`
	AnsweredBy string `json:"answered_by,omitempty"`
	Tainted    bool   `json:"tainted"`
}

type AnswerInput struct {
	TokenID            string
	Answer             string
	AnsweredBy         string
	ParentSessionID    string
	CheckParentSession bool
	IsAgent            bool
	Tainted            bool
}

type ClarificationServiceDeps struct {
	Store   *SQLiteStore
	Backend DelegationBackend
	Signals SignalSender
	Secrets secret.Source
	Bus     *ClarificationBus
	OnOpen  func()
	Config  *Config
	Now     func() time.Time
}

type ClarificationService struct {
	store   *SQLiteStore
	backend DelegationBackend
	signals SignalSender
	secrets secret.Source
	bus     *ClarificationBus
	onOpen  func()
	cfg     *Config
	now     func() time.Time
}

func NewClarificationService(deps *ClarificationServiceDeps) (*ClarificationService, error) {
	if deps == nil {
		return nil, errNilArgument("deps")
	}
	if deps.Store == nil {
		return nil, errNilArgument("store")
	}
	if deps.Backend == nil {
		return nil, errNilArgument("backend")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	bus := deps.Bus
	if bus == nil {
		bus = NewClarificationBus()
	}
	return &ClarificationService{
		store:   deps.Store,
		backend: deps.Backend,
		signals: deps.Signals,
		secrets: deps.Secrets,
		bus:     bus,
		onOpen:  deps.OnOpen,
		cfg:     cfg,
		now:     now,
	}, nil
}

func (s *ClarificationService) Bus() *ClarificationBus {
	if s == nil {
		return nil
	}
	return s.bus
}

func (s *ClarificationService) Execute(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	return toolbroker.ToolResult{}, fault.Wrap(
		toolbroker.ResultCapabilityUnavailable,
		"ask_coordinator requires durable execution",
		Errorf(ErrorCodeUnavailable, "ask_coordinator requires durable execution"),
	)
}

func (s *ClarificationService) OpenWait(ctx context.Context, req *toolbroker.DurableWaitOpenRequest) (toolbroker.DurableWaitOpenResult, error) {
	if s == nil || s.store == nil || s.backend == nil {
		return toolbroker.DurableWaitOpenResult{}, fault.Wrap(
			toolbroker.ResultCapabilityUnavailable,
			"staff clarification service is unavailable",
			Errorf(ErrorCodeUnavailable, "staff clarification service is unavailable"),
		)
	}
	if req == nil || req.Request == nil {
		return toolbroker.DurableWaitOpenResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "durable wait request must not be nil")
	}
	if req.Request.PrincipalClass != principal.ClassOwner {
		return toolbroker.DurableWaitOpenResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "ask_coordinator is only available to owner principals")
	}
	if req.Request.Origin != turn.OriginChild {
		return toolbroker.DurableWaitOpenResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "ask_coordinator may only be called by delegated specialist child runs")
	}
	args, err := decodeAskCoordinatorArgs(req.Request.Arguments)
	if err != nil {
		return toolbroker.DurableWaitOpenResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", err.Error())
	}
	if err := s.screenText(ctx, args.Question, "question"); err != nil {
		return toolbroker.DurableWaitOpenResult{}, err
	}
	if args.ContextSummary != "" {
		if err := s.screenText(ctx, args.ContextSummary, "context_summary"); err != nil {
			return toolbroker.DurableWaitOpenResult{}, err
		}
	}

	clarificationID := req.RunKey + ":" + req.SignalName
	existing, found, err := s.store.GetByClarificationID(ctx, clarificationID)
	if err != nil {
		return toolbroker.DurableWaitOpenResult{}, err
	}
	if found {
		return toolbroker.DurableWaitOpenResult{
			TokenID:    existing.TokenID,
			SignalName: existing.SignalName,
			OpenedAt:   existing.CreatedAt,
			ExpiresAt:  existing.ExpiresAt,
		}, nil
	}

	childRec, found, err := s.backend.GetByChildSession(ctx, req.Request.SessionID)
	if err != nil {
		return toolbroker.DurableWaitOpenResult{}, err
	}
	if !found {
		return toolbroker.DurableWaitOpenResult{
			Refused: true,
			Failure: &toolbroker.DurableWaitFailure{
				Class:     toolbroker.ResultCapabilityUnavailable,
				ErrorCode: string(ErrorCodeNotFound),
				Detail:    "delegated child run record not found for session",
			},
		}, nil
	}
	if childRec.ParentWakeupDepth+1 > maxStaffWakeupDepth {
		return toolbroker.DurableWaitOpenResult{
			Refused: true,
			Failure: &toolbroker.DurableWaitFailure{
				Class:     toolbroker.ResultPolicyDenied,
				ErrorCode: string(ErrorCodeClarificationLimit),
				Detail:    "clarification wakeup depth limit exceeded",
			},
		}, nil
	}
	count, err := s.store.CountForChild(ctx, childRec.ChildID)
	if err != nil {
		return toolbroker.DurableWaitOpenResult{}, err
	}
	if count >= s.cfg.MaxClarificationsPerChild {
		return toolbroker.DurableWaitOpenResult{
			Refused: true,
			Failure: &toolbroker.DurableWaitFailure{
				Class:     toolbroker.ResultPolicyDenied,
				ErrorCode: string(ErrorCodeClarificationLimit),
				Detail:    fmt.Sprintf("clarification limit (%d) reached for this delegation", s.cfg.MaxClarificationsPerChild),
			},
		}, nil
	}

	now := req.OpenedAt.UTC()
	if now.IsZero() {
		now = s.now().UTC()
	}
	expiresAt := now.Add(time.Duration(s.cfg.ClarificationTimeout))
	if !req.ExplicitEnd.IsZero() && req.ExplicitEnd.Before(expiresAt) {
		expiresAt = req.ExplicitEnd.UTC()
	}
	tokenID, err := mintClarificationToken()
	if err != nil {
		return toolbroker.DurableWaitOpenResult{}, err
	}
	parentAgentID := strings.TrimSpace(childRec.ParentAgentID)
	if parentAgentID == "" {
		parentAgentID = "main"
	}
	specialistID := strings.TrimSpace(childRec.AgentID)
	if specialistID == "" {
		specialistID = strings.TrimSpace(req.Request.AgentID)
	}
	if specialistID == "" {
		specialistID = "main"
	}

	rec := &ClarificationRecord{
		TokenID:                tokenID,
		ClarificationID:        clarificationID,
		RunKey:                 req.RunKey,
		SignalName:             req.SignalName,
		ChildID:                childRec.ChildID,
		ChildSessionID:         childRec.ChildSessionID,
		SpecialistAgentID:      specialistID,
		ParentSessionID:        childRec.ParentSessionID,
		ParentTurnID:           childRec.ParentTurnID,
		ParentAgentID:          parentAgentID,
		ParentOrigin:           childRec.ParentOrigin,
		ParentReplyContextJSON: childRec.ParentReplyContextJSON,
		ParentWakeupDepth:      childRec.ParentWakeupDepth,
		Question:               args.Question,
		ContextSummary:         args.ContextSummary,
		Tainted:                req.Request.Tainted || childRec.Tainted,
		OwnerOnly:              childRec.Private,
		State:                  ClarificationStatePending,
		CreatedAt:              now,
		ExpiresAt:              expiresAt,
	}
	if err := s.store.Open(ctx, rec); err != nil {
		if fault.HasCode(err, ErrorCodeConflict) {
			replay, replayFound, replayErr := s.store.GetByClarificationID(ctx, clarificationID)
			if replayErr == nil && replayFound {
				return toolbroker.DurableWaitOpenResult{
					TokenID:    replay.TokenID,
					SignalName: replay.SignalName,
					OpenedAt:   replay.CreatedAt,
					ExpiresAt:  replay.ExpiresAt,
				}, nil
			}
			return toolbroker.DurableWaitOpenResult{
				Refused: true,
				Failure: &toolbroker.DurableWaitFailure{
					Class:     toolbroker.ResultPolicyDenied,
					ErrorCode: string(ErrorCodeConflict),
					Detail:    "another clarification is already pending for this delegation",
				},
			}, nil
		}
		return toolbroker.DurableWaitOpenResult{}, err
	}

	s.bus.Notify(rec.ChildID)
	s.bus.NotifyLifecycle(rec)
	if s.onOpen != nil && !rec.OwnerOnly && !s.bus.HasWaiter(rec.ChildID) {
		s.onOpen()
	}

	return toolbroker.DurableWaitOpenResult{
		TokenID:    rec.TokenID,
		SignalName: rec.SignalName,
		OpenedAt:   rec.CreatedAt,
		ExpiresAt:  rec.ExpiresAt,
	}, nil
}

func (s *ClarificationService) FinishWait(
	ctx context.Context,
	open *toolbroker.DurableWaitOpenResult,
	payload []byte,
	timedOut bool,
	endedAt time.Time,
) (toolbroker.ToolResult, error) {
	if timedOut {
		if s != nil && s.store != nil && open != nil && open.TokenID != "" {
			if endedAt.IsZero() {
				endedAt = s.now().UTC()
			}
			_ = s.store.MarkExpired(context.WithoutCancel(ctx), open.TokenID, endedAt)
		}
		return encodeAskCoordinatorResult(&ClarificationSignalPayload{Status: "timed_out"})
	}
	res, err := decodeClarificationSignal(payload)
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "clarification signal payload is unreadable")
	}
	if res.Status == "timed_out" || res.Status == "cancelled" {
		return encodeAskCoordinatorResult(&ClarificationSignalPayload{Status: res.Status})
	}
	if res.Status != "answered" || strings.TrimSpace(res.Answer) == "" {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "clarification signal payload has invalid status %q", res.Status)
	}
	return encodeAskCoordinatorResult(&res)
}

func (s *ClarificationService) CancelAndSignal(ctx context.Context, tokenID string, now time.Time) error {
	if s == nil || s.store == nil {
		return Errorf(ErrorCodeUnavailable, "staff clarification service is unavailable")
	}
	trimmed := strings.TrimSpace(tokenID)
	if trimmed == "" {
		return Errorf(ErrorCodeInvalidArgument, "token_id must not be blank")
	}
	if now.IsZero() {
		now = s.now().UTC()
	}
	existing, found, err := s.store.GetByToken(ctx, trimmed)
	if err != nil {
		return err
	}
	if !found {
		return Errorf(ErrorCodeNotFound, "clarification %q not found", trimmed)
	}
	if existing.State != ClarificationStatePending {
		return Errorf(ErrorCodeConflict, "clarification %q is already %s", trimmed, existing.State)
	}
	if err := s.store.MarkCancelled(ctx, trimmed, now); err != nil {
		return err
	}
	if s.bus != nil {
		existing.State = ClarificationStateCancelled
		s.bus.NotifyLifecycle(&existing)
	}
	if s.signals == nil || strings.TrimSpace(existing.RunKey) == "" || strings.TrimSpace(existing.SignalName) == "" {
		return Errorf(ErrorCodeUnavailable, "clarification signal sender is unavailable")
	}
	payload, err := json.Marshal(ClarificationSignalPayload{Status: "cancelled"})
	if err != nil {
		return Wrapf(ErrorCodeUnavailable, err, "encode clarification cancel signal")
	}
	if err := s.signals.Signal(ctx, existing.RunKey, existing.SignalName, payload); err != nil {
		return Wrapf(ErrorCodeUnavailable, err, "deliver clarification cancel signal")
	}
	return nil
}

func (s *ClarificationService) CancelWait(ctx context.Context, tokenID string, now time.Time) error {
	if s == nil || s.store == nil {
		return Errorf(ErrorCodeUnavailable, "staff clarification service is unavailable")
	}
	if strings.TrimSpace(tokenID) == "" {
		return nil
	}
	if now.IsZero() {
		now = s.now().UTC()
	}
	existing, found, _ := s.store.GetByToken(ctx, tokenID)
	if err := s.store.MarkCancelled(ctx, tokenID, now); err != nil {
		return err
	}
	if found && s.bus != nil {
		existing.State = ClarificationStateCancelled
		s.bus.NotifyLifecycle(&existing)
	}
	return nil
}

func (s *ClarificationService) PrepareAnswer(ctx context.Context, in *AnswerInput) (ClarificationRecord, []byte, error) {
	if s == nil || s.store == nil {
		return ClarificationRecord{}, nil, Errorf(ErrorCodeUnavailable, "staff clarification service is unavailable")
	}
	if in == nil {
		return ClarificationRecord{}, nil, errNilArgument("input")
	}
	tokenID := strings.TrimSpace(in.TokenID)
	if tokenID == "" {
		return ClarificationRecord{}, nil, Errorf(ErrorCodeInvalidArgument, "token_id must not be blank")
	}
	answer := strings.TrimSpace(in.Answer)
	if answer == "" || utf8.RuneCountInString(answer) > maxAnswerRunes {
		return ClarificationRecord{}, nil, Errorf(ErrorCodeInvalidArgument, "answer must be between 1 and %d runes", maxAnswerRunes)
	}
	if hasDisallowedControlOrBidi(answer) {
		return ClarificationRecord{}, nil, Errorf(ErrorCodeInvalidArgument, "answer contains disallowed control or formatting characters")
	}
	if err := s.screenAnswer(ctx, answer); err != nil {
		return ClarificationRecord{}, nil, err
	}

	existing, found, err := s.store.GetByToken(ctx, tokenID)
	if err != nil {
		return ClarificationRecord{}, nil, err
	}
	if !found {
		return ClarificationRecord{}, nil, Errorf(ErrorCodeNotFound, "clarification %q not found", tokenID)
	}
	if in.CheckParentSession && strings.TrimSpace(in.ParentSessionID) != existing.ParentSessionID {
		return ClarificationRecord{}, nil, Errorf(ErrorCodePermissionDenied, "session does not own clarification %q", tokenID)
	}
	if existing.OwnerOnly && in.IsAgent {
		return ClarificationRecord{}, nil, Errorf(ErrorCodePermissionDenied, "private worker questions may only be answered by the owner")
	}

	answeredBy := strings.TrimSpace(in.AnsweredBy)
	if answeredBy == "" {
		answeredBy = existing.ParentAgentID
	}
	rec, err := s.store.MarkAnswered(ctx, tokenID, answer, answeredBy, s.now().UTC())
	if err != nil {
		return ClarificationRecord{}, nil, err
	}
	if s.bus != nil {
		s.bus.NotifyLifecycle(&rec)
	}
	payload, err := json.Marshal(ClarificationSignalPayload{
		Status:     "answered",
		Answer:     answer,
		AnsweredBy: answeredBy,
		Tainted:    in.Tainted,
	})
	if err != nil {
		return ClarificationRecord{}, nil, Wrapf(ErrorCodeUnavailable, err, "encode clarification answer signal")
	}
	return rec, payload, nil
}

func (s *ClarificationService) DeliverAnswerSignal(ctx context.Context, rec *ClarificationRecord, payload []byte) error {
	if s == nil || s.signals == nil {
		return Errorf(ErrorCodeUnavailable, "clarification signal sender is unavailable")
	}
	if rec == nil {
		return errNilArgument("record")
	}
	if err := s.signals.Signal(ctx, rec.RunKey, rec.SignalName, payload); err != nil {
		return Wrapf(ErrorCodeUnavailable, err, "deliver clarification answer signal")
	}
	return nil
}

func (s *ClarificationService) CancelByParentTurn(ctx context.Context, parentSessionID, parentTurnID string) error {
	if s == nil || s.store == nil {
		return Errorf(ErrorCodeUnavailable, "staff clarification service is unavailable")
	}
	if strings.TrimSpace(parentSessionID) == "" || strings.TrimSpace(parentTurnID) == "" {
		return nil
	}
	var cancelled []ClarificationRecord
	if err := s.store.RunInTx(ctx, func(txCtx context.Context) error {
		var err error
		cancelled, err = s.store.CancelByParentTurn(txCtx, parentSessionID, parentTurnID, s.now().UTC())
		return err
	}); err != nil {
		return err
	}
	if s.bus != nil {
		for i := range cancelled {
			cancelled[i].State = ClarificationStateCancelled
			s.bus.NotifyLifecycle(&cancelled[i])
		}
	}
	return nil
}

func (s *ClarificationService) ExpireOverdueAndSignal(ctx context.Context, limit int) (int, error) {
	if s == nil || s.store == nil {
		return 0, Errorf(ErrorCodeUnavailable, "staff clarification service is unavailable")
	}
	if limit <= 0 {
		limit = 64
	}
	expired, err := s.store.ExpireOverdue(ctx, s.now().UTC(), limit)
	if err != nil {
		return 0, err
	}
	if s.bus != nil {
		for i := range expired {
			expired[i].State = ClarificationStateExpired
			s.bus.NotifyLifecycle(&expired[i])
		}
	}
	if len(expired) == 0 || s.signals == nil {
		return len(expired), nil
	}
	payload, err := json.Marshal(ClarificationSignalPayload{Status: "timed_out"})
	if err != nil {
		return len(expired), err
	}
	for i := range expired {
		_ = s.signals.Signal(ctx, expired[i].RunKey, expired[i].SignalName, payload)
	}
	return len(expired), nil
}

func (s *ClarificationService) Prune(ctx context.Context, limit int) (int64, error) {
	if s == nil || s.store == nil {
		return 0, Errorf(ErrorCodeUnavailable, "staff clarification service is unavailable")
	}
	if limit <= 0 {
		limit = 256
	}
	cutoff := s.now().UTC().Add(-time.Duration(s.cfg.RetentionTTL))
	return s.store.Prune(ctx, cutoff, limit)
}

func (s *ClarificationService) screenText(ctx context.Context, text, field string) error {
	var screen secret.Screen
	if s.secrets != nil {
		snap, err := s.secrets.Snapshot(ctx)
		if err != nil {
			return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "clarification %s secret screening failed closed", field)
		}
		screen = snap
	}
	if _, matched := secret.MatchSensitive(text, screen); matched {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "clarification %s contains sensitive content and failed closed", field)
	}
	return nil
}

func (s *ClarificationService) screenAnswer(ctx context.Context, text string) error {
	var screen secret.Screen
	if s.secrets != nil {
		snap, err := s.secrets.Snapshot(ctx)
		if err != nil {
			return Errorf(ErrorCodePermissionDenied, "clarification answer secret screening failed closed")
		}
		screen = snap
	}
	if _, matched := secret.MatchSensitive(text, screen); matched {
		return Errorf(ErrorCodePermissionDenied, "clarification answer contains sensitive content and failed closed")
	}
	return nil
}

func decodeClarificationSignal(raw []byte) (ClarificationSignalPayload, error) {
	var payload ClarificationSignalPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ClarificationSignalPayload{}, err
	}
	return payload, nil
}

func encodeAskCoordinatorResult(res *ClarificationSignalPayload) (toolbroker.ToolResult, error) {
	encoded, err := json.Marshal(res)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return toolbroker.ToolResult{
		Class:     toolbroker.ResultOK,
		Output:    encoded,
		Untrusted: res.Tainted,
	}, nil
}

func mintClarificationToken() (string, error) {
	var raw [15]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("mint clarification token: %w", err)
	}
	return "sc_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])), nil
}

func hasDisallowedControlOrBidi(text string) bool {
	for _, r := range text {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return true
		}
		switch r {
		case '\u200e', '\u200f', '\u202a', '\u202b', '\u202c', '\u202d', '\u202e',
			'\u2066', '\u2067', '\u2068', '\u2069', '\ufeff':
			return true
		}
	}
	return false
}
