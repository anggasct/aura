package reviewer

import (
	"context"
	"database/sql"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	defaultDecisionRetentionDays = 90
	defaultSuggestionCooldown    = 90
	digestTickInterval           = time.Minute
)

type BudgetStatusPort interface {
	PoolStatus(ctx context.Context, pool string) (*usage.Status, error)
}

type DigestSender interface {
	SendDigest(ctx context.Context, digest *RenderedDigest) error
}

type Deps struct {
	DB            *sql.DB
	Config        Config
	OwnerTimezone string
	Models        ModelPort
	Catalog       TargetCatalog
	Budget        BudgetStatusPort
	DigestSender  DigestSender
	InstallKey    []byte
	SecretValues  func() []string
	SecretVault   secret.Screen
	Clock         durable.Clock
	Logger        *slog.Logger
}

type Module struct {
	store        *Store
	cfg          Config
	ownerLoc     *time.Location
	models       ModelPort
	catalog      TargetCatalog
	budget       BudgetStatusPort
	digestSender DigestSender
	installKey   []byte
	secretsFn    func() []string
	secretVault  secret.Screen
	clock        durable.Clock
	logger       *slog.Logger

	cacheMu     sync.RWMutex
	cacheLoaded bool
	cachedState State
	cachedRules []Rule
}

func New(deps *Deps) (*Module, error) {
	if deps == nil || deps.DB == nil {
		return nil, errf(ErrorCodeInvalidArgument, "reviewer: database handle must not be nil")
	}
	cfg := deps.Config
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	store, err := NewStore(deps.DB)
	if err != nil {
		return nil, err
	}
	clock := deps.Clock
	if clock == nil {
		clock = durable.RealClock()
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Module{
		store:        store,
		cfg:          cfg,
		ownerLoc:     cfg.EffectiveLocation(deps.OwnerTimezone),
		models:       deps.Models,
		catalog:      deps.Catalog,
		budget:       deps.Budget,
		digestSender: deps.DigestSender,
		installKey:   slices.Clone(deps.InstallKey),
		secretsFn:    deps.SecretValues,
		secretVault:  deps.SecretVault,
		clock:        clock,
		logger:       logger,
	}, nil
}

func (m *Module) Config() Config {
	return m.cfg
}

func (m *Module) Store() *Store {
	return m.store
}

func (m *Module) secretValues() []string {
	if m == nil || m.secretsFn == nil {
		return nil
	}
	return m.secretsFn()
}

func (m *Module) invalidateCache() {
	m.cacheMu.Lock()
	m.cacheLoaded = false
	m.cachedRules = nil
	m.cacheMu.Unlock()
}

func (m *Module) snapshotStateAndRules(ctx context.Context) (State, []Rule, error) {
	m.cacheMu.RLock()
	if m.cacheLoaded {
		st := m.cachedState
		rules := slices.Clone(m.cachedRules)
		m.cacheMu.RUnlock()
		return st, rules, nil
	}
	m.cacheMu.RUnlock()

	st, err := m.store.GetState(ctx)
	if err != nil {
		return State{}, nil, err
	}
	enabled := true
	rules, err := m.store.ListRules(ctx, "", &enabled)
	if err != nil {
		return State{}, nil, err
	}

	m.cacheMu.Lock()
	m.cachedState = st
	m.cachedRules = slices.Clone(rules)
	m.cacheLoaded = true
	m.cacheMu.Unlock()
	return st, rules, nil
}

func (m *Module) AddRule(ctx context.Context, rule *Rule, actor string) (Rule, error) {
	if err := ValidateRule(rule, m.catalog); err != nil {
		return Rule{}, err
	}
	created, err := m.store.CreateRule(ctx, rule, actor, m.clock.Now().UTC())
	if err != nil {
		return Rule{}, err
	}
	m.invalidateCache()
	return created, nil
}

func (m *Module) UpdateRule(ctx context.Context, rule *Rule, actor string) (Rule, error) {
	if err := ValidateRule(rule, m.catalog); err != nil {
		return Rule{}, err
	}
	updated, err := m.store.UpdateRule(ctx, rule, actor, m.clock.Now().UTC())
	if err != nil {
		return Rule{}, err
	}
	m.invalidateCache()
	return updated, nil
}

func (m *Module) DeleteRule(ctx context.Context, ruleID, actor, approvedCardID string) (Rule, error) {
	updated, err := m.store.RevokeRule(ctx, ruleID, "delete", "owner_delete", actor, approvedCardID, m.clock.Now().UTC())
	if err != nil {
		return Rule{}, err
	}
	m.invalidateCache()
	return updated, nil
}

func (m *Module) UndoRule(ctx context.Context, ruleID, decisionID, reason, actor string) (Rule, error) {
	targetRuleID := strings.TrimSpace(ruleID)
	if targetRuleID == "" && strings.TrimSpace(decisionID) != "" {
		dec, found, err := m.store.GetDecision(ctx, strings.TrimSpace(decisionID))
		if err != nil {
			return Rule{}, err
		}
		if !found || dec.RuleID == "" {
			return Rule{}, errf(ErrorCodeNotFound, "reviewer: decision %q has no associated rule", decisionID)
		}
		targetRuleID = dec.RuleID
	}
	if targetRuleID == "" {
		return Rule{}, errf(ErrorCodeInvalidArgument, "reviewer: rule_id or decision_id is required")
	}
	if strings.TrimSpace(reason) == "" {
		reason = "owner_undo"
	}
	updated, err := m.store.RevokeRule(ctx, targetRuleID, "undo", reason, actor, "", m.clock.Now().UTC())
	if err != nil {
		return Rule{}, err
	}
	m.invalidateCache()
	return updated, nil
}

func (m *Module) Pause(ctx context.Context, actor string) (State, error) {
	st, err := m.store.SetPaused(ctx, true, actor, m.clock.Now().UTC())
	if err != nil {
		return State{}, err
	}
	m.invalidateCache()
	return st, nil
}

func (m *Module) Resume(ctx context.Context, actor string) (State, error) {
	st, err := m.store.SetPaused(ctx, false, actor, m.clock.Now().UTC())
	if err != nil {
		return State{}, err
	}
	m.invalidateCache()
	return st, nil
}

type StatusSnapshot struct {
	Enabled        bool          `json:"enabled"`
	Paused         bool          `json:"paused"`
	PausedAt       string        `json:"paused_at,omitempty"`
	ActiveRules    int           `json:"active_rules"`
	LastDigestAt   string        `json:"last_digest_at,omitempty"`
	PoolSpendMicro int64         `json:"pool_spend_day_micros"`
	PoolCapMicro   int64         `json:"pool_cap_day_micros"`
	PoolStatus     *usage.Status `json:"pool_status,omitempty"`
}

func (m *Module) Status(ctx context.Context) (StatusSnapshot, error) {
	st, rules, err := m.snapshotStateAndRules(ctx)
	if err != nil {
		return StatusSnapshot{}, err
	}
	snap := StatusSnapshot{
		Enabled:      m.cfg.Enabled,
		Paused:       st.Paused,
		PausedAt:     st.PausedAt,
		ActiveRules:  len(rules),
		LastDigestAt: st.LastDigestAt,
		PoolCapMicro: m.cfg.Budget.DailyCapMicros,
	}
	if m.budget != nil {
		if pst, pErr := m.budget.PoolStatus(ctx, usage.PoolReviewer); pErr == nil && pst != nil {
			snap.PoolSpendMicro = pst.DayUsedMicros()
			snap.PoolCapMicro = pst.DailyCapMicros
			snap.PoolStatus = pst
		}
	}
	return snap, nil
}

func (m *Module) EraseSession(ctx context.Context, sessionID string) error {
	return m.store.EraseSession(ctx, sessionID)
}

func (m *Module) SweepRetention(ctx context.Context) error {
	patternDays := max(m.cfg.Suggestions.WindowDays*2, 14)
	return m.store.SweepRetention(ctx, m.clock.Now().UTC(), defaultDecisionRetentionDays, patternDays)
}

func (m *Module) Run(ctx context.Context) error {
	if !m.cfg.Enabled || !m.cfg.Digest.Enabled {
		<-ctx.Done()
		return nil
	}
	ticker := time.NewTicker(digestTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			m.maybeRunScheduledDigest(ctx)
		}
	}
}

func (m *Module) maybeRunScheduledDigest(ctx context.Context) {
	if m.digestSender == nil || m.cfg.Digest.ScheduleTime == "" {
		return
	}
	hour, minute, err := parseClockTime(m.cfg.Digest.ScheduleTime)
	if err != nil {
		return
	}
	now := m.clock.Now().In(m.ownerLoc)
	scheduled := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, m.ownerLoc)
	if now.Before(scheduled) {
		return
	}
	st, err := m.store.GetState(ctx)
	if err != nil {
		return
	}
	if st.LastDigestAt != "" {
		if last, pErr := parseTime(st.LastDigestAt); pErr == nil && !last.In(m.ownerLoc).Before(scheduled) {
			return
		}
	}
	if _, err := m.SendDigest(ctx); err != nil {
		m.logger.WarnContext(ctx, "reviewer daily digest failed", "component", "reviewer", "error", err.Error())
	}
}
