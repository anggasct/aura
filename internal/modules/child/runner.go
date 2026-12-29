package child

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	aurausage "github.com/anggasct/aura/internal/platform/usage"
)

type SessionStore interface {
	Get(ctx context.Context, id string) (turn.Session, error)
	Create(ctx context.Context, session *turn.Session) error
}

type EventStore interface {
	UpsertEvent(ctx context.Context, event *turn.Event) (sequence uint64, existed bool, err error)
}

type PersonaKnowledge interface {
	Knowledge(agentID string, class principal.Class) []string
}

type personaDelegationInfo interface {
	Name(agentID string) string
	ExplicitlyDelegatesTo(parentAgentID, targetAgentID string) bool
}

type TurnRunner interface {
	Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error]
}

type txRunner interface {
	RunInTx(ctx context.Context, fn func(context.Context) error) error
}

type RegistryOption func(*StoreRegistry)

func WithConfig(cfg *Config) RegistryOption {
	return func(r *StoreRegistry) {
		if cfg != nil {
			copied := *cfg
			r.cfg = &copied
		}
	}
}

type StoreRegistry struct {
	store    Store
	sessions SessionStore
	cfg      *Config
}

func NewStoreRegistry(store Store, sessions SessionStore, opts ...RegistryOption) (*StoreRegistry, error) {
	if store == nil {
		return nil, errNilArgument("store")
	}
	if sessions == nil {
		return nil, errNilArgument("sessions")
	}
	reg := &StoreRegistry{store: store, sessions: sessions, cfg: Default()}
	for _, opt := range opts {
		if opt != nil {
			opt(reg)
		}
	}
	return reg, nil
}

func (r *StoreRegistry) limits() *Config {
	if r != nil && r.cfg != nil {
		return r.cfg
	}
	return Default()
}

func (r *StoreRegistry) Spawn(ctx context.Context, spec *Spec, now time.Time) (Spawn, bool, error) {
	if r == nil || r.store == nil {
		return Spawn{}, false, errNilArgument("store")
	}
	if r.sessions == nil {
		return Spawn{}, false, errNilArgument("sessions")
	}
	if spec == nil {
		return Spawn{}, false, errNilArgument("spec")
	}
	grants, err := json.Marshal(spec.RequestedGrants)
	if err != nil {
		return Spawn{}, false, fmt.Errorf("child: encode grants: %w", err)
	}
	budget, err := json.Marshal(spec.Budget)
	if err != nil {
		return Spawn{}, false, fmt.Errorf("child: encode budget: %w", err)
	}
	var out Spawn
	var created bool
	spawnInCtx := func(opCtx context.Context) error {
		existing, found, err := r.store.GetRunByInvocation(opCtx, spec.ParentInvocation, spec.IdempotencyKey)
		if err != nil {
			return err
		}
		if found {
			if existing.ContextDigest != spec.ContextDigest {
				return fmt.Errorf("child: invocation conflicts with an existing child: %w", conflictSentinel())
			}
			out = spawnFromRun(&existing)
			created = false
			return nil
		}
		limits := r.limits()
		maxDepth := limits.MaxDepth
		if maxDepth <= 0 {
			maxDepth = maxDepthAllowed
		}
		parentDepth, err := r.store.Depth(opCtx, spec.ParentSessionID)
		if err != nil {
			return err
		}
		if parentDepth+1 > maxDepth {
			return Errorf(ErrorCodeChildDepthExceeded, "child depth exceeds the maximum of one")
		}
		if limits.MaxActivePerParent > 0 {
			parentActive, err := r.store.ActiveCountForParent(opCtx, spec.ParentSessionID)
			if err != nil {
				return err
			}
			if parentActive >= limits.MaxActivePerParent {
				return Errorf(ErrorCodeRuntimeOverloaded, "parent has reached the active child limit")
			}
		}
		if limits.MaxActiveGlobal > 0 {
			globalActive, err := r.store.ActiveCountGlobal(opCtx)
			if err != nil {
				return err
			}
			if globalActive >= limits.MaxActiveGlobal {
				return Errorf(ErrorCodeRuntimeOverloaded, "global active child limit has been reached")
			}
		}
		parent, err := r.sessions.Get(opCtx, spec.ParentSessionID)
		if err != nil {
			return err
		}
		agentID := cmp.Or(strings.TrimSpace(spec.AgentID), parent.AgentID)
		if _, getErr := r.sessions.Get(opCtx, spec.ChildSessionID); getErr != nil {
			if !errors.Is(getErr, sql.ErrNoRows) {
				return getErr
			}
			sessionMeta := []byte(`{}`)
			if spec.Private {
				sessionMeta = []byte(`{"private":true}`)
			}
			if createErr := r.sessions.Create(opCtx, &turn.Session{
				ID: spec.ChildSessionID, OwnerID: spec.OwnerID, AgentID: agentID,
				CreatedAt: now, UpdatedAt: now, Metadata: sessionMeta,
			}); createErr != nil {
				return createErr
			}
		}
		parentAgentID := cmp.Or(strings.TrimSpace(spec.ParentAgentID), parent.AgentID)
		taskSummary := strings.TrimSpace(spec.TaskSummary)
		if taskSummary == "" {
			taskSummary = SummarizeTask(spec.Task, nil)
		}
		deadline := now.Add(spec.Budget.Timeout)
		run := &Run{
			ID: spec.ID, IdempotencyKey: spec.IdempotencyKey,
			ParentSessionID: spec.ParentSessionID, ParentTurnID: spec.ParentTurnID,
			ParentInvocation: spec.ParentInvocation, ChildSessionID: spec.ChildSessionID,
			DurableKey: DurableChildGenKey(spec.ID, 1), ContextDigest: spec.ContextDigest,
			GrantsJSON: string(grants), BudgetJSON: string(budget),
			State: StatusQueued, Deadline: deadline, CreatedAt: now, UpdatedAt: now,
			Background: spec.Background, SuppressCompletionWakeup: spec.SuppressCompletionWakeup, AgentID: agentID,
			ParentOrigin: spec.ParentOrigin, ParentReplyContextJSON: spec.ParentReplyContextJSON,
			ParentWakeupDepth: spec.ParentWakeupDepth,
			ParentTainted:     spec.ParentTainted, ParentTaintSource: spec.ParentTaintSource,
			Generation: 1, TaskSummary: taskSummary, ParentAgentID: parentAgentID,
			WorkspaceRoot: spec.WorkspaceRoot, WorktreeBranch: spec.WorktreeBranch,
			WorktreeRepo: spec.WorktreeRepo, WorktreeBaseCommit: spec.WorktreeBaseCommit,
			Private: spec.Private, GroupBound: spec.GroupBound,
		}
		if err := r.store.InsertRun(opCtx, run); err != nil {
			if fault.HasCode(err, ErrorCodeChildConflict) {
				existing, found, readErr := r.store.GetRunByInvocation(opCtx, spec.ParentInvocation, spec.IdempotencyKey)
				if readErr != nil {
					return readErr
				}
				if found && existing.ContextDigest == spec.ContextDigest {
					out = spawnFromRun(&existing)
					created = false
					return nil
				}
				return fmt.Errorf("child: run conflicts under concurrency: %w", conflictSentinel())
			}
			return err
		}
		out = Spawn{
			ID: run.ID, SessionID: run.ChildSessionID, AgentID: agentID, State: run.State, Generation: 1,
			Grants: spec.RequestedGrants, DurableKey: run.DurableKey,
			ContextDigest: run.ContextDigest, Deadline: deadline, CreatedAt: now,
			ParentSessionID: run.ParentSessionID, ParentTurnID: run.ParentTurnID,
			ParentInvocation: run.ParentInvocation, OwnerID: spec.OwnerID,
			Background: run.Background, WorkspaceRoot: run.WorkspaceRoot,
			WorktreeBranch: run.WorktreeBranch, WorktreeRepo: run.WorktreeRepo,
			WorktreeBaseCommit: run.WorktreeBaseCommit,
			Private:            run.Private, GroupBound: run.GroupBound,
		}
		created = true
		return nil
	}
	if runner, ok := r.store.(txRunner); ok {
		if err := runner.RunInTx(ctx, spawnInCtx); err != nil {
			return Spawn{}, false, err
		}
		return out, created, nil
	}
	if err := spawnInCtx(ctx); err != nil {
		return Spawn{}, false, err
	}
	return out, created, nil
}

func (r *StoreRegistry) Get(ctx context.Context, id string) (Spawn, bool, error) {
	if r == nil || r.store == nil {
		return Spawn{}, false, errNilArgument("store")
	}
	run, found, err := r.store.GetRun(ctx, id)
	if err != nil || !found {
		return Spawn{}, found, err
	}
	return spawnFromRun(&run), true, nil
}

func (r *StoreRegistry) Depth(ctx context.Context, sessionID string) (int, error) {
	if r == nil || r.store == nil {
		return 0, errNilArgument("store")
	}
	return r.store.Depth(ctx, sessionID)
}

func (r *StoreRegistry) RunState(ctx context.Context, id string) (string, error) {
	if r == nil || r.store == nil {
		return "", errNilArgument("store")
	}
	run, found, err := r.store.GetRun(ctx, id)
	if err != nil {
		return "", err
	}
	if !found {
		return "", Errorf(ErrorCodeChildNotFound, "child is not found")
	}
	return run.State, nil
}

func (r *StoreRegistry) SetChildState(ctx context.Context, id, state string, now time.Time) error {
	if r == nil || r.store == nil {
		return errNilArgument("store")
	}
	return r.store.SetState(ctx, id, state, now)
}

func (r *StoreRegistry) ActiveForParent(ctx context.Context, parentSessionID string) ([]Spawn, error) {
	if r == nil || r.store == nil {
		return nil, errNilArgument("store")
	}
	runs, err := r.store.ActiveForParent(ctx, parentSessionID)
	if err != nil {
		return nil, err
	}
	spawns := make([]Spawn, 0, len(runs))
	for i := range runs {
		spawns = append(spawns, spawnFromRun(&runs[i]))
	}
	return spawns, nil
}

func spawnFromRun(run *Run) Spawn {
	var grants []Grant
	if err := json.Unmarshal([]byte(run.GrantsJSON), &grants); err != nil {
		grants = nil
	}
	generation := run.Generation
	if generation < 1 {
		generation = 1
	}
	return Spawn{
		ID: run.ID, SessionID: run.ChildSessionID, AgentID: run.AgentID, State: run.State, Generation: generation,
		Grants: grants, DurableKey: run.DurableKey,
		ContextDigest: run.ContextDigest, Deadline: run.Deadline, CreatedAt: run.CreatedAt,
		ParentSessionID: run.ParentSessionID, ParentTurnID: run.ParentTurnID,
		ParentInvocation: run.ParentInvocation, Background: run.Background,
		WorkspaceRoot: run.WorkspaceRoot, WorktreeBranch: run.WorktreeBranch,
		WorktreeRepo: run.WorktreeRepo, WorktreeBaseCommit: run.WorktreeBaseCommit,
		Private: run.Private, GroupBound: run.GroupBound,
	}
}

func conflictSentinel() error {
	return Errorf(ErrorCodeChildConflict, "child run conflicts")
}

type StoreHandlerRuns struct {
	store Store
}

func NewStoreHandlerRuns(store Store) (*StoreHandlerRuns, error) {
	if store == nil {
		return nil, errNilArgument("store")
	}
	return &StoreHandlerRuns{store: store}, nil
}

func (r *StoreHandlerRuns) GetRun(ctx context.Context, id string) (HandlerRun, bool, error) {
	if r == nil || r.store == nil {
		return HandlerRun{}, false, errNilArgument("store")
	}
	run, found, err := r.store.GetRun(ctx, id)
	if err != nil || !found {
		return HandlerRun{}, found, err
	}
	generation := run.Generation
	if generation < 1 {
		generation = 1
	}
	return HandlerRun{
		ID: run.ID, SessionID: run.ChildSessionID, State: run.State,
		Deadline: run.Deadline, GrantsJSON: run.GrantsJSON, BudgetJSON: run.BudgetJSON,
		TokensUsed: run.TokensUsed, CostMicros: run.CostMicros,
		ContextDigest: run.ContextDigest, DurableKey: run.DurableKey,
		ParentInvocation: run.ParentInvocation, Generation: generation,
		Background: run.Background, AgentID: run.AgentID,
		ParentSessionID: run.ParentSessionID, ParentOrigin: run.ParentOrigin,
		ParentReplyJSON: run.ParentReplyContextJSON, ParentWakeupDepth: run.ParentWakeupDepth,
		ParentTainted: run.ParentTainted, ParentTaintSource: run.ParentTaintSource,
	}, true, nil
}

func (r *StoreHandlerRuns) SetState(ctx context.Context, id, state string, now time.Time) error {
	if r == nil || r.store == nil {
		return errNilArgument("store")
	}
	return r.store.SetState(ctx, id, state, now)
}

func (r *StoreHandlerRuns) SetStateForGeneration(ctx context.Context, id string, generation int, state string, now time.Time) error {
	if r == nil || r.store == nil {
		return errNilArgument("store")
	}
	if genStore, ok := r.store.(HandlerGenerationState); ok {
		return genStore.SetStateForGeneration(ctx, id, generation, state, now)
	}
	return r.store.SetState(ctx, id, state, now)
}

func (r *StoreHandlerRuns) SetResult(ctx context.Context, id string, result *Result, now time.Time) error {
	stored, err := r.buildStoredResult(ctx, id, result, now)
	if err != nil {
		return err
	}
	return r.store.SetResult(ctx, id, stored, now)
}

type storeSettler interface {
	Settle(ctx context.Context, id string, generation int, state string, result *StoredResult, now time.Time) error
}

type storeOutcomeSettler interface {
	SettleWithOutcome(ctx context.Context, id string, generation int, state string, result *StoredResult, tainted bool, now time.Time) (SettleOutcome, error)
}

func (r *StoreHandlerRuns) Settle(ctx context.Context, id string, generation int, state string, result *Result, now time.Time) error {
	_, err := r.SettleWithOutcome(ctx, id, generation, state, result, false, now)
	return err
}

func (r *StoreHandlerRuns) SettleWithOutcome(ctx context.Context, id string, generation int, state string, result *Result, tainted bool, now time.Time) (SettleOutcome, error) {
	if r == nil || r.store == nil {
		return SettleOutcome{}, errNilArgument("store")
	}
	var stored *StoredResult
	if result != nil {
		var err error
		stored, err = r.buildStoredResult(ctx, id, result, now)
		if err != nil {
			return SettleOutcome{}, err
		}
	}
	if settler, ok := r.store.(storeOutcomeSettler); ok {
		return settler.SettleWithOutcome(ctx, id, generation, state, stored, tainted, now)
	}
	if settler, ok := r.store.(storeSettler); ok {
		return SettleOutcome{}, settler.Settle(ctx, id, generation, state, stored, now)
	}
	if stored != nil && state == StatusSucceeded {
		if err := r.store.SetResult(ctx, id, stored, now); err != nil {
			return SettleOutcome{}, err
		}
	}
	return SettleOutcome{}, r.store.SetState(ctx, id, state, now)
}

func (r *StoreHandlerRuns) buildStoredResult(ctx context.Context, id string, result *Result, now time.Time) (*StoredResult, error) {
	if r == nil || r.store == nil {
		return nil, errNilArgument("store")
	}
	if result == nil {
		return nil, errNilArgument("result")
	}
	run, found, err := r.store.GetRun(ctx, id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, Errorf(ErrorCodeChildNotFound, "child is not found")
	}
	artifactsJSON := "[]"
	if len(result.Artifacts) > 0 {
		encoded, err := json.Marshal(result.Artifacts)
		if err != nil {
			return nil, fmt.Errorf("child: encode result artifacts: %w", err)
		}
		artifactsJSON = string(encoded)
	}
	completedAt := result.CompletedAt
	if completedAt.IsZero() {
		completedAt = now.UTC()
	}
	childID := cmp.Or(strings.TrimSpace(result.ChildID), run.ID)
	sessionID := cmp.Or(strings.TrimSpace(result.SessionID), run.ChildSessionID)
	digest := cmp.Or(strings.TrimSpace(result.ContextDigest), run.ContextDigest)
	durableKey := cmp.Or(strings.TrimSpace(result.DurableKey), run.DurableKey)
	sourceRange := cmp.Or(strings.TrimSpace(result.SourceRange), run.ParentInvocation)
	model := cmp.Or(strings.TrimSpace(result.Model), "child-default")
	promptVersion := cmp.Or(strings.TrimSpace(result.PromptVersion), "v1")
	trust := cmp.Or(strings.TrimSpace(result.Trust), "derived_untrusted")
	provenance := "child=" + childID + " session=" + sessionID + " digest=" + digest + " durable=" + durableKey
	return &StoredResult{
		Status: result.Status, Output: result.Output, ArtifactsJSON: artifactsJSON,
		TokensUsed: result.TokensUsed, CostMicros: result.CostMicros,
		CompletedAt: completedAt, Provenance: provenance,
		ChildID: childID, SessionID: sessionID, ContextDigest: digest, DurableKey: durableKey,
		SourceRange: sourceRange, Model: model, PromptVersion: promptVersion, Trust: trust,
		ErrorCode: result.ErrorCode, ErrorMessage: result.ErrorMessage, FailedTool: result.FailedTool,
	}, nil
}

type DurableCanceller struct {
	runtime durable.Runtime
}

func NewDurableCanceller(runtime durable.Runtime) (*DurableCanceller, error) {
	if runtime == nil {
		return nil, errNilArgument("runtime")
	}
	return &DurableCanceller{runtime: runtime}, nil
}

func (d *DurableCanceller) CancelRun(ctx context.Context, durableKey string) error {
	if d == nil || d.runtime == nil {
		return errNilArgument("runtime")
	}
	if durableKey == "" {
		return Errorf(ErrorCodeInvalidArgument, "durable key must not be empty")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = d.runtime.Signal(ctx, durable.RunRef{Key: durableKey}, "child-cancel/"+durableKey, []byte("cancel"))
	return d.runtime.Cancel(ctx, durable.RunRef{Key: durableKey})
}

type RuntimeSignaler struct {
	runtime durable.Runtime
}

func NewRuntimeSignaler(runtime durable.Runtime) (*RuntimeSignaler, error) {
	if runtime == nil {
		return nil, errNilArgument("runtime")
	}
	return &RuntimeSignaler{runtime: runtime}, nil
}

func (s *RuntimeSignaler) SignalChild(ctx context.Context, durableKey, signal string, payload []byte) error {
	if s == nil || s.runtime == nil {
		return errNilArgument("runtime")
	}
	if strings.TrimSpace(durableKey) == "" || strings.TrimSpace(signal) == "" {
		return Errorf(ErrorCodeInvalidArgument, "durable key and signal must not be empty")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.runtime.Signal(ctx, durable.RunRef{Key: strings.TrimSpace(durableKey)}, strings.TrimSpace(signal), payload)
}

type SessionRunnerDeps struct {
	Store        Store
	Sessions     SessionStore
	Events       EventStore
	Turns        TurnRunner
	Prices       *aurausage.PriceRegistry
	Currency     string
	Personas     PersonaKnowledge
	ModelName    string
	ResolveModel func(agentID string) (definitionID, modelName string)
	OnProgress   func(childID, focusTool string, tokensUsed, costMicros int64)
}

type SessionRunner struct {
	mu           sync.RWMutex
	store        Store
	sessions     SessionStore
	events       EventStore
	turns        TurnRunner
	prices       *aurausage.PriceRegistry
	currency     string
	personas     PersonaKnowledge
	modelName    string
	resolveModel func(agentID string) (definitionID, modelName string)
	onProgress   func(childID, focusTool string, tokensUsed, costMicros int64)
}

func (r *SessionRunner) notifyProgress(childID, focusTool string, tokensUsed, costMicros int64) {
	if r == nil || r.onProgress == nil || strings.TrimSpace(childID) == "" {
		return
	}
	r.onProgress(childID, focusTool, tokensUsed, costMicros)
}

func (r *SessionRunner) BindTurns(turns TurnRunner) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.turns = turns
	r.mu.Unlock()
}

func (r *SessionRunner) turnRunner() TurnRunner {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	turns := r.turns
	r.mu.RUnlock()
	return turns
}

func NewSessionRunner(deps *SessionRunnerDeps) (*SessionRunner, error) {
	if deps == nil {
		return nil, errNilArgument("deps")
	}
	return &SessionRunner{
		store:        deps.Store,
		sessions:     deps.Sessions,
		events:       deps.Events,
		turns:        deps.Turns,
		prices:       deps.Prices,
		currency:     deps.Currency,
		personas:     deps.Personas,
		modelName:    deps.ModelName,
		resolveModel: deps.ResolveModel,
		onProgress:   deps.OnProgress,
	}, nil
}

func (r *SessionRunner) RunSession(ctx context.Context, req *RunRequest) (Result, error) {
	if r == nil {
		return Result{}, errNilArgument("runner")
	}
	if req == nil {
		return Result{}, errNilArgument("request")
	}
	sessionID := strings.TrimSpace(req.SessionID)
	deadline := req.Deadline
	task := strings.TrimSpace(req.Task)
	if sessionID == "" {
		return Result{}, Errorf(ErrorCodeInvalidArgument, "child session must not be empty")
	}
	now := time.Now().UTC()
	if !deadline.IsZero() && !now.Before(deadline.UTC()) {
		return Result{Status: "deadline", SessionID: sessionID, Model: r.modelNameOrDefault(), PromptVersion: "v1", Trust: "derived_untrusted", CompletedAt: now}, nil
	}
	if task == "" {
		return Result{}, Errorf(ErrorCodeChildInvalid, "child task must not be empty")
	}
	turns := r.turnRunner()
	if turns == nil {
		return Result{}, Errorf(ErrorCodeChildUnavailable, "child executor is not configured")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	projection, err := r.loadProjection(ctx, sessionID)
	if err != nil {
		return Result{}, err
	}
	if req.Generation > 0 && projection.childID != "" && projection.generation != req.Generation {
		return Result{}, errGenerationSuperseded
	}
	if strings.TrimSpace(projection.ownerID) == "" {
		return Result{}, Errorf(ErrorCodeChildInvalid, "child owner is not resolved")
	}
	if projection.hasBudget {
		if projection.maxTokens > 0 && projection.tokensUsed >= projection.maxTokens {
			return Result{}, Errorf(ErrorCodeBudgetExceeded, "child budget is exceeded")
		}
		if projection.maxCost > 0 && projection.costMicros >= projection.maxCost {
			return Result{ErrorCode: FailureCodeCostBudgetExceeded}, Errorf(ErrorCodeBudgetExceeded, "child cost budget is exceeded")
		}
	}
	if err := r.enforceApprovalBinding(ctx, sessionID, deadline, projection); err != nil {
		return Result{}, err
	}
	generation := req.Generation
	if generation < 1 {
		generation = max(projection.generation, 1)
	}
	defaultDefID, defaultModel := r.resolveModelFor(projection)
	actualModel := defaultModel
	turnReq := childTurnRequest(sessionID, strings.TrimSpace(req.ChildID), generation, task, deadline, projection)
	if attr, ok := aurausage.AttributionFromContext(ctx); ok {
		if turnReq.BudgetPool == "" {
			turnReq.BudgetPool = attr.BudgetPool
		}
		if turnReq.BudgetScopeKey == "" {
			turnReq.BudgetScopeKey = attr.ScopeKey
		}
		if turnReq.BudgetGroupKey == "" {
			turnReq.BudgetGroupKey = attr.GroupKey
		}
	}
	if projection.private {
		ctx = privacy.WithPrivacyMode(ctx, string(privacy.ModeLocalOnly))
	}
	var texts []string
	var tokens int64
	var cost int64
	var steps int
	var eventSeq int
	var focusTool string
	var lastFailedTool string
	childID := cmp.Or(strings.TrimSpace(req.ChildID), strings.TrimSpace(projection.childID))
	recordEventUsage := func(ev *turn.Event, at time.Time) {
		if ev == nil {
			return
		}
		evDefID := strings.TrimSpace(ev.ModelDefinitionID)
		evModel := strings.TrimSpace(ev.ModelVersion)
		if evModel != "" {
			actualModel = evModel
		} else if evDefID != "" {
			actualModel = evDefID
		}
		evTokens, evUsage := childUsageFromRaw(ev.ProviderUsage)
		if evTokens == 0 && evUsage == (aurausage.Usage{}) {
			return
		}
		if nextTokens, ok := addChecked(tokens, evTokens); ok {
			tokens = nextTokens
		} else {
			tokens = math.MaxInt64
		}
		evCost := r.computeCostMicros(cmp.Or(evDefID, defaultDefID), cmp.Or(evModel, defaultModel), &evUsage, at)
		if nextCost, ok := addChecked(cost, evCost); ok {
			cost = nextCost
		} else {
			cost = math.MaxInt64
		}
	}
	for ev, err := range turns.Execute(ctx, turnReq) {
		if err != nil {
			at := time.Now().UTC()
			recordEventUsage(&ev, at)
			partial := partialUsageResult(sessionID, actualModel, tokens, cost, at, projection)
			partial.Output = truncateUTF8Bytes(strings.TrimSpace(strings.Join(texts, "\n")), 8192)
			partial.FailedTool = lastFailedTool
			if fault.HasCode(err, aurausage.ErrorCodeGroupBudgetExceeded) ||
				fault.HasCode(err, turn.ErrorCodeGroupBudgetExhausted) ||
				fault.HasCode(err, ErrorCodeGroupBudgetExceeded) {
				partial.FailedTool = ""
				return partial, fault.Wrap(ErrorCodeGroupBudgetExceeded, "team group cost limit reached", err)
			}
			if fault.HasCode(err, turn.ErrorCodeBudgetExhausted) ||
				fault.HasCode(err, turn.ErrorCodeScopeBudgetExhausted) ||
				fault.HasCode(err, aurausage.ErrorCodeBudgetExceeded) ||
				fault.HasCode(err, aurausage.ErrorCodePoolBudgetExceeded) ||
				fault.HasCode(err, aurausage.ErrorCodeScopeBudgetExceeded) ||
				errors.Is(err, aurausage.ErrBudgetExceeded) {
				partial.FailedTool = ""
				return partial, fault.Wrap(ErrorCodeBudgetExceeded, "child budget is exceeded", err)
			}
			return partial, err
		}
		if isPartialMessageEvent(&ev) {
			continue
		}
		if err := r.persistEvent(ctx, sessionID, turnReq.TurnID, projection.ownerID, &ev, &eventSeq); err != nil {
			partial := partialUsageResult(sessionID, actualModel, tokens, cost, time.Now().UTC(), projection)
			partial.FailedTool = lastFailedTool
			return partial, err
		}
		steps++
		calledTool, failedTool := extractToolActivity(ev.Payload)
		if calledTool != "" {
			focusTool = calledTool
		}
		if failedTool != "" {
			lastFailedTool = failedTool
		}
		texts = append(texts, childTextParts(ev.Payload)...)
		prevTokens, prevCost := tokens, cost
		recordEventUsage(&ev, time.Now().UTC())
		if calledTool != "" || tokens != prevTokens || cost != prevCost {
			r.notifyProgress(childID, focusTool, projection.tokensUsed+tokens, projection.costMicros+cost)
		}
	}
	output := strings.TrimSpace(strings.Join(texts, "\n"))
	if output == "" {
		return partialUsageResult(sessionID, actualModel, tokens, cost, time.Now().UTC(), projection), Errorf(ErrorCodeChildInvalid, "child produced no output")
	}
	if containsPseudoToolMarkup(output, len(projection.grantNames()) > 0) {
		return partialUsageResult(sessionID, actualModel, tokens, cost, time.Now().UTC(), projection), Errorf(ErrorCodeChildInvalid, "child emitted unexecuted tool-call markup")
	}
	output = truncateUTF8Bytes(output, 8192)
	if steps == 0 {
		return partialUsageResult(sessionID, actualModel, tokens, cost, time.Now().UTC(), projection), Errorf(ErrorCodeChildInvalid, "child produced no events")
	}
	if tokens == 0 {
		tokens = childTokensFor(output)
	}
	completedAt := time.Now().UTC()
	if projection.hasBudget {
		if projection.maxTokens > 0 {
			totalTokens, ok := addChecked(projection.tokensUsed, tokens)
			if !ok || totalTokens > projection.maxTokens {
				partial := partialUsageResult(sessionID, actualModel, tokens, cost, completedAt, projection)
				partial.Output = output
				return partial, Errorf(ErrorCodeBudgetExceeded, "child budget is exceeded")
			}
		}
		if projection.maxCost > 0 {
			totalCost, ok := addChecked(projection.costMicros, cost)
			if !ok || totalCost > projection.maxCost {
				partial := partialUsageResult(sessionID, actualModel, tokens, cost, completedAt, projection)
				partial.Output = output
				partial.ErrorCode = FailureCodeCostBudgetExceeded
				return partial, Errorf(ErrorCodeBudgetExceeded, "child cost budget is exceeded")
			}
		}
	}
	result := Result{
		Status: "completed", Output: output, SessionID: sessionID,
		Model: actualModel, PromptVersion: "v1", Trust: "derived_untrusted",
		TokensUsed: tokens, CostMicros: cost, CompletedAt: completedAt,
	}
	projection.applyTo(&result)
	return result, nil
}

func (r *SessionRunner) persistEvent(ctx context.Context, sessionID, turnID, ownerID string, ev *turn.Event, seq *int) error {
	if r.events == nil || ev == nil {
		return nil
	}
	persisted := *ev
	if scope, scoped := durable.TurnScopeFrom(ctx); scoped {
		persisted.ID = scope.NextEventID(turnID)
		raw, err := scope.Invocation().RunAction(ctx, scope.NextClock(), func(context.Context) ([]byte, error) {
			return json.Marshal(time.Now().UTC())
		})
		if err != nil {
			return err
		}
		var clock time.Time
		if err := json.Unmarshal(raw, &clock); err != nil {
			return fmt.Errorf("child: decode journaled clock: %w", err)
		}
		persisted.CreatedAt = clock.UTC()
	} else {
		*seq++
		if persisted.ID == "" {
			persisted.ID = fmt.Sprintf("%s-ev-%d", turnID, *seq)
		}
		if persisted.CreatedAt.IsZero() {
			persisted.CreatedAt = time.Now().UTC()
		}
	}
	persisted.SessionID = sessionID
	persisted.TurnID = turnID
	if persisted.InvocationID == "" {
		persisted.InvocationID = turnID
	}
	if persisted.Author == "" {
		persisted.Author = ownerID
	}
	if persisted.Kind == "" {
		persisted.Kind = turnstore.EventKindMessage
	}
	if persisted.SchemaVersion == 0 {
		persisted.SchemaVersion = 1
	}
	if _, _, err := r.events.UpsertEvent(ctx, &persisted); err != nil {
		return fmt.Errorf("child: persist event: %w", err)
	}
	return nil
}

func isPartialMessageEvent(ev *turn.Event) bool {
	if ev == nil || ev.Kind != turnstore.EventKindMessage || len(ev.Payload) == 0 {
		return false
	}
	decoded, err := turnstore.RuntimeEventToLLM(ev)
	if err != nil || decoded == nil {
		return false
	}
	return decoded.Partial
}

func (r *SessionRunner) resolveModelFor(projection *childProjection) (definitionID, modelName string) {
	if r != nil && r.resolveModel != nil {
		var agentID string
		if projection != nil {
			agentID = strings.TrimSpace(projection.agentID)
		}
		defID, resolved := r.resolveModel(agentID)
		definitionID = strings.TrimSpace(defID)
		modelName = strings.TrimSpace(resolved)
	}
	if modelName == "" {
		modelName = cmp.Or(definitionID, r.modelNameOrDefault())
	}
	return definitionID, modelName
}

func partialUsageResult(sessionID, modelName string, tokens, cost int64, at time.Time, projection *childProjection) Result {
	res := Result{
		SessionID: sessionID, Model: modelName, PromptVersion: "v1", Trust: "derived_untrusted",
		TokensUsed: tokens, CostMicros: cost, CompletedAt: at,
	}
	projection.applyTo(&res)
	return res
}

func (r *SessionRunner) computeCostMicros(definitionID, modelName string, totals *aurausage.Usage, at time.Time) int64 {
	if r == nil || r.prices == nil || totals == nil {
		return 0
	}
	if totals.InputTokens == 0 && totals.OutputTokens == 0 && totals.CacheTokens == 0 && totals.ReasoningTokens == 0 {
		return 0
	}
	currency := cmp.Or(strings.TrimSpace(r.currency), "USD")
	var price *aurausage.Price
	var err error
	if definitionID != "" {
		price, err = r.prices.At(definitionID, currency, at)
	}
	if err == nil && price == nil && modelName != "" && modelName != definitionID {
		price, err = r.prices.At(modelName, currency, at)
	}
	if err == nil && price == nil && definitionID == "" && modelName != "primary" {
		price, err = r.prices.At("primary", currency, at)
	}
	if err != nil || price == nil {
		return 0
	}
	return price.CostMicros(totals)
}

func (r *SessionRunner) CancelSession(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return Errorf(ErrorCodeInvalidArgument, "child session must not be empty")
	}
	return ctx.Err()
}

func (r *SessionRunner) modelNameOrDefault() string {
	if strings.TrimSpace(r.modelName) != "" {
		return strings.TrimSpace(r.modelName)
	}
	return "child-default"
}

func childTextParts(payload []byte) []string {
	if len(payload) == 0 {
		return nil
	}
	var decoded struct {
		Content *struct {
			Role  string `json:"role"`
			Parts []struct {
				Text    string `json:"text"`
				Thought bool   `json:"thought"`
			} `json:"parts"`
		} `json:"content"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return nil
	}
	// The user side is the brief sent to the worker, never part of what it produced.
	if decoded.Content == nil || decoded.Content.Role == llm.RoleUser {
		return nil
	}
	texts := make([]string, 0, len(decoded.Content.Parts))
	for _, part := range decoded.Content.Parts {
		if part.Thought || strings.TrimSpace(part.Text) == "" {
			continue
		}
		texts = append(texts, part.Text)
	}
	return texts
}

func childUsageFromRaw(usageJSON json.RawMessage) (int64, aurausage.Usage) {
	if len(usageJSON) == 0 {
		return 0, aurausage.Usage{}
	}
	var raw struct {
		PromptTokenCount        int32 `json:"promptTokenCount"`
		CandidatesTokenCount    int32 `json:"candidatesTokenCount"`
		CachedContentTokenCount int32 `json:"cachedContentTokenCount"`
		CacheCreationTokenCount int32 `json:"cacheCreationTokenCount"`
		ThoughtsTokenCount      int32 `json:"thoughtsTokenCount"`
		TotalTokenCount         int32 `json:"totalTokenCount"`
	}
	if err := json.Unmarshal(usageJSON, &raw); err != nil {
		return 0, aurausage.Usage{}
	}
	u := aurausage.Usage{
		InputTokens:      max(int64(raw.PromptTokenCount), 0),
		OutputTokens:     max(int64(raw.CandidatesTokenCount), 0),
		CacheTokens:      max(int64(raw.CachedContentTokenCount), 0),
		CacheWriteTokens: max(int64(raw.CacheCreationTokenCount), 0),
		ReasoningTokens:  max(int64(raw.ThoughtsTokenCount), 0),
	}
	total := max(int64(raw.TotalTokenCount), 0)
	if total == 0 {
		total = u.InputTokens + u.OutputTokens + u.CacheTokens + u.CacheWriteTokens + u.ReasoningTokens
	}
	return total, u
}

type childProjection struct {
	childID                string
	digest                 string
	durableKey             string
	sourceRange            string
	ownerID                string
	parentSessionID        string
	parentAgentID          string
	agentID                string
	specialistName         string
	taskSummary            string
	parentOrigin           string
	parentReplyContextJSON string
	generation             int
	grants                 []Grant
	knowledge              []string
	hasBudget              bool
	maxTokens              int64
	maxCost                int64
	maxTools               int
	tokensUsed             int64
	costMicros             int64
	budgetPool             string
	budgetScopeKey         string
	budgetGroupKey         string
	allowedRecipients      []string
	allowedDomains         []string
	denyDestructive        bool
	denyTrustGrant         bool
	access                 string
	hasPrivateContext      bool
	confinedWorkDir        string
	executionTarget        *turn.ExecutionTarget
	parentTainted          bool
	parentTaintSource      string
	workspaceRoot          string
	worktreeBranch         string
	private                bool
}

func normalizeChildAccess(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "write") {
		return "write"
	}
	return "read"
}

func childTurnRequest(sessionID, childID string, generation int, task string, deadline time.Time, projection *childProjection) *turn.TurnRequest {
	gen := generation
	if gen < 1 {
		gen = max(projection.generation, 1)
	}
	turnIDBase := childID
	if turnIDBase == "" {
		turnIDBase = sessionID
	}
	turnID := ChildTurnID(turnIDBase, gen)
	var remainingTokens int64
	if projection.maxTokens > 0 {
		remainingTokens = max(projection.maxTokens-projection.tokensUsed, 0)
	}
	var replyCtx json.RawMessage
	if trimmed := strings.TrimSpace(projection.parentReplyContextJSON); trimmed != "" && json.Valid([]byte(trimmed)) {
		replyCtx = json.RawMessage(trimmed)
	}
	var delegation *turn.DelegationContext
	if strings.TrimSpace(projection.childID) != "" {
		delegation = &turn.DelegationContext{
			ChildID:           projection.childID,
			ParentSessionID:   projection.parentSessionID,
			ParentAgentID:     projection.parentAgentID,
			SpecialistAgentID: projection.agentID,
			SpecialistName:    cmp.Or(projection.specialistName, projection.agentID),
			TaskSummary:       projection.taskSummary,
			ParentOrigin:      turn.Origin(projection.parentOrigin),
			ParentReplyCtx:    replyCtx,
			AllowedTools:      projection.grantNames(),
			Access:            normalizeChildAccess(projection.access),
			HasPrivateContext: projection.hasPrivateContext || projection.private,
			WorkspaceRoot:     projection.workspaceRoot,
			ConfinedWorkDir:   projection.confinedWorkDir,
			WorktreeBranch:    projection.worktreeBranch,
			ExecutionTarget:   projection.executionTarget.Clone(),
		}
	}
	effectiveTask := task
	if strings.TrimSpace(projection.workspaceRoot) != "" {
		effectiveTask = fmt.Sprintf("[isolated_git_worktree path=%q branch=%q]\n%s", projection.workspaceRoot, projection.worktreeBranch, task)
	}
	return &turn.TurnRequest{
		TurnID:          turnID,
		SessionID:       sessionID,
		PrincipalID:     projection.ownerID,
		PrincipalClass:  principal.ClassForPrincipal(projection.ownerID),
		Origin:          turn.OriginChild,
		Parts:           []runtimeingress.InputPart{{Text: effectiveTask}},
		ReplyContext:    replyCtx,
		IdempotencyKey:  turnID,
		Deadline:        deadline,
		Budget:          turn.Budget{MaxTokens: remainingTokens, MaxTools: projection.maxTools},
		BudgetPool:      projection.budgetPool,
		BudgetScopeKey:  projection.budgetScopeKey,
		BudgetGroupKey:  projection.budgetGroupKey,
		AgentID:         projection.agentID,
		Knowledge:       slices.Clone(projection.knowledge),
		InputTainted:    projection.parentTainted,
		Delegation:      delegation,
		ExecutionTarget: projection.executionTarget.Clone(),
		ToolRestriction: &turn.ToolRestriction{
			Allowed:           projection.grantNames(),
			AllowedRecipients: slices.Clone(projection.allowedRecipients),
			AllowedDomains:    slices.Clone(projection.allowedDomains),
			DenyDestructive:   projection.denyDestructive,
			DenyTrustGrant:    projection.denyTrustGrant,
		},
	}
}

func (r *SessionRunner) parentSession(ctx context.Context, parentSessionID string) (turn.Session, error) {
	if r.sessions == nil || strings.TrimSpace(parentSessionID) == "" {
		return turn.Session{}, Errorf(ErrorCodeInvalidArgument, "parent session must not be empty")
	}
	sess, err := r.sessions.Get(ctx, strings.TrimSpace(parentSessionID))
	if err != nil {
		return turn.Session{}, err
	}
	if strings.TrimSpace(sess.OwnerID) == "" {
		return turn.Session{}, Errorf(ErrorCodeChildInvalid, "parent owner must not be empty")
	}
	return sess, nil
}

func (p *childProjection) grantNames() []string {
	names := make([]string, 0, len(p.grants))
	for _, grant := range p.grants {
		name := strings.TrimSpace(grant.Capability)
		if name == "" {
			continue
		}
		names = append(names, name)
	}
	return names
}

func (p *childProjection) applyTo(result *Result) {
	if result == nil {
		return
	}
	if strings.TrimSpace(result.ChildID) == "" && strings.TrimSpace(p.childID) != "" {
		result.ChildID = p.childID
	}
	if strings.TrimSpace(result.ContextDigest) == "" && strings.TrimSpace(p.digest) != "" {
		result.ContextDigest = p.digest
	}
	if strings.TrimSpace(result.DurableKey) == "" && strings.TrimSpace(p.durableKey) != "" {
		result.DurableKey = p.durableKey
	}
	if strings.TrimSpace(result.SourceRange) == "" && strings.TrimSpace(p.sourceRange) != "" {
		result.SourceRange = p.sourceRange
	}
}

func hasKnowledgeGrant(grants []Grant) bool {
	for _, grant := range grants {
		switch strings.ToLower(strings.TrimSpace(grant.Capability)) {
		case "kb_search", "kb_read":
			return true
		}
	}
	return false
}

func intersectSorted(a, b []string) []string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	set := make(map[string]bool, len(a))
	for _, item := range a {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			set[trimmed] = true
		}
	}
	seen := make(map[string]bool)
	var out []string
	for _, item := range b {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || !set[trimmed] || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	slices.Sort(out)
	return out
}

func (r *SessionRunner) loadProjection(ctx context.Context, sessionID string) (*childProjection, error) {
	projection := &childProjection{generation: 1, access: "read"}
	if r.store == nil {
		return projection, nil
	}
	run, found, err := r.store.GetByChildSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !found {
		return projection, nil
	}
	projection.childID = run.ID
	projection.parentSessionID = run.ParentSessionID
	projection.parentAgentID = strings.TrimSpace(run.ParentAgentID)
	projection.taskSummary = run.TaskSummary
	projection.parentOrigin = run.ParentOrigin
	projection.parentReplyContextJSON = run.ParentReplyContextJSON
	projection.digest = run.ContextDigest
	projection.durableKey = run.DurableKey
	projection.sourceRange = run.ParentInvocation
	projection.generation = max(run.Generation, 1)
	projection.tokensUsed = run.TokensUsed
	projection.costMicros = run.CostMicros
	projection.parentTainted = run.ParentTainted
	projection.parentTaintSource = run.ParentTaintSource
	projection.workspaceRoot = run.WorkspaceRoot
	projection.worktreeBranch = run.WorktreeBranch
	projection.private = run.Private
	if parent, parentErr := r.parentSession(ctx, run.ParentSessionID); parentErr == nil {
		projection.ownerID = parent.OwnerID
		projection.parentAgentID = cmp.Or(projection.parentAgentID, parent.AgentID)
		projection.agentID = cmp.Or(strings.TrimSpace(run.AgentID), parent.AgentID)
		if projection.executionTarget == nil && strings.TrimSpace(parent.ProjectID) != "" {
			projection.executionTarget = &turn.ExecutionTarget{ProjectID: strings.TrimSpace(parent.ProjectID)}
		}
	} else {
		if !errors.Is(parentErr, sql.ErrNoRows) {
			return nil, parentErr
		}
		projection.agentID = strings.TrimSpace(run.AgentID)
	}
	if info, ok := r.personas.(personaDelegationInfo); ok {
		projection.specialistName = info.Name(projection.agentID)
	}
	if strings.TrimSpace(run.GrantsJSON) != "" {
		if !json.Valid([]byte(run.GrantsJSON)) {
			return nil, Errorf(ErrorCodeChildInvalid, "child grants JSON is invalid")
		}
		var grants []Grant
		if err := json.Unmarshal([]byte(run.GrantsJSON), &grants); err != nil {
			return nil, Errorf(ErrorCodeChildInvalid, "child grants JSON is invalid")
		}
		valid := grants[:0]
		for _, grant := range grants {
			if isForbiddenChildCapability(grant.Capability) {
				continue
			}
			valid = append(valid, grant)
		}
		projection.grants = valid
	}
	if strings.TrimSpace(run.BudgetJSON) != "" {
		if !json.Valid([]byte(run.BudgetJSON)) {
			return nil, Errorf(ErrorCodeChildInvalid, "child budget JSON is invalid")
		}
		var budget Budget
		if err := json.Unmarshal([]byte(run.BudgetJSON), &budget); err != nil {
			return nil, Errorf(ErrorCodeChildInvalid, "child budget JSON is invalid")
		}
		if budget.MaxTokens < 0 || budget.MaxCost < 0 || budget.MaxTools < 0 {
			return nil, Errorf(ErrorCodeChildInvalid, "child budget must not be negative")
		}
		projection.hasBudget = true
		projection.maxTokens = budget.MaxTokens
		projection.maxCost = budget.MaxCost
		projection.maxTools = budget.MaxTools
		projection.budgetPool = budget.BudgetPool
		projection.budgetScopeKey = budget.BudgetScopeKey
		projection.budgetGroupKey = budget.BudgetGroupKey
		projection.allowedRecipients = slices.Clone(budget.AllowedRecipients)
		projection.allowedDomains = slices.Clone(budget.AllowedDomains)
		projection.denyDestructive = budget.DenyDestructive
		projection.denyTrustGrant = budget.DenyTrustGrant
		projection.access = normalizeChildAccess(budget.Access)
		projection.hasPrivateContext = budget.HasPrivateContext
		projection.confinedWorkDir = strings.TrimSpace(budget.ConfinedWorkDir)
		projection.executionTarget = budget.ExecutionTarget.Clone()
	}
	if r.personas != nil && hasKnowledgeGrant(projection.grants) {
		class := principal.ClassForPrincipal(projection.ownerID)
		targetKB := r.personas.Knowledge(projection.agentID, class)
		if info, ok := r.personas.(personaDelegationInfo); ok && class == principal.ClassOwner && info.ExplicitlyDelegatesTo(projection.parentAgentID, projection.agentID) {
			projection.knowledge = slices.Clone(targetKB)
			slices.Sort(projection.knowledge)
		} else {
			parentKB := r.personas.Knowledge(projection.parentAgentID, class)
			projection.knowledge = intersectSorted(parentKB, targetKB)
		}
	}
	return projection, nil
}

func childTokensFor(summary string) int64 {
	return int64(len(summary)+3)/4 + 1
}

func truncateUTF8Bytes(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	end := limit
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

func stripInlineCodeSpans(text string) string {
	if !strings.ContainsRune(text, '`') {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		if text[i] != '`' {
			b.WriteByte(text[i])
			i++
			continue
		}
		runEnd := i
		for runEnd < len(text) && text[runEnd] == '`' {
			runEnd++
		}
		if runEnd-i > 1 {
			b.WriteString(text[i:runEnd])
			i = runEnd
			continue
		}
		closeIdx := -1
		for j := i + 1; j < len(text) && text[j] != '\n'; j++ {
			if text[j] != '`' {
				continue
			}
			endTick := j
			for endTick < len(text) && text[endTick] == '`' {
				endTick++
			}
			if endTick-j == 1 {
				closeIdx = j
				break
			}
			j = endTick - 1
		}
		if closeIdx >= 0 {
			b.WriteByte(' ')
			i = closeIdx + 1
			continue
		}
		b.WriteByte('`')
		i++
	}
	return b.String()
}

func containsPseudoToolMarkup(output string, hasTools bool) bool {
	lower := strings.ToLower(stripInlineCodeSpans(output))
	for _, marker := range []string{
		"<｜dsml｜function_calls",
		"<｜dsml｜invoke",
		"<|dsml|function_calls",
		"<|dsml|invoke",
		"</｜dsml｜",
		"</|dsml|",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	if hasTools {
		return false
	}
	for _, tag := range []string{"tool_call", "function_calls", "minimax:tool_call"} {
		if hasPairedXMLTag(lower, tag) {
			return true
		}
	}
	return strings.Contains(lower, `<invoke name="`) ||
		strings.Contains(lower, `<invoke name='`) ||
		strings.Contains(lower, "<|tool_calls_section_begin|>")
}

func hasPairedXMLTag(lower, tag string) bool {
	closeTag := "</" + tag + ">"
	openPrefix := "<" + tag
	offset := 0
	for {
		idx := strings.Index(lower[offset:], openPrefix)
		if idx < 0 {
			return false
		}
		pos := offset + idx + len(openPrefix)
		if pos < len(lower) {
			next := lower[pos]
			if next == '>' || next == ' ' || next == '\t' || next == '\n' || next == '\r' {
				if strings.Contains(lower[pos:], closeTag) {
					return true
				}
			}
		}
		offset = pos
	}
}

type allowChildGate struct{}

func (allowChildGate) Authorize(_ context.Context, _ *ToolRequest, _ *GrantBinding, _ time.Time) error {
	return nil
}

func (r *SessionRunner) enforceApprovalBinding(ctx context.Context, sessionID string, deadline time.Time, projection *childProjection) error {
	if projection == nil || strings.TrimSpace(projection.childID) == "" || strings.TrimSpace(projection.ownerID) == "" {
		return nil
	}
	spawn := &Spawn{
		ID: projection.childID, SessionID: sessionID, OwnerID: projection.ownerID,
		Grants: projection.grants, DurableKey: projection.durableKey,
		ParentInvocation: projection.sourceRange, Deadline: deadline,
	}
	check := CheckChildToolCall(spawn, allowChildGate{}, nil)
	names := projection.grantNames()
	if len(names) == 0 {
		return nil
	}
	probe := &ToolRequest{
		RequestID: "probe-" + projection.childID, TurnID: "turn-" + projection.childID,
		SessionID: sessionID, PrincipalID: projection.ownerID,
		ToolName: names[0], ToolVersion: "v1",
		Deadline: deadline, IdempotencyKey: "probe-key-" + projection.childID,
	}
	if err := check(ctx, probe); err != nil {
		return err
	}
	nested := &ToolRequest{
		RequestID: "probe-spawn-" + projection.childID, TurnID: "turn-" + projection.childID,
		SessionID: sessionID, PrincipalID: projection.ownerID,
		ToolName: SpawnToolName, ToolVersion: "v1",
		Deadline: deadline, IdempotencyKey: "probe-spawn-key-" + projection.childID,
	}
	if err := check(ctx, nested); err == nil {
		return Errorf(ErrorCodeChildSpawnDenied, "child catalogs cannot carry orchestration or operation tools")
	}
	return nil
}
