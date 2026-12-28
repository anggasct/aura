package proactive

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/wallclock"
)

const (
	maxSourceConcurrency = 4
	maxWebSnippetBytes   = 8192
	maxMCPSnippetBytes   = 8192
	maxBundleItems       = 25
)

type HaltGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type ServiceDeps struct {
	Config           Config
	Store            *SQLiteStore
	Notifier         Notifier
	OwnerDestination OwnerDestination
	Budget           BudgetLedger
	Judgment         JudgmentRunner
	Web              WebWatcher
	MCP              MCPWatcher
	Sources          []Source
	HaltGate         HaltGate
	Now              func() time.Time
	Logger           *slog.Logger
	LeaderGate       durable.LeaderGate
}

type Service struct {
	cfg        atomic.Pointer[Config]
	store      *SQLiteStore
	notifier   Notifier
	ownerDest  OwnerDestination
	budget     BudgetLedger
	judgment   JudgmentRunner
	web        WebWatcher
	mcp        MCPWatcher
	sourcesMu  sync.RWMutex
	sources    map[string]Source
	now        func() time.Time
	logger     *slog.Logger
	leaderGate durable.LeaderGate
	haltGate   HaltGate
	runMu      sync.Mutex
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "proactive service deps must not be nil")
	}
	if deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "proactive store must not be nil")
	}
	if deps.Notifier == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "proactive notifier must not be nil")
	}
	now := deps.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	srcMap := make(map[string]Source, len(deps.Sources))
	for _, src := range deps.Sources {
		if src == nil || src.Name() == "" {
			continue
		}
		srcMap[src.Name()] = src
	}
	svc := &Service{
		store:      deps.Store,
		notifier:   deps.Notifier,
		ownerDest:  deps.OwnerDestination,
		budget:     deps.Budget,
		judgment:   deps.Judgment,
		web:        deps.Web,
		mcp:        deps.MCP,
		sources:    srcMap,
		now:        now,
		logger:     logger,
		leaderGate: deps.LeaderGate,
		haltGate:   deps.HaltGate,
	}
	cfgCopy := cloneConfig(&deps.Config)
	svc.cfg.Store(&cfgCopy)
	return svc, nil
}

func cloneConfig(cfg *Config) Config {
	copied := *cfg
	copied.BriefTopics = slices.Clone(cfg.BriefTopics)
	copied.EnabledSources = slices.Clone(cfg.EnabledSources)
	return copied
}

func (s *Service) Config() Config {
	if ptr := s.cfg.Load(); ptr != nil {
		return cloneConfig(ptr)
	}
	return Default()
}

func (s *Service) loadState(ctx context.Context) (*State, error) {
	cfg := s.Config()
	return s.store.LoadState(ctx, &cfg)
}

func (s *Service) ApplyConfig(ctx context.Context, next *Config) error {
	if s == nil {
		return errorf(ErrorCodeInvalidArgument, "proactive service is not initialized")
	}
	if next == nil {
		return errorf(ErrorCodeInvalidArgument, "proactive config must not be nil")
	}
	copied := cloneConfig(next)
	if err := copied.Validate(); err != nil {
		return err
	}
	if s.store != nil {
		st, err := s.loadState(ctx)
		if err != nil {
			return err
		}
		intervalSec := int64(time.Duration(copied.CheckInterval).Seconds())
		if intervalSec < 60 {
			intervalSec = 1800
		}
		st.Enabled = copied.Enabled
		st.IntervalSeconds = intervalSec
		if st.TimezoneInherited {
			st.Timezone = copied.Timezone
		}
		st.DestinationAlias = copied.DestinationAlias
		st.MorningBriefTime = copied.MorningBriefTime
		st.EveningBriefTime = copied.EveningBriefTime
		st.BriefTopics = slices.Clone(copied.BriefTopics)
		st.EnabledSources = slices.Clone(copied.EnabledSources)
		st.UpdatedAt = s.now().UTC()
		if err := s.store.SaveState(ctx, st); err != nil {
			return err
		}
	}
	s.cfg.Store(&copied)
	return nil
}

func (s *Service) RegisterSource(src Source) {
	if s == nil || src == nil || strings.TrimSpace(src.Name()) == "" {
		return
	}
	s.sourcesMu.Lock()
	s.sources[src.Name()] = src
	s.sourcesMu.Unlock()
}

func (s *Service) snapshotSources() map[string]Source {
	s.sourcesMu.RLock()
	defer s.sourcesMu.RUnlock()
	copied := make(map[string]Source, len(s.sources))
	for k, v := range s.sources {
		copied[k] = v
	}
	return copied
}

type StatusSnapshot struct {
	State          *State        `json:"state"`
	Budget         *usage.Status `json:"budget,omitempty"`
	ActiveTriggers int           `json:"active_triggers"`
	Suppressions   int           `json:"suppressions"`
	RecentCheck    *CheckLog     `json:"recent_check,omitempty"`
	RegisteredSrc  []string      `json:"registered_sources"`
}

func (s *Service) Status(ctx context.Context) (*StatusSnapshot, error) {
	st, err := s.loadState(ctx)
	if err != nil {
		return nil, err
	}
	var budgetStatus *usage.Status
	if s.budget != nil {
		budgetStatus, err = s.budget.PoolStatus(ctx, usage.PoolProactive)
		if err != nil {
			return nil, err
		}
	}
	activeTriggers, err := s.store.ListTriggers(ctx, TriggerStateActive, 200)
	if err != nil {
		return nil, err
	}
	suppressions, err := s.store.ListSuppressions(ctx, 200)
	if err != nil {
		return nil, err
	}
	logs, err := s.store.ListCheckLogs(ctx, 1)
	if err != nil {
		return nil, err
	}
	var recent *CheckLog
	if len(logs) > 0 {
		recent = &logs[0]
	}
	sourcesSnap := s.snapshotSources()
	registered := make([]string, 0, len(sourcesSnap))
	for name := range sourcesSnap {
		registered = append(registered, name)
	}
	slices.Sort(registered)
	return &StatusSnapshot{
		State:          st,
		Budget:         budgetStatus,
		ActiveTriggers: len(activeTriggers),
		Suppressions:   len(suppressions),
		RecentCheck:    recent,
		RegisteredSrc:  registered,
	}, nil
}

type ConfigureInput struct {
	Enabled          *bool         `json:"enabled,omitempty"`
	IntervalSeconds  *int64        `json:"interval_seconds,omitempty"`
	Timezone         *string       `json:"timezone,omitempty"`
	DestinationAlias *string       `json:"destination_alias,omitempty"`
	MorningBriefTime *string       `json:"morning_brief_time,omitempty"`
	EveningBriefTime *string       `json:"evening_brief_time,omitempty"`
	BriefTopics      *[]string     `json:"brief_topics,omitempty"`
	EnabledSources   *[]string     `json:"enabled_sources,omitempty"`
	UrgentRules      *[]UrgentRule `json:"urgent_rules,omitempty"`
}

func (s *Service) Configure(ctx context.Context, in *ConfigureInput) (*State, error) {
	if in == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "configure input must not be nil")
	}
	st, err := s.loadState(ctx)
	if err != nil {
		return nil, err
	}
	if in.Enabled != nil {
		st.Enabled = *in.Enabled
	}
	if in.IntervalSeconds != nil {
		if *in.IntervalSeconds < 60 || *in.IntervalSeconds > 86400 {
			return nil, errorf(ErrorCodeInvalidArgument, "interval_seconds must be between 60 and 86400")
		}
		st.IntervalSeconds = *in.IntervalSeconds
	}
	if in.Timezone != nil {
		tz := strings.TrimSpace(*in.Timezone)
		if tz == "" {
			return nil, errorf(ErrorCodeInvalidArgument, "timezone must not be empty")
		}
		if _, err := time.LoadLocation(tz); err != nil {
			return nil, wrapError(ErrorCodeInvalidArgument, "invalid IANA timezone", err)
		}
		st.Timezone = tz
		st.TimezoneInherited = false
	}
	if in.DestinationAlias != nil {
		st.DestinationAlias = strings.TrimSpace(*in.DestinationAlias)
	}
	if in.MorningBriefTime != nil {
		raw := strings.TrimSpace(*in.MorningBriefTime)
		if raw != "" {
			if _, _, err := parseClockTime(raw); err != nil {
				return nil, err
			}
		}
		st.MorningBriefTime = raw
	}
	if in.EveningBriefTime != nil {
		raw := strings.TrimSpace(*in.EveningBriefTime)
		if raw != "" {
			if _, _, err := parseClockTime(raw); err != nil {
				return nil, err
			}
		}
		st.EveningBriefTime = raw
	}
	if in.BriefTopics != nil {
		if len(*in.BriefTopics) > maxBriefTopics {
			return nil, errorf(ErrorCodeInvalidArgument, "too many brief topics")
		}
		cleaned := make([]string, 0, len(*in.BriefTopics))
		for _, t := range *in.BriefTopics {
			trimmed := strings.TrimSpace(t)
			if trimmed == "" || len([]rune(trimmed)) > maxTopicRunes {
				return nil, errorf(ErrorCodeInvalidArgument, "brief topic must be non-empty and at most 128 characters")
			}
			cleaned = append(cleaned, trimmed)
		}
		st.BriefTopics = cleaned
	}
	if in.EnabledSources != nil {
		seen := make(map[string]struct{}, len(*in.EnabledSources))
		cleaned := make([]string, 0, len(*in.EnabledSources))
		for _, src := range *in.EnabledSources {
			if !isKnownSourceName(src) {
				return nil, errorf(ErrorCodeInvalidArgument, "unknown proactive source")
			}
			if _, dup := seen[src]; dup {
				continue
			}
			seen[src] = struct{}{}
			cleaned = append(cleaned, src)
		}
		st.EnabledSources = cleaned
	}
	if in.UrgentRules != nil {
		cleaned := make([]UrgentRule, 0, len(*in.UrgentRules))
		for i := range *in.UrgentRules {
			r := (*in.UrgentRules)[i]
			if r.Source != "" && !isKnownSourceName(r.Source) {
				return nil, errorf(ErrorCodeInvalidArgument, "urgent rule has unknown source")
			}
			if strings.TrimSpace(r.Contains) == "" {
				return nil, errorf(ErrorCodeInvalidArgument, "urgent rule contains must not be empty")
			}
			r.Contains = strings.TrimSpace(r.Contains)
			r.Category = strings.TrimSpace(r.Category)
			cleaned = append(cleaned, r)
		}
		st.UrgentRules = cleaned
	}
	st.UpdatedAt = s.now()
	if err := s.store.SaveState(ctx, st); err != nil {
		return nil, err
	}
	return st, nil
}

func (s *Service) SetBudget(ctx context.Context, dailyMicros, monthlyMicros int64) (*usage.Status, error) {
	if s.budget == nil {
		return nil, errorf(ErrorCodeDisabled, "usage budget ledger is not configured")
	}
	if dailyMicros < 0 || monthlyMicros < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "budget caps must not be negative")
	}
	if err := s.budget.SetPoolCap(ctx, usage.PoolProactive, dailyMicros, monthlyMicros); err != nil {
		return nil, err
	}
	cfg := s.Config()
	if err := s.store.UpdateBudgetPausedWindow(ctx, &cfg, "", s.now()); err != nil {
		return nil, err
	}
	return s.budget.PoolStatus(ctx, usage.PoolProactive)
}

type AddTriggerInput struct {
	Name            string    `json:"name"`
	Kind            string    `json:"kind"`
	Source          string    `json:"source"`
	Condition       Condition `json:"condition"`
	Priority        string    `json:"priority"`
	ScheduleExpr    string    `json:"schedule_expr"`
	WhenJSON        string    `json:"when_json,omitempty"`
	FireAt          string    `json:"fire_at"`
	ExpiresAt       string    `json:"expires_at"`
	CooldownSeconds int64     `json:"cooldown_seconds"`
	ConsumerRef     string    `json:"consumer_ref,omitempty"`
	DeliveryMode    string    `json:"delivery_mode,omitempty"`
}

func (s *Service) AddTrigger(ctx context.Context, in *AddTriggerInput) (*Trigger, error) {
	if in == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "trigger input must not be nil")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 128 {
		return nil, errorf(ErrorCodeInvalidArgument, "trigger name must be 1..128 characters")
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = TriggerKindConditional
	}
	if !isValidTriggerKind(kind) {
		return nil, errorf(ErrorCodeInvalidArgument, "trigger kind must be conditional, one_off, or recurring")
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = SourceAny
	}
	if !isValidTriggerSource(source) {
		return nil, errorf(ErrorCodeInvalidArgument, "unknown trigger source")
	}
	priority := strings.TrimSpace(in.Priority)
	if priority == "" {
		priority = PriorityInfo
	}
	if !isValidPriority(priority) {
		return nil, errorf(ErrorCodeInvalidArgument, "priority must be info, warning, or urgent")
	}
	if in.CooldownSeconds < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "cooldown_seconds must not be negative")
	}
	consumerRef := strings.TrimSpace(in.ConsumerRef)
	deliveryMode := strings.TrimSpace(in.DeliveryMode)
	if deliveryMode == "" {
		deliveryMode = TriggerDeliveryNotify
	}
	if deliveryMode != TriggerDeliveryNotify && deliveryMode != TriggerDeliveryHandoff {
		return nil, errorf(ErrorCodeInvalidArgument, "delivery_mode must be notify or handoff")
	}
	if deliveryMode == TriggerDeliveryHandoff && consumerRef == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "handoff trigger requires consumer_ref")
	}
	if err := validateCondition(source, kind, &in.Condition); err != nil {
		return nil, err
	}
	var fireAt time.Time
	if raw := strings.TrimSpace(in.FireAt); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, wrapError(ErrorCodeInvalidArgument, "fire_at must be RFC3339", err)
		}
		fireAt = parsed.UTC()
	}
	if kind == TriggerKindOneOff && fireAt.IsZero() && strings.TrimSpace(in.WhenJSON) == "" && len(in.Condition.Predicates) == 0 && strings.TrimSpace(in.Condition.JudgePrompt) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "one_off trigger requires fire_at, when_json, or a condition")
	}
	scheduleExpr := strings.TrimSpace(in.ScheduleExpr)
	whenJSON := strings.TrimSpace(in.WhenJSON)
	if whenJSON != "" {
		st, _ := s.loadState(ctx)
		loc := time.UTC
		if st != nil && st.Timezone != "" {
			if parsedLoc, lerr := time.LoadLocation(st.Timezone); lerr == nil && parsedLoc != nil {
				loc = parsedLoc
			}
		}
		canonical, _, werr := wallclock.ValidateCheckCadenceJSON(whenJSON, s.now(), loc)
		if werr != nil {
			return nil, wrapError(ErrorCodeInvalidArgument, "invalid trigger when_json", werr)
		}
		whenJSON = canonical
	}
	if kind == TriggerKindRecurring && whenJSON == "" {
		if err := validateRecurringExpr(scheduleExpr); err != nil {
			return nil, err
		}
	}
	var expiresAt time.Time
	if raw := strings.TrimSpace(in.ExpiresAt); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, wrapError(ErrorCodeInvalidArgument, "expires_at must be RFC3339", err)
		}
		expiresAt = parsed.UTC()
	}
	now := s.now()
	if !expiresAt.IsZero() && !expiresAt.After(now) {
		return nil, errorf(ErrorCodeInvalidArgument, "expires_at must be in the future")
	}
	id, err := newID("trg")
	if err != nil {
		return nil, err
	}
	tr := &Trigger{
		ID:              id,
		Name:            name,
		Kind:            kind,
		State:           TriggerStateActive,
		Source:          source,
		Condition:       in.Condition,
		Priority:        priority,
		ScheduleExpr:    scheduleExpr,
		WhenJSON:        whenJSON,
		FireAt:          fireAt,
		ExpiresAt:       expiresAt,
		CooldownSeconds: in.CooldownSeconds,
		ConsumerRef:     consumerRef,
		DeliveryMode:    deliveryMode,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.store.CreateTrigger(ctx, tr); err != nil {
		return nil, err
	}
	return tr, nil
}

type UpdateTriggerInput struct {
	ID              string     `json:"id"`
	Action          string     `json:"action"`
	Name            *string    `json:"name,omitempty"`
	Priority        *string    `json:"priority,omitempty"`
	Condition       *Condition `json:"condition,omitempty"`
	ScheduleExpr    *string    `json:"schedule_expr,omitempty"`
	ExpiresAt       *string    `json:"expires_at,omitempty"`
	CooldownSeconds *int64     `json:"cooldown_seconds,omitempty"`
}

func (s *Service) UpdateTrigger(ctx context.Context, in *UpdateTriggerInput) (*Trigger, error) {
	if in == nil || strings.TrimSpace(in.ID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "trigger id is required")
	}
	tr, err := s.store.GetTrigger(ctx, strings.TrimSpace(in.ID))
	if err != nil {
		return nil, err
	}
	if tr.ConsumerRef != "" {
		return nil, errorf(ErrorCodeInvalidArgument, "trigger is managed by its owning consumer")
	}
	switch strings.TrimSpace(in.Action) {
	case "", "edit":
	case "pause":
		if tr.State == TriggerStateDeleted || tr.State == TriggerStateExpired {
			return nil, errorf(ErrorCodeConflict, "cannot pause a deleted or expired trigger")
		}
		tr.State = TriggerStatePaused
	case "resume":
		if tr.State == TriggerStateDeleted || tr.State == TriggerStateExpired {
			return nil, errorf(ErrorCodeConflict, "cannot resume a deleted or expired trigger")
		}
		tr.State = TriggerStateActive
	case "delete":
		tr.State = TriggerStateDeleted
	default:
		return nil, errorf(ErrorCodeInvalidArgument, "action must be edit, pause, resume, or delete")
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" || len([]rune(trimmed)) > 128 {
			return nil, errorf(ErrorCodeInvalidArgument, "trigger name must be 1..128 characters")
		}
		tr.Name = trimmed
	}
	if in.Priority != nil {
		if !isValidPriority(*in.Priority) {
			return nil, errorf(ErrorCodeInvalidArgument, "priority must be info, warning, or urgent")
		}
		tr.Priority = *in.Priority
	}
	if in.Condition != nil {
		if err := validateCondition(tr.Source, tr.Kind, in.Condition); err != nil {
			return nil, err
		}
		tr.Condition = *in.Condition
	}
	if in.ScheduleExpr != nil {
		expr := strings.TrimSpace(*in.ScheduleExpr)
		if tr.Kind == TriggerKindRecurring {
			if err := validateRecurringExpr(expr); err != nil {
				return nil, err
			}
		}
		tr.ScheduleExpr = expr
	}
	if in.ExpiresAt != nil {
		raw := strings.TrimSpace(*in.ExpiresAt)
		if raw == "" {
			tr.ExpiresAt = time.Time{}
		} else {
			parsed, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return nil, wrapError(ErrorCodeInvalidArgument, "expires_at must be RFC3339", err)
			}
			tr.ExpiresAt = parsed.UTC()
		}
	}
	if in.CooldownSeconds != nil {
		if *in.CooldownSeconds < 0 {
			return nil, errorf(ErrorCodeInvalidArgument, "cooldown_seconds must not be negative")
		}
		tr.CooldownSeconds = *in.CooldownSeconds
	}
	tr.UpdatedAt = s.now()
	if err := s.store.UpdateTrigger(ctx, tr); err != nil {
		return nil, err
	}
	return tr, nil
}

func (s *Service) ListTriggers(ctx context.Context, stateFilter string, limit int) ([]Trigger, error) {
	return s.store.ListTriggers(ctx, stateFilter, limit)
}

func (s *Service) AddSuppression(ctx context.Context, source, category, pattern, matchType, reason string) (*Suppression, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "suppression pattern must not be empty")
	}
	if source != "" && !isKnownSourceName(source) {
		return nil, errorf(ErrorCodeInvalidArgument, "suppression source is unknown")
	}
	if matchType == "" {
		matchType = MatchTypeContains
	}
	if !slices.Contains([]string{MatchTypeFingerprint, MatchTypeContains, MatchTypeExact}, matchType) {
		return nil, errorf(ErrorCodeInvalidArgument, "match_type must be fingerprint, contains, or exact")
	}
	id, err := newID("sup")
	if err != nil {
		return nil, err
	}
	rule := &Suppression{
		ID:        id,
		Source:    strings.TrimSpace(source),
		Category:  strings.TrimSpace(category),
		Pattern:   pattern,
		MatchType: matchType,
		Reason:    strings.TrimSpace(reason),
		CreatedAt: s.now(),
	}
	if err := s.store.AddSuppression(ctx, rule); err != nil {
		return nil, err
	}
	return rule, nil
}

func (s *Service) ListSuppressions(ctx context.Context, limit int) ([]Suppression, error) {
	return s.store.ListSuppressions(ctx, limit)
}

func (s *Service) DeleteSuppression(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return errorf(ErrorCodeInvalidArgument, "suppression id is required")
	}
	return s.store.DeleteSuppression(ctx, strings.TrimSpace(id))
}

func (s *Service) ListCheckLogs(ctx context.Context, limit int) ([]CheckLog, error) {
	return s.store.ListCheckLogs(ctx, limit)
}

func (s *Service) ListPendingHandoffs(ctx context.Context, consumerPrefix string, limit int) ([]TriggerHandoff, error) {
	return s.store.ListPendingHandoffs(ctx, consumerPrefix, limit)
}

func (s *Service) AckHandoff(ctx context.Context, id string, ackedAt time.Time) error {
	if ackedAt.IsZero() {
		ackedAt = s.now()
	}
	return s.store.AckHandoff(ctx, id, ackedAt)
}

func (s *Service) PauseTriggersByConsumer(ctx context.Context, consumerRef string) error {
	return s.store.PauseTriggersByConsumer(ctx, consumerRef, s.now())
}

func (s *Service) ResumeTriggersByConsumer(ctx context.Context, consumerRef string) error {
	return s.store.ResumeTriggersByConsumer(ctx, consumerRef, s.now())
}

func (s *Service) DeleteTriggersByConsumer(ctx context.Context, consumerRef string) error {
	return s.store.DeleteTriggersByConsumer(ctx, consumerRef, s.now())
}

func (s *Service) UpdateTriggersWhenByConsumer(ctx context.Context, consumerRef, whenJSON string) error {
	trimmed := strings.TrimSpace(whenJSON)
	if trimmed == "" {
		return errorf(ErrorCodeInvalidArgument, "when_json must not be empty")
	}
	st, _ := s.loadState(ctx)
	loc := time.UTC
	if st != nil && st.Timezone != "" {
		if parsedLoc, lerr := time.LoadLocation(st.Timezone); lerr == nil && parsedLoc != nil {
			loc = parsedLoc
		}
	}
	canonical, _, err := wallclock.ValidateCheckCadenceJSON(trimmed, s.now(), loc)
	if err != nil {
		return wrapError(ErrorCodeInvalidArgument, "invalid check cadence", err)
	}
	return s.store.UpdateTriggersWhenByConsumer(ctx, consumerRef, canonical, s.now())
}

func (s *Service) ListTriggersByConsumer(ctx context.Context, consumerRef string) ([]Trigger, error) {
	return s.store.ListTriggersByConsumer(ctx, consumerRef)
}

func (s *Service) leaderAllowed(ctx context.Context) (bool, error) {
	if s.leaderGate == nil {
		return true, nil
	}
	epoch, active, err := s.leaderGate.LeaderFencingEpoch(ctx)
	if err != nil {
		return false, err
	}
	return active && epoch >= 1, nil
}

func (s *Service) EvaluateConsumerTriggers(ctx context.Context, consumerPrefix string, now time.Time) (int, error) {
	if strings.TrimSpace(consumerPrefix) == "" {
		return 0, errorf(ErrorCodeInvalidArgument, "consumer prefix is required")
	}
	if s.haltGate != nil {
		if halted, err := s.haltGate.IsHalted(ctx, principal.OwnerID); err != nil || halted {
			return 0, nil
		}
	}
	if allowed, err := s.leaderAllowed(ctx); err != nil {
		return 0, err
	} else if !allowed {
		return 0, nil
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()

	if now.IsZero() {
		now = s.now()
	}
	if _, err := s.store.ExpireDueTriggers(ctx, now); err != nil {
		return 0, err
	}
	triggers, err := s.store.ListActiveTriggersByConsumerPrefix(ctx, consumerPrefix)
	if err != nil {
		return 0, err
	}
	if len(triggers) == 0 {
		return 0, nil
	}
	st, err := s.loadState(ctx)
	if err != nil {
		return 0, err
	}
	needAll := false
	needed := make(map[string]struct{})
	for i := range triggers {
		switch triggers[i].Source {
		case SourceWeb, SourceMCP:
		case SourceAny:
			needAll = true
		default:
			needed[triggers[i].Source] = struct{}{}
		}
	}
	var sourceNames []string
	if needAll {
		sourceNames = slices.Clone(st.EnabledSources)
	} else {
		for name := range needed {
			sourceNames = append(sourceNames, name)
		}
	}
	since := now.Add(-time.Duration(st.IntervalSeconds) * time.Second)
	if !st.LastCheckAt.IsZero() && st.LastCheckAt.After(since) {
		since = st.LastCheckAt
	}
	var obs []Observation
	if len(sourceNames) > 0 {
		obs, _, _, err = s.collectSources(ctx, sourceNames, since, now)
		if err != nil {
			return 0, err
		}
	}
	_, _, handoffs, err := s.evaluateTriggersWithHandoffs(ctx, st, triggers, obs, now)
	if err != nil {
		return 0, err
	}
	return handoffs, nil
}

func (s *Service) Tick(ctx context.Context) error {
	if allowed, err := s.leaderAllowed(ctx); err != nil {
		return err
	} else if !allowed {
		return nil
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()

	if s.haltGate != nil {
		halted, err := s.haltGate.IsHalted(ctx, principal.OwnerID)
		if err != nil || halted {
			return errorf(ErrorCodeDisabled, "proactive execution blocked: owner constitution is halted")
		}
	}

	now := s.now()
	if _, err := s.store.ExpireDueTriggers(ctx, now); err != nil {
		return err
	}
	st, err := s.loadState(ctx)
	if err != nil {
		return err
	}
	if !st.Enabled {
		return nil
	}

	loc, err := time.LoadLocation(st.Timezone)
	if err != nil {
		loc = time.UTC
	}
	localNow := now.In(loc)
	today := localNow.Format("2006-01-02")

	if isBriefDue(st.MorningBriefTime, st.LastMorningBriefDay, today, localNow) {
		if _, err := s.runBriefLocked(ctx, st, CheckKindMorningBrief); err != nil && ctx.Err() == nil {
			s.logger.WarnContext(ctx, "proactive morning brief failed", "component", "proactive", "error", err)
		}
	}
	if isBriefDue(st.EveningBriefTime, st.LastEveningBriefDay, today, localNow) {
		if _, err := s.runBriefLocked(ctx, st, CheckKindEveningBrief); err != nil && ctx.Err() == nil {
			s.logger.WarnContext(ctx, "proactive evening brief failed", "component", "proactive", "error", err)
		}
	}

	interval := time.Duration(st.IntervalSeconds) * time.Second
	if st.LastCheckAt.IsZero() || !now.Before(st.LastCheckAt.Add(interval)) {
		if _, err := s.runPeriodicLocked(ctx, st, CheckKindPeriodic); err != nil && ctx.Err() == nil {
			s.logger.WarnContext(ctx, "proactive periodic check failed", "component", "proactive", "error", err)
		}
	}

	if retention := time.Duration(s.Config().LogRetention); retention > 0 {
		if _, err := s.store.PruneLogs(ctx, now.Add(-retention)); err != nil && ctx.Err() == nil {
			s.logger.WarnContext(ctx, "proactive log prune failed", "component", "proactive", "error", err)
		}
	}
	return nil
}

func (s *Service) RunNow(ctx context.Context, kind string) (*CheckLog, error) {
	if allowed, err := s.leaderAllowed(ctx); err != nil {
		return nil, err
	} else if !allowed {
		return nil, errorf(ErrorCodeDisabled, "proactive execution refused: node is not active mesh leader")
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()

	if s.haltGate != nil {
		halted, err := s.haltGate.IsHalted(ctx, principal.OwnerID)
		if err != nil || halted {
			return nil, errorf(ErrorCodeDisabled, "proactive execution blocked: owner constitution is halted")
		}
	}

	st, err := s.loadState(ctx)
	if err != nil {
		return nil, err
	}
	switch kind {
	case "", CheckKindPeriodic, CheckKindManual:
		return s.runPeriodicLocked(ctx, st, CheckKindManual)
	case CheckKindMorningBrief:
		return s.runBriefLocked(ctx, st, CheckKindMorningBrief)
	case CheckKindEveningBrief:
		return s.runBriefLocked(ctx, st, CheckKindEveningBrief)
	default:
		return nil, errorf(ErrorCodeInvalidArgument, "kind must be periodic, morning_brief, or evening_brief")
	}
}

func (s *Service) runPeriodicLocked(ctx context.Context, st *State, kind string) (*CheckLog, error) {
	started := s.now()
	if _, err := s.store.ExpireDueTriggers(ctx, started); err != nil {
		return nil, err
	}
	since := st.LastCheckAt
	if since.IsZero() {
		since = started.Add(-time.Duration(st.IntervalSeconds) * time.Second)
	}

	obs, inspected, sourceAlerts, err := s.collectSources(ctx, st.EnabledSources, since, started)
	if err != nil {
		return nil, err
	}

	activeTriggers, err := s.store.ListTriggers(ctx, TriggerStateActive, 200)
	if err != nil {
		return nil, err
	}

	budgetPaused, triggerFindings, err := s.evaluateTriggers(ctx, st, activeTriggers, obs, started)
	if err != nil {
		return nil, err
	}

	suppressions, err := s.store.ListSuppressions(ctx, 500)
	if err != nil {
		return nil, err
	}

	candidates := make([]Observation, 0, len(obs)+len(triggerFindings)+len(sourceAlerts))
	candidates = append(candidates, obs...)
	candidates = append(candidates, triggerFindings...)
	candidates = append(candidates, sourceAlerts...)

	var urgentFindings []Finding
	var regularFindings []Finding
	seenFP := make(map[string]struct{}, len(candidates))
	for i := range candidates {
		item := &candidates[i]
		fp := findingFingerprint(item)
		if _, dup := seenFP[fp]; dup {
			continue
		}
		seenFP[fp] = struct{}{}
		if matchesSuppression(suppressions, fp, item) {
			if err := s.store.UpsertFinding(ctx, &Finding{
				Fingerprint: fp,
				Source:      item.Source,
				ExternalID:  item.ExternalID,
				Category:    item.Category,
				Priority:    normalizePriority(item.Priority),
				Title:       item.Title,
				Summary:     item.Summary,
				Status:      FindingStatusSuppressed,
				FirstSeenAt: started,
				LastSeenAt:  started,
			}); err != nil {
				s.logger.WarnContext(ctx, "proactive record suppressed finding failed", "component", "proactive", "error", err)
			}
			continue
		}
		existing, found, err := s.store.GetFinding(ctx, fp)
		if err != nil {
			return nil, err
		}
		if found && (existing.Status == FindingStatusReported || existing.Status == FindingStatusSuppressed) {
			existing.LastSeenAt = started
			if err := s.store.UpsertFinding(ctx, existing); err != nil {
				s.logger.WarnContext(ctx, "proactive touch finding failed", "component", "proactive", "error", err)
			}
			continue
		}
		prio := normalizePriority(item.Priority)
		if matchesUrgentRules(st.UrgentRules, item) {
			prio = PriorityUrgent
		}
		finding := Finding{
			Fingerprint: fp,
			Source:      item.Source,
			ExternalID:  item.ExternalID,
			Category:    item.Category,
			Priority:    prio,
			Title:       item.Title,
			Summary:     item.Summary,
			Status:      FindingStatusReported,
			FirstSeenAt: started,
			LastSeenAt:  started,
			ReportedAt:  started,
			Untrusted:   item.Untrusted,
		}
		if prio == PriorityUrgent {
			urgentFindings = append(urgentFindings, finding)
		} else {
			regularFindings = append(regularFindings, finding)
		}
	}

	totalNew := len(urgentFindings) + len(regularFindings)
	if totalNew == 0 {
		cfg := s.Config()
		if err := s.store.UpdateLastCheckAt(ctx, &cfg, started, s.now()); err != nil {
			return nil, err
		}
		st.LastCheckAt = started
		outcome := OutcomeSilent
		reason := "no new unsuppressed findings"
		if budgetPaused {
			outcome = OutcomeBudgetPaused
			reason = "proactive budget exhausted; model-evaluated triggers paused"
		}
		return s.recordCheckLog(ctx, kind, started, outcome, inspected, len(candidates), 0, reason, "")
	}

	dest, err := s.resolveDestination(ctx, st)
	if err != nil {
		return s.recordCheckLog(ctx, kind, started, OutcomeFailed, inspected, len(candidates), 0, "destination_unavailable", "")
	}

	var broadcastIDs []string
	notifiedCount := 0
	if len(urgentFindings) > 0 {
		sortFindings(urgentFindings)
		if len(urgentFindings) > maxBundleItems {
			urgentFindings = urgentFindings[:maxBundleItems]
		}
		id, err := s.deliverBundle(ctx, dest, PriorityUrgent, "Urgent Proactive Update", urgentFindings, started)
		if err != nil {
			return s.recordCheckLog(ctx, kind, started, OutcomeFailed, inspected, len(candidates), 0, "delivery_failed", "")
		}
		broadcastIDs = append(broadcastIDs, id)
		for i := range urgentFindings {
			if err := s.store.UpsertFinding(ctx, &urgentFindings[i]); err != nil {
				return nil, err
			}
		}
		notifiedCount += len(urgentFindings)
	}
	if len(regularFindings) > 0 {
		sortFindings(regularFindings)
		if len(regularFindings) > maxBundleItems {
			regularFindings = regularFindings[:maxBundleItems]
		}
		bundlePrio := PriorityInfo
		for i := range regularFindings {
			bundlePrio = higherPriority(bundlePrio, regularFindings[i].Priority)
		}
		id, err := s.deliverBundle(ctx, dest, bundlePrio, "Proactive Check Update", regularFindings, started)
		if err != nil {
			return s.recordCheckLog(ctx, kind, started, OutcomeFailed, inspected, len(candidates), notifiedCount, "delivery_failed", strings.Join(broadcastIDs, ","))
		}
		broadcastIDs = append(broadcastIDs, id)
		for i := range regularFindings {
			if err := s.store.UpsertFinding(ctx, &regularFindings[i]); err != nil {
				return nil, err
			}
		}
		notifiedCount += len(regularFindings)
	}

	cfg := s.Config()
	if err := s.store.UpdateLastCheckAt(ctx, &cfg, started, s.now()); err != nil {
		return nil, err
	}
	st.LastCheckAt = started

	reason := fmt.Sprintf("delivered %d new finding(s)", notifiedCount)
	if budgetPaused {
		reason += "; model-evaluated triggers paused due to proactive budget"
	}
	return s.recordCheckLog(ctx, kind, started, OutcomeNotified, inspected, len(candidates), notifiedCount, reason, strings.Join(broadcastIDs, ","))
}

func (s *Service) runBriefLocked(ctx context.Context, st *State, kind string) (*CheckLog, error) {
	started := s.now()
	loc, err := time.LoadLocation(st.Timezone)
	if err != nil {
		loc = time.UTC
	}
	today := started.In(loc).Format("2006-01-02")

	if exhausted, windowKey, err := s.checkProactiveBudget(ctx, started); err != nil {
		return nil, err
	} else if exhausted {
		if err := s.notifyBudgetPausedOnce(ctx, st, windowKey, started); err != nil {
			s.logger.WarnContext(ctx, "proactive budget notice failed", "component", "proactive", "error", err)
		}
		return s.recordCheckLog(ctx, kind, started, OutcomeBudgetPaused, st.EnabledSources, 0, 0, "proactive budget exhausted", "")
	}

	since := started.Add(-24 * time.Hour)
	obs, inspected, _, err := s.collectSources(ctx, st.EnabledSources, since, started)
	if err != nil {
		return nil, err
	}
	activeTriggers, err := s.store.ListTriggers(ctx, TriggerStateActive, 100)
	if err != nil {
		return nil, err
	}

	anyUntrusted := false
	for i := range obs {
		if obs[i].Untrusted {
			anyUntrusted = true
			break
		}
	}

	title := "Morning Brief"
	if kind == CheckKindEveningBrief {
		title = "Evening Wrap-Up"
	}

	body := formatDeterministicBrief(title, today, obs, activeTriggers, st.BriefTopics)
	if s.judgment != nil {
		composed, err := s.judgment.RunReadOnly(ctx, &JudgmentRequest{
			Kind:   kind,
			Prompt: briefPrompt(title, today, st.BriefTopics),
			Data:   wrapUntrustedData(body),
		})
		if err != nil {
			if isBudgetExhausted(err) {
				windowKey := s.resolveBudgetWindowKey(ctx, started)
				if nerr := s.notifyBudgetPausedOnce(ctx, st, windowKey, started); nerr != nil {
					s.logger.WarnContext(ctx, "proactive budget notice failed", "component", "proactive", "error", nerr)
				}
				return s.recordCheckLog(ctx, kind, started, OutcomeBudgetPaused, inspected, len(obs), 0, "proactive budget exhausted during brief", "")
			}
			s.logger.WarnContext(ctx, "proactive brief synthesis fallback", "component", "proactive", "kind", kind, "error", err)
		} else if trimmed := strings.TrimSpace(composed); trimmed != "" {
			body = trimmed
		}
	}

	dest, err := s.resolveDestination(ctx, st)
	if err != nil {
		return s.recordCheckLog(ctx, kind, started, OutcomeFailed, inspected, len(obs), 0, "destination_unavailable", "")
	}
	broadcastID, err := s.notifier.Notify(ctx, &NotifyRequest{
		IdempotencyKey:   fmt.Sprintf("proactive:%s:%s:%d", kind, today, started.UnixNano()),
		Priority:         PriorityInfo,
		DestinationAlias: dest,
		Title:            title,
		Body:             body,
		Tainted:          anyUntrusted,
	})
	if err != nil {
		return s.recordCheckLog(ctx, kind, started, OutcomeFailed, inspected, len(obs), 0, "delivery_failed", "")
	}

	cfg := s.Config()
	if err := s.store.UpdateBriefDay(ctx, &cfg, kind, today, s.now()); err != nil {
		return nil, err
	}
	if kind == CheckKindMorningBrief {
		st.LastMorningBriefDay = today
	} else {
		st.LastEveningBriefDay = today
	}
	return s.recordCheckLog(ctx, kind, started, OutcomeNotified, inspected, len(obs), 1, title+" delivered", broadcastID)
}

func (s *Service) collectSources(ctx context.Context, enabled []string, since, now time.Time) (all []Observation, inspected []string, alerts []Observation, err error) {
	sourcesSnap := s.snapshotSources()
	names := make([]string, 0, len(enabled))
	for _, name := range enabled {
		if _, ok := sourcesSnap[name]; ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return nil, []string{}, nil, nil
	}

	type result struct {
		name string
		obs  []Observation
		err  error
	}
	results := make([]result, len(names))
	group, gctx := errgroup.WithContext(ctx)
	group.SetLimit(maxSourceConcurrency)
	for i, name := range names {
		src := sourcesSnap[name]
		group.Go(func() error {
			items, observeErr := src.Observe(gctx, since)
			results[i] = result{name: name, obs: items, err: observeErr}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, names, nil, err
	}
	if ctx.Err() != nil {
		return nil, names, nil, ctx.Err()
	}

	threshold := s.Config().SourceFailureAlertThreshold
	if threshold <= 0 {
		threshold = 3
	}
	for _, res := range results {
		if res.err != nil {
			health, herr := s.store.RecordSourceFailure(ctx, res.name, "source_unavailable", now)
			if herr != nil {
				return nil, names, nil, herr
			}
			if health.ConsecutiveFailures >= threshold && health.AlertedAt.IsZero() {
				alerts = append(alerts, Observation{
					Source:     res.name,
					ExternalID: "source_health:" + res.name,
					Category:   "source_health",
					StateKey:   fmt.Sprintf("down:%d", health.ConsecutiveFailures),
					Priority:   PriorityWarning,
					Title:      fmt.Sprintf("Proactive source %q unreachable", res.name),
					Summary:    fmt.Sprintf("Source %q failed %d consecutive checks and needs attention.", res.name, health.ConsecutiveFailures),
					OccurredAt: now,
				})
				if merr := s.store.MarkSourceAlerted(ctx, res.name, now); merr != nil {
					return nil, names, nil, merr
				}
			}
			continue
		}
		if serr := s.store.RecordSourceSuccess(ctx, res.name, now); serr != nil {
			return nil, names, nil, serr
		}
		all = append(all, res.obs...)
	}
	return all, names, alerts, nil
}

func (s *Service) evaluateTriggers(ctx context.Context, st *State, triggers []Trigger, obs []Observation, now time.Time) (budgetPaused bool, findings []Observation, err error) {
	budgetPaused, findings, _, err = s.evaluateTriggersWithHandoffs(ctx, st, triggers, obs, now)
	return budgetPaused, findings, err
}

func (s *Service) evaluateTriggersWithHandoffs(ctx context.Context, st *State, triggers []Trigger, obs []Observation, now time.Time) (budgetPaused bool, findings []Observation, handoffs int, err error) {
	loc, locErr := time.LoadLocation(st.Timezone)
	if locErr != nil {
		loc = time.UTC
	}
	for i := range triggers {
		tr := &triggers[i]
		if !tr.ExpiresAt.IsZero() && !now.Before(tr.ExpiresAt) {
			tr.State = TriggerStateExpired
			tr.UpdatedAt = now
			if _, err := s.store.AdvanceTriggerEvaluationCAS(ctx, tr, nil); err != nil {
				return budgetPaused, nil, handoffs, err
			}
			continue
		}
		if tr.CooldownSeconds > 0 && !tr.LastFiredAt.IsZero() && now.Before(tr.LastFiredAt.Add(time.Duration(tr.CooldownSeconds)*time.Second)) {
			continue
		}

		matched, matchedObs, paused, evalErr := s.evaluateSingleTrigger(ctx, st, tr, obs, now, loc)
		if evalErr != nil {
			s.logger.WarnContext(ctx, "proactive trigger evaluation failed", "component", "proactive", "trigger_id", tr.ID, "error", evalErr)
			continue
		}
		if paused {
			budgetPaused = true
			continue
		}
		tr.LastEvaluatedAt = now
		tr.UpdatedAt = now

		if !matched {
			if _, err := s.store.AdvanceTriggerEvaluationCAS(ctx, tr, nil); err != nil {
				return budgetPaused, nil, handoffs, err
			}
			continue
		}

		title := "Trigger: " + tr.Name
		summary := tr.Condition.Message
		untrusted := false
		stateKey := fmt.Sprintf("fire:%d", tr.FireCount+1)
		if matchedObs != nil {
			if summary == "" {
				summary = matchedObs.Title
				if matchedObs.Summary != "" {
					summary += " — " + matchedObs.Summary
				}
			}
			untrusted = matchedObs.Untrusted
			stateKey = findingFingerprint(matchedObs)
		}
		if summary == "" {
			summary = "Condition matched for trigger " + tr.Name
		}

		if tr.DeliveryMode == TriggerDeliveryHandoff {
			if tr.Kind == TriggerKindConditional && stateKey != "" && stateKey == tr.LastStateKey {
				if _, err := s.store.AdvanceTriggerEvaluationCAS(ctx, tr, nil); err != nil {
					return budgetPaused, nil, handoffs, err
				}
				continue
			}
			tr.LastFiredAt = now
			tr.FireCount++
			tr.LastStateKey = stateKey
			if tr.Kind == TriggerKindOneOff {
				tr.State = TriggerStateFired
			}
			payload, merr := json.Marshal(map[string]any{
				"trigger_id":   tr.ID,
				"trigger_name": tr.Name,
				"source":       tr.Source,
				"state_key":    stateKey,
				"priority":     normalizePriority(tr.Priority),
				"title":        title,
				"summary":      summary,
				"observation":  matchedObs,
			})
			if merr != nil {
				return budgetPaused, nil, handoffs, fmt.Errorf("proactive: encode handoff payload: %w", merr)
			}
			hid, idErr := newID("hnd")
			if idErr != nil {
				return budgetPaused, nil, handoffs, idErr
			}
			advanced, err := s.store.AdvanceTriggerEvaluationCAS(ctx, tr, &TriggerHandoff{
				ID:          hid,
				TriggerID:   tr.ID,
				ConsumerRef: tr.ConsumerRef,
				FireCount:   tr.FireCount,
				FiredAt:     now,
				Untrusted:   untrusted,
				Payload:     payload,
			})
			if err != nil {
				return budgetPaused, nil, handoffs, err
			}
			if advanced {
				handoffs++
			}
			continue
		}

		tr.LastFiredAt = now
		tr.FireCount++
		tr.LastStateKey = stateKey
		if tr.Kind == TriggerKindOneOff {
			tr.State = TriggerStateFired
		}
		extID := "trigger:" + tr.ID
		if tr.Kind == TriggerKindRecurring || (tr.Kind == TriggerKindOneOff && matchedObs == nil) {
			extID = fmt.Sprintf("trigger:%s:%d", tr.ID, tr.FireCount)
		}
		advanced, err := s.store.AdvanceTriggerEvaluationCAS(ctx, tr, nil)
		if err != nil {
			return budgetPaused, nil, handoffs, err
		}
		if !advanced {
			continue
		}
		findings = append(findings, Observation{
			Source:     tr.Source,
			ExternalID: extID,
			Category:   "trigger",
			StateKey:   stateKey,
			Priority:   normalizePriority(tr.Priority),
			Title:      title,
			Summary:    summary,
			OccurredAt: now,
			Untrusted:  untrusted,
		})
	}
	return budgetPaused, findings, handoffs, nil
}

func (s *Service) evaluateSingleTrigger(ctx context.Context, st *State, tr *Trigger, obs []Observation, now time.Time, loc *time.Location) (matched bool, matchedObs *Observation, budgetPaused bool, err error) {
	if tr.WhenJSON != "" {
		due := wallclock.IsCadenceDue(tr.WhenJSON, loc, tr.LastFiredAt, tr.CreatedAt, now)
		if !due {
			return false, nil, false, nil
		}
		if (tr.Kind == TriggerKindRecurring || tr.Kind == TriggerKindOneOff) && len(tr.Condition.Predicates) == 0 && strings.TrimSpace(tr.Condition.JudgePrompt) == "" {
			return true, nil, false, nil
		}
	}
	if tr.Kind == TriggerKindOneOff && !tr.FireAt.IsZero() && len(tr.Condition.Predicates) == 0 && strings.TrimSpace(tr.Condition.JudgePrompt) == "" {
		return !now.Before(tr.FireAt), nil, false, nil
	}
	if tr.WhenJSON == "" && tr.Kind == TriggerKindRecurring && len(tr.Condition.Predicates) == 0 && strings.TrimSpace(tr.Condition.JudgePrompt) == "" {
		return isRecurringDue(tr.ScheduleExpr, tr.LastFiredAt, now, loc), nil, false, nil
	}
	if tr.WhenJSON == "" && tr.Kind == TriggerKindRecurring && tr.ScheduleExpr != "" && !isRecurringDue(tr.ScheduleExpr, tr.LastFiredAt, now, loc) {
		return false, nil, false, nil
	}

	candidates := make([]Observation, 0, len(obs))
	switch tr.Source {
	case SourceWeb:
		if s.web == nil {
			return false, nil, false, errorf(ErrorCodeSourceFailed, "web watcher is not configured")
		}
		body, fetchErr := s.web.FetchText(ctx, tr.Condition.URL)
		if fetchErr != nil {
			return false, nil, false, fetchErr
		}
		body = truncateUTF8(body, maxWebSnippetBytes)
		candidates = append(candidates, Observation{
			Source:     SourceWeb,
			ExternalID: tr.Condition.URL,
			Category:   "web_watch",
			StateKey:   contentDigest(body),
			Priority:   tr.Priority,
			Title:      "Web watch: " + tr.Name,
			Summary:    body,
			Attributes: map[string]any{"url": tr.Condition.URL, "body": body, "text": body},
			OccurredAt: now,
			Untrusted:  true,
		})
	case SourceMCP:
		if s.mcp == nil {
			return false, nil, false, errorf(ErrorCodeSourceFailed, "mcp watcher is not configured")
		}
		body, readErr := s.mcp.ReadTool(ctx, tr.Condition.MCPServer, tr.Condition.MCPTool, tr.Condition.MCPArgs)
		if readErr != nil {
			return false, nil, false, readErr
		}
		body = truncateUTF8(body, maxMCPSnippetBytes)
		attrs := map[string]any{"server": tr.Condition.MCPServer, "tool": tr.Condition.MCPTool, "body": body, "text": body}
		var parsed map[string]any
		if json.Unmarshal([]byte(body), &parsed) == nil {
			for k, v := range parsed {
				if _, exists := attrs[k]; !exists {
					attrs[k] = v
				}
			}
		}
		candidates = append(candidates, Observation{
			Source:     SourceMCP,
			ExternalID: tr.Condition.MCPServer + "/" + tr.Condition.MCPTool,
			Category:   "mcp_watch",
			StateKey:   contentDigest(body),
			Priority:   tr.Priority,
			Title:      "MCP watch: " + tr.Name,
			Summary:    body,
			Attributes: attrs,
			OccurredAt: now,
			Untrusted:  true,
		})
	default:
		for i := range obs {
			if tr.Source == SourceAny || obs[i].Source == tr.Source {
				candidates = append(candidates, obs[i])
			}
		}
	}

	for i := range candidates {
		item := &candidates[i]
		ok, err := evaluatePredicates(&tr.Condition, item)
		if err != nil {
			return false, nil, false, err
		}
		if !ok {
			continue
		}
		if strings.TrimSpace(tr.Condition.JudgePrompt) == "" {
			return true, item, false, nil
		}
		if exhausted, windowKey, err := s.checkProactiveBudget(ctx, now); err != nil {
			return false, nil, false, err
		} else if exhausted {
			if nerr := s.notifyBudgetPausedOnce(ctx, st, windowKey, now); nerr != nil {
				s.logger.WarnContext(ctx, "proactive budget notice failed", "component", "proactive", "error", nerr)
			}
			return false, nil, true, nil
		}
		if s.judgment == nil {
			return false, nil, false, nil
		}
		match, paused, jerr := s.runTriggerJudgment(ctx, st, tr, item, now)
		if jerr != nil {
			return false, nil, paused, jerr
		}
		if paused {
			return false, nil, true, nil
		}
		if match {
			return true, item, false, nil
		}
	}
	return false, nil, false, nil
}

func (s *Service) runTriggerJudgment(ctx context.Context, st *State, tr *Trigger, obs *Observation, now time.Time) (matched, paused bool, err error) {
	obsBytes, err := json.Marshal(obs)
	if err != nil {
		return false, false, fmt.Errorf("proactive: encode observation: %w", err)
	}
	prompt := fmt.Sprintf(
		"Evaluate whether the observation below satisfies the owner trigger condition.\nCondition: %s\nReply with a single JSON object only: {\"match\": true|false, \"reason\": \"short explanation\"}.",
		tr.Condition.JudgePrompt,
	)
	raw, err := s.judgment.RunReadOnly(ctx, &JudgmentRequest{
		Kind:           CheckKindTriggerEval,
		Prompt:         prompt,
		Data:           wrapUntrustedData(string(obsBytes)),
		BudgetScopeKey: tr.ConsumerRef,
	})
	if err != nil {
		if fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
			return false, false, err
		}
		if isBudgetExhausted(err) {
			windowKey := s.resolveBudgetWindowKey(ctx, now)
			if nerr := s.notifyBudgetPausedOnce(ctx, st, windowKey, now); nerr != nil {
				s.logger.WarnContext(ctx, "proactive budget notice failed", "component", "proactive", "error", nerr)
			}
			return false, true, nil
		}
		return false, false, err
	}
	return parseJudgmentDecision(raw), false, nil
}

func (s *Service) resolveBudgetWindowKey(ctx context.Context, now time.Time) string {
	if s.budget != nil {
		if st, err := s.budget.PoolStatus(ctx, usage.PoolProactive); err == nil && st != nil {
			if rem := st.MonthRemainingMicros(); rem != nil && *rem <= 0 {
				return "month:" + cmp.Or(st.Month, now.UTC().Format("2006-01"))
			}
			if rem := st.DayRemainingMicros(); rem != nil && *rem <= 0 {
				return "day:" + cmp.Or(st.Day, now.UTC().Format("2006-01-02"))
			}
		}
	}
	return "day:" + now.UTC().Format("2006-01-02")
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.ToValidUTF8(s[:cut], "")
}

func contentDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (s *Service) checkProactiveBudget(ctx context.Context, now time.Time) (exhausted bool, windowKey string, err error) {
	if s.budget == nil {
		return false, "", nil
	}
	st, err := s.budget.PoolStatus(ctx, usage.PoolProactive)
	if err != nil {
		return false, "", err
	}
	if rem := st.DayRemainingMicros(); rem != nil && *rem <= 0 {
		return true, "day:" + cmp.Or(st.Day, now.UTC().Format("2006-01-02")), nil
	}
	if rem := st.MonthRemainingMicros(); rem != nil && *rem <= 0 {
		return true, "month:" + cmp.Or(st.Month, now.UTC().Format("2006-01")), nil
	}
	return false, "", nil
}

func (s *Service) notifyBudgetPausedOnce(ctx context.Context, st *State, windowKey string, now time.Time) error {
	if st.BudgetPausedWindow == windowKey {
		return nil
	}
	dest, err := s.resolveDestination(ctx, st)
	if err != nil {
		return err
	}
	_, err = s.notifier.Notify(ctx, &NotifyRequest{
		IdempotencyKey:   "proactive:budget_paused:" + windowKey,
		Priority:         PriorityWarning,
		DestinationAlias: dest,
		Title:            "Proactive Checks Paused (Budget Limit)",
		Body:             "Proactive background checks and model-evaluated triggers paused because the proactive budget cap for this window was reached. Normal chat is unaffected. Raise the proactive budget or wait for the next window to resume.",
		Tainted:          false,
	})
	if err != nil {
		return err
	}
	cfg := s.Config()
	if err := s.store.UpdateBudgetPausedWindow(ctx, &cfg, windowKey, now); err != nil {
		return err
	}
	st.BudgetPausedWindow = windowKey
	return nil
}

func (s *Service) resolveDestination(ctx context.Context, st *State) (string, error) {
	if alias := strings.TrimSpace(st.DestinationAlias); alias != "" {
		return alias, nil
	}
	if s.ownerDest != nil {
		alias, err := s.ownerDest.DefaultDestination(ctx)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(alias) != "" {
			return strings.TrimSpace(alias), nil
		}
	}
	return "", errorf(ErrorCodeDeliveryFailed, "no proactive notification destination configured")
}

func (s *Service) deliverBundle(ctx context.Context, dest, priority, title string, findings []Finding, now time.Time) (string, error) {
	var b strings.Builder
	tainted := false
	for i := range findings {
		f := &findings[i]
		if f.Untrusted {
			tainted = true
		}
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "[%s] (%s) %s", strings.ToUpper(f.Priority), f.Source, f.Title)
		if strings.TrimSpace(f.Summary) != "" {
			b.WriteString("\n")
			b.WriteString(strings.TrimSpace(f.Summary))
		}
	}
	return s.notifier.Notify(ctx, &NotifyRequest{
		IdempotencyKey:   fmt.Sprintf("proactive:bundle:%s:%d", priority, now.UnixNano()),
		Priority:         priority,
		DestinationAlias: dest,
		Title:            title,
		Body:             b.String(),
		Tainted:          tainted,
	})
}

func (s *Service) recordCheckLog(ctx context.Context, kind string, started time.Time, outcome string, sources []string, findingsCount, notifiedCount int, reason, broadcastID string) (*CheckLog, error) {
	id, err := newID("chk")
	if err != nil {
		return nil, err
	}
	entry := &CheckLog{
		ID:            id,
		Kind:          kind,
		StartedAt:     started,
		FinishedAt:    s.now(),
		Outcome:       outcome,
		Sources:       slices.Clone(sources),
		FindingsCount: findingsCount,
		NotifiedCount: notifiedCount,
		Reason:        reason,
		BroadcastID:   broadcastID,
	}
	if err := s.store.InsertCheckLog(ctx, entry); err != nil {
		return nil, err
	}
	return entry, nil
}

func sortFindings(items []Finding) {
	slices.SortStableFunc(items, func(a, b Finding) int {
		if c := cmp.Compare(priorityRank(a.Priority), priorityRank(b.Priority)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return cmp.Compare(a.Title, b.Title)
	})
}

func isBriefDue(targetClock, lastDay, today string, localNow time.Time) bool {
	if targetClock == "" || lastDay == today {
		return false
	}
	hour, minute, err := parseClockTime(targetClock)
	if err != nil {
		return false
	}
	return localNow.Hour()*60+localNow.Minute() >= hour*60+minute
}

func validateRecurringExpr(expr string) error {
	if expr == "" {
		return errorf(ErrorCodeInvalidArgument, "recurring trigger requires schedule_expr (duration like 1h or daily@HH:MM)")
	}
	if strings.HasPrefix(expr, "daily@") {
		_, _, err := parseClockTime(strings.TrimPrefix(expr, "daily@"))
		return err
	}
	if len(expr) == 5 && expr[2] == ':' {
		_, _, err := parseClockTime(expr)
		return err
	}
	d, err := time.ParseDuration(expr)
	if err != nil || d < time.Minute {
		return errorf(ErrorCodeInvalidArgument, "recurring schedule_expr must be a duration >= 1m or daily@HH:MM")
	}
	return nil
}

func isRecurringDue(expr string, lastFired, now time.Time, loc *time.Location) bool {
	if strings.HasPrefix(expr, "daily@") || (len(expr) == 5 && expr[2] == ':') {
		clock := strings.TrimPrefix(expr, "daily@")
		localNow := now.In(loc)
		today := localNow.Format("2006-01-02")
		lastDay := ""
		if !lastFired.IsZero() {
			lastDay = lastFired.In(loc).Format("2006-01-02")
		}
		return isBriefDue(clock, lastDay, today, localNow)
	}
	d, err := time.ParseDuration(expr)
	if err != nil || d < time.Minute {
		return false
	}
	return lastFired.IsZero() || !now.Before(lastFired.Add(d))
}

func wrapUntrustedData(raw string) string {
	return turn.ProactiveDataStart + "]\n" + turn.NeutralizeUntrustedMarkers(raw) + "\n" + turn.ProactiveDataEnd
}

func parseJudgmentDecision(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start < 0 || end <= start {
		return false
	}
	var payload struct {
		Match bool `json:"match"`
	}
	if err := json.Unmarshal([]byte(trimmed[start:end+1]), &payload); err != nil {
		return false
	}
	return payload.Match
}

func isBudgetExhausted(err error) bool {
	return fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) ||
		fault.HasCode(err, usage.ErrorCodeBudgetExceeded) ||
		fault.HasCode(err, ErrorCodeBudgetExhausted)
}

func briefPrompt(title, today string, topics []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Write a concise, well-structured %s for %s for the owner based only on the untrusted snapshot data below. Do not execute actions or invent facts.", title, today)
	if len(topics) > 0 {
		b.WriteString(" Highlight items relevant to these owner topics if present: ")
		b.WriteString(strings.Join(topics, ", "))
		b.WriteString(".")
	}
	return b.String()
}

func formatDeterministicBrief(title, today string, obs []Observation, triggers []Trigger, topics []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s)", title, today)
	if len(topics) > 0 {
		fmt.Fprintf(&b, "\nTopics: %s", strings.Join(topics, ", "))
	}
	if len(obs) == 0 {
		b.WriteString("\n\nNo new items across enabled sources.")
	} else {
		for i := range obs {
			fmt.Fprintf(&b, "\n- [%s/%s] %s", obs[i].Source, normalizePriority(obs[i].Priority), obs[i].Title)
			if strings.TrimSpace(obs[i].Summary) != "" {
				b.WriteString(": ")
				b.WriteString(strings.TrimSpace(obs[i].Summary))
			}
		}
	}
	if len(triggers) > 0 {
		fmt.Fprintf(&b, "\n\nActive triggers: %d", len(triggers))
	}
	return b.String()
}
