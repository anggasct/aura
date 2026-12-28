package goals

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/wallclock"
)

const (
	maxTitleRunes        = 160
	maxIntentRunes       = 4000
	maxSummaryRunes      = 2000
	maxStepResultRunes   = 160
	maxAnswerRunes       = 2000
	maxListEntries       = 32
	maxListEntryRunes    = 256
	maxDependencies      = 32
	maxPlanSteps         = 32
	maxPlanWorkflows     = 16
	maxPlanWatchers      = 16
	maxPreviewLinesBytes = 820
)

func maxGoalDeadline(now time.Time) time.Time {
	return now.UTC().AddDate(1, 0, 0)
}

type ServiceDeps struct {
	Config       Config
	Store        *SQLiteStore
	Workflows    WorkflowPort
	Triggers     TriggerPort
	Budget       BudgetPort
	Risk         ToolRiskInspector
	Dependencies DependencyHealthPort
	Notifier     Notifier
	Checker      CheckRunner
	Now          func() time.Time
	Logger       *slog.Logger
}

type Service struct {
	cfg          Config
	store        *SQLiteStore
	workflows    WorkflowPort
	triggers     TriggerPort
	budget       BudgetPort
	risk         ToolRiskInspector
	dependencies DependencyHealthPort
	notifier     Notifier
	checkerMu    sync.RWMutex
	checker      CheckRunner
	now          func() time.Time
	logger       *slog.Logger
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "goals service requires a store")
	}
	cfg := mergeConfigDefaults(deps.Config)
	if err := cfg.Validate(); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "invalid goals config", err)
	}
	now := deps.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		cfg:          cfg,
		store:        deps.Store,
		workflows:    deps.Workflows,
		triggers:     deps.Triggers,
		budget:       deps.Budget,
		risk:         deps.Risk,
		dependencies: deps.Dependencies,
		notifier:     deps.Notifier,
		checker:      deps.Checker,
		now:          now,
		logger:       logger,
	}, nil
}

func (s *Service) BindCheckRunner(checker CheckRunner) {
	if s == nil {
		return
	}
	s.checkerMu.Lock()
	s.checker = checker
	s.checkerMu.Unlock()
}

func (s *Service) currentChecker() CheckRunner {
	s.checkerMu.RLock()
	defer s.checkerMu.RUnlock()
	return s.checker
}

func (s *Service) Store() *SQLiteStore {
	if s == nil {
		return nil
	}
	return s.store
}

func (s *Service) Config() Config {
	if s == nil {
		return Default()
	}
	return s.cfg
}

func mergeConfigDefaults(cfg Config) Config {
	def := Default()
	if cfg.CheckInterval == 0 {
		cfg.CheckInterval = def.CheckInterval
	}
	if cfg.MaxActiveGoals == 0 {
		cfg.MaxActiveGoals = def.MaxActiveGoals
	}
	if cfg.DefaultGoalBudgetMicros == 0 {
		cfg.DefaultGoalBudgetMicros = def.DefaultGoalBudgetMicros
	}
	if cfg.MaxGoalBudgetMicros == 0 {
		cfg.MaxGoalBudgetMicros = def.MaxGoalBudgetMicros
	}
	if cfg.DeadlineRiskRatio == 0 {
		cfg.DeadlineRiskRatio = def.DeadlineRiskRatio
	}
	if cfg.ApprovalReminderAfter == 0 {
		cfg.ApprovalReminderAfter = def.ApprovalReminderAfter
	}
	return cfg
}

func requireOwner(caller *Caller) error {
	if caller == nil {
		return errorf(ErrorCodeGoalForbidden, "goals require an authenticated owner principal")
	}
	if caller.PrincipalClass != principal.ClassOwner {
		return errorf(ErrorCodeGoalForbidden, "goals are owner-only")
	}
	return nil
}

func usdToMicros(usd float64) (int64, error) {
	if math.IsNaN(usd) || math.IsInf(usd, 0) || usd <= 0 {
		return 0, errorf(ErrorCodeBudgetInvalid, "budget_usd must be a positive finite number")
	}
	micros := int64(math.Round(usd * 1_000_000.0))
	if micros <= 0 {
		return 0, errorf(ErrorCodeBudgetInvalid, "budget_usd must be at least $0.000001")
	}
	return micros, nil
}

func normalizeStringList(items []string, label string) ([]string, error) {
	if len(items) > maxListEntries {
		return nil, errorf(ErrorCodeGoalInvalid, "%s has more than %d entries", label, maxListEntries)
	}
	out := make([]string, 0, len(items))
	for _, raw := range items {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if utf8.RuneCountInString(trimmed) > maxListEntryRunes {
			return nil, errorf(ErrorCodeGoalInvalid, "%s entry exceeds %d characters", label, maxListEntryRunes)
		}
		if !slices.Contains(out, trimmed) {
			out = append(out, trimmed)
		}
	}
	return out, nil
}

func normalizeDependencies(items []string) ([]string, error) {
	if len(items) > maxDependencies {
		return nil, errorf(ErrorCodeDependencyInvalid, "dependencies has more than %d entries", maxDependencies)
	}
	out := make([]string, 0, len(items))
	for _, raw := range items {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		key, err := ValidateDependencyKey(raw)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, key) {
			out = append(out, key)
		}
	}
	slices.Sort(out)
	return out, nil
}

type CreateGoalInput struct {
	Title        string
	Intent       string
	Deadline     string
	BudgetUSD    *float64
	Constraints  []string
	ResourceKeys []string
	Dependencies []string
	LeadTime     time.Duration
}

func (s *Service) CreateGoal(ctx context.Context, caller *Caller, in *CreateGoalInput) (*Goal, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	if in == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "create goal input must not be nil")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" || utf8.RuneCountInString(title) > maxTitleRunes {
		return nil, errorf(ErrorCodeGoalInvalid, "title must be 1..%d characters", maxTitleRunes)
	}
	intent := strings.TrimSpace(in.Intent)
	if intent == "" || utf8.RuneCountInString(intent) > maxIntentRunes {
		return nil, errorf(ErrorCodeGoalInvalid, "intent must be 1..%d characters", maxIntentRunes)
	}
	now := s.now()
	var deadline time.Time
	if raw := strings.TrimSpace(in.Deadline); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, wrapError(ErrorCodeGoalInvalid, "deadline must be RFC3339", err)
		}
		deadline = parsed.UTC()
		if !deadline.After(now) {
			return nil, errorf(ErrorCodeGoalInvalid, "deadline must be in the future")
		}
		if deadline.After(maxGoalDeadline(now)) {
			return nil, errorf(ErrorCodeGoalInvalid, "deadline must be at most 1 year ahead")
		}
	}
	if in.LeadTime < 0 {
		return nil, errorf(ErrorCodeGoalInvalid, "lead_time must not be negative")
	}
	budgetMicros := s.cfg.DefaultGoalBudgetMicros
	if in.BudgetUSD != nil {
		parsed, err := usdToMicros(*in.BudgetUSD)
		if err != nil {
			return nil, err
		}
		budgetMicros = parsed
	}
	if budgetMicros < minGoalBudgetMicros || budgetMicros > s.cfg.MaxGoalBudgetMicros {
		return nil, errorf(ErrorCodeBudgetInvalid, "goal budget must be between %s and %s", formatUSD(minGoalBudgetMicros), formatUSD(s.cfg.MaxGoalBudgetMicros))
	}
	constraints, err := normalizeStringList(in.Constraints, "constraints")
	if err != nil {
		return nil, err
	}
	resourceKeys, err := normalizeStringList(in.ResourceKeys, "resource_keys")
	if err != nil {
		return nil, err
	}
	deps, err := normalizeDependencies(in.Dependencies)
	if err != nil {
		return nil, err
	}

	id, err := newID("goal")
	if err != nil {
		return nil, err
	}
	agentID := cmp.Or(strings.TrimSpace(caller.AgentID), "main")
	goal := &Goal{
		ID:                   id,
		OwnerID:              principal.OwnerID,
		AgentID:              agentID,
		Title:                title,
		Intent:               intent,
		Status:               StatusDraft,
		Constraints:          constraints,
		ResourceKeys:         resourceKeys,
		RequiredDependencies: deps,
		BudgetMicros:         budgetMicros,
		DeadlineAt:           deadline,
		LeadTimeSeconds:      int64(in.LeadTime / time.Second),
		OriginSessionID:      strings.TrimSpace(caller.SessionID),
		Reply:                caller.Reply,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		activeCount, cerr := s.store.CountNonTerminalGoals(txCtx, principal.OwnerID)
		if cerr != nil {
			return cerr
		}
		if activeCount >= s.cfg.MaxActiveGoals {
			return errorf(ErrorCodeGoalLimitReached, "active goal limit (%d) reached", s.cfg.MaxActiveGoals)
		}
		if err := s.store.CreateGoal(txCtx, goal); err != nil {
			return err
		}
		return s.store.RecordEvent(txCtx, &GoalEvent{
			GoalID:    goal.ID,
			Kind:      EventCreated,
			Summary:   "Goal created: " + goal.Title,
			CreatedAt: now,
		})
	}); err != nil {
		return nil, err
	}
	return goal, nil
}

func (s *Service) ListGoals(ctx context.Context, caller *Caller, statusFilter string, limit int) ([]Goal, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	if statusFilter != "" && !IsKnownGoalStatus(statusFilter) {
		return nil, errorf(ErrorCodeGoalInvalid, "unknown goal status %q", statusFilter)
	}
	return s.store.ListGoals(ctx, principal.OwnerID, statusFilter, limit)
}

type GoalDetail struct {
	Goal           *Goal              `json:"goal"`
	ActiveEnvelope *Envelope          `json:"active_envelope,omitempty"`
	LatestPlan     *Plan              `json:"latest_plan,omitempty"`
	PendingPlan    *Plan              `json:"pending_plan,omitempty"`
	OpenQuestion   *GoalQuestion      `json:"open_question,omitempty"`
	Questions      []GoalQuestion     `json:"questions,omitempty"`
	Runs           []GoalRun          `json:"runs"`
	Triggers       []GoalTrigger      `json:"triggers"`
	Events         []GoalEvent        `json:"events"`
	Budget         *usage.ScopeStatus `json:"budget,omitempty"`
}

func (s *Service) GetGoal(ctx context.Context, caller *Caller, id string) (*GoalDetail, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	goalID := strings.TrimSpace(id)
	if goalID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "goal id is required")
	}
	goal, err := s.store.GetGoal(ctx, goalID)
	if err != nil {
		return nil, err
	}
	detail := &GoalDetail{Goal: goal}
	if goal.ActiveEnvelopeID != "" {
		env, eerr := s.store.GetEnvelope(ctx, goal.ActiveEnvelopeID)
		if eerr != nil {
			return nil, eerr
		}
		detail.ActiveEnvelope = env
	}
	latest, ok, perr := s.store.LatestPlan(ctx, goal.ID)
	if perr != nil {
		return nil, perr
	}
	if ok {
		detail.LatestPlan = latest
	}
	pending, ok, perr := s.store.PendingApprovalPlan(ctx, goal.ID)
	if perr != nil {
		return nil, perr
	}
	if ok {
		detail.PendingPlan = pending
	}
	runs, err := s.store.ListGoalRuns(ctx, goal.ID)
	if err != nil {
		return nil, err
	}
	detail.Runs = runs
	triggers, err := s.store.ListGoalTriggers(ctx, goal.ID)
	if err != nil {
		return nil, err
	}
	detail.Triggers = triggers
	events, err := s.store.ListEvents(ctx, goal.ID, 20)
	if err != nil {
		return nil, err
	}
	detail.Events = events
	if openQ, hasOpenQ, qerr := s.store.GetOpenQuestion(ctx, goal.ID); qerr != nil {
		return nil, qerr
	} else if hasOpenQ {
		detail.OpenQuestion = openQ
	}
	if qs, qerr := s.store.ListQuestions(ctx, goal.ID); qerr != nil {
		return nil, qerr
	} else {
		detail.Questions = qs
	}
	if s.budget != nil {
		st, berr := s.budget.ScopeStatus(ctx, ScopeKeyForGoal(goal.ID))
		if berr != nil {
			return nil, wrapError(ErrorCodeStorageFailed, "load goal scope budget status", berr)
		}
		detail.Budget = st
	}
	return detail, nil
}

type PlanGoalInput struct {
	GoalID             string
	Summary            string
	Deadline           string
	Steps              []PlanStep
	Workflows          []WorkflowSpecRef
	Watchers           []WatcherSpec
	AllowedTools       []string
	AllowedRecipients  []string
	AllowedDomains     []string
	MaxBudgetUSD       *float64
	MaxRuns            int
	MaxStepsPerRun     int
	TaintedSource      bool
	RequireCAS         bool
	ExpectStatus       string
	ExpectPlanRevision int
}

type PlanGoalResult struct {
	Goal          *Goal `json:"goal"`
	Plan          *Plan `json:"plan"`
	AutoApproved  bool  `json:"auto_approved"`
	NeedsApproval bool  `json:"needs_approval"`
	LaunchedRuns  int   `json:"launched_runs"`
	ArmedWatchers int   `json:"armed_watchers"`
}

func (s *Service) PlanGoal(ctx context.Context, caller *Caller, in *PlanGoalInput) (*PlanGoalResult, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	if in == nil || strings.TrimSpace(in.GoalID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "goal id is required")
	}
	goal, err := s.store.GetGoal(ctx, strings.TrimSpace(in.GoalID))
	if err != nil {
		return nil, err
	}
	if IsTerminalStatus(goal.Status) {
		return nil, errorf(ErrorCodeGoalConflict, "cannot plan a %s goal", goal.Status)
	}
	summary := strings.TrimSpace(in.Summary)
	if summary == "" || utf8.RuneCountInString(summary) > maxSummaryRunes {
		return nil, errorf(ErrorCodeGoalInvalid, "plan summary must be 1..%d characters", maxSummaryRunes)
	}
	if len(in.Steps) > maxPlanSteps {
		return nil, errorf(ErrorCodeGoalInvalid, "plan has more than %d steps", maxPlanSteps)
	}
	if len(in.Workflows) > maxPlanWorkflows {
		return nil, errorf(ErrorCodeGoalInvalid, "plan has more than %d workflows", maxPlanWorkflows)
	}
	if len(in.Watchers) > maxPlanWatchers {
		return nil, errorf(ErrorCodeGoalInvalid, "plan has more than %d watchers", maxPlanWatchers)
	}
	if len(in.Workflows) == 0 && len(in.Watchers) == 0 {
		return nil, errorf(ErrorCodeGoalInvalid, "plan must declare at least one workflow or watcher")
	}

	seenSlots := make(map[string]struct{}, len(in.Workflows))
	workflows := make([]WorkflowSpecRef, len(in.Workflows))
	for i, wf := range in.Workflows {
		slot := strings.TrimSpace(wf.SlotName)
		if slot == "" {
			return nil, errorf(ErrorCodeGoalInvalid, "workflows[%d].slot_name is required", i)
		}
		if _, dup := seenSlots[slot]; dup {
			return nil, errorf(ErrorCodeGoalInvalid, "duplicate workflow slot_name %q", slot)
		}
		seenSlots[slot] = struct{}{}
		if len(wf.SpecJSON) == 0 || !json.Valid(wf.SpecJSON) {
			return nil, errorf(ErrorCodeGoalInvalid, "workflows[%d].spec must be valid JSON", i)
		}
		wf.SlotName = slot
		workflows[i] = wf
	}

	now := s.now()
	var parsedInputDeadline time.Time
	if raw := strings.TrimSpace(in.Deadline); raw != "" {
		parsed, derr := time.Parse(time.RFC3339, raw)
		if derr != nil {
			return nil, wrapError(ErrorCodeGoalInvalid, "deadline must be RFC3339", derr)
		}
		parsedInputDeadline = parsed.UTC()
		if !parsedInputDeadline.After(now) {
			return nil, errorf(ErrorCodeGoalInvalid, "deadline must be in the future")
		}
		if parsedInputDeadline.After(maxGoalDeadline(now)) {
			return nil, errorf(ErrorCodeGoalInvalid, "deadline must be at most 1 year ahead")
		}
	}
	effectiveDeadline := goal.DeadlineAt
	if !parsedInputDeadline.IsZero() {
		effectiveDeadline = parsedInputDeadline
	}
	if effectiveDeadline.IsZero() {
		return nil, errorf(ErrorCodeGoalInvalid, "goal plan requires an end date (deadline_at, at most 1 year ahead)")
	}
	if effectiveDeadline.After(maxGoalDeadline(now)) {
		return nil, errorf(ErrorCodeGoalInvalid, "goal deadline must be at most 1 year ahead")
	}

	seenWatchers := make(map[string]struct{}, len(in.Watchers))
	watchers := make([]WatcherSpec, len(in.Watchers))
	for i := range in.Watchers {
		w, werr := normalizeWatcherSpec(&in.Watchers[i], i, seenWatchers, now)
		if werr != nil {
			return nil, werr
		}
		watchers[i] = w
	}

	if len(workflows) > 0 && s.workflows == nil {
		return nil, errorf(ErrorCodeGoalInvalid, "workflow execution port is unavailable")
	}

	var maxBudgetMicros int64
	if in.MaxBudgetUSD != nil {
		parsed, uerr := usdToMicros(*in.MaxBudgetUSD)
		if uerr != nil {
			return nil, uerr
		}
		maxBudgetMicros = parsed
	} else {
		maxBudgetMicros = goal.BudgetMicros
	}

	rawProposed := &ProposedEnvelope{
		AllowedTools:      slices.Clone(in.AllowedTools),
		AllowedRecipients: slices.Clone(in.AllowedRecipients),
		AllowedDomains:    slices.Clone(in.AllowedDomains),
		MaxBudgetMicros:   maxBudgetMicros,
		MaxRuns:           in.MaxRuns,
		MaxStepsPerRun:    in.MaxStepsPerRun,
	}

	prelimEnv, err := CompileProposedEnvelope(&s.cfg, goal, rawProposed, nil, s.risk)
	if err != nil {
		return nil, err
	}
	prelimConstraint := &turn.ToolRestriction{
		AllowedRecipients: slices.Clone(prelimEnv.AllowedRecipients),
		AllowedDomains:    slices.Clone(prelimEnv.AllowedDomains),
		DenyDestructive:   true,
		DenyTrustGrant:    true,
	}
	if len(in.AllowedTools) > 0 {
		prelimConstraint.Allowed = slices.Clone(prelimEnv.AllowedTools)
	}

	validations := make([]WorkflowValidation, len(workflows))
	for i := range workflows {
		val, verr := s.workflows.ValidateGoalWorkflow(ctx, goal.AgentID, workflows[i].SpecJSON, prelimConstraint)
		if verr != nil {
			return nil, wrapError(ErrorCodeGoalInvalid, fmt.Sprintf("workflow %q validation failed", workflows[i].SlotName), verr)
		}
		validations[i] = val
	}

	planID, err := newID("gpl")
	if err != nil {
		return nil, err
	}

	var result *PlanGoalResult
	if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		curGoal, gerr := s.store.GetGoal(txCtx, goal.ID)
		if gerr != nil {
			return gerr
		}
		if IsTerminalStatus(curGoal.Status) {
			return errorf(ErrorCodeGoalConflict, "cannot plan a %s goal", curGoal.Status)
		}
		if !parsedInputDeadline.IsZero() {
			curGoal.DeadlineAt = parsedInputDeadline
		}
		if curGoal.DeadlineAt.IsZero() {
			return errorf(ErrorCodeGoalInvalid, "goal plan requires an end date (deadline_at, at most 1 year ahead)")
		}
		if curGoal.DeadlineAt.After(maxGoalDeadline(now)) {
			return errorf(ErrorCodeGoalInvalid, "goal deadline must be at most 1 year ahead")
		}
		if !now.Before(curGoal.DeadlineAt) {
			return errorf(ErrorCodeGoalConflict, "cannot plan goal %q past its deadline", curGoal.ID)
		}
		if in.RequireCAS && (curGoal.Status != in.ExpectStatus || curGoal.ActivePlanRevision != in.ExpectPlanRevision) {
			return errorf(ErrorCodeGoalConflict, "goal %q changed concurrently during planning", curGoal.ID)
		}
		expectStatus := curGoal.Status
		expectPlanRev := curGoal.ActivePlanRevision

		compiledEnv, cerr := CompileProposedEnvelope(&s.cfg, curGoal, &prelimEnv, validations, s.risk)
		if cerr != nil {
			return cerr
		}

		var activeEnv *Envelope
		if curGoal.ActiveEnvelopeID != "" {
			env, eerr := s.store.GetEnvelope(txCtx, curGoal.ActiveEnvelopeID)
			if eerr != nil {
				return eerr
			}
			activeEnv = env
		}
		existingRuns, rerr := s.store.ListGoalRuns(txCtx, curGoal.ID)
		if rerr != nil {
			return rerr
		}
		existingTriggers, terr := s.store.ListGoalTriggers(txCtx, curGoal.ID)
		if terr != nil {
			return terr
		}
		existingQuestions, qerr := s.store.ListQuestions(txCtx, curGoal.ID)
		if qerr != nil {
			return qerr
		}
		var prevPlan *Plan
		if curGoal.ActivePlanRevision > 0 {
			if p, perr := s.store.GetPlan(txCtx, curGoal.ID, curGoal.ActivePlanRevision); perr == nil {
				prevPlan = p
			}
		} else if latest, ok, lerr := s.store.LatestPlan(txCtx, curGoal.ID); lerr == nil && ok {
			prevPlan = latest
		}
		normSteps := normalizeAndClampSteps(in.Steps, prevPlan, existingRuns, existingTriggers, existingQuestions)

		tainted := curGoal.TaintedExternal || in.TaintedSource
		inside, expansionReasons := EvaluateEnvelopeExpansion(activeEnv, &compiledEnv, validations, len(existingRuns), tainted, s.risk, now)
		if prevPlan != nil {
			if cadenceReasons := EvaluateWatcherCadenceExpansion(prevPlan.Watchers, watchers); len(cadenceReasons) > 0 {
				inside = false
				expansionReasons = append(expansionReasons, cadenceReasons...)
			}
		}

		canAutoApprove := inside && activeEnv != nil && (curGoal.Status == StatusActive || curGoal.Status == StatusWatching)
		if inside && !canAutoApprove {
			expansionReasons = append(expansionReasons, "goal is "+curGoal.Status+" and requires owner approval or explicit resume")
		}

		rev, nerr := s.store.NextPlanRevision(txCtx, curGoal.ID)
		if nerr != nil {
			return nerr
		}
		digest := ComputePlanDigest(summary, normSteps, workflows, watchers, &compiledEnv)
		rendered := RenderPlan(curGoal, rev, summary, normSteps, workflows, watchers, &compiledEnv, expansionReasons)

		plan := &Plan{
			ID:               planID,
			GoalID:           curGoal.ID,
			Revision:         rev,
			Status:           PlanPendingApproval,
			Summary:          summary,
			Steps:            normSteps,
			Workflows:        workflows,
			Watchers:         watchers,
			ProposedEnvelope: compiledEnv,
			RenderedPlan:     rendered,
			PlanDigest:       digest,
			ExpansionReasons: expansionReasons,
			TaintedSource:    tainted,
			CreatedAt:        now,
			UpdatedAt:        now,
		}

		if canAutoApprove {
			if err := s.store.CreatePlanSupersedingPending(txCtx, plan, now); err != nil {
				return err
			}
			if err := s.store.ActivatePlan(txCtx, curGoal.ID, plan.Revision, now); err != nil {
				return err
			}
			plan.Status = PlanActive
			plan.ApprovedAt = now

			if err := s.replaceGoalTriggers(txCtx, curGoal.ID, now); err != nil {
				return err
			}

			curGoal.ActivePlanRevision = plan.Revision
			curGoal.TaintedExternal = curGoal.TaintedExternal || tainted
			curGoal.Summary = summary
			if len(workflows) > 0 {
				curGoal.Status = StatusActive
			} else {
				curGoal.Status = StatusWatching
			}
			curGoal.UpdatedAt = now
			if err := s.store.UpdateGoalCAS(txCtx, curGoal, expectStatus, expectPlanRev); err != nil {
				return err
			}
			if err := s.store.RecordEvent(txCtx, &GoalEvent{
				GoalID:    curGoal.ID,
				Kind:      EventAutoReplanned,
				Summary:   fmt.Sprintf("Auto-replanned revision %d within approved envelope", plan.Revision),
				Tainted:   tainted,
				CreatedAt: now,
			}); err != nil {
				return err
			}
			launched, armed, derr := s.dispatchPlanExecution(txCtx, curGoal, plan, activeEnv, now)
			if derr != nil {
				return derr
			}
			result = &PlanGoalResult{
				Goal:          curGoal,
				Plan:          plan,
				AutoApproved:  true,
				NeedsApproval: false,
				LaunchedRuns:  launched,
				ArmedWatchers: armed,
			}
			return nil
		}

		plan.ApprovalRequestedAt = now
		if err := s.store.CreatePlanSupersedingPending(txCtx, plan, now); err != nil {
			return err
		}
		if curGoal.Status == StatusDraft {
			curGoal.Status = StatusPendingApproval
		}
		curGoal.TaintedExternal = curGoal.TaintedExternal || tainted
		curGoal.UpdatedAt = now
		if err := s.store.UpdateGoalCAS(txCtx, curGoal, expectStatus, expectPlanRev); err != nil {
			return err
		}
		if err := s.store.RecordEvent(txCtx, &GoalEvent{
			GoalID:    curGoal.ID,
			Kind:      EventPlanned,
			Summary:   fmt.Sprintf("Plan revision %d created (%d workflow(s), %d watcher(s))", plan.Revision, len(workflows), len(watchers)),
			Tainted:   tainted,
			CreatedAt: now,
		}); err != nil {
			return err
		}
		if err := s.store.RecordEvent(txCtx, &GoalEvent{
			GoalID:    curGoal.ID,
			Kind:      EventApprovalRequested,
			Summary:   fmt.Sprintf("Plan revision %d awaits owner approval", plan.Revision),
			Tainted:   tainted,
			CreatedAt: now,
		}); err != nil {
			return err
		}
		result = &PlanGoalResult{
			Goal:          curGoal,
			Plan:          plan,
			AutoApproved:  false,
			NeedsApproval: true,
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return result, nil
}

type PreviewResult struct {
	Title  string
	Lines  []string
	Digest string
}

func (s *Service) PreviewApprove(ctx context.Context, caller *Caller, goalID string, revision int, digest string) (*PreviewResult, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	goal, plan, err := s.resolvePlanForApproval(ctx, goalID, revision, digest)
	if err != nil {
		return nil, err
	}
	now := s.now()
	if !goal.DeadlineAt.IsZero() && !now.Before(goal.DeadlineAt) {
		return nil, errorf(ErrorCodeGoalConflict, "cannot approve goal %q past its deadline", goal.ID)
	}
	compiledEnv, err := CompileProposedEnvelope(&s.cfg, goal, &plan.ProposedEnvelope, nil, s.risk)
	if err != nil {
		return nil, err
	}
	envDigest := ComputeEnvelopeDigest(&compiledEnv)
	tainted := plan.TaintedSource || goal.TaintedExternal
	lines := []string{
		fmt.Sprintf("Approve goal: %s (%s)", truncateRunes(goal.Title, 64), goal.ID),
		fmt.Sprintf("Plan rev: %d | Workflows: %d | Watchers: %d", plan.Revision, len(plan.Workflows), len(plan.Watchers)),
		fmt.Sprintf("Budget cap: %s | Max runs: %d | Max steps/run: %d", formatUSD(compiledEnv.MaxBudgetMicros), compiledEnv.MaxRuns, compiledEnv.MaxStepsPerRun),
		"Allowed tools: " + truncateRunes(joinOrNone(compiledEnv.AllowedTools), 180),
	}
	if len(compiledEnv.AllowedRecipients) > 0 {
		lines = append(lines, "Allowed recipients: "+truncateRunes(joinOrNone(compiledEnv.AllowedRecipients), 140))
	}
	if len(compiledEnv.AllowedDomains) > 0 {
		lines = append(lines, "Allowed domains: "+truncateRunes(joinOrNone(compiledEnv.AllowedDomains), 140))
	}
	if !compiledEnv.ExpiresAt.IsZero() {
		lines = append(lines, "Envelope expires: "+compiledEnv.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if tainted {
		lines = append(lines, "Source taint: untrusted external content influenced this plan")
	}
	lines = append(lines,
		"Plan digest: "+plan.PlanDigest[:min(16, len(plan.PlanDigest))],
		"Envelope digest: "+envDigest[:min(16, len(envDigest))],
	)
	lines = boundPreviewLines(lines, maxPreviewLinesBytes)
	stateDigest := statePreviewDigest(
		"approve",
		goal.ID,
		goal.Title,
		formatOptionalTime(goal.DeadlineAt),
		strconv.FormatInt(goal.BudgetMicros, 10),
		strconv.Itoa(plan.Revision),
		plan.PlanDigest,
		envDigest,
		strconv.FormatBool(tainted),
		strconv.FormatInt(goal.UpdatedAt.UTC().UnixNano(), 10),
	)
	return &PreviewResult{
		Title:  fmt.Sprintf("Approve goal %s plan revision %d", goal.ID, plan.Revision),
		Lines:  lines,
		Digest: stateDigest,
	}, nil
}

type ApproveGoalResult struct {
	GoalID         string `json:"goal_id"`
	Status         string `json:"status"`
	PlanRevision   int    `json:"plan_revision"`
	EnvelopeID     string `json:"envelope_id"`
	EnvelopeDigest string `json:"envelope_digest"`
	LaunchedRuns   int    `json:"launched_runs"`
	ArmedWatchers  int    `json:"armed_watchers"`
}

func (s *Service) ApproveGoal(ctx context.Context, caller *Caller, goalID string, revision int, digest string) (*ApproveGoalResult, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	now := s.now()
	envID, err := newID("genv")
	if err != nil {
		return nil, err
	}
	var result *ApproveGoalResult
	if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		goal, plan, rerr := s.resolvePlanForApproval(txCtx, goalID, revision, digest)
		if rerr != nil {
			return rerr
		}
		if !goal.DeadlineAt.IsZero() && !now.Before(goal.DeadlineAt) {
			return errorf(ErrorCodeGoalConflict, "cannot approve goal %q past its deadline", goal.ID)
		}
		expectStatus := goal.Status
		expectPlanRev := goal.ActivePlanRevision

		compiledEnv, cerr := CompileProposedEnvelope(&s.cfg, goal, &plan.ProposedEnvelope, nil, s.risk)
		if cerr != nil {
			return cerr
		}
		envDigest := ComputeEnvelopeDigest(&compiledEnv)
		envRev, nerr := s.store.NextEnvelopeRevision(txCtx, goal.ID)
		if nerr != nil {
			return nerr
		}
		envelope := &Envelope{
			ID:                envID,
			GoalID:            goal.ID,
			Revision:          envRev,
			AllowedTools:      compiledEnv.AllowedTools,
			AllowedRecipients: compiledEnv.AllowedRecipients,
			AllowedDomains:    compiledEnv.AllowedDomains,
			MaxBudgetMicros:   compiledEnv.MaxBudgetMicros,
			MaxRuns:           compiledEnv.MaxRuns,
			MaxStepsPerRun:    compiledEnv.MaxStepsPerRun,
			Digest:            envDigest,
			ApprovedBy:        principal.OwnerID,
			ApprovedAt:        now,
			ExpiresAt:         compiledEnv.ExpiresAt,
		}
		if s.budget != nil {
			if berr := s.budget.SetScopeCap(txCtx, ScopeKeyForGoal(goal.ID), envelope.MaxBudgetMicros); berr != nil {
				return wrapError(ErrorCodeStorageFailed, "configure goal scope budget cap", berr)
			}
		}
		if err := s.store.RevokeEnvelopesForGoal(txCtx, goal.ID, now); err != nil {
			return err
		}
		if err := s.store.SaveEnvelope(txCtx, envelope); err != nil {
			return err
		}
		if err := s.store.ActivatePlan(txCtx, goal.ID, plan.Revision, now); err != nil {
			return err
		}
		if err := s.replaceGoalTriggers(txCtx, goal.ID, now); err != nil {
			return err
		}
		nextStatus := StatusWatching
		if len(plan.Workflows) > 0 {
			nextStatus = StatusActive
		}
		goal.ActiveEnvelopeID = envelope.ID
		goal.ActivePlanRevision = plan.Revision
		goal.BudgetMicros = envelope.MaxBudgetMicros
		goal.Status = nextStatus
		goal.PauseReason = ""
		goal.Summary = plan.Summary
		goal.UpdatedAt = now
		if err := s.store.UpdateGoalCAS(txCtx, goal, expectStatus, expectPlanRev); err != nil {
			return err
		}
		if err := s.store.RecordEvent(txCtx, &GoalEvent{
			GoalID:    goal.ID,
			Kind:      EventApproved,
			Summary:   fmt.Sprintf("Owner approved plan revision %d with envelope %s", plan.Revision, envelope.ID),
			Tainted:   plan.TaintedSource || goal.TaintedExternal,
			CreatedAt: now,
		}); err != nil {
			return err
		}
		launched, armed, derr := s.dispatchPlanExecution(txCtx, goal, plan, envelope, now)
		if derr != nil {
			return derr
		}
		result = &ApproveGoalResult{
			GoalID:         goal.ID,
			Status:         goal.Status,
			PlanRevision:   plan.Revision,
			EnvelopeID:     envelope.ID,
			EnvelopeDigest: envelope.Digest,
			LaunchedRuns:   launched,
			ArmedWatchers:  armed,
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) resolvePlanForApproval(ctx context.Context, goalID string, revision int, digest string) (*Goal, *Plan, error) {
	id := strings.TrimSpace(goalID)
	if id == "" {
		return nil, nil, errorf(ErrorCodeInvalidArgument, "goal id is required")
	}
	goal, err := s.store.GetGoal(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if IsTerminalStatus(goal.Status) {
		return nil, nil, errorf(ErrorCodeGoalConflict, "cannot approve a %s goal", goal.Status)
	}
	var plan *Plan
	if revision > 0 {
		plan, err = s.store.GetPlan(ctx, goal.ID, revision)
		if err != nil {
			return nil, nil, err
		}
	} else {
		var ok bool
		plan, ok, err = s.store.PendingApprovalPlan(ctx, goal.ID)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			return nil, nil, errorf(ErrorCodePlanNotFound, "goal %q has no plan awaiting approval", goal.ID)
		}
	}
	if plan.Status != PlanPendingApproval {
		return nil, nil, errorf(ErrorCodeGoalConflict, "plan revision %d is %s, not pending_approval", plan.Revision, plan.Status)
	}
	wantDigest := strings.TrimSpace(digest)
	if wantDigest == "" {
		return nil, nil, errorf(ErrorCodeDigestMismatch, "plan digest is required to approve")
	}
	if wantDigest != plan.PlanDigest && !strings.HasPrefix(plan.PlanDigest, wantDigest) {
		return nil, nil, errorf(ErrorCodeDigestMismatch, "plan digest mismatch for goal %q revision %d", goal.ID, plan.Revision)
	}
	if len(wantDigest) < 12 {
		return nil, nil, errorf(ErrorCodeDigestMismatch, "plan digest must be at least 12 hex characters")
	}
	return goal, plan, nil
}

func (s *Service) dispatchPlanExecution(ctx context.Context, goal *Goal, plan *Plan, envelope *Envelope, now time.Time) (launched, armed int, err error) {
	restriction := envelope.ToToolRestriction()
	for i := range plan.Workflows {
		wf := &plan.Workflows[i]
		durableKey := fmt.Sprintf("goal:%s:rev:%d:slot:%s", goal.ID, plan.Revision, wf.SlotName)
		runID, defID := "", ""
		status := RunPending
		if s.workflows != nil {
			runID, defID, err = s.workflows.LaunchGoalWorkflow(ctx, &GoalWorkflowLaunch{
				GoalID:          goal.ID,
				PlanRevision:    plan.Revision,
				SlotName:        wf.SlotName,
				DurableKey:      durableKey,
				AgentID:         goal.AgentID,
				SessionID:       goal.OriginSessionID,
				Reply:           goal.Reply,
				Tainted:         goal.TaintedExternal || plan.TaintedSource,
				Objective:       cmp.Or(strings.TrimSpace(wf.Objective), goal.Intent),
				SpecJSON:        wf.SpecJSON,
				ToolConstraints: restriction,
			})
			if err != nil {
				return launched, armed, wrapError(ErrorCodeStorageFailed, fmt.Sprintf("launch goal workflow slot %q", wf.SlotName), err)
			}
			status = RunRunning
		}
		grID, idErr := newID("grn")
		if idErr != nil {
			return launched, armed, idErr
		}
		if err := s.store.UpsertGoalRun(ctx, &GoalRun{
			ID:            grID,
			GoalID:        goal.ID,
			PlanRevision:  plan.Revision,
			SlotName:      wf.SlotName,
			DurableKey:    durableKey,
			WorkflowRunID: runID,
			WorkflowDefID: defID,
			Status:        status,
			Tainted:       goal.TaintedExternal || plan.TaintedSource,
			CreatedAt:     now,
			UpdatedAt:     now,
		}); err != nil {
			return launched, armed, err
		}
		if err := s.store.RecordEvent(ctx, &GoalEvent{
			GoalID:    goal.ID,
			Kind:      EventRunStarted,
			Summary:   fmt.Sprintf("Started workflow slot %q (rev %d)", wf.SlotName, plan.Revision),
			Tainted:   goal.TaintedExternal || plan.TaintedSource,
			CreatedAt: now,
		}); err != nil {
			return launched, armed, err
		}
		launched++
	}

	if s.triggers != nil {
		for i := range plan.Watchers {
			w := &plan.Watchers[i]
			trigID, terr := s.triggers.ArmGoalTrigger(ctx, goal.ID, w)
			if terr != nil {
				return launched, armed, wrapError(ErrorCodeStorageFailed, fmt.Sprintf("arm goal watcher %q", w.Key), terr)
			}
			gtID, idErr := newID("gtr")
			if idErr != nil {
				return launched, armed, idErr
			}
			if err := s.store.SaveGoalTrigger(ctx, &GoalTrigger{
				ID:                 gtID,
				GoalID:             goal.ID,
				PlanRevision:       plan.Revision,
				WatcherKey:         w.Key,
				ProactiveTriggerID: trigID,
				State:              TriggerActive,
				CreatedAt:          now,
				UpdatedAt:          now,
			}); err != nil {
				return launched, armed, err
			}
			if err := s.store.RecordEvent(ctx, &GoalEvent{
				GoalID:    goal.ID,
				Kind:      EventTriggerArmed,
				Summary:   fmt.Sprintf("Armed watcher %q (%s)", w.Key, trigID),
				CreatedAt: now,
			}); err != nil {
				return launched, armed, err
			}
			armed++
		}
	}
	return launched, armed, nil
}

type EditGoalInput struct {
	GoalID         string
	Title          *string
	Intent         *string
	Deadline       *string
	ClearDeadline  bool
	BudgetUSD      *float64
	Constraints    []string
	HasConstraints bool
	ResourceKeys   []string
	HasResources   bool
	Dependencies   []string
	HasDeps        bool
	LeadTime       *time.Duration
	When           json.RawMessage
	HasWhen        bool
}

type EditGoalResult struct {
	Goal           *Goal `json:"goal"`
	NeedsApproval  bool  `json:"needs_approval"`
	BudgetNarrowed bool  `json:"budget_narrowed"`
}

func (s *Service) EditGoal(ctx context.Context, caller *Caller, in *EditGoalInput) (*EditGoalResult, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	if in == nil || strings.TrimSpace(in.GoalID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "goal id is required")
	}
	goalID := strings.TrimSpace(in.GoalID)
	now := s.now()

	var (
		titleVal    string
		hasTitle    bool
		intentVal   string
		hasIntent   bool
		deadlineSet bool
		nextDead    time.Time
		constraints []string
		resources   []string
		deps        []string
		budgetVal   int64
		hasBudget   bool
		leadSec     int64
		hasLead     bool
	)
	if in.Title != nil {
		trimmed := strings.TrimSpace(*in.Title)
		if trimmed == "" || utf8.RuneCountInString(trimmed) > maxTitleRunes {
			return nil, errorf(ErrorCodeGoalInvalid, "title must be 1..%d characters", maxTitleRunes)
		}
		titleVal = trimmed
		hasTitle = true
	}
	if in.Intent != nil {
		trimmed := strings.TrimSpace(*in.Intent)
		if trimmed == "" || utf8.RuneCountInString(trimmed) > maxIntentRunes {
			return nil, errorf(ErrorCodeGoalInvalid, "intent must be 1..%d characters", maxIntentRunes)
		}
		intentVal = trimmed
		hasIntent = true
	}
	if in.ClearDeadline {
		deadlineSet = true
	} else if in.Deadline != nil {
		raw := strings.TrimSpace(*in.Deadline)
		deadlineSet = true
		if raw != "" {
			parsed, perr := time.Parse(time.RFC3339, raw)
			if perr != nil {
				return nil, wrapError(ErrorCodeGoalInvalid, "deadline must be RFC3339", perr)
			}
			nextDead = parsed.UTC()
			if !nextDead.After(now) {
				return nil, errorf(ErrorCodeGoalInvalid, "deadline must be in the future")
			}
			if nextDead.After(maxGoalDeadline(now)) {
				return nil, errorf(ErrorCodeGoalInvalid, "deadline must be at most 1 year ahead")
			}
		}
	}
	var canonicalWhen string
	if in.HasWhen {
		cw, _, werr := wallclock.ValidateCheckCadenceJSON(string(in.When), now, time.UTC)
		if werr != nil {
			return nil, wrapError(ErrorCodeGoalInvalid, "invalid check cadence", werr)
		}
		canonicalWhen = cw
	}
	if in.LeadTime != nil {
		if *in.LeadTime < 0 {
			return nil, errorf(ErrorCodeGoalInvalid, "lead_time must not be negative")
		}
		leadSec = int64(*in.LeadTime / time.Second)
		hasLead = true
	}
	if in.HasConstraints {
		list, lerr := normalizeStringList(in.Constraints, "constraints")
		if lerr != nil {
			return nil, lerr
		}
		constraints = list
	}
	if in.HasResources {
		list, lerr := normalizeStringList(in.ResourceKeys, "resource_keys")
		if lerr != nil {
			return nil, lerr
		}
		resources = list
	}
	if in.HasDeps {
		list, derr := normalizeDependencies(in.Dependencies)
		if derr != nil {
			return nil, derr
		}
		deps = list
	}
	if in.BudgetUSD != nil {
		nextMicros, uerr := usdToMicros(*in.BudgetUSD)
		if uerr != nil {
			return nil, uerr
		}
		if nextMicros < minGoalBudgetMicros || nextMicros > s.cfg.MaxGoalBudgetMicros {
			return nil, errorf(ErrorCodeBudgetInvalid, "goal budget must be between %s and %s", formatUSD(minGoalBudgetMicros), formatUSD(s.cfg.MaxGoalBudgetMicros))
		}
		budgetVal = nextMicros
		hasBudget = true
	}

	var result *EditGoalResult
	if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		goal, err := s.store.GetGoal(txCtx, goalID)
		if err != nil {
			return err
		}
		if IsTerminalStatus(goal.Status) {
			return errorf(ErrorCodeGoalConflict, "cannot edit a %s goal", goal.Status)
		}
		expectStatus := goal.Status
		expectPlanRev := goal.ActivePlanRevision

		if hasTitle {
			goal.Title = titleVal
		}
		if hasIntent {
			goal.Intent = intentVal
		}
		if deadlineSet {
			if nextDead.IsZero() && goal.ActivePlanRevision > 0 {
				return errorf(ErrorCodeGoalInvalid, "cannot clear deadline on a planned goal")
			}
			if nextDead.IsZero() || nextDead.After(goal.DeadlineAt) {
				goal.DeadlineRiskAlertedAt = time.Time{}
			}
			goal.DeadlineAt = nextDead
		}
		if in.HasWhen {
			if goal.ActivePlanRevision > 0 {
				if err := s.store.UpdatePlanWatchersWhen(txCtx, goal.ID, goal.ActivePlanRevision, canonicalWhen, now); err != nil {
					return err
				}
			} else if latest, ok, lerr := s.store.LatestPlan(txCtx, goal.ID); lerr == nil && ok {
				if err := s.store.UpdatePlanWatchersWhen(txCtx, goal.ID, latest.Revision, canonicalWhen, now); err != nil {
					return err
				}
			}
			if s.triggers != nil {
				if err := s.triggers.UpdateGoalTriggersWhen(txCtx, goal.ID, canonicalWhen); err != nil {
					return wrapError(ErrorCodeStorageFailed, "update goal trigger cadence", err)
				}
			}
		}
		if hasLead {
			goal.LeadTimeSeconds = leadSec
		}
		if in.HasConstraints {
			goal.Constraints = constraints
		}
		if in.HasResources {
			goal.ResourceKeys = resources
		}
		if in.HasDeps {
			goal.RequiredDependencies = deps
		}

		needsApproval := false
		budgetNarrowed := false
		if hasBudget {
			var activeEnv *Envelope
			if goal.ActiveEnvelopeID != "" {
				env, eerr := s.store.GetEnvelope(txCtx, goal.ActiveEnvelopeID)
				if eerr != nil {
					return eerr
				}
				activeEnv = env
			}
			switch {
			case activeEnv != nil && budgetVal > activeEnv.MaxBudgetMicros:
				needsApproval = true
			case activeEnv != nil && budgetVal < activeEnv.MaxBudgetMicros:
				if _, err := s.store.NarrowActiveEnvelopeBudget(txCtx, goal.ID, activeEnv.ID, budgetVal, now); err != nil {
					return err
				}
				if s.budget != nil {
					if err := s.budget.SetScopeCap(txCtx, ScopeKeyForGoal(goal.ID), budgetVal); err != nil {
						return wrapError(ErrorCodeStorageFailed, "narrow goal scope budget cap", err)
					}
				}
				goal.BudgetMicros = budgetVal
				budgetNarrowed = true
			default:
				goal.BudgetMicros = budgetVal
			}
		}

		goal.UpdatedAt = now
		if err := s.store.UpdateGoalCAS(txCtx, goal, expectStatus, expectPlanRev); err != nil {
			return err
		}
		summary := "Goal updated"
		if budgetNarrowed {
			summary = "Goal updated and budget narrowed to " + formatUSD(goal.BudgetMicros)
		} else if needsApproval {
			summary = "Goal updated; requested budget increase requires plan approval"
		}
		if err := s.store.RecordEvent(txCtx, &GoalEvent{
			GoalID:    goal.ID,
			Kind:      EventEdited,
			Summary:   summary,
			CreatedAt: now,
		}); err != nil {
			return err
		}
		result = &EditGoalResult{Goal: goal, NeedsApproval: needsApproval, BudgetNarrowed: budgetNarrowed}
		return nil
	}); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) PauseGoal(ctx context.Context, caller *Caller, id, reason string) (*Goal, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	goalID := strings.TrimSpace(id)
	if goalID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "goal id is required")
	}
	now := s.now()
	pauseReason := cmp.Or(strings.TrimSpace(reason), "paused by owner")
	var updated *Goal
	if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		goal, err := s.store.GetGoal(txCtx, goalID)
		if err != nil {
			return err
		}
		if IsTerminalStatus(goal.Status) {
			return errorf(ErrorCodeGoalConflict, "cannot pause a %s goal", goal.Status)
		}
		switch goal.Status {
		case StatusPaused, StatusPausedBudget, StatusPausedDependency:
			return errorf(ErrorCodeGoalConflict, "goal %q is already %s", goal.ID, goal.Status)
		}
		expectStatus := goal.Status
		expectPlanRev := goal.ActivePlanRevision
		if s.triggers != nil {
			if err := s.triggers.PauseGoalTriggers(txCtx, goal.ID); err != nil {
				return wrapError(ErrorCodeStorageFailed, "pause goal triggers", err)
			}
		}
		if err := s.store.UpdateGoalTriggersState(txCtx, goal.ID, TriggerActive, TriggerPaused, now); err != nil {
			return err
		}
		goal.Status = StatusPaused
		goal.PauseReason = pauseReason
		goal.UpdatedAt = now
		if err := s.store.UpdateGoalCAS(txCtx, goal, expectStatus, expectPlanRev); err != nil {
			return err
		}
		if err := s.store.RecordEvent(txCtx, &GoalEvent{
			GoalID:    goal.ID,
			Kind:      EventPaused,
			Summary:   "Goal paused: " + pauseReason,
			CreatedAt: now,
		}); err != nil {
			return err
		}
		updated = goal
		return nil
	}); err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *Service) ResumeGoal(ctx context.Context, caller *Caller, id string) (*Goal, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	goalID := strings.TrimSpace(id)
	if goalID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "goal id is required")
	}
	now := s.now()
	var updated *Goal
	if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		goal, err := s.store.GetGoal(txCtx, goalID)
		if err != nil {
			return err
		}
		switch goal.Status {
		case StatusPaused, StatusPausedBudget, StatusPausedDependency:
		default:
			return errorf(ErrorCodeGoalConflict, "goal %q is %s and cannot be resumed", goal.ID, goal.Status)
		}
		expectStatus := goal.Status
		expectPlanRev := goal.ActivePlanRevision
		if !goal.DeadlineAt.IsZero() && !now.Before(goal.DeadlineAt) {
			return errorf(ErrorCodeGoalConflict, "cannot resume goal %q past its deadline", goal.ID)
		}
		if s.dependencies != nil && len(goal.RequiredDependencies) > 0 {
			for _, dep := range goal.RequiredDependencies {
				st, derr := s.dependencies.CheckDependency(txCtx, dep)
				if derr != nil || !st.Healthy {
					reason := st.Reason
					if reason == "" && derr != nil {
						reason = derr.Error()
					}
					return errorf(ErrorCodeGoalConflict, "required dependency %q is unhealthy: %s", dep, reason)
				}
			}
		}
		if s.budget != nil && (goal.Status == StatusPausedBudget || goal.ActiveEnvelopeID != "") {
			st, berr := s.budget.ScopeStatus(txCtx, ScopeKeyForGoal(goal.ID))
			if berr != nil {
				return wrapError(ErrorCodeStorageFailed, "verify goal scope budget before resume", berr)
			}
			if st != nil {
				if rem := st.RemainingMicros(); rem != nil && *rem <= 0 {
					return errorf(ErrorCodeGoalConflict, "goal %q scope budget is still exhausted; raise budget and approve a new plan first", goal.ID)
				}
			}
			if goal.Status == StatusPausedBudget {
				poolSt, perr := s.budget.PoolStatus(txCtx, usage.PoolProactive)
				if perr != nil {
					return wrapError(ErrorCodeStorageFailed, "verify proactive pool budget before resume", perr)
				}
				if poolSt != nil {
					if rem := poolSt.DayRemainingMicros(); rem != nil && *rem <= 0 {
						return errorf(ErrorCodeGoalConflict, "proactive daily budget pool is still exhausted")
					}
					if rem := poolSt.MonthRemainingMicros(); rem != nil && *rem <= 0 {
						return errorf(ErrorCodeGoalConflict, "proactive monthly budget pool is still exhausted")
					}
				}
			}
		}
		runs, err := s.store.ListGoalRuns(txCtx, goal.ID)
		if err != nil {
			return err
		}
		nextStatus := StatusWatching
		for i := range runs {
			if runs[i].Status == RunPending || runs[i].Status == RunRunning {
				nextStatus = StatusActive
				break
			}
		}
		if nextStatus == StatusWatching {
			if _, hasOpenQ, qerr := s.store.GetOpenQuestion(txCtx, goal.ID); qerr != nil {
				return qerr
			} else if hasOpenQ {
				nextStatus = StatusWaitingAnswer
			}
		}
		if goal.ActiveEnvelopeID == "" {
			nextStatus = StatusDraft
			_, ok, perr := s.store.PendingApprovalPlan(txCtx, goal.ID)
			if perr != nil {
				return perr
			}
			if ok {
				nextStatus = StatusPendingApproval
			}
		}
		if s.triggers != nil {
			if err := s.triggers.ResumeGoalTriggers(txCtx, goal.ID); err != nil {
				return wrapError(ErrorCodeStorageFailed, "resume goal triggers", err)
			}
		}
		if err := s.store.UpdateGoalTriggersState(txCtx, goal.ID, TriggerPaused, TriggerActive, now); err != nil {
			return err
		}
		goal.Status = nextStatus
		goal.PauseReason = ""
		goal.UpdatedAt = now
		if err := s.store.UpdateGoalCAS(txCtx, goal, expectStatus, expectPlanRev); err != nil {
			return err
		}
		if err := s.store.RecordEvent(txCtx, &GoalEvent{
			GoalID:    goal.ID,
			Kind:      EventResumed,
			Summary:   "Goal resumed (" + nextStatus + ")",
			CreatedAt: now,
		}); err != nil {
			return err
		}
		updated = goal
		return nil
	}); err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *Service) PreviewCancel(ctx context.Context, caller *Caller, id, reason string) (*PreviewResult, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	goalID := strings.TrimSpace(id)
	if goalID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "goal id is required")
	}
	goal, err := s.store.GetGoal(ctx, goalID)
	if err != nil {
		return nil, err
	}
	if IsTerminalStatus(goal.Status) {
		return nil, errorf(ErrorCodeGoalConflict, "goal %q is already %s", goal.ID, goal.Status)
	}
	runs, err := s.store.ListGoalRuns(ctx, goal.ID)
	if err != nil {
		return nil, err
	}
	var activeRunIDs []string
	for i := range runs {
		if runs[i].Status == RunPending || runs[i].Status == RunRunning {
			activeRunIDs = append(activeRunIDs, runs[i].ID)
		}
	}
	slices.Sort(activeRunIDs)
	triggers, err := s.store.ListGoalTriggers(ctx, goal.ID)
	if err != nil {
		return nil, err
	}
	activeTriggers := 0
	for i := range triggers {
		if triggers[i].State == TriggerActive || triggers[i].State == TriggerPaused {
			activeTriggers++
		}
	}
	trimmedReason := strings.TrimSpace(reason)
	lines := []string{
		fmt.Sprintf("Cancel goal: %s (%s)", truncateRunes(goal.Title, 64), goal.ID),
		fmt.Sprintf("Current status: %s | Active runs to cancel: %d | Watchers to delete: %d", goal.Status, len(activeRunIDs), activeTriggers),
		"Effect: revokes approval envelope and disables goal budget cap",
	}
	if trimmedReason != "" {
		lines = append(lines, "Reason: "+truncateRunes(trimmedReason, 140))
	}
	lines = boundPreviewLines(lines, maxPreviewLinesBytes)
	digest := statePreviewDigest(
		"cancel",
		goal.ID,
		goal.Status,
		goal.ActiveEnvelopeID,
		strings.Join(activeRunIDs, ","),
		strconv.Itoa(activeTriggers),
		trimmedReason,
	)
	return &PreviewResult{
		Title:  "Cancel goal " + goal.ID,
		Lines:  lines,
		Digest: digest,
	}, nil
}

func (s *Service) CancelGoal(ctx context.Context, caller *Caller, id, reason string) (*Goal, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	goalID := strings.TrimSpace(id)
	if goalID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "goal id is required")
	}
	goal, err := s.store.GetGoal(ctx, goalID)
	if err != nil {
		return nil, err
	}
	if IsTerminalStatus(goal.Status) {
		return nil, errorf(ErrorCodeGoalConflict, "goal %q is already %s", goal.ID, goal.Status)
	}
	return s.TerminateGoal(ctx, goal.ID, StatusCancelled, cmp.Or(strings.TrimSpace(reason), "cancelled by owner"))
}

func (s *Service) TerminateGoal(ctx context.Context, id, terminalStatus, reason string) (*Goal, error) {
	goalID := strings.TrimSpace(id)
	if goalID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "goal id is required")
	}
	now := s.now()
	eventKind := EventCancelled
	switch terminalStatus {
	case StatusExpired:
		eventKind = EventExpired
	case StatusFailed:
		eventKind = EventFailed
	case StatusCompleted:
		eventKind = EventCompleted
	}
	var updated *Goal
	if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		goal, err := s.store.GetGoal(txCtx, goalID)
		if err != nil {
			return err
		}
		if IsTerminalStatus(goal.Status) {
			updated = goal
			return nil
		}
		expectStatus := goal.Status
		expectPlanRev := goal.ActivePlanRevision

		runs, err := s.store.ListGoalRuns(txCtx, goal.ID)
		if err != nil {
			return err
		}
		var workflowRunIDs []string
		for i := range runs {
			if runs[i].Status == RunPending || runs[i].Status == RunRunning {
				if runs[i].WorkflowRunID != "" {
					workflowRunIDs = append(workflowRunIDs, runs[i].WorkflowRunID)
				}
				if err := s.store.UpdateGoalRunStatus(txCtx, runs[i].ID, RunCancelled, "", "", runs[i].Tainted, now); err != nil {
					return err
				}
			}
		}
		if s.triggers != nil {
			if derr := s.triggers.DeleteGoalTriggers(txCtx, goal.ID); derr != nil {
				return wrapError(ErrorCodeStorageFailed, "delete goal triggers", derr)
			}
		}
		if s.budget != nil {
			if berr := s.budget.DisableScopeCap(txCtx, ScopeKeyForGoal(goal.ID)); berr != nil {
				return wrapError(ErrorCodeStorageFailed, "disable goal scope cap", berr)
			}
		}
		if err := s.store.UpdateGoalTriggersState(txCtx, goal.ID, "", TriggerDeleted, now); err != nil {
			return err
		}
		if err := s.store.RevokeEnvelopesForGoal(txCtx, goal.ID, now); err != nil {
			return err
		}
		if err := s.store.CancelOpenPlans(txCtx, goal.ID, now); err != nil {
			return err
		}
		if err := s.store.CloseOpenQuestions(txCtx, goal.ID); err != nil {
			return err
		}
		goal.Status = terminalStatus
		goal.ActiveEnvelopeID = ""
		if terminalStatus == StatusCompleted {
			goal.PauseReason = ""
		} else {
			goal.PauseReason = reason
		}
		goal.UpdatedAt = now
		goal.CompletedAt = now
		if err := s.store.UpdateGoalCAS(txCtx, goal, expectStatus, expectPlanRev); err != nil {
			return err
		}
		if err := s.store.RecordEvent(txCtx, &GoalEvent{
			GoalID:    goal.ID,
			Kind:      eventKind,
			Summary:   fmt.Sprintf("Goal %s: %s", terminalStatus, reason),
			CreatedAt: now,
		}); err != nil {
			return err
		}
		if s.workflows != nil && len(workflowRunIDs) > 0 {
			cancelCtx := sqlite.WithoutTx(txCtx)
			gid := goal.ID
			sqlite.AfterCommit(txCtx, s.store.DB(), func() {
				for _, wfRunID := range workflowRunIDs {
					if cerr := s.workflows.CancelWorkflowRun(cancelCtx, wfRunID); cerr != nil {
						s.logger.WarnContext(cancelCtx, "cancel goal workflow run failed", "component", "goals", "goal_id", gid, "workflow_run_id", wfRunID, "error", cerr)
					}
				}
			})
		}
		updated = goal
		return nil
	}); err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *Service) CheckGoal(ctx context.Context, caller *Caller, goalID string, deterministicOnly bool) (*CheckOutcome, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	if checker := s.currentChecker(); checker != nil {
		return checker.RunCheck(ctx, strings.TrimSpace(goalID), deterministicOnly)
	}
	id := strings.TrimSpace(goalID)
	if id != "" {
		if _, err := s.store.GetGoal(ctx, id); err != nil {
			return nil, err
		}
		return &CheckOutcome{GoalID: id, CheckedGoals: 1}, nil
	}
	nonTerminal, err := s.store.ListNonTerminalGoals(ctx, principal.OwnerID)
	if err != nil {
		return nil, err
	}
	return &CheckOutcome{CheckedGoals: len(nonTerminal)}, nil
}

type AnswerGoalQuestionResult struct {
	GoalID     string    `json:"goal_id"`
	QuestionID string    `json:"question_id"`
	Status     string    `json:"status"`
	AnsweredAt time.Time `json:"answered_at"`
}

func (s *Service) AnswerGoalQuestion(ctx context.Context, caller *Caller, goalID, questionID, answer string, callerTainted bool) (*AnswerGoalQuestionResult, error) {
	if err := requireOwner(caller); err != nil {
		return nil, err
	}
	if callerTainted {
		return nil, errorf(ErrorCodeGoalForbidden, "outside content cannot answer a goal question")
	}
	gid := strings.TrimSpace(goalID)
	qid := strings.TrimSpace(questionID)
	ans := strings.TrimSpace(answer)
	if gid == "" || qid == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "goal_id and question_id are required")
	}
	if ans == "" || utf8.RuneCountInString(ans) > maxAnswerRunes {
		return nil, errorf(ErrorCodeGoalInvalid, "answer must be 1..%d characters", maxAnswerRunes)
	}
	now := s.now()
	var result *AnswerGoalQuestionResult
	if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		goal, err := s.store.GetGoal(txCtx, gid)
		if err != nil {
			return err
		}
		if IsTerminalStatus(goal.Status) {
			return errorf(ErrorCodeGoalConflict, "cannot answer question on %s goal", goal.Status)
		}
		answered, err := s.store.AnswerQuestionCAS(txCtx, gid, qid, ans, now)
		if err != nil {
			return err
		}
		nextStatus := goal.Status
		if goal.Status == StatusWaitingAnswer {
			runs, rerr := s.store.ListGoalRuns(txCtx, gid)
			if rerr != nil {
				return rerr
			}
			nextStatus = StatusWatching
			for i := range runs {
				if runs[i].Status == RunPending || runs[i].Status == RunRunning {
					nextStatus = StatusActive
					break
				}
			}
			expectStatus := goal.Status
			expectRev := goal.ActivePlanRevision
			goal.Status = nextStatus
			goal.UpdatedAt = now
			if err := s.store.UpdateGoalCAS(txCtx, goal, expectStatus, expectRev); err != nil {
				return err
			}
		}
		if err := s.store.RecordEvent(txCtx, &GoalEvent{
			GoalID:    gid,
			Kind:      EventQuestionAnswered,
			Summary:   "Owner answered question: " + truncateRunes(auratools.EscapeDisplayText(ans), 160),
			CreatedAt: now,
		}); err != nil {
			return err
		}
		if answered.StepID != "" && goal.ActivePlanRevision > 0 {
			if plan, perr := s.store.GetPlan(txCtx, gid, goal.ActivePlanRevision); perr == nil && len(plan.Steps) > 0 {
				changed := false
				for i := range plan.Steps {
					if plan.Steps[i].ID == answered.StepID && plan.Steps[i].State != StepStateDone {
						plan.Steps[i].State = StepStateDone
						plan.Steps[i].Result = truncateRunes(ans, maxStepResultRunes)
						changed = true
					}
				}
				if changed {
					if err := s.store.UpdatePlanSteps(txCtx, gid, goal.ActivePlanRevision, plan.Steps, now); err != nil {
						return err
					}
					if err := s.store.RecordEvent(txCtx, &GoalEvent{
						GoalID:    gid,
						Kind:      EventCheckStepDone,
						Summary:   fmt.Sprintf("Step %s completed via owner answer", answered.StepID),
						CreatedAt: now,
					}); err != nil {
						return err
					}
				}
			}
		}
		result = &AnswerGoalQuestionResult{
			GoalID:     gid,
			QuestionID: answered.ID,
			Status:     nextStatus,
			AnsweredAt: answered.AnsweredAt,
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if checker := s.currentChecker(); checker != nil {
		checkCtx := sqlite.WithoutTx(ctx)
		sqlite.AfterCommit(ctx, s.store.DB(), func() {
			_, _ = checker.RunCheck(checkCtx, gid, false)
		})
	}
	return result, nil
}

func (s *Service) ListSnapshots(ctx context.Context, ownerID string) ([]GoalSnapshot, error) {
	if strings.TrimSpace(ownerID) != principal.OwnerID {
		return nil, errorf(ErrorCodeGoalForbidden, "goal snapshots are owner-only")
	}
	nonTerminal, err := s.store.ListNonTerminalGoals(ctx, principal.OwnerID)
	if err != nil {
		return nil, err
	}
	out := make([]GoalSnapshot, 0, len(nonTerminal))
	for i := range nonTerminal {
		g := &nonTerminal[i]
		snap := GoalSnapshot{
			ID:                 g.ID,
			Title:              g.Title,
			Status:             g.Status,
			Summary:            g.Summary,
			PauseReason:        g.PauseReason,
			DeadlineAt:         g.DeadlineAt,
			BudgetMicros:       g.BudgetMicros,
			ActivePlanRevision: g.ActivePlanRevision,
			TaintedExternal:    g.TaintedExternal,
			UpdatedAt:          g.UpdatedAt,
		}
		if s.budget != nil {
			st, berr := s.budget.ScopeStatus(ctx, ScopeKeyForGoal(g.ID))
			if berr != nil {
				return nil, wrapError(ErrorCodeStorageFailed, "load goal scope budget status", berr)
			}
			if st != nil {
				snap.BudgetUsedMicros = st.UsedMicros()
			}
		}
		pending, ok, perr := s.store.PendingApprovalPlan(ctx, g.ID)
		if perr != nil {
			return nil, perr
		}
		if ok {
			snap.PendingApprovalRev = pending.Revision
			snap.PendingPlanDigest = pending.PlanDigest
		}
		runs, rerr := s.store.ListGoalRuns(ctx, g.ID)
		if rerr != nil {
			return nil, rerr
		}
		for j := range runs {
			switch runs[j].Status {
			case RunPending, RunRunning:
				snap.RunningWorkflows++
			case RunSucceeded:
				snap.CompletedWorkflows++
			}
		}
		triggers, terr := s.store.ListGoalTriggers(ctx, g.ID)
		if terr != nil {
			return nil, terr
		}
		for j := range triggers {
			if triggers[j].State == TriggerActive {
				snap.ActiveWatchers++
			}
		}
		out = append(out, snap)
	}
	return out, nil
}

func (s *Service) replaceGoalTriggers(ctx context.Context, goalID string, now time.Time) error {
	if s.triggers != nil {
		if err := s.triggers.DeleteGoalTriggers(ctx, goalID); err != nil {
			return wrapError(ErrorCodeStorageFailed, "delete previous goal triggers", err)
		}
	}
	return s.store.UpdateGoalTriggersState(ctx, goalID, "", TriggerDeleted, now)
}

func normalizeAndClampSteps(inSteps []PlanStep, prevPlan *Plan, runs []GoalRun, triggers []GoalTrigger, questions []GoalQuestion) []PlanStep {
	prevDone := make(map[string]PlanStep)
	if prevPlan != nil {
		for i := range prevPlan.Steps {
			st := prevPlan.Steps[i]
			if st.State == StepStateDone && st.ID != "" {
				prevDone[st.ID+"\x00"+strings.TrimSpace(st.Title)] = st
			}
		}
	}
	out := make([]PlanStep, 0, len(inSteps))
	seenIDs := make(map[string]bool, len(inSteps))
	for i := range inSteps {
		st := inSteps[i]
		st.Title = strings.TrimSpace(st.Title)
		st.Details = strings.TrimSpace(st.Details)
		st.Slot = strings.TrimSpace(st.Slot)
		st.ID = strings.TrimSpace(st.ID)
		if st.ID == "" || seenIDs[st.ID] {
			st.ID = fmt.Sprintf("step_%d", i+1)
			for seenIDs[st.ID] {
				st.ID += "_x"
			}
		}
		seenIDs[st.ID] = true
		st.Result = truncateRunes(strings.TrimSpace(st.Result), maxStepResultRunes)
		switch st.State {
		case StepStateWaiting, StepStateActive, StepStateDone, StepStateSkipped:
		default:
			st.State = StepStateWaiting
		}
		if prev, ok := prevDone[st.ID+"\x00"+st.Title]; ok {
			st.State = StepStateDone
			if st.Result == "" {
				st.Result = prev.Result
			}
		} else if st.State == StepStateDone {
			if !hasDoneEvidence(&st, runs, triggers, questions, "") {
				if hasActiveWork(&st, runs, triggers, questions) {
					st.State = StepStateActive
				} else {
					st.State = StepStateWaiting
				}
			}
		}
		out = append(out, st)
	}
	return out
}

func hasDoneEvidence(st *PlanStep, runs []GoalRun, triggers []GoalTrigger, questions []GoalQuestion, firedTriggerID string) bool {
	if st == nil {
		return false
	}
	if st.Slot != "" {
		for i := range runs {
			if runs[i].SlotName == st.Slot && runs[i].Status == RunSucceeded {
				return true
			}
		}
		for i := range triggers {
			if triggers[i].WatcherKey == st.Slot && (triggers[i].State == TriggerFired || (firedTriggerID != "" && triggers[i].ProactiveTriggerID == firedTriggerID)) {
				return true
			}
		}
	}
	if st.ID != "" {
		for i := range questions {
			if questions[i].StepID == st.ID && questions[i].State == QuestionAnswered {
				return true
			}
		}
	}
	return false
}

func hasActiveWork(st *PlanStep, runs []GoalRun, triggers []GoalTrigger, questions []GoalQuestion) bool {
	if st == nil {
		return false
	}
	if st.Slot != "" {
		for i := range runs {
			if runs[i].SlotName == st.Slot && (runs[i].Status == RunPending || runs[i].Status == RunRunning) {
				return true
			}
		}
		for i := range triggers {
			if triggers[i].WatcherKey == st.Slot && triggers[i].State == TriggerActive {
				return true
			}
		}
	}
	if st.ID != "" {
		for i := range questions {
			if questions[i].StepID == st.ID && questions[i].State == QuestionOpen {
				return true
			}
		}
	}
	return false
}

func normalizeWatcherSpec(raw *WatcherSpec, idx int, seen map[string]struct{}, now time.Time) (WatcherSpec, error) {
	w := *raw
	key := strings.TrimSpace(w.Key)
	if key == "" {
		return WatcherSpec{}, errorf(ErrorCodeGoalInvalid, "watchers[%d].key is required", idx)
	}
	if _, dup := seen[key]; dup {
		return WatcherSpec{}, errorf(ErrorCodeGoalInvalid, "duplicate watcher key %q", key)
	}
	seen[key] = struct{}{}
	w.Key = key
	w.Name = cmp.Or(strings.TrimSpace(w.Name), key)
	w.Kind = cmp.Or(strings.TrimSpace(w.Kind), "conditional")
	switch w.Kind {
	case "conditional", "one_off", "recurring":
	default:
		return WatcherSpec{}, errorf(ErrorCodeGoalInvalid, "watchers[%d].kind %q must be conditional, one_off, or recurring", idx, w.Kind)
	}
	w.Source = strings.TrimSpace(w.Source)
	if w.Source == "" {
		return WatcherSpec{}, errorf(ErrorCodeGoalInvalid, "watchers[%d].source is required", idx)
	}
	w.Priority = cmp.Or(strings.TrimSpace(w.Priority), "info")
	switch w.Priority {
	case "info", "warning", "urgent":
	default:
		return WatcherSpec{}, errorf(ErrorCodeGoalInvalid, "watchers[%d].priority %q must be info, warning, or urgent", idx, w.Priority)
	}
	if w.CooldownSeconds < 0 {
		return WatcherSpec{}, errorf(ErrorCodeGoalInvalid, "watchers[%d].cooldown_seconds must not be negative", idx)
	}
	w.ScheduleExpr = strings.TrimSpace(w.ScheduleExpr)
	w.FireAt = strings.TrimSpace(w.FireAt)
	w.ExpiresAt = strings.TrimSpace(w.ExpiresAt)
	hasWhen := len(w.When) > 0 && strings.TrimSpace(string(w.When)) != "" && strings.TrimSpace(string(w.When)) != "null"
	if hasWhen {
		canonical, _, werr := wallclock.ValidateCheckCadenceJSON(string(w.When), now, time.UTC)
		if werr != nil {
			return WatcherSpec{}, wrapError(ErrorCodeGoalInvalid, fmt.Sprintf("watchers[%d].when is invalid", idx), werr)
		}
		w.When = json.RawMessage(canonical)
	}
	if w.Kind == "recurring" && w.ScheduleExpr == "" && !hasWhen {
		return WatcherSpec{}, errorf(ErrorCodeGoalInvalid, "watchers[%d] requires when or schedule_expr for recurring watchers", idx)
	}
	if w.Kind == "one_off" && w.FireAt == "" && !hasWhen {
		return WatcherSpec{}, errorf(ErrorCodeGoalInvalid, "watchers[%d].fire_at or when is required for one_off watchers", idx)
	}
	if w.FireAt != "" {
		if _, err := time.Parse(time.RFC3339, w.FireAt); err != nil {
			return WatcherSpec{}, wrapError(ErrorCodeGoalInvalid, fmt.Sprintf("watchers[%d].fire_at must be RFC3339", idx), err)
		}
	}
	if w.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339, w.ExpiresAt); err != nil {
			return WatcherSpec{}, wrapError(ErrorCodeGoalInvalid, fmt.Sprintf("watchers[%d].expires_at must be RFC3339", idx), err)
		}
	}
	if len(w.ConditionJSON) == 0 {
		w.ConditionJSON = json.RawMessage(`{}`)
	} else if !json.Valid(w.ConditionJSON) {
		return WatcherSpec{}, errorf(ErrorCodeGoalInvalid, "watchers[%d].condition must be valid JSON", idx)
	}
	return w, nil
}

func statePreviewDigest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 1 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-1]) + "…"
}

func boundPreviewLines(lines []string, limit int) []string {
	total := 0
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		cost := len(line) + 1
		if total+cost > limit {
			rem := limit - total - 4
			if rem > 16 {
				out = append(out, truncateBytes(line, rem))
			}
			break
		}
		out = append(out, line)
		total += cost
	}
	return out
}

func truncateBytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := 0
	for idx := range s {
		if idx > maxBytes-3 {
			break
		}
		cut = idx
	}
	if cut == 0 {
		return ""
	}
	return s[:cut] + "…"
}
