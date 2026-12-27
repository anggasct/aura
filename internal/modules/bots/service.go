package bots

import (
	"cmp"
	"context"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	DefaultPaceWindow         = time.Minute
	DefaultOverLimitThreshold = 100
	DefaultOverLimitWindow    = time.Hour
	DefaultSilenceDuration    = 24 * time.Hour
	maxTrackedPeople          = 10000

	DefaultLimitMessage = "I've reached today's message limit for this chat. Please try again tomorrow."
	DefaultSpendMessage = "This bot has reached its daily limit. Please try again tomorrow."
	DefaultAwayMessage  = "I'm paused right now. Please try again later."
)

type SpendLedger interface {
	SetScopeCap(ctx context.Context, scopeKey string, capMicros int64) error
	ScopeStatus(ctx context.Context, scopeKey string) (*usage.ScopeStatus, error)
}

type PairingCleaner interface {
	ClearPendingForScope(ctx context.Context, principalID, scope string) error
}

type SilenceObserver func(ctx context.Context, botID, principalID, displayName string, until time.Time)

type SpendCapObserver func(ctx context.Context, botID string, capMicros int64)

type AdmitOutcome string

const (
	OutcomeAllowed     AdmitOutcome = "allowed"
	OutcomeBlocked     AdmitOutcome = "blocked"
	OutcomeSilent      AdmitOutcome = "silent"
	OutcomeRateLimited AdmitOutcome = "rate_limited"
	OutcomeDailyLimit  AdmitOutcome = "daily_limit"
)

type AdmitInput struct {
	BotID             string
	PrincipalID       string
	Account           string
	DisplayName       string
	Username          string
	MessagesPerPerson int
	SpendPerDayMicros int64
	MaxPerMinute      int
	FirstMessage      string
	SkipDailyCount    bool
}

type AdmitResult struct {
	Outcome               AdmitOutcome
	ReplyText             string
	DisclosureText        string
	BudgetScopeKey        string
	BudgetScopeCapMicros  int64
	BudgetUnpricedMaxRuns int
	SilentUntil           time.Time
	RetryAfter            time.Duration
}

type ServiceDeps struct {
	Store             *Store
	SpendLedger       SpendLedger
	PairingCleaner    PairingCleaner
	Location          *time.Location
	Now               func() time.Time
	OnSilenced        SilenceObserver
	OnSpendCapReached SpendCapObserver
	Logger            *slog.Logger
}

type personKey struct {
	botID       string
	principalID string
}

type paceEntry struct {
	at time.Time
	id uint64
}

type Service struct {
	store             *Store
	spendLedger       SpendLedger
	pairingCleaner    PairingCleaner
	loc               *time.Location
	now               func() time.Time
	onSilenced        SilenceObserver
	onSpendCapReached SpendCapObserver
	logger            *slog.Logger

	mu              sync.Mutex
	nextPaceID      uint64
	paceEvents      map[personKey][]paceEntry
	overLimitEvents map[personKey][]time.Time
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "bots service requires a store")
	}
	loc := deps.Location
	if loc == nil {
		loc = time.UTC
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		store:             deps.Store,
		spendLedger:       deps.SpendLedger,
		pairingCleaner:    deps.PairingCleaner,
		loc:               loc,
		now:               now,
		onSilenced:        deps.OnSilenced,
		onSpendCapReached: deps.OnSpendCapReached,
		logger:            logger,
		paceEvents:        make(map[personKey][]paceEntry),
		overLimitEvents:   make(map[personKey][]time.Time),
	}, nil
}

func (s *Service) Location() *time.Location {
	if s == nil || s.loc == nil {
		return time.UTC
	}
	return s.loc
}

func (s *Service) DayFor(at time.Time) string {
	return usage.DayWindow(at, s.Location())
}

func (s *Service) BotScopeKey(botID string, at time.Time) string {
	return usage.BotScopeKey(botID, at, s.Location())
}

func (s *Service) IsBlocked(ctx context.Context, botID, principalID string) (bool, error) {
	if s == nil || s.store == nil {
		return false, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	return s.store.IsBlocked(ctx, botID, principalID)
}

func (s *Service) Block(ctx context.Context, scope, principalID, blockedBy string) error {
	if s == nil || s.store == nil {
		return errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	if err := s.store.Block(ctx, scope, principalID, blockedBy); err != nil {
		return err
	}
	if s.pairingCleaner != nil {
		if err := s.pairingCleaner.ClearPendingForScope(ctx, principalID, scope); err != nil {
			s.logger.WarnContext(ctx, "failed to clear pending pairing after block", "component", "bots", "error", err)
		}
	}
	return nil
}

func (s *Service) Unblock(ctx context.Context, scope, principalID string) (bool, error) {
	if s == nil || s.store == nil {
		return false, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	return s.store.Unblock(ctx, scope, principalID)
}

func (s *Service) RecordPerson(ctx context.Context, in *PersonUpsert) (Person, error) {
	if s == nil || s.store == nil {
		return Person{}, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	return s.store.UpsertPerson(ctx, in)
}

func (s *Service) GetPerson(ctx context.Context, botID, principalID string) (Person, bool, error) {
	if s == nil || s.store == nil {
		return Person{}, false, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	return s.store.GetPerson(ctx, botID, principalID)
}

func (s *Service) LatestPersonByPrincipal(ctx context.Context, principalID string) (Person, bool, error) {
	if s == nil || s.store == nil {
		return Person{}, false, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	return s.store.LatestPersonByPrincipal(ctx, principalID)
}

func (s *Service) ListPeople(ctx context.Context, botID string, limit int) ([]Person, error) {
	if s == nil || s.store == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	return s.store.ListPeople(ctx, botID, limit)
}

func (s *Service) EffectiveSpendCap(ctx context.Context, botID string, baseSpendMicros int64, at time.Time) (capMicros int64, unpricedMaxRuns int, err error) {
	if s == nil || s.store == nil {
		return 0, 0, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	if baseSpendMicros < 0 {
		return 0, 0, errorf(ErrorCodeInvalidArgument, "base spend must not be negative")
	}
	if baseSpendMicros == 0 {
		baseSpendMicros = auraagent.DefaultBotSpendPerDayMicros
	}
	day := s.DayFor(at)
	extra, err := s.store.ExtraSpendMicros(ctx, botID, day)
	if err != nil {
		return 0, 0, err
	}
	unpriced := usage.DefaultBotUnpricedAnswers
	if extra > 0 {
		steps := extra / DefaultExtraSpendMicros
		if steps > int64((math.MaxInt-unpriced)/DefaultUnpricedExtra) {
			unpriced = math.MaxInt
		} else {
			unpriced += int(steps) * DefaultUnpricedExtra
		}
	}
	return addInt64Saturated(baseSpendMicros, extra), unpriced, nil
}

func (s *Service) AdmitMessage(ctx context.Context, in *AdmitInput) (AdmitResult, error) {
	if s == nil || s.store == nil {
		return AdmitResult{}, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	if in == nil {
		return AdmitResult{}, errorf(ErrorCodeInvalidArgument, "admit input must not be nil")
	}
	botID := strings.TrimSpace(in.BotID)
	principalID := strings.TrimSpace(in.PrincipalID)
	if botID == "" || principalID == "" {
		return AdmitResult{}, errorf(ErrorCodeInvalidArgument, "bot id and principal id are required")
	}
	if in.MessagesPerPerson < 0 || in.SpendPerDayMicros < 0 || in.MaxPerMinute < 0 {
		return AdmitResult{}, errorf(ErrorCodeInvalidArgument, "bot limits must not be negative")
	}
	blocked, err := s.store.IsBlocked(ctx, botID, principalID)
	if err != nil {
		return AdmitResult{}, err
	}
	if blocked {
		return AdmitResult{Outcome: OutcomeBlocked}, nil
	}
	now := s.now().UTC()
	day := s.DayFor(now)
	silent, until, err := s.store.IsSilent(ctx, botID, principalID, now)
	if err != nil {
		return AdmitResult{}, err
	}
	if silent {
		return AdmitResult{Outcome: OutcomeSilent, SilentUntil: until}, nil
	}
	maxPerMin := in.MaxPerMinute
	if maxPerMin == 0 {
		maxPerMin = auraagent.DefaultBotPacePerMinute
	}
	allowed, retryAfter, slotID := s.reservePaceSlot(botID, principalID, maxPerMin, now)
	if !allowed {
		silenced, silentUntil, oErr := s.recordOverLimitHit(ctx, botID, principalID, in.DisplayName, day, now)
		if oErr != nil {
			return AdmitResult{}, oErr
		}
		if silenced {
			return AdmitResult{Outcome: OutcomeSilent, SilentUntil: silentUntil}, nil
		}
		return AdmitResult{Outcome: OutcomeRateLimited, RetryAfter: retryAfter}, nil
	}
	committed := false
	defer func() {
		if !committed {
			s.releasePaceSlot(botID, principalID, slotID)
		}
	}()

	if !in.SkipDailyCount {
		baseLimit := in.MessagesPerPerson
		if baseLimit == 0 {
			baseLimit = auraagent.DefaultBotMessagesPerPerson
		}
		daily, dErr := s.store.AdmitDailyMessage(ctx, botID, principalID, day, baseLimit, now)
		if dErr != nil {
			return AdmitResult{}, dErr
		}
		if daily.Silent {
			return AdmitResult{Outcome: OutcomeSilent, SilentUntil: daily.SilentUntil}, nil
		}
		if daily.Exceeded {
			silenced, silentUntil, oErr := s.recordOverLimitHit(ctx, botID, principalID, in.DisplayName, day, now)
			if oErr != nil {
				return AdmitResult{}, oErr
			}
			if silenced {
				return AdmitResult{Outcome: OutcomeSilent, SilentUntil: silentUntil}, nil
			}
			reply := ""
			if daily.SendLimitNotice {
				reply = DefaultLimitMessage
			}
			return AdmitResult{Outcome: OutcomeDailyLimit, ReplyText: reply}, nil
		}
	}

	if _, err := s.store.UpsertPerson(ctx, &PersonUpsert{
		BotID:       botID,
		PrincipalID: principalID,
		Account:     in.Account,
		DisplayName: in.DisplayName,
		Username:    in.Username,
		SeenAt:      now,
	}); err != nil {
		return AdmitResult{}, err
	}
	committed = true

	disclosure := ""
	if text := strings.TrimSpace(in.FirstMessage); text != "" {
		claimed, cErr := s.store.ClaimAssistantDisclosure(ctx, botID, principalID)
		if cErr != nil {
			return AdmitResult{}, cErr
		}
		if claimed {
			disclosure = text
		}
	}

	capMicros, unpricedRuns, err := s.EffectiveSpendCap(ctx, botID, in.SpendPerDayMicros, now)
	if err != nil {
		return AdmitResult{}, err
	}

	return AdmitResult{
		Outcome:               OutcomeAllowed,
		DisclosureText:        disclosure,
		BudgetScopeKey:        s.BotScopeKey(botID, now),
		BudgetScopeCapMicros:  capMicros,
		BudgetUnpricedMaxRuns: unpricedRuns,
	}, nil
}

func (s *Service) CheckPaceOnly(ctx context.Context, botID, principalID string, maxPerMin int) (AdmitResult, error) {
	if s == nil || s.store == nil {
		return AdmitResult{}, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	botID = strings.TrimSpace(botID)
	principalID = strings.TrimSpace(principalID)
	if botID == "" || principalID == "" {
		return AdmitResult{}, errorf(ErrorCodeInvalidArgument, "bot id and principal id are required")
	}
	blocked, err := s.store.IsBlocked(ctx, botID, principalID)
	if err != nil {
		return AdmitResult{}, err
	}
	if blocked {
		return AdmitResult{Outcome: OutcomeBlocked}, nil
	}
	now := s.now().UTC()
	day := s.DayFor(now)
	silent, until, err := s.store.IsSilent(ctx, botID, principalID, now)
	if err != nil {
		return AdmitResult{}, err
	}
	if silent {
		return AdmitResult{Outcome: OutcomeSilent, SilentUntil: until}, nil
	}
	if maxPerMin < 0 {
		return AdmitResult{}, errorf(ErrorCodeInvalidArgument, "max per minute must not be negative")
	}
	if maxPerMin == 0 {
		maxPerMin = auraagent.DefaultBotPacePerMinute
	}
	if allowed, retryAfter, _ := s.reservePaceSlot(botID, principalID, maxPerMin, now); !allowed {
		silenced, silentUntil, oErr := s.recordOverLimitHit(ctx, botID, principalID, "", day, now)
		if oErr != nil {
			return AdmitResult{}, oErr
		}
		if silenced {
			return AdmitResult{Outcome: OutcomeSilent, SilentUntil: silentUntil}, nil
		}
		return AdmitResult{Outcome: OutcomeRateLimited, RetryAfter: retryAfter}, nil
	}
	return AdmitResult{Outcome: OutcomeAllowed}, nil
}

func (s *Service) HandleSpendExceeded(ctx context.Context, botID, principalID string, capMicros int64) (replyText string, silenced bool, err error) {
	if s == nil || s.store == nil {
		return "", false, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	botID = strings.TrimSpace(botID)
	principalID = strings.TrimSpace(principalID)
	now := s.now().UTC()
	day := s.DayFor(now)

	silenced, _, err = s.recordOverLimitHit(ctx, botID, principalID, "", day, now)
	if err != nil {
		return "", false, err
	}
	if silenced {
		return "", true, nil
	}

	alerted, err := s.store.ClaimBotSpendAlert(ctx, botID, day)
	if err != nil {
		return "", false, err
	}
	if alerted && s.onSpendCapReached != nil {
		s.onSpendCapReached(ctx, botID, capMicros)
	}

	claimed, err := s.store.ClaimSpendNotice(ctx, botID, principalID, day)
	if err != nil {
		return "", false, err
	}
	if claimed {
		return DefaultSpendMessage, false, nil
	}
	return "", false, nil
}

func (s *Service) HandleAwayNotice(ctx context.Context, botID, principalID, awayText string) (string, error) {
	if s == nil || s.store == nil {
		return "", errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	botID = strings.TrimSpace(botID)
	principalID = strings.TrimSpace(principalID)
	if botID == "" || principalID == "" {
		return "", nil
	}
	blocked, err := s.store.IsBlocked(ctx, botID, principalID)
	if err != nil {
		return "", err
	}
	if blocked {
		return "", nil
	}
	now := s.now().UTC()
	silent, _, err := s.store.IsSilent(ctx, botID, principalID, now)
	if err != nil {
		return "", err
	}
	if silent {
		return "", nil
	}
	claimed, err := s.store.ClaimAwayNotice(ctx, botID, principalID, s.DayFor(now))
	if err != nil {
		return "", err
	}
	if !claimed {
		return "", nil
	}
	return cmp.Or(strings.TrimSpace(awayText), DefaultAwayMessage), nil
}

func (s *Service) AllowExtraMessages(ctx context.Context, botID, principalID string, delta int) (int, error) {
	if s == nil || s.store == nil {
		return 0, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	day := s.DayFor(s.now().UTC())
	return s.store.AllowExtraMessages(ctx, botID, principalID, day, delta)
}

func (s *Service) AllowExtraSpend(ctx context.Context, botID string, baseSpendMicros, deltaMicros int64) (int64, error) {
	if s == nil || s.store == nil {
		return 0, errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	if baseSpendMicros < 0 {
		return 0, errorf(ErrorCodeInvalidArgument, "base spend must not be negative")
	}
	if baseSpendMicros == 0 {
		baseSpendMicros = auraagent.DefaultBotSpendPerDayMicros
	}
	now := s.now().UTC()
	day := s.DayFor(now)
	totalExtra, err := s.store.AllowExtraSpend(ctx, botID, day, deltaMicros)
	if err != nil {
		return 0, err
	}
	effective := addInt64Saturated(baseSpendMicros, totalExtra)
	if s.spendLedger != nil {
		if err := s.spendLedger.SetScopeCap(ctx, s.BotScopeKey(botID, now), effective); err != nil {
			return 0, err
		}
	}
	return effective, nil
}

func (s *Service) ClearSilence(ctx context.Context, botID, principalID string) error {
	if s == nil || s.store == nil {
		return errorf(ErrorCodeUnavailable, "bots service is unavailable")
	}
	key := personKey{botID: strings.TrimSpace(botID), principalID: strings.TrimSpace(principalID)}
	s.mu.Lock()
	delete(s.overLimitEvents, key)
	delete(s.paceEvents, key)
	s.mu.Unlock()
	return s.store.ClearSilence(ctx, botID, principalID)
}

func (s *Service) reservePaceSlot(botID, principalID string, maxPerMin int, now time.Time) (allowed bool, retryAfter time.Duration, slotID uint64) {
	key := personKey{botID: botID, principalID: principalID}
	cutoff := now.Add(-DefaultPaceWindow)
	s.mu.Lock()
	defer s.mu.Unlock()
	recent := prunePaceWindow(s.paceEvents[key], cutoff)
	if len(recent) >= maxPerMin {
		s.paceEvents[key] = recent
		retry := recent[0].at.Add(DefaultPaceWindow).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return false, retry, 0
	}
	evictPaceIfFull(s.paceEvents, key)
	s.nextPaceID++
	id := s.nextPaceID
	s.paceEvents[key] = append(recent, paceEntry{at: now, id: id})
	return true, 0, id
}

func (s *Service) releasePaceSlot(botID, principalID string, slotID uint64) {
	if slotID == 0 {
		return
	}
	key := personKey{botID: botID, principalID: principalID}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.paceEvents[key]
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].id == slotID {
			entries = append(entries[:i], entries[i+1:]...)
			if len(entries) == 0 {
				delete(s.paceEvents, key)
			} else {
				s.paceEvents[key] = entries
			}
			return
		}
	}
}

func (s *Service) recordOverLimitHit(ctx context.Context, botID, principalID, displayName, day string, now time.Time) (bool, time.Time, error) {
	key := personKey{botID: botID, principalID: principalID}
	cutoff := now.Add(-DefaultOverLimitWindow)
	s.mu.Lock()
	recent := pruneWindow(s.overLimitEvents[key], cutoff)
	evictIfFull(s.overLimitEvents, key)
	recent = append(recent, now)
	hitCount := len(recent)
	if hitCount >= DefaultOverLimitThreshold {
		delete(s.overLimitEvents, key)
	} else {
		s.overLimitEvents[key] = recent
	}
	s.mu.Unlock()

	if hitCount < DefaultOverLimitThreshold {
		return false, time.Time{}, nil
	}
	until := now.Add(DefaultSilenceDuration)
	if err := s.store.SetSilentUntil(ctx, botID, principalID, day, until); err != nil {
		return false, time.Time{}, err
	}
	name := principal.SanitizeDisplayName(displayName)
	if name == "" {
		if person, ok, err := s.store.GetPerson(ctx, botID, principalID); err == nil && ok {
			name = person.DisplayName
		}
	}
	if s.onSilenced != nil {
		s.onSilenced(ctx, botID, principalID, name, until)
	}
	return true, until, nil
}

func prunePaceWindow(entries []paceEntry, cutoff time.Time) []paceEntry {
	keep := 0
	for _, e := range entries {
		if !e.at.Before(cutoff) {
			entries[keep] = e
			keep++
		}
	}
	return entries[:keep]
}

func evictPaceIfFull(m map[personKey][]paceEntry, incoming personKey) {
	if _, ok := m[incoming]; ok || len(m) < maxTrackedPeople {
		return
	}
	var oldestKey personKey
	var oldestTime time.Time
	first := true
	for k, vals := range m {
		if len(vals) == 0 {
			delete(m, k)
			return
		}
		last := vals[len(vals)-1].at
		if first || last.Before(oldestTime) {
			oldestKey = k
			oldestTime = last
			first = false
		}
	}
	if !first {
		delete(m, oldestKey)
	}
}

func addInt64Saturated(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}

func pruneWindow(ts []time.Time, cutoff time.Time) []time.Time {
	keep := 0
	for _, t := range ts {
		if !t.Before(cutoff) {
			ts[keep] = t
			keep++
		}
	}
	return ts[:keep]
}

func evictIfFull(m map[personKey][]time.Time, incoming personKey) {
	if _, ok := m[incoming]; ok || len(m) < maxTrackedPeople {
		return
	}
	var oldestKey personKey
	var oldestTime time.Time
	first := true
	for k, vals := range m {
		if len(vals) == 0 {
			delete(m, k)
			return
		}
		last := vals[len(vals)-1]
		if first || last.Before(oldestTime) {
			oldestKey = k
			oldestTime = last
			first = false
		}
	}
	if !first {
		delete(m, oldestKey)
	}
}
