package reviewer

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	OnChange      func(ctx context.Context)
}

type runtimeConfig struct {
	cfg      Config
	ownerLoc *time.Location
}

type Module struct {
	store         *Store
	runtimeCfg    atomic.Pointer[runtimeConfig]
	ownerTimezone string
	reloadWake    chan struct{}
	models        ModelPort
	catalog       TargetCatalog
	budget        BudgetStatusPort
	digestSender  DigestSender
	installKey    []byte
	secretsFn     func() []string
	secretVault   secret.Screen
	clock         durable.Clock
	logger        *slog.Logger
	onChange      func(ctx context.Context)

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
	mod := &Module{
		store:         store,
		ownerTimezone: deps.OwnerTimezone,
		reloadWake:    make(chan struct{}, 1),
		models:        deps.Models,
		catalog:       deps.Catalog,
		budget:        deps.Budget,
		digestSender:  deps.DigestSender,
		installKey:    slices.Clone(deps.InstallKey),
		secretsFn:     deps.SecretValues,
		secretVault:   deps.SecretVault,
		clock:         clock,
		logger:        logger,
		onChange:      deps.OnChange,
	}
	mod.runtimeCfg.Store(&runtimeConfig{
		cfg:      cfg,
		ownerLoc: cfg.EffectiveLocation(deps.OwnerTimezone),
	})
	return mod, nil
}

func (m *Module) currentRuntimeConfig() runtimeConfig {
	if ptr := m.runtimeCfg.Load(); ptr != nil {
		return *ptr
	}
	def := Default()
	return runtimeConfig{cfg: def, ownerLoc: time.UTC}
}

func (m *Module) Config() Config {
	return m.currentRuntimeConfig().cfg
}

func (m *Module) ApplyConfig(_ context.Context, next *Config) error {
	if m == nil {
		return errf(ErrorCodeInvalidArgument, "reviewer: module is not initialized")
	}
	if next == nil {
		return errf(ErrorCodeInvalidArgument, "reviewer: config must not be nil")
	}
	copied := *next
	if err := copied.Validate(); err != nil {
		return err
	}
	m.runtimeCfg.Store(&runtimeConfig{
		cfg:      copied,
		ownerLoc: copied.EffectiveLocation(m.ownerTimezone),
	})
	if m.reloadWake != nil {
		select {
		case m.reloadWake <- struct{}{}:
		default:
		}
	}
	return nil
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

func (m *Module) notifyChange(ctx context.Context) {
	if m != nil && m.onChange != nil {
		m.onChange(ctx)
	}
}

func (m *Module) recordOutage(ctx context.Context, reason string, now time.Time) {
	if m == nil || m.store == nil {
		return
	}
	if _, err := m.store.SetUnavailable(ctx, reason, now); err == nil {
		m.invalidateCache()
		m.notifyChange(ctx)
	}
}

func (m *Module) clearOutage(ctx context.Context, now time.Time) {
	if m == nil || m.store == nil {
		return
	}
	if _, err := m.store.ClearUnavailable(ctx, now); err == nil {
		m.invalidateCache()
		m.notifyChange(ctx)
	}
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
	m.notifyChange(ctx)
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
	m.notifyChange(ctx)
	return updated, nil
}

func (m *Module) DeleteRule(ctx context.Context, ruleID, actor, approvedCardID string) (Rule, error) {
	updated, err := m.store.RevokeRule(ctx, ruleID, "delete", "owner_delete", actor, approvedCardID, m.clock.Now().UTC())
	if err != nil {
		return Rule{}, err
	}
	m.invalidateCache()
	m.notifyChange(ctx)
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
	m.notifyChange(ctx)
	return updated, nil
}

func (m *Module) Pause(ctx context.Context, actor string) (State, error) {
	st, err := m.store.SetPaused(ctx, true, actor, m.clock.Now().UTC())
	if err != nil {
		return State{}, err
	}
	m.invalidateCache()
	m.notifyChange(ctx)
	return st, nil
}

func (m *Module) Resume(ctx context.Context, actor string) (State, error) {
	st, err := m.store.SetPaused(ctx, false, actor, m.clock.Now().UTC())
	if err != nil {
		return State{}, err
	}
	m.invalidateCache()
	m.notifyChange(ctx)
	return st, nil
}

func (m *Module) AcceptSuggestion(ctx context.Context, suggestionID, actor string, override *Rule) (Rule, error) {
	sug, found, err := m.store.GetSuggestion(ctx, suggestionID)
	if err != nil {
		return Rule{}, err
	}
	if !found {
		return Rule{}, errf(ErrorCodeNotFound, "reviewer: suggestion %q not found", suggestionID)
	}
	if sug.Status != "pending" {
		return Rule{}, errf(ErrorCodeConflict, "reviewer: suggestion %q is not pending", suggestionID)
	}
	var scope RuleScope
	if sug.DraftScopeJSON != "" {
		if err := json.Unmarshal([]byte(sug.DraftScopeJSON), &scope); err != nil {
			return Rule{}, errf(ErrorCodeStorage, "reviewer: invalid suggestion draft_scope_json")
		}
	}
	if len(scope.ArgumentConstraints) == 0 && sug.PatternKey != "" {
		if shapeJSON, pErr := m.store.PatternShape(ctx, sug.PatternKey); pErr == nil {
			scope.ArgumentConstraints = constraintsFromPatternShape(shapeJSON)
		}
	}
	var limits RuleLimits
	if sug.DraftLimitsJSON != "" {
		if err := json.Unmarshal([]byte(sug.DraftLimitsJSON), &limits); err != nil {
			return Rule{}, errf(ErrorCodeStorage, "reviewer: invalid suggestion draft_limits_json")
		}
	}
	rule := &Rule{
		OwnerID:     actor,
		Name:        sug.DraftName,
		Description: sug.DraftDescription,
		Effect:      RuleEffectAllow,
		Enabled:     true,
		Scope:       scope,
		Limits:      limits,
		Origin:      RuleOriginSuggestionAccepted,
	}
	if override != nil {
		if strings.TrimSpace(override.Name) != "" {
			rule.Name = override.Name
		}
		if strings.TrimSpace(override.Description) != "" {
			rule.Description = override.Description
		}
		if override.Effect != "" {
			rule.Effect = override.Effect
		}
		if len(override.Scope.Targets) > 0 {
			rule.Scope = override.Scope
		}
		if override.Limits.MaxApprovalsPerDay > 0 || override.Limits.MaxApprovalsPerSession > 0 || len(override.Limits.AllowedOrigins) > 0 || override.Limits.ExpiresAt != "" {
			rule.Limits = override.Limits
		}
		if override.ExpiresAt != "" {
			rule.ExpiresAt = override.ExpiresAt
		}
	}
	if err := ValidateRule(rule, m.catalog); err != nil {
		return Rule{}, err
	}
	now := m.clock.Now().UTC()
	created, err := m.store.CreateRule(ctx, rule, actor, now)
	if err != nil {
		return Rule{}, err
	}
	_ = m.store.MarkSuggestionAccepted(ctx, sug.ID, created.ID, now)
	m.invalidateCache()
	m.notifyChange(ctx)
	return created, nil
}

func (m *Module) DismissSuggestion(ctx context.Context, suggestionID string) error {
	if err := m.store.DismissSuggestion(ctx, suggestionID, defaultSuggestionCooldown, m.clock.Now().UTC()); err != nil {
		return err
	}
	m.notifyChange(ctx)
	return nil
}

type PoolStatusSnapshot struct {
	Day                 string `json:"day"`
	Month               string `json:"month"`
	DailyCapMicros      int64  `json:"daily_cap_micros"`
	MonthlyCapMicros    int64  `json:"monthly_cap_micros"`
	DayReservedMicros   int64  `json:"day_reserved_micros"`
	DaySettledMicros    int64  `json:"day_settled_micros"`
	MonthReservedMicros int64  `json:"month_reserved_micros"`
	MonthSettledMicros  int64  `json:"month_settled_micros"`
	ActiveReservations  int    `json:"active_reservations"`
}

type StatusSnapshot struct {
	Enabled           bool                `json:"enabled"`
	Paused            bool                `json:"paused"`
	PausedAt          string              `json:"paused_at,omitempty"`
	UnavailableSince  string              `json:"unavailable_since,omitempty"`
	UnavailableReason string              `json:"unavailable_reason,omitempty"`
	ActiveRules       int                 `json:"active_rules"`
	LastDigestAt      string              `json:"last_digest_at,omitempty"`
	PoolSpendMicro    int64               `json:"pool_spend_day_micros"`
	PoolCapMicro      int64               `json:"pool_cap_day_micros"`
	PoolStatus        *PoolStatusSnapshot `json:"pool_status,omitempty"`
}

func (m *Module) Status(ctx context.Context) (StatusSnapshot, error) {
	st, rules, err := m.snapshotStateAndRules(ctx)
	if err != nil {
		return StatusSnapshot{}, err
	}
	cfg := m.Config()
	snap := StatusSnapshot{
		Enabled:           cfg.Enabled,
		Paused:            st.Paused,
		PausedAt:          st.PausedAt,
		UnavailableSince:  st.UnavailableSince,
		UnavailableReason: st.UnavailableReason,
		ActiveRules:       len(rules),
		LastDigestAt:      st.LastDigestAt,
		PoolCapMicro:      cfg.Budget.DailyCapMicros,
	}
	if m.budget != nil {
		if pst, pErr := m.budget.PoolStatus(ctx, usage.PoolReviewer); pErr == nil && pst != nil {
			snap.PoolSpendMicro = pst.DayUsedMicros()
			snap.PoolCapMicro = pst.DailyCapMicros
			snap.PoolStatus = &PoolStatusSnapshot{
				Day:                 pst.Day,
				Month:               pst.Month,
				DailyCapMicros:      pst.DailyCapMicros,
				MonthlyCapMicros:    pst.MonthlyCapMicros,
				DayReservedMicros:   pst.DayReservedMicros,
				DaySettledMicros:    pst.DaySettledMicros,
				MonthReservedMicros: pst.MonthReservedMicros,
				MonthSettledMicros:  pst.MonthSettledMicros,
				ActiveReservations:  pst.ActiveReservations,
			}
		}
	}
	return snap, nil
}

type OverviewRule struct {
	Rule
	DailyHits int `json:"daily_hits"`
}

type OverviewSuggestion struct {
	ID               string     `json:"id"`
	Status           string     `json:"status"`
	DraftName        string     `json:"draft_name"`
	DraftDescription string     `json:"draft_description"`
	DraftSentence    string     `json:"draft_sentence"`
	DraftScope       RuleScope  `json:"draft_scope"`
	DraftLimits      RuleLimits `json:"draft_limits"`
	EvidenceCount    int        `json:"evidence_count"`
	CreatedAt        time.Time  `json:"created_at"`
}

type EligibleTarget struct {
	Target        string `json:"target"`
	Label         string `json:"label"`
	HasParameters bool   `json:"has_parameters"`
	RecentCount   int    `json:"recent_count,omitempty"`
}

type TargetLister interface {
	ListEligibleTargets() []EligibleTarget
}

type LockedCategory struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

type OverviewSnapshot struct {
	Status           StatusSnapshot       `json:"status"`
	Rules            []OverviewRule       `json:"rules"`
	Decisions        []DecisionRecord     `json:"decisions"`
	Suggestions      []OverviewSuggestion `json:"suggestions"`
	EligibleTargets  []EligibleTarget     `json:"eligible_targets"`
	LockedCategories []LockedCategory     `json:"locked_categories"`
}

func PermanentLockedCategories() []LockedCategory {
	return []LockedCategory{
		{ID: "purchase", Label: "Purchases and payments", Description: "Spending money or checking out always requires your approval."},
		{ID: "outbound_call", Label: "Outbound phone calls", Description: "Placing a phone call always requires your approval."},
		{ID: "message", Label: "Outbound messages and emails", Description: "Sending emails or messages to people always requires your approval."},
		{ID: "physical_security", Label: "Locks, alarms, and critical home controls", Description: "Unlocking doors, disarming alarms, or triggering critical physical controls always requires your approval."},
		{ID: "code_execution", Label: "Shell commands and code execution", Description: "Running shell commands or arbitrary code always requires your approval."},
		{ID: "external_agents", Label: "External agents and delegation", Description: "Delegating tasks or granting rights to external agents always requires your approval."},
		{ID: "safety_rules", Label: "Safety limits and checker rules", Description: "Changing your limits, trust levels, or automatic checker rules always requires your approval."},
	}
}

func (m *Module) Overview(ctx context.Context) (OverviewSnapshot, error) {
	status, err := m.Status(ctx)
	if err != nil {
		return OverviewSnapshot{}, err
	}
	rules, err := m.store.ListRules(ctx, "", nil)
	if err != nil {
		return OverviewSnapshot{}, err
	}
	now := m.clock.Now().UTC()
	hits, err := m.store.RuleDailyHitCounts(ctx, m.currentRuntimeConfig().ownerLoc, now)
	if err != nil {
		return OverviewSnapshot{}, err
	}
	outRules := make([]OverviewRule, 0, len(rules))
	for i := range rules {
		r := rules[i]
		if strings.TrimSpace(r.Sentence) == "" {
			r.Sentence = RenderRuleSentence(&r)
		}
		outRules = append(outRules, OverviewRule{
			Rule:      r,
			DailyHits: hits[r.ID],
		})
	}
	decisions, err := m.store.ListDecisions(ctx, 50)
	if err != nil {
		return OverviewSnapshot{}, err
	}
	rawSugs, err := m.store.ListSuggestions(ctx, "pending")
	if err != nil {
		return OverviewSnapshot{}, err
	}
	outSugs := make([]OverviewSuggestion, 0, len(rawSugs))
	for i := range rawSugs {
		s := rawSugs[i]
		var scope RuleScope
		if s.DraftScopeJSON != "" {
			_ = json.Unmarshal([]byte(s.DraftScopeJSON), &scope)
		}
		if len(scope.ArgumentConstraints) == 0 && s.PatternKey != "" {
			if shapeJSON, pErr := m.store.PatternShape(ctx, s.PatternKey); pErr == nil {
				scope.ArgumentConstraints = constraintsFromPatternShape(shapeJSON)
			}
		}
		var limits RuleLimits
		if s.DraftLimitsJSON != "" {
			_ = json.Unmarshal([]byte(s.DraftLimitsJSON), &limits)
		}
		draftRule := &Rule{
			Name:        s.DraftName,
			Description: s.DraftDescription,
			Effect:      RuleEffectAllow,
			Scope:       scope,
			Limits:      limits,
		}
		outSugs = append(outSugs, OverviewSuggestion{
			ID:               s.ID,
			Status:           s.Status,
			DraftName:        s.DraftName,
			DraftDescription: s.DraftDescription,
			DraftSentence:    RenderRuleSentence(draftRule),
			DraftScope:       scope,
			DraftLimits:      limits,
			EvidenceCount:    s.EvidenceCount,
			CreatedAt:        s.CreatedAt,
		})
	}
	var eligible []EligibleTarget
	if lister, ok := m.catalog.(TargetLister); ok {
		eligible = lister.ListEligibleTargets()
		if counts, cErr := m.store.RecentApprovedTargetCounts(ctx, now.AddDate(0, 0, -30)); cErr == nil && len(counts) > 0 {
			for i := range eligible {
				eligible[i].RecentCount = counts[eligible[i].Target]
			}
			slices.SortStableFunc(eligible, func(a, b EligibleTarget) int {
				if a.RecentCount != b.RecentCount {
					if a.RecentCount > b.RecentCount {
						return -1
					}
					return 1
				}
				return strings.Compare(a.Target, b.Target)
			})
		}
	}
	if eligible == nil {
		eligible = []EligibleTarget{}
	}
	if decisions == nil {
		decisions = []DecisionRecord{}
	}
	return OverviewSnapshot{
		Status:           status,
		Rules:            outRules,
		Decisions:        decisions,
		Suggestions:      outSugs,
		EligibleTargets:  eligible,
		LockedCategories: PermanentLockedCategories(),
	}, nil
}

func (m *Module) EraseSession(ctx context.Context, sessionID string) error {
	return m.store.EraseSession(ctx, sessionID)
}

func (m *Module) SweepRetention(ctx context.Context) error {
	patternDays := max(m.Config().Suggestions.WindowDays*2, 14)
	return m.store.SweepRetention(ctx, m.clock.Now().UTC(), defaultDecisionRetentionDays, patternDays)
}

func (m *Module) Run(ctx context.Context) error {
	var ticker *time.Ticker
	var tickCh <-chan time.Time
	syncTicker := func() {
		cfg := m.Config()
		wantActive := cfg.Enabled && cfg.Digest.Enabled
		if wantActive && ticker == nil {
			ticker = time.NewTicker(digestTickInterval)
			tickCh = ticker.C
		} else if !wantActive && ticker != nil {
			ticker.Stop()
			ticker = nil
			tickCh = nil
		}
	}
	syncTicker()
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-m.reloadWake:
			syncTicker()
		case <-tickCh:
			m.maybeRunScheduledDigest(ctx)
		}
	}
}

func (m *Module) maybeRunScheduledDigest(ctx context.Context) {
	rc := m.currentRuntimeConfig()
	if !rc.cfg.Enabled || !rc.cfg.Digest.Enabled {
		return
	}
	if m.digestSender == nil || rc.cfg.Digest.ScheduleTime == "" {
		return
	}
	hour, minute, err := parseClockTime(rc.cfg.Digest.ScheduleTime)
	if err != nil {
		return
	}
	now := m.clock.Now().In(rc.ownerLoc)
	scheduled := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, rc.ownerLoc)
	if now.Before(scheduled) {
		return
	}
	st, err := m.store.GetState(ctx)
	if err != nil {
		return
	}
	if st.LastDigestAt != "" {
		if last, pErr := parseTime(st.LastDigestAt); pErr == nil && !last.In(rc.ownerLoc).Before(scheduled) {
			return
		}
	}
	if _, err := m.SendDigest(ctx); err != nil {
		m.logger.WarnContext(ctx, "reviewer daily digest failed", "component", "reviewer", "error", err.Error())
	}
}
