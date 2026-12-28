package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/hooks"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/toolcall"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/vision"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type ModelSource interface {
	LLM(ctx context.Context, name string) (llm.LLM, error)
}

type catalogVersioner interface {
	CatalogVersion() uint64
}

type builtinDefinitionLookup interface {
	Definition(name string) (BuiltinToolDefinition, bool)
}

type toolCatalogSnapshot struct {
	version         uint64
	tools           []Tool
	defsByName      map[string]BuiltinToolDefinition
	optIn           map[string]bool
	ownerOptIn      map[string]bool
	orchestration   map[string]bool
	channelTools    map[string]string
	externalServers map[string]string
	pluginTools     map[string]string
	risks           map[string]auratools.Risk
	deferredMeta    map[string]deferredToolMeta
}

type Executor struct {
	appName                 string
	modelName               string
	models                  ModelSource
	sessions                SessionPort
	broker                  turn.ToolBroker
	operations              *OperationPort
	catalog                 atomic.Pointer[toolCatalogSnapshot]
	catalogMu               sync.Mutex
	logger                  *slog.Logger
	builtins                BuiltinToolExecutor
	agents                  AgentResolver
	modelForRoute           func(route string) (string, error)
	modelDefForRoute        func(route string) (string, error)
	adaptiveWrap            func(ctx context.Context, definition *auraagent.Definition, deepModelName string, deepModel llm.LLM) (llm.LLM, error)
	ledger                  *usage.Ledger
	modelDefinitionID       string
	ownerContext            string
	providers               []turn.ContextProvider
	toolBudget              ToolBudget
	taintObserver           func(context.Context, turn.TaintSource)
	doomLoopObserver        func(context.Context, string, string)
	effortPolicy            *auramodel.EffortPolicyConfig
	effortObserver          func(context.Context, auramodel.EffortDecision)
	compactor               HistoryCompactor
	microCompactor          MicroCompactor
	microCompactObserver    MicroCompactObserver
	capabilities            CapabilityLookup
	budgetReader            BudgetSnapshotReader
	contextHighWaterRatio   float64
	contextCompactAvailable bool
	contextBudgetPolicySet  bool
	deferredDiscovery       DeferredDiscoveryConfig
	deferredDiscoverySet    bool
	clock                   func() time.Time
	hooks                   hooks.Evaluator
	projectResolver         TurnProjectResolver
	botBudgetLoc            *time.Location
	botSpendCapLookup       func(ctx context.Context, botID string, now time.Time) (int64, int)
}

type TurnProjectResolver interface {
	ResolveTurnProject(ctx context.Context, req *turn.TurnRequest) (*turn.ExecutionTarget, bool, error)
}

type AgentResolver interface {
	Resolve(required []string, preferID *string) (auraagent.Definition, error)
}

type TurnAgentResolver interface {
	ResolveForTurn(ctx context.Context, req *turn.TurnRequest) (auraagent.Definition, string, error)
}

func NewExecutor(appName, modelName string, models ModelSource, sessions SessionPort, broker turn.ToolBroker, tools []Tool, logger *slog.Logger, opts ...ExecutorOption) (*Executor, error) {
	if appName == "" {
		return nil, invalidArgument("app name must not be empty")
	}
	if models == nil {
		return nil, invalidArgument("model source must not be nil")
	}
	if sessions == nil {
		return nil, invalidArgument("session port must not be nil")
	}
	if broker == nil {
		return nil, invalidArgument("tool broker must not be nil")
	}
	if logger == nil {
		logger = slog.Default()
	}
	e := &Executor{
		appName:   appName,
		modelName: modelName,
		models:    models,
		sessions:  sessions,
		broker:    broker,
		logger:    logger,
	}
	e.catalog.Store(&toolCatalogSnapshot{
		tools: slices.Clone(tools),
	})
	for _, opt := range opts {
		if err := opt(e); err != nil {
			return nil, err
		}
	}
	if e.modelName == "" && e.modelForRoute == nil {
		return nil, invalidArgument("model name must not be empty")
	}
	return e, nil
}

type ExecutorOption func(*Executor) error

func WithAgentResolver(resolver AgentResolver, modelForRoute func(route string) (string, error)) ExecutorOption {
	return func(e *Executor) error {
		if resolver == nil {
			return invalidArgument("agent resolver must not be nil")
		}
		e.agents = resolver
		e.modelForRoute = modelForRoute
		return nil
	}
}

func WithModelDefinitionResolver(modelDefForRoute func(route string) (string, error)) ExecutorOption {
	return func(e *Executor) error {
		e.modelDefForRoute = modelDefForRoute
		return nil
	}
}

func WithAdaptiveModelResolver(wrap func(ctx context.Context, definition *auraagent.Definition, deepModelName string, deepModel llm.LLM) (llm.LLM, error)) ExecutorOption {
	return func(e *Executor) error {
		e.adaptiveWrap = wrap
		return nil
	}
}

func WithEffortPolicy(policy *auramodel.EffortPolicyConfig) ExecutorOption {
	return func(e *Executor) error {
		e.effortPolicy = policy
		return nil
	}
}

func WithEffortObserver(observer func(context.Context, auramodel.EffortDecision)) ExecutorOption {
	return func(e *Executor) error {
		e.effortObserver = observer
		return nil
	}
}

func WithBudgetLedger(ledger *usage.Ledger, modelDefinitionID string) ExecutorOption {
	return func(e *Executor) error {
		if ledger == nil {
			return invalidArgument("budget ledger must not be nil")
		}
		if modelDefinitionID == "" {
			return invalidArgument("model definition id must not be empty")
		}
		e.ledger = ledger
		e.modelDefinitionID = modelDefinitionID
		return nil
	}
}

func WithBuiltinToolExecutor(executor BuiltinToolExecutor) ExecutorOption {
	return func(e *Executor) error {
		return e.loadBuiltins(executor)
	}
}

func WithHooks(eval hooks.Evaluator) ExecutorOption {
	return func(e *Executor) error {
		e.hooks = eval
		return nil
	}
}

func WithProjectResolver(resolver TurnProjectResolver) ExecutorOption {
	return func(e *Executor) error {
		e.projectResolver = resolver
		return nil
	}
}

func WithBotBudgetResolver(loc *time.Location, lookup func(ctx context.Context, botID string, now time.Time) (int64, int)) ExecutorOption {
	return func(e *Executor) error {
		e.botBudgetLoc = loc
		e.botSpendCapLookup = lookup
		return nil
	}
}

func (x *Executor) loadBuiltins(executor BuiltinToolExecutor) error {
	if executor == nil {
		return invalidArgument("builtin tool executor must not be nil")
	}
	snap, err := buildToolCatalogSnapshot(executor)
	if err != nil {
		return err
	}
	x.builtins = executor
	x.catalog.Store(snap)
	return nil
}

func builtinCatalogVersion(executor BuiltinToolExecutor) uint64 {
	if v, ok := executor.(catalogVersioner); ok {
		return v.CatalogVersion()
	}
	return 0
}

func buildToolCatalogSnapshot(executor BuiltinToolExecutor) (*toolCatalogSnapshot, error) {
	version := builtinCatalogVersion(executor)
	all := cloneBuiltinDefinitions(executor.Definitions())
	defsByName := make(map[string]BuiltinToolDefinition, len(all))
	for i := range all {
		defsByName[all[i].Name] = all[i]
	}
	definitions := slices.DeleteFunc(all, func(d BuiltinToolDefinition) bool { return isOperationDefinition(&d) })
	var builtTools []Tool
	if len(definitions) > 0 {
		built, err := buildBuiltinTools(definitions)
		if err != nil {
			return nil, err
		}
		builtTools = built
	}
	snap := &toolCatalogSnapshot{
		version:         version,
		tools:           builtTools,
		defsByName:      defsByName,
		optIn:           make(map[string]bool),
		ownerOptIn:      make(map[string]bool),
		orchestration:   make(map[string]bool),
		channelTools:    make(map[string]string),
		externalServers: make(map[string]string),
		pluginTools:     make(map[string]string),
		risks:           make(map[string]auratools.Risk),
		deferredMeta:    make(map[string]deferredToolMeta, len(definitions)),
	}
	for i := range definitions {
		snap.deferredMeta[definitions[i].Name] = deferredToolMetaFromDefinition(&definitions[i])
		if definitions[i].Risk != "" {
			snap.risks[definitions[i].Name] = definitions[i].Risk
		}
		if definitions[i].OptIn {
			snap.optIn[definitions[i].Name] = true
		}
		if definitions[i].OwnerOptIn {
			snap.ownerOptIn[definitions[i].Name] = true
		}
		if definitions[i].Orchestration {
			snap.orchestration[definitions[i].Name] = true
		}
		if definitions[i].Channel != "" {
			snap.channelTools[definitions[i].Name] = definitions[i].Channel
		}
		if definitions[i].Server != "" {
			snap.externalServers[definitions[i].Name] = definitions[i].Server
		}
		if definitions[i].Plugin != "" {
			snap.pluginTools[definitions[i].Name] = definitions[i].Plugin
		}
	}
	return snap, nil
}

func (x *Executor) currentToolSnapshot() (*toolCatalogSnapshot, error) {
	s := x.catalog.Load()
	if x.builtins == nil {
		if s == nil {
			return &toolCatalogSnapshot{}, nil
		}
		return s, nil
	}
	wantVersion := builtinCatalogVersion(x.builtins)
	if s != nil && s.version == wantVersion {
		return s, nil
	}
	x.catalogMu.Lock()
	defer x.catalogMu.Unlock()
	s = x.catalog.Load()
	wantVersion = builtinCatalogVersion(x.builtins)
	if s != nil && s.version == wantVersion {
		return s, nil
	}
	next, err := buildToolCatalogSnapshot(x.builtins)
	if err != nil {
		return nil, err
	}
	x.catalog.Store(next)
	return next, nil
}

func (x *Executor) snapshotOrCurrent(extra *turnContext) *toolCatalogSnapshot {
	if extra != nil && extra.catalog != nil {
		return extra.catalog
	}
	snap, err := x.currentToolSnapshot()
	if err == nil && snap != nil {
		return snap
	}
	if s := x.catalog.Load(); s != nil {
		return s
	}
	return &toolCatalogSnapshot{}
}

func WithOwnerContext(block string) ExecutorOption {
	return func(e *Executor) error {
		e.ownerContext = strings.TrimSpace(block)
		return nil
	}
}

func WithContextProvider(provider turn.ContextProvider) ExecutorOption {
	return func(e *Executor) error {
		if provider == nil {
			return invalidArgument("context provider must not be nil")
		}
		e.providers = append(e.providers, provider)
		return nil
	}
}

func WithTaintObserver(observer func(context.Context, turn.TaintSource)) ExecutorOption {
	return func(e *Executor) error {
		e.taintObserver = observer
		return nil
	}
}

func WithDoomLoopObserver(observer func(ctx context.Context, stage, kind string)) ExecutorOption {
	return func(e *Executor) error {
		e.doomLoopObserver = observer
		return nil
	}
}

func (x *Executor) ToolBudget() ToolBudget {
	return x.toolBudget
}

func (x *Executor) now() time.Time {
	if x.clock != nil {
		return x.clock().UTC()
	}
	return time.Now().UTC()
}

func (x *Executor) Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		definition, resolvedBotVersionID, err := x.resolveDefinition(ctx, req)
		if err != nil {
			yield(turn.Event{}, err)
			return
		}
		if err := x.checkPersonaPin(req, &definition); err != nil {
			yield(turn.Event{}, err)
			return
		}
		execReq := *req
		if execReq.BotVersionID == "" && resolvedBotVersionID != "" {
			execReq.BotVersionID = resolvedBotVersionID
		}
		if resolvedBotVersionID != "" && execReq.PrincipalClass != "" && execReq.PrincipalClass != principal.ClassOwner && !execReq.WebOnly {
			execReq.Knowledge = definition.KnowledgeFor(execReq.PrincipalClass)
			if definition.KnowledgeContextMode != "" {
				execReq.KnowledgeContextMode = definition.KnowledgeContextMode
			}
		}
		if x.projectResolver != nil {
			resolvedTarget, ok, pErr := x.projectResolver.ResolveTurnProject(ctx, &execReq)
			if pErr != nil {
				yield(turn.Event{}, pErr)
				return
			}
			if ok {
				execReq.ExecutionTarget = resolvedTarget
			}
		}
		req = &execReq
		runCtx := x.withTurnAccess(withTurnID(ctx, req.TurnID), req, definition.ID)
		if req.SessionID != "" {
			runCtx = auramodel.WithSessionID(runCtx, req.SessionID)
		}
		callRunner := newToolCallRunner()
		if !req.Deadline.IsZero() && req.Origin == turn.OriginChild {
			var cancel context.CancelFunc
			runCtx, cancel = context.WithDeadline(runCtx, req.Deadline.UTC())
			defer cancel()
		} else if definition.Limits.TurnTimeout > 0 {
			var cancel context.CancelFunc
			runCtx, cancel = context.WithTimeout(runCtx, definition.Limits.TurnTimeout)
			defer cancel()
		}
		effectiveBudget := x.toolBudget
		if req.Budget.MaxTools > 0 && (req.Origin == turn.OriginChild || effectiveBudget.MaxTools == 0 || req.Budget.MaxTools < effectiveBudget.MaxTools) {
			effectiveBudget.MaxTools = req.Budget.MaxTools
		}
		toolBudget := newTurnToolBudget(runCtx, effectiveBudget, req.TurnID, x.now, x.logger)
		toolBudget.doomLoopObserver = x.doomLoopObserver
		effortSignals := auramodel.NewEffortStepSignals()
		toolBudget.effortSignals = effortSignals
		runCtx = withTurnToolBudget(runCtx, toolBudget)
		eventSnapshot := x.loadSessionEventSnapshot(runCtx, req)
		taintTracker := x.newTurnTaintTracker(runCtx, req, eventSnapshot)
		runCtx = withTurnTaintTracker(runCtx, taintTracker)
		toolImages := newToolImageRegistry()
		runCtx = withToolImageRegistry(runCtx, toolImages)
		hookState := newTurnHookState(req, x.now)
		runCtx = withTurnHookState(runCtx, hookState)
		sessionService, err := NewSessionService(x.sessions)
		if err != nil {
			yield(turn.Event{}, err)
			return
		}
		sessionService.preloaded = eventSnapshot
		sessionService.historyAuthor = x.agentName(&definition)
		if _, ok := durable.TurnScopeFrom(runCtx); ok {
			sessionService.leaveOutTurn = req.TurnID
		}
		var blocks []turn.ContextBlock
		if !req.WebOnly {
			blocks, err = x.collectContextBlocks(runCtx, req)
			if err != nil {
				yield(turn.Event{}, err)
				return
			}
		}
		admittedMark, admittedTainted := taintTracker.initAdmission(runCtx, req, blocks, x.lookupSessionTaint(runCtx, req, eventSnapshot))
		defer func() {
			if span := trace.SpanFromContext(runCtx); span.IsRecording() {
				mark, tainted := taintTracker.currentState()
				span.SetAttributes(attribute.Bool(telemetry.AttrTurnTainted, tainted))
				if tainted {
					span.SetAttributes(attribute.String(telemetry.AttrTaintSource, string(mark.Source)))
				}
			}
		}()
		catalogSnap, err := x.currentToolSnapshot()
		if err != nil {
			yield(turn.Event{}, err)
			return
		}
		var clonedRestriction *turn.ToolRestriction
		if req.ToolRestriction != nil {
			rc := *req.ToolRestriction
			rc.Allowed = slices.Clone(req.ToolRestriction.Allowed)
			rc.AllowedDomains = slices.Clone(req.ToolRestriction.AllowedDomains)
			rc.ResultTools = slices.Clone(req.ToolRestriction.ResultTools)
			clonedRestriction = &rc
		}
		extra := turnContext{
			blocks:            blocks,
			knowledgeScope:    req.Knowledge,
			restriction:       clonedRestriction,
			history:           sessionService,
			catalog:           catalogSnap,
			compactionEnabled: x.compactor != nil,
			checkEventsErr:    sessionService.eventsError,
			logger:            x.logger,
			turnID:            req.TurnID,
			sessionID:         req.SessionID,
			toolImages:        toolImages,
			toolBudget:        toolBudget,
			projectContext:    renderProjectContext(req),
			automationRun:     req.Origin == turn.OriginSchedule && req.JobID != "" && req.ToolRestriction != nil && req.ToolRestriction.DenyAutomationMutations,
		}
		runTel := turn.RunTelemetryFrom(runCtx)
		if runTel == nil {
			runTel = turn.NewRunTelemetry()
			runCtx = turn.WithRunTelemetry(runCtx, runTel)
		}
		emitAutomationTelemetry := func() {
			if !extra.automationRun {
				return
			}
			raw, mErr := json.Marshal(runTel.Snapshot())
			if mErr != nil {
				return
			}
			yield(turn.Event{
				ID:            req.TurnID + "-automation-telemetry",
				SessionID:     req.SessionID,
				TurnID:        req.TurnID,
				Author:        turn.AuthorSystem,
				Kind:          turn.EventKindAutomationTelemetry,
				SchemaVersion: 1,
				CreatedAt:     x.now().UTC(),
				Payload:       raw,
			}, nil)
		}
		if req.Origin == turn.OriginProactive || req.Origin == turn.OriginSelfImprove {
			extra.knowledgeScope = nil
			extra.restriction = &turn.ToolRestriction{}
		}
		if req.WebOnly {
			extra.knowledgeScope = nil
			webOnly := turn.WebOnlyRestriction()
			if extra.restriction != nil {
				filtered := make([]string, 0, len(webOnly.Allowed))
				for _, name := range webOnly.Allowed {
					if len(extra.restriction.Allowed) == 0 || slices.Contains(extra.restriction.Allowed, name) {
						filtered = append(filtered, name)
					}
				}
				webOnly.Allowed = filtered
				webOnly.AllowedRecipients = slices.Clone(extra.restriction.AllowedRecipients)
				webOnly.AllowedDomains = slices.Clone(extra.restriction.AllowedDomains)
				webOnly.DenyDestructive = extra.restriction.DenyDestructive
				webOnly.DenyTrustGrant = extra.restriction.DenyTrustGrant
				webOnly.AccessLook = extra.restriction.AccessLook
				webOnly.AccessAsk = extra.restriction.AccessAsk
				webOnly.DenyAutomationMutations = extra.restriction.DenyAutomationMutations
				webOnly.DryRunCapture = extra.restriction.DryRunCapture
				webOnly.AllowReadOnlyExec = extra.restriction.AllowReadOnlyExec
				webOnly.ParkedWaitUntil = extra.restriction.ParkedWaitUntil
				webOnly.MaxParkedRunsPerOwner = extra.restriction.MaxParkedRunsPerOwner
			}
			extra.restriction = webOnly
			extra.webOnly = webOnlyInstruction(x.now(), req.Timezone)
			if len(x.webOnlyTools(catalogSnap, &definition, req.PrincipalClass, extra.restriction)) == 0 {
				yield(turn.Event{}, codedError(turn.ErrorCodeWebOnlyUnavailable, "the persona offers neither web_search nor web_fetch to a web-only run", nil))
				return
			}
		}
		runCtx = withTurnRestriction(runCtx, extra.restriction)
		extra.plan = x.planOperations(runCtx, &planInput{definition: &definition, req: req, extra: &extra})
		if auraCoreApplies(&definition, req) {
			extra.auraCore = renderAuraCore(x.agentName(&definition), planExposesTool(extra.plan, auraStaffDelegateToolName))
		}
		extra.askQuestionAvailable = askQuestionAvailableForTurn(req, extra.plan)
		runCtx = withOperationPlan(runCtx, extra.plan)
		personaEffort, _ := auramodel.ParseEffortLevel(definition.ReasoningEffort)
		effectivePrivacyMode := strings.TrimSpace(definition.PrivacyMode)
		if ctxPrivacy := strings.TrimSpace(privacy.PrivacyModeFromContext(runCtx)); strings.EqualFold(ctxPrivacy, string(privacy.ModeLocalOnly)) {
			effectivePrivacyMode = string(privacy.ModeLocalOnly)
		}
		runCtx = auramodel.WithAdaptiveHints(runCtx, &auramodel.AdaptiveHints{
			TierHint:      req.TierHint,
			EffortHint:    req.EffortHint,
			PersonaEffort: personaEffort,
			Origin:        string(req.Origin),
			HasSkillPin:   req.Skill != nil,
			StepSignals:   effortSignals,
			PrivacyMode:   effectivePrivacyMode,
		})
		ownerCtx := x.ownerContextFor(req)
		pinnedModel := strings.TrimSpace(req.ModelOverride)
		var modelName string
		var resolvedModel llm.LLM
		var resolveErr error
		if pinnedModel != "" {
			if x.models == nil {
				code := turn.ErrorCodeModelUnavailable
				if req.Origin.Unattended() {
					code = turn.ErrorCodeModelDown
				}
				yield(turn.Event{}, codedError(code, "selected model is unavailable", nil))
				return
			}
			resolvedModel, resolveErr = x.models.LLM(runCtx, pinnedModel)
			if resolveErr != nil || resolvedModel == nil {
				code := turn.ErrorCodeModelUnavailable
				if req.Origin.Unattended() {
					code = turn.ErrorCodeModelDown
				}
				yield(turn.Event{}, codedError(code, "selected model is unavailable", resolveErr))
				return
			}
			modelName = pinnedModel
			if strings.EqualFold(effectivePrivacyMode, string(privacy.ModeLocalOnly)) {
				caps := x.lookupCapabilities(modelName, resolvedModel)
				if caps.EgressZone != auramodel.EgressZoneLocal {
					yield(turn.Event{}, codedError(turn.ErrorCodeModelUnavailable, "selected model is not allowed in local-only mode", nil))
					return
				}
			}
			errCode := turn.ErrorCodeModelUnavailable
			if req.Origin.Unattended() {
				errCode = turn.ErrorCodeModelDown
			}
			resolvedModel = &pinnedModelErrorAdapter{inner: resolvedModel, code: errCode}
		} else {
			modelName, resolvedModel, resolveErr = x.resolveModelWithName(runCtx, &definition)
			if resolveErr != nil {
				yield(turn.Event{}, resolveErr)
				return
			}
		}
		existingAttr, hasExistingAttr := usage.AttributionFromContext(runCtx)
		var existingPtr *usage.Attribution
		if hasExistingAttr {
			existingPtr = &existingAttr
		}
		budgetPool := resolveTurnBudgetPoolWithParent(req.BudgetPool, req.Origin, existingPtr)
		scopeKey := req.BudgetScopeKey
		if scopeKey == "" && hasExistingAttr {
			scopeKey = existingAttr.ScopeKey
		}
		scopeCapMicros := req.BudgetScopeCapMicros
		if scopeCapMicros == 0 && hasExistingAttr {
			scopeCapMicros = existingAttr.ScopeCapMicros
		}
		scopeUnpricedMaxRuns := 0
		if hasExistingAttr {
			scopeUnpricedMaxRuns = existingAttr.ScopeUnpricedMaxRuns
		}
		if scopeKey == "" && req.Origin == turn.OriginSchedule {
			if strings.TrimSpace(req.JobID) != "" {
				scopeKey = "cron:" + strings.TrimSpace(req.JobID)
			} else if strings.HasPrefix(req.SessionID, "cron:") {
				scopeKey = req.SessionID
			}
		}
		if scopeKey == "" && definition.IsBot() && req.PrincipalClass != principal.ClassOwner {
			loc := x.botBudgetLoc
			if loc == nil && x.ledger != nil {
				loc = x.ledger.Location()
			}
			scopeKey = usage.BotScopeKey(definition.ID, x.now(), loc)
		}
		if usage.IsBotScopeKey(scopeKey) {
			if x.botSpendCapLookup != nil {
				lookedUpCap, lookedUpUnpriced := x.botSpendCapLookup(runCtx, definition.ID, x.now())
				if lookedUpCap > 0 {
					scopeCapMicros = lookedUpCap
				}
				if lookedUpUnpriced > 0 {
					scopeUnpricedMaxRuns = lookedUpUnpriced
				}
			}
			if scopeCapMicros <= 0 {
				scopeCapMicros = definition.BotSpendPerDayMicros()
			}
		}
		groupKey := req.BudgetGroupKey
		if groupKey == "" && hasExistingAttr {
			groupKey = existingAttr.GroupKey
		}
		sessionID := req.SessionID
		if sessionID == "" && hasExistingAttr {
			sessionID = existingAttr.SessionID
		}
		runCtx = usage.WithAttribution(runCtx, &usage.Attribution{
			AgentID:              definition.ID,
			PrincipalID:          req.PrincipalID,
			PrincipalClass:       string(req.PrincipalClass),
			BudgetPool:           budgetPool,
			ScopeKey:             scopeKey,
			ScopeCapMicros:       scopeCapMicros,
			ScopeUnpricedMaxRuns: scopeUnpricedMaxRuns,
			GroupKey:             groupKey,
			SessionID:            sessionID,
		})
		capability := x.lookupCapabilities(modelName, resolvedModel)
		if _, isAdaptive := resolvedModel.(*auramodel.AdaptiveRouteAdapter); !isAdaptive {
			extra.directEffort = &directEffortConfig{
				reasoningSupported: capability.Reasoning,
				policy:             x.effortPolicy,
				observer:           x.effortObserver,
			}
		}
		runCtx = withTurnVisionSupported(runCtx, x.lookupVisionSupported(modelName, resolvedModel))
		if x.compactor != nil {
			highWaterRatio, _ := x.effectiveContextBudgetPolicy()
			systemText := assembleSystemInstruction(&definition, ownerCtx, &extra)
			if ephemeral := ephemeralBlocksText(extra.blocks); ephemeral != "" {
				systemText = strings.TrimSpace(systemText + "\n\n" + ephemeral)
			}
			sessionService.compaction = &sessionCompaction{
				compactor:        x.compactor,
				turnID:           req.TurnID,
				capability:       capability,
				systemText:       systemText,
				coreTools:        extra.plan.core,
				operationPlan:    extra.plan,
				operationBinding: x.binding(),
				highWaterRatio:   highWaterRatio,
			}
		}
		extra.budgetProvider = x.newBudgetProvider(capability.ContextTokens, sessionService)
		extra.microCompactor = x.microCompactor
		extra.microCompactObserver = x.microCompactObserver
		extra.effectiveBudget = capability.ContextTokens
		resolvedDefID := cmp.Or(x.modelDefinitionID, modelName)
		if pinnedModel != "" {
			resolvedDefID = pinnedModel
		} else if x.modelDefForRoute != nil {
			if definition.ModelRoute != "" {
				routedDefID, derr := x.modelDefForRoute(definition.ModelRoute)
				if derr != nil {
					yield(turn.Event{}, fmt.Errorf("resolve model definition for route %q: %w", definition.ModelRoute, derr))
					return
				}
				if routedDefID != "" {
					resolvedDefID = routedDefID
				}
			} else if routedDefID, derr := x.modelDefForRoute(""); derr == nil && routedDefID != "" {
				resolvedDefID = routedDefID
			}
		}
		loop, err := x.buildLoopWithModel(runCtx, sessionService, callRunner, &definition, resolvedDefID, resolvedModel, ownerCtx, &extra, req.StreamPartial)
		if err != nil {
			yield(turn.Event{}, err)
			return
		}
		loop.wakeup = req.Wakeup.Clone()
		if req.PrincipalClass != "" && req.PrincipalClass != principal.ClassOwner && req.PrincipalID != "" {
			if !x.hasOtherPrincipalMark(runCtx, req, eventSnapshot) {
				otherMark := turn.TaintMark{Source: turn.TaintSourceOtherPrincipal, Principal: req.PrincipalID}
				markEv, markErr := x.newTaintEvent(req, "other_principal", otherMark)
				if markErr != nil {
					yield(turn.Event{}, markErr)
					return
				}
				x.observeTaintMark(runCtx, req.TurnID, otherMark.Source)
				if !yield(markEv, nil) {
					return
				}
			}
		}
		if admittedTainted && admittedMark.Source != turn.TaintSourceSession {
			markEv, markErr := x.newTaintEvent(req, "admission", admittedMark)
			if markErr != nil {
				yield(turn.Event{}, markErr)
				return
			}
			taintTracker.markAdmissionWritten()
			x.observeTaintMark(runCtx, req.TurnID, admittedMark.Source)
			if !yield(markEv, nil) {
				return
			}
		}
		for i := range blocks {
			for j := range blocks[i].Events {
				if !yield(blocks[i].Events[j], nil) {
					return
				}
			}
		}

		var userParts []string
		for i := range blocks {
			if blocks[i].Placement == turn.ContextPlacementUserPart {
				if text := strings.TrimSpace(blocks[i].Content); text != "" {
					userParts = append(userParts, text)
				}
			}
		}
		content, err := contentFromParts(req, userParts...)
		if err != nil {
			yield(turn.Event{}, err)
			return
		}

		turnUsage := &usageTracker{maxTokens: req.Budget.MaxTokens}
		contextUsed := newContextUsedCollector(blocks)
		flushPendingMark := func() bool {
			mark, ok := taintTracker.takeAnyPendingMark()
			if !ok {
				return true
			}
			markEv, markErr := x.newTaintEvent(req, "result", mark)
			if markErr != nil {
				return true
			}
			x.observeTaintMark(runCtx, req.TurnID, mark.Source)
			return yield(markEv, nil)
		}
		flushPendingHooks := func() bool {
			pending := hookState.drainEvents()
			for i := range pending {
				if !yield(pending[i], nil) {
					return false
				}
			}
			return true
		}
		for ev, err := range loop.run(runCtx, req.PrincipalID, req.SessionID, content) {
			if !flushPendingHooks() {
				return
			}
			if err != nil {
				if !flushPendingMark() {
					return
				}
				errEvent := errorTurnEvent(ev)
				if turnUsage.exceeded {
					runTel.MarkTruncated()
					emitAutomationTelemetry()
					yield(errEvent, codedError(turn.ErrorCodeBudgetExhausted, "turn budget exhausted", nil))
					return
				}
				emitAutomationTelemetry()
				yield(errEvent, err)
				return
			}
			if ev != nil && !ev.Partial && ev.FinishReason == llm.FinishReasonMaxTokens {
				runTel.MarkTruncated()
			}
			if exceeded := turnUsage.add(ev); exceeded {
				if !flushPendingMark() {
					return
				}
				runTel.MarkTruncated()
				emitAutomationTelemetry()
				yield(errorTurnEvent(ev), codedError(turn.ErrorCodeBudgetExhausted, "turn budget exhausted", nil))
				return
			}
			if budgetErr := toolBudget.observeEvent(runCtx, ev, req.Origin); budgetErr != nil {
				if !flushPendingMark() {
					return
				}
				runTel.MarkTruncated()
				emitAutomationTelemetry()
				yield(errorTurnEvent(ev), budgetErr)
				return
			}
			if steerID, mark, ok := taintTracker.takePendingSteerMark(ev); ok {
				markEv, markErr := x.newTaintEvent(req, "steer-"+steerID, mark)
				if markErr != nil {
					yield(turn.Event{}, markErr)
					return
				}
				x.observeTaintMark(runCtx, req.TurnID, mark.Source)
				if !yield(markEv, nil) {
					return
				}
			}
			if mark, ok := taintTracker.takePendingMark(ev); ok {
				markEv, markErr := x.newTaintEvent(req, "result", mark)
				if markErr != nil {
					yield(turn.Event{}, markErr)
					return
				}
				x.observeTaintMark(runCtx, req.TurnID, mark.Source)
				if !yield(markEv, nil) {
					return
				}
			}
			contextUsed.observeEvent(ev)
			re, err := turnstore.RuntimeEventFromLLM(req.SessionID, req.TurnID, ev)
			if err != nil {
				yield(turn.Event{}, fmt.Errorf("map turn message event: %w", err))
				return
			}
			if !yield(re, nil) {
				return
			}
		}
		flushPendingHooks()
		if usedEv, ok, usedErr := contextUsed.buildEvent(req, x.now()); usedErr == nil && ok {
			if !yield(usedEv, nil) {
				return
			}
		}
		emitAutomationTelemetry()
	}
}

func (x *Executor) resolveDefinition(ctx context.Context, req *turn.TurnRequest) (auraagent.Definition, string, error) {
	if x.agents == nil {
		return auraagent.Definition{}, "", nil
	}
	if turnResolver, ok := x.agents.(TurnAgentResolver); ok {
		definition, versionID, err := turnResolver.ResolveForTurn(ctx, req)
		if err != nil {
			return auraagent.Definition{}, "", fmt.Errorf("resolve agent definition: %w", err)
		}
		return definition, versionID, nil
	}
	var prefer *string
	if req.AgentID != "" {
		prefer = &req.AgentID
	}
	definition, err := x.agents.Resolve(nil, prefer)
	if err != nil {
		return auraagent.Definition{}, "", fmt.Errorf("resolve agent definition: %w", err)
	}
	return definition, "", nil
}

func (x *Executor) checkPersonaPin(req *turn.TurnRequest, definition *auraagent.Definition) error {
	pin := req.Persona
	if pin == nil || x.agents == nil || req.Origin != turn.OriginWorkflow {
		return nil
	}
	current := definition.Fingerprint()
	if current.SoulSHA256 != pin.SoulSHA256 || current.ModelRoute != pin.ModelRoute {
		return codedError(turn.ErrorCodePersonaMismatch, fmt.Sprintf("persona %q changed since it was pinned", definition.ID), nil)
	}
	return nil
}

func (x *Executor) ownerContextFor(req *turn.TurnRequest) string {
	if req.PrincipalClass != principal.ClassOwner {
		return ""
	}
	return x.ownerContext
}

type turnContext struct {
	blocks               []turn.ContextBlock
	knowledgeScope       []string
	restriction          *turn.ToolRestriction
	history              historyReader
	catalog              *toolCatalogSnapshot
	plan                 *operationPlan
	auraCore             string
	webOnly              string
	compactionEnabled    bool
	askQuestionAvailable bool
	checkEventsErr       func() error
	logger               *slog.Logger
	turnID               string
	sessionID            string
	budgetProvider       func(ctx context.Context, metrics contextLayerMetrics) string
	toolImages           *toolImageRegistry
	toolBudget           *turnToolBudget
	directEffort         *directEffortConfig
	microCompactor       MicroCompactor
	microCompactObserver MicroCompactObserver
	effectiveBudget      int
	projectContext       string
	automationRun        bool
}

func (x *Executor) collectContextBlocks(ctx context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	var blocks []turn.ContextBlock
	for _, provider := range x.providers {
		provided, err := provider.TurnContext(ctx, req)
		if err != nil {
			if provider.Required(req) {
				return nil, codedError(turn.ErrorCodeStorageUnavailable, "required context provider is unavailable", err)
			}
			x.logger.WarnContext(ctx, "context provider unavailable", "component", "turn", "error", err, "turn_id", req.TurnID)
			continue
		}
		blocks = append(blocks, provided...)
	}
	slices.SortStableFunc(blocks, func(a, b turn.ContextBlock) int {
		return cmp.Compare(a.Order, b.Order)
	})
	return blocks, nil
}

const userAuthor = "user"

func (x *Executor) agentName(definition *auraagent.Definition) string {
	return cmp.Or(definition.Name, x.appName)
}

func resolveTurnBudgetPool(requested string, origin turn.Origin) string {
	if requested != "" {
		return requested
	}
	switch origin {
	case turn.OriginProactive:
		return usage.PoolProactive
	case turn.OriginSelfImprove:
		return usage.PoolSelfImprovement
	default:
		return usage.PoolChat
	}
}

func resolveTurnBudgetPoolWithParent(requested string, origin turn.Origin, parent *usage.Attribution) string {
	if requested != "" || origin == turn.OriginProactive || origin == turn.OriginSelfImprove {
		return resolveTurnBudgetPool(requested, origin)
	}
	if parent != nil && parent.BudgetPool != "" {
		return parent.BudgetPool
	}
	return usage.PoolChat
}

func (x *Executor) buildLoopWithModel(ctx context.Context, sessionService *SessionService, callRunner *toolCallRunner, definition *auraagent.Definition, modelDefID string, model llm.LLM, ownerContext string, extra *turnContext, stream bool) (*turnLoop, error) {
	if x.ledger != nil {
		access := turnAccessFromContext(ctx)
		existingAttr, hasExistingAttr := usage.AttributionFromContext(ctx)
		var existingPtr *usage.Attribution
		if hasExistingAttr {
			existingPtr = &existingAttr
		}
		budgetPool := resolveTurnBudgetPoolWithParent(access.budgetPool, access.origin, existingPtr)
		scopeKey := access.budgetScopeKey
		if scopeKey == "" && hasExistingAttr {
			scopeKey = existingAttr.ScopeKey
		}
		var scopeCapMicros int64
		var scopeUnpricedMaxRuns int
		groupKey := ""
		sessionID := extra.sessionID
		if hasExistingAttr {
			scopeCapMicros = existingAttr.ScopeCapMicros
			scopeUnpricedMaxRuns = existingAttr.ScopeUnpricedMaxRuns
			groupKey = existingAttr.GroupKey
			if sessionID == "" {
				sessionID = existingAttr.SessionID
			}
		}
		resolvedID := cmp.Or(modelDefID, x.modelDefinitionID)
		wrapped, werr := usage.NewBudgeted(model, x.ledger, resolvedID, &usage.Attribution{
			AgentID:              definition.ID,
			PrincipalID:          access.principalID,
			PrincipalClass:       string(access.class),
			BudgetPool:           budgetPool,
			ScopeKey:             scopeKey,
			ScopeCapMicros:       scopeCapMicros,
			ScopeUnpricedMaxRuns: scopeUnpricedMaxRuns,
			GroupKey:             groupKey,
			SessionID:            sessionID,
		}, x.logger)
		if werr != nil {
			return nil, fmt.Errorf("wrap model with budget: %w", werr)
		}
		model = wrapped
	}
	model = nameCalls(model)
	if extra.plan != nil && extra.plan.toolset != nil {
		model = withDeferredOperations(model, extra.plan, x.binding(), auramodel.SessionIDFromContext(ctx))
	}
	if _, ok := durable.TurnScopeFrom(ctx); ok {
		model = journalModel(model)
	}
	model = snapshotTaintModel(model, turnTaintTrackerFromContext(ctx))
	loop, err := buildAgent(x.agentName(definition), definition, model, extra.plan.core, x.beforeTool, ownerContext, extra)
	if err != nil {
		return nil, err
	}
	loop.sessions = sessionService
	loop.callRunner = callRunner
	loop.stream = stream
	if x.hooks != nil {
		loop.afterTool = x.afterTool
		loop.stopVerifier = x.verifyStop
		loop.maxStopRetries = x.hooks.MaxStopRetries()
	}
	if steerSrc := turn.SteerSourceFrom(ctx); steerSrc != nil {
		tracker := turnTaintTrackerFromContext(ctx)
		loop.steerSource = steerSrc
		loop.steerLimit = turn.DefaultMaxPendingSteers
		loop.buildSteerContent = steerContentFromInput
		loop.onSteer = tracker.recordMidTurnSteer
	}
	return loop, nil
}

func steerContentFromInput(steer *turn.SteerInput) (*llm.Content, error) {
	if steer == nil {
		return nil, invalidArgument("steer input must not be nil")
	}
	return contentFromParts(&turn.TurnRequest{Parts: steer.Parts})
}

func canonicalToolArguments(args map[string]any) (json.RawMessage, error) {
	if args == nil {
		args = map[string]any{}
	}
	return json.Marshal(args)
}

func (x *Executor) toolGate(callCtx context.Context, meta *CallMeta, toolName string, args map[string]any) error {
	if meta == nil {
		meta = &CallMeta{}
	}
	raw, err := canonicalToolArguments(args)
	if err != nil {
		return codedError(turn.ErrorCodeRuntimeInternal, "failed to marshal tool arguments", err)
	}
	if toolName == auratools.AutomationResultToolName {
		return nil
	}
	access := turnAccessFromContext(callCtx)
	if access.restriction != nil {
		if access.restriction.HasAllowedWhitelist() && !slices.Contains(access.restriction.Allowed, toolName) {
			return codedError(turn.ErrorCodePolicyDenied, fmt.Sprintf("tool %q is outside execution restriction", toolName), nil)
		}
		snap := x.snapshotOrCurrent(nil)
		risk := snap.risks[toolName]
		if access.restriction.DenyDestructive && risk == auratools.RiskDestructive {
			return codedError(turn.ErrorCodePolicyDenied, fmt.Sprintf("destructive tool %q is denied by execution restriction", toolName), nil)
		}
		if access.restriction.DenyTrustGrant && risk == auratools.RiskTrustGrant {
			return codedError(turn.ErrorCodePolicyDenied, fmt.Sprintf("trust-grant tool %q is denied by execution restriction", toolName), nil)
		}
		tainted := false
		if tracker := turnTaintTrackerFromContext(callCtx); tracker != nil {
			_, tainted = tracker.currentState()
		}
		if err := turn.CheckToolRestrictionArgs(toolName, raw, access.restriction, tainted); err != nil {
			return codedError(turn.ErrorCodePolicyDenied, err.Error(), nil)
		}
		if len(access.restriction.AllowedDomains) > 0 {
			callCtx = turn.WithAllowedDomains(callCtx, access.restriction.AllowedDomains)
		}
	}
	decision, err := x.broker.Evaluate(callCtx, &approval.ToolRequest{
		RequestID:   meta.InvocationID,
		TurnID:      meta.InvocationID,
		SessionID:   meta.SessionID,
		PrincipalID: meta.UserID,
		ToolName:    toolName,
		Arguments:   raw,
		Trust:       approval.TrustDerivedUntrusted,
	})
	if err != nil {
		return codedError(turn.ErrorCodePolicyDenied, "tool evaluation failed closed", err)
	}
	if decision.Outcome != "allow" {
		return codedError(turn.ErrorCodePolicyDenied, "tool call denied by policy", nil)
	}
	return nil
}

func (x *Executor) executeBuiltinTool(callCtx context.Context, meta *CallMeta, toolName string, args map[string]any, callDeadline time.Time) (map[string]any, error) {
	return x.executeBuiltinToolWithApproval(callCtx, meta, toolName, args, callDeadline, "")
}

func (x *Executor) lookupBuiltinDefinition(toolName string) (BuiltinToolExecutor, BuiltinToolDefinition, bool) {
	if binding := x.binding(); binding != nil && binding.owns(toolName) {
		builtins := binding.executor
		if builtins == nil {
			return nil, BuiltinToolDefinition{}, false
		}
		if lookup, ok := builtins.(builtinDefinitionLookup); ok {
			if def, found := lookup.Definition(toolName); found {
				return builtins, def, true
			}
			return builtins, BuiltinToolDefinition{}, false
		}
		defs := builtins.Definitions()
		for i := range defs {
			if defs[i].Name == toolName {
				return builtins, defs[i], true
			}
		}
		return builtins, BuiltinToolDefinition{}, false
	}
	if x.builtins == nil {
		return nil, BuiltinToolDefinition{}, false
	}
	snap := x.snapshotOrCurrent(nil)
	if def, ok := snap.defsByName[toolName]; ok {
		return x.builtins, def, true
	}
	if lookup, ok := x.builtins.(builtinDefinitionLookup); ok {
		if def, found := lookup.Definition(toolName); found {
			return x.builtins, def, true
		}
	}
	return x.builtins, BuiltinToolDefinition{}, false
}

func (x *Executor) executeBuiltinToolWithApproval(callCtx context.Context, meta *CallMeta, toolName string, args map[string]any, callDeadline time.Time, forceApprovalReason string) (map[string]any, error) {
	if meta == nil {
		meta = &CallMeta{}
	}
	builtins, def, found := x.lookupBuiltinDefinition(toolName)
	if builtins == nil || !found {
		return nil, invalidArgument(fmt.Sprintf("unknown builtin tool %q", toolName))
	}
	definition := &def
	raw, err := canonicalToolArguments(args)
	if err != nil {
		return nil, codedError(turn.ErrorCodeRuntimeInternal, "failed to marshal tool arguments", err)
	}
	slot, ok := toolcall.From(callCtx)
	if !ok {
		return nil, invalidArgument(fmt.Sprintf("tool %q has no call key", toolName))
	}
	if err := slot.AwaitTaint(callCtx); err != nil {
		return nil, err
	}
	requestID := meta.FunctionCallID
	if requestID == "" {
		requestID = meta.InvocationID
	}
	turnID := turnIDFromContext(callCtx)
	if turnID == "" {
		turnID = meta.InvocationID
	}
	deadline := callDeadline
	if deadline.IsZero() {
		deadline, _ = callCtx.Deadline()
	}
	if deadline.IsZero() {
		if ctrl := turn.DeadlineControllerFrom(callCtx); ctrl != nil {
			deadline = ctrl.ExplicitDeadline()
		}
	}
	access := turnAccessFromContext(callCtx)
	if toolName == auratools.OperationSearchToolName {
		scoped, err := x.withSearchScope(callCtx, meta.SessionID, &access)
		if err != nil {
			return nil, err
		}
		callCtx = scoped
	}
	request := &BuiltinToolRequest{
		RequestID:           requestID,
		TurnID:              turnID,
		SessionID:           meta.SessionID,
		PrincipalID:         meta.UserID,
		PrincipalClass:      access.class,
		AgentID:             access.agentID,
		BotVersionID:        access.botVersionID,
		Knowledge:           slices.Clone(access.knowledge),
		Origin:              access.origin,
		ReplyContext:        slices.Clone(access.replyContext),
		WakeupDepth:         access.wakeupDepth,
		TurnBudget:          access.turnBudget,
		Delegation:          access.delegation.Clone(),
		ExecutionTarget:     access.executionTarget.Clone(),
		Unattended:          access.unattended && x.generatesOperation(definition.Name),
		WebOnlyRelief:       access.webOnlyRelief,
		ToolName:            definition.Name,
		ToolVersion:         definition.Version,
		Arguments:           raw,
		Capabilities:        slices.Clone(definition.RequiredCapabilities),
		Trust:               "derived_untrusted",
		Deadline:            deadline,
		IdempotencyKey:      "turn/" + meta.SessionID + "/" + turnID + "/" + slot.Key(),
		EventInvocation:     meta.InvocationID,
		EventBranch:         meta.Branch,
		EventAuthor:         meta.AgentName,
		ContentTaintTracked: access.contentTaintTracked,
		VisionSupported:     access.visionSupported,
		ForceApprovalReason: forceApprovalReason,
		PreCallText:         meta.PreCallText,
	}
	taintTracker := turnTaintTrackerFromContext(callCtx)
	taintTracker.prepareCall(callCtx, slot, request, definition)
	if request.Tainted {
		request.PreCallText = ""
	}
	slot.TaintRecorded()
	if access.restriction != nil {
		if access.restriction.HasAllowedWhitelist() && !slices.Contains(access.restriction.Allowed, definition.Name) {
			if tel := turn.RunTelemetryFrom(callCtx); tel != nil {
				tel.RecordToolRefusal()
			}
			return nil, codedError(turn.ErrorCodePolicyDenied, fmt.Sprintf("tool %q is outside execution restriction", definition.Name), nil)
		}
		if access.restriction.DenyDestructive && definition.Risk == auratools.RiskDestructive {
			if tel := turn.RunTelemetryFrom(callCtx); tel != nil {
				tel.RecordToolRefusal()
			}
			return nil, codedError(turn.ErrorCodePolicyDenied, fmt.Sprintf("destructive tool %q is denied by execution restriction", definition.Name), nil)
		}
		if access.restriction.DenyTrustGrant && definition.Risk == auratools.RiskTrustGrant {
			if tel := turn.RunTelemetryFrom(callCtx); tel != nil {
				tel.RecordToolRefusal()
			}
			return nil, codedError(turn.ErrorCodePolicyDenied, fmt.Sprintf("trust-grant tool %q is denied by execution restriction", definition.Name), nil)
		}
		if access.restriction.DenyAutomationMutations && auratools.IsAutomationMutationDescriptor(
			definition.Name, definition.Operation, definition.Risk, definition.Effectful, definition.StateChanging, definition.RequiresApproval,
		) {
			if tel := turn.RunTelemetryFrom(callCtx); tel != nil {
				tel.RecordToolRefusal()
			}
			return nil, codedError(turn.ErrorCodePolicyDenied, fmt.Sprintf("tool %q cannot modify automations, goals, or routines during an automation run", definition.Name), nil)
		}
		tdef := builtinToToolsDef(definition)
		if access.restriction.AccessLook && !access.restriction.DryRunCapture {
			if ok, reason := auratools.LookAllowed(tdef, access.restriction.AllowReadOnlyExec); !ok {
				if tel := turn.RunTelemetryFrom(callCtx); tel != nil {
					tel.RecordToolRefusal()
				}
				return nil, codedError(turn.ErrorCodePolicyDenied, fmt.Sprintf("tool %q is denied: %s", definition.Name, reason), nil)
			}
		}
		if err := turn.CheckToolRestrictionArgs(definition.Name, raw, access.restriction, request.Tainted); err != nil {
			if tel := turn.RunTelemetryFrom(callCtx); tel != nil {
				tel.RecordToolRefusal()
			}
			return nil, codedError(turn.ErrorCodePolicyDenied, err.Error(), nil)
		}
		callCtx = turn.WithToolRestriction(callCtx, access.restriction)
		if len(access.restriction.AllowedDomains) > 0 {
			callCtx = turn.WithAllowedDomains(callCtx, access.restriction.AllowedDomains)
		}
	}
	res, err := builtins.Execute(callCtx, request)
	taintTracker.observeResult(definition, requestID, raw, res, err)
	if err != nil {
		return nil, err
	}
	if len(res.ImageRefs) > 0 {
		if reg := toolImageRegistryFromContext(callCtx); reg != nil {
			reg.record(requestID, res.ImageRefs)
		}
	}
	var result map[string]any
	if err := json.Unmarshal(res.Output, &result); err != nil {
		return nil, fmt.Errorf("decode builtin tool result: %w", err)
	}
	return result, nil
}

func (x *Executor) newTaintEvent(req *turn.TurnRequest, suffix string, mark turn.TaintMark) (turn.Event, error) {
	payload, err := turn.EncodeTaintMark(mark)
	if err != nil {
		return turn.Event{}, fmt.Errorf("encode taint mark: %w", err)
	}
	return turn.Event{
		ID:            req.TurnID + ":taint:" + suffix,
		SessionID:     req.SessionID,
		TurnID:        req.TurnID,
		InvocationID:  req.TurnID,
		Author:        turn.AuthorSystem,
		Kind:          turn.EventKindSessionTainted,
		SchemaVersion: 1,
		Payload:       payload,
		CreatedAt:     x.now(),
	}, nil
}

func (x *Executor) observeTaintMark(ctx context.Context, turnID string, source turn.TaintSource) {
	if x.taintObserver != nil {
		x.taintObserver(ctx, source)
	}
	x.logger.InfoContext(ctx, "session tainted", "component", "turn", "turn_id", turnID, "source", string(source))
}

func (x *Executor) loadSessionEventSnapshot(ctx context.Context, req *turn.TurnRequest) *sessionEventSnapshot {
	if x.sessions == nil || req == nil || req.SessionID == "" {
		return nil
	}
	events, err := x.sessions.ListEvents(ctx, req.SessionID, 0, maxEventLoad)
	if err != nil {
		return nil
	}
	decoded := make(map[uint64]*llm.Event, len(events))
	for i := range events {
		ev := &events[i]
		if ev.Kind != turnstore.EventKindMessage || ev.TurnID == req.TurnID {
			continue
		}
		msgEv, decErr := turnstore.RuntimeEventToLLM(ev)
		if decErr != nil {
			continue
		}
		decoded[ev.Sequence] = msgEv
	}
	return &sessionEventSnapshot{
		sessionID: req.SessionID,
		events:    events,
		decoded:   decoded,
	}
}

func (x *Executor) lookupSessionTaint(ctx context.Context, req *turn.TurnRequest, snapshot *sessionEventSnapshot) func() (turn.TaintMark, bool, error) {
	return func() (turn.TaintMark, bool, error) {
		if x.sessions == nil || req == nil || req.SessionID == "" {
			return turn.TaintMark{}, false, nil
		}
		if reader, ok := x.sessions.(turnstore.TaintReader); ok {
			return reader.SessionTaint(ctx, req.SessionID, req.TurnID, req.PrincipalID)
		}
		if snapshot != nil && snapshot.sessionID == req.SessionID {
			return sessionTaintFromEvents(snapshot.events, req.TurnID, req.PrincipalID)
		}
		events, err := x.sessions.ListEvents(ctx, req.SessionID, 0, maxEventLoad)
		if err != nil {
			return turn.TaintMark{}, false, err
		}
		return sessionTaintFromEvents(events, req.TurnID, req.PrincipalID)
	}
}

func (x *Executor) hasOtherPrincipalMark(ctx context.Context, req *turn.TurnRequest, snapshot *sessionEventSnapshot) bool {
	if x.sessions == nil || req == nil || req.SessionID == "" || req.PrincipalID == "" {
		return false
	}
	if checker, ok := x.sessions.(turnstore.OtherPrincipalMarkChecker); ok {
		found, err := checker.HasOtherPrincipalMark(ctx, req.SessionID, req.TurnID, req.PrincipalID)
		return err == nil && found
	}
	var events []turn.Event
	if snapshot != nil && snapshot.sessionID == req.SessionID {
		events = snapshot.events
	} else {
		var err error
		events, err = x.sessions.ListEvents(ctx, req.SessionID, 0, maxEventLoad)
		if err != nil {
			return false
		}
	}
	for i := range events {
		ev := &events[i]
		if ev.Kind != turn.EventKindSessionTainted || (req.TurnID != "" && ev.TurnID == req.TurnID) {
			continue
		}
		mark, ok := turn.DecodeTaintMark(ev.Payload)
		if ok && mark.Source == turn.TaintSourceOtherPrincipal && mark.Principal == req.PrincipalID {
			return true
		}
	}
	return false
}

func sessionTaintFromEvents(events []turn.Event, turnID, principalID string) (turn.TaintMark, bool, error) {
	var best turn.TaintMark
	var bestEff uint64
	var bestOwn uint64
	found := false
	for i := range events {
		ev := &events[i]
		if ev.Kind != turn.EventKindSessionTainted {
			continue
		}
		if turnID != "" && ev.TurnID == turnID {
			continue
		}
		mark, ok := turn.DecodeTaintMark(ev.Payload)
		if !ok {
			mark = turn.TaintMark{Source: turn.TaintSourceLegacy}
		}
		if mark.Source == turn.TaintSourceOtherPrincipal && principalID != "" && mark.Principal == principalID {
			continue
		}
		eff := ev.Sequence
		if mark.AtSequence > 0 {
			eff = uint64(mark.AtSequence)
		}
		if !found || eff < bestEff || (eff == bestEff && ev.Sequence < bestOwn) {
			best = mark
			bestEff = eff
			bestOwn = ev.Sequence
			found = true
		}
	}
	return best, found, nil
}

func contentFromParts(req *turn.TurnRequest, extraParts ...string) (*llm.Content, error) {
	var parts []*llm.Part
	for _, p := range req.Parts {
		if len(p.Image) > 0 {
			imageParts, err := imageContentParts(p.Image)
			if err != nil {
				return nil, err
			}
			parts = append(parts, imageParts...)
			continue
		}
		if len(p.Audio) > 0 || p.Source == turn.PartSourceVoiceTranscript {
			text := turn.RenderUntrustedVoiceTranscript(p.Source, p.Audio, p.Text)
			parts = append(parts, &llm.Part{Text: text})
			continue
		}
		if strings.TrimSpace(p.Text) == "" {
			continue
		}
		text := p.Text
		if p.Source != "" {
			text = turn.RenderUntrustedInput(p.Source, p.Text)
		}
		parts = append(parts, &llm.Part{Text: text})
	}
	if block := turn.RenderUntrustedRecall(req.UntrustedContext); strings.TrimSpace(block) != "" {
		parts = append(parts, &llm.Part{Text: block})
	}
	for _, extra := range extraParts {
		if strings.TrimSpace(extra) != "" {
			parts = append(parts, &llm.Part{Text: extra})
		}
	}
	if len(parts) == 0 {
		return nil, invalidArgument("turn has no input parts")
	}
	return &llm.Content{Parts: parts, Role: llm.RoleUser}, nil
}

func imageContentParts(envelope json.RawMessage) ([]*llm.Part, error) {
	part, err := vision.UnmarshalPart(envelope)
	if err != nil {
		return nil, invalidArgument("turn image reference is invalid")
	}
	out := []*llm.Part{{
		FileData: &llm.FileData{
			FileURI:  "artifact://" + part.ArtifactID,
			MIMEType: part.MIME,
		},
		PartMetadata: map[string]any{vision.PartMetadataKey: string(envelope)},
	}}
	if alt := strings.TrimSpace(part.AltText); alt != "" {
		out = append(out, &llm.Part{Text: alt})
	}
	return out, nil
}

type usageTracker struct {
	maxTokens int64
	exceeded  bool
	tokens    int64
}

func (u *usageTracker) add(ev *llm.Event) bool {
	if ev == nil || ev.Partial || ev.UsageMetadata == nil {
		return u.exceeded
	}
	u.tokens += int64(ev.UsageMetadata.TotalTokenCount)
	if u.maxTokens > 0 && u.tokens > u.maxTokens {
		u.exceeded = true
	}
	return u.exceeded
}

func errorTurnEvent(ev *llm.Event) turn.Event {
	defID, modelVersion := turnstore.EventModelMetadata(ev)
	return turn.Event{
		ProviderUsage:     marshalEventUsage(ev),
		ModelDefinitionID: defID,
		ModelVersion:      modelVersion,
	}
}

func marshalEventUsage(ev *llm.Event) json.RawMessage {
	if ev == nil || ev.UsageMetadata == nil {
		return nil
	}
	raw, err := json.Marshal(ev.UsageMetadata)
	if err != nil {
		return nil
	}
	return raw
}

func (x *Executor) resolveModel(ctx context.Context, definition *auraagent.Definition) (llm.LLM, error) {
	_, resolved, err := x.resolveModelWithName(ctx, definition)
	return resolved, err
}

func (x *Executor) resolveModelWithName(ctx context.Context, definition *auraagent.Definition) (string, llm.LLM, error) {
	modelName := x.modelName
	if definition.ModelRoute != "" {
		if x.modelForRoute == nil {
			return "", nil, invalidArgument("agent model route requires a route resolver")
		}
		routeModel, err := x.modelForRoute(definition.ModelRoute)
		if err != nil {
			return "", nil, fmt.Errorf("resolve model route %q: %w", definition.ModelRoute, err)
		}
		modelName = routeModel
	} else if x.modelForRoute != nil {
		routeModel, err := x.modelForRoute("")
		if err != nil {
			if modelName == "" {
				return "", nil, err
			}
		} else if routeModel != "" {
			modelName = routeModel
		}
	}
	if modelName == "" {
		return "", nil, auramodel.NoModelConfiguredError()
	}
	model, err := x.models.LLM(ctx, modelName)
	if err != nil {
		return "", nil, fmt.Errorf("resolve model %q: %w", modelName, err)
	}
	if x.adaptiveWrap != nil {
		wrapped, err := x.adaptiveWrap(ctx, definition, modelName, model)
		if err != nil {
			return "", nil, fmt.Errorf("wrap adaptive model %q: %w", modelName, err)
		}
		model = wrapped
	}
	return modelName, model, nil
}

func (x *Executor) toolsFor(definition *auraagent.Definition, class principal.Class, origin turn.Origin, extra *turnContext) []Tool {
	snap := x.snapshotOrCurrent(extra)
	if extra != nil && extra.webOnly != "" {
		webTools := x.webOnlyTools(snap, definition, class, extra.restriction)
		if extra.automationRun {
			if rt := newAutomationResultTool(); rt != nil {
				webTools = append(webTools, rt)
			}
		}
		return webTools
	}
	allowed, ok := definition.ListedTools(class)
	if !ok && class != "" && class != principal.ClassOwner {
		return nil
	}
	filtered := make([]Tool, 0, len(snap.tools))
	for _, t := range snap.tools {
		if extra != nil && extra.restriction != nil {
			if def, hasDef := snap.defsByName[t.Name()]; hasDef {
				if !allowsBuiltinUnderRestriction(&def, extra.restriction) {
					continue
				}
			} else {
				if extra.restriction.HasAllowedWhitelist() && !slices.Contains(extra.restriction.Allowed, t.Name()) {
					continue
				}
				risk := snap.risks[t.Name()]
				if extra.restriction.DenyDestructive && risk == auratools.RiskDestructive {
					continue
				}
				if extra.restriction.DenyTrustGrant && risk == auratools.RiskTrustGrant {
					continue
				}
			}
		}
		if plugin, owned := snap.pluginTools[t.Name()]; owned {
			if exposesPluginTool(definition, class, t.Name(), plugin) {
				filtered = append(filtered, t)
			}
			continue
		}
		if server, external := snap.externalServers[t.Name()]; external {
			if exposesExternalTool(definition, class, t.Name(), server) {
				filtered = append(filtered, t)
			}
			continue
		}
		if auratools.IsKnowledgeTool(t.Name()) {
			var scope []string
			if extra != nil {
				scope = extra.knowledgeScope
			}
			if exposesKnowledgeTool(definition, t.Name(), class, allowed, scope) {
				filtered = append(filtered, t)
			}
			continue
		}
		channel := snap.channelTools[t.Name()]
		if channel != "" && !originOnChannel(origin, channel) {
			continue
		}
		if snap.optIn[t.Name()] {
			if origin == turn.OriginChild && extra != nil && extra.restriction != nil && definition.EffectiveToolsPolicy() != auraagent.ToolsPolicyNone && slices.Contains(extra.restriction.Allowed, t.Name()) && !snap.orchestration[t.Name()] {
				filtered = append(filtered, t)
				continue
			}
			if !definition.AllowsOptInTool(class, t.Name(), channel != "" || ownerListed(snap, t.Name(), origin)) {
				continue
			}
			filtered = append(filtered, t)
			continue
		}
		if definition.OffersPlainTool(class, t.Name()) {
			filtered = append(filtered, t)
		}
	}
	filtered = append(filtered, x.listedOperationTools(definition, class, origin, extra, allowed)...)
	out := filtered
	if extra != nil && extra.restriction != nil && extra.restriction.AccessLook {
		for _, t := range out {
			if def, ok := snap.defsByName[t.Name()]; ok {
				if auratools.IsPrivateReadTool(builtinToToolsDef(&def)) {
					extra.restriction.DisableBoundedQueryRelief = true
					break
				}
			} else if t.Name() != "web_fetch" && t.Name() != "web_search" && t.Name() != auratools.AutomationResultToolName {
				extra.restriction.DisableBoundedQueryRelief = true
				break
			}
		}
	}
	if extra != nil && extra.automationRun {
		if rt := newAutomationResultTool(); rt != nil {
			out = append(out, rt)
		}
	}
	return out
}

func ownerListed(snap *toolCatalogSnapshot, name string, origin turn.Origin) bool {
	return snap.ownerOptIn[name] && origin != turn.OriginChild && origin != turn.OriginWorkflow
}

func exposesKnowledgeTool(definition *auraagent.Definition, name string, class principal.Class, allowed, knowledge []string) bool {
	if len(knowledge) == 0 {
		return false
	}
	if class == "" || class == principal.ClassOwner {
		return definition.EffectiveToolsPolicy() != auraagent.ToolsPolicyNone
	}
	return slices.Contains(allowed, name)
}

func originOnChannel(origin turn.Origin, channel string) bool {
	head, _, found := strings.Cut(string(origin), ":")
	return found && head == channel
}

func exposesExternalTool(definition *auraagent.Definition, class principal.Class, toolName, server string) bool {
	if class == principal.ClassPublic {
		return false
	}
	if class == "" {
		class = principal.ClassOwner
	}
	return definition.AllowsTool(class, &auratools.Definition{Name: toolName, Server: server})
}

func exposesPluginTool(definition *auraagent.Definition, class principal.Class, toolName, plugin string) bool {
	if class == "" {
		class = principal.ClassOwner
	}
	return definition.AllowsTool(class, &auratools.Definition{
		Name:   toolName,
		Plugin: &auratools.PluginRef{ID: plugin},
	})
}

func assembleSystemInstruction(definition *auraagent.Definition, ownerContext string, extra *turnContext) string {
	instruction := definition.Instructions
	if extra.webOnly != "" {
		instruction = extra.webOnly
	} else if extra.auraCore != "" || ownerContext != "" || extra.projectContext != "" {
		var parts []string
		if extra.auraCore != "" {
			parts = append(parts, extra.auraCore)
		}
		if ownerContext != "" {
			parts = append(parts, ownerContext)
		}
		if extra.projectContext != "" {
			parts = append(parts, extra.projectContext)
		}
		if soul := strings.TrimSpace(definition.Instructions); soul != "" {
			parts = append(parts, soul)
		}
		instruction = strings.Join(parts, "\n\n")
	}
	if extra.plan != nil && extra.plan.description != "" {
		instruction = strings.TrimSpace(instruction + "\n\n" + extra.plan.description)
	}
	if extra.webOnly == "" {
		instruction = strings.TrimSpace(instruction) + "\n\n" + turn.RecallEvidenceCaveat
	}
	if extra.compactionEnabled {
		instruction = strings.TrimSpace(instruction) + "\n\n" + turn.CompactionSummaryCaveat
	}
	if extra.automationRun {
		instruction = strings.TrimSpace(instruction) + "\n\n" + automationResultInstruction
	}
	return appendTurnProtocol(instruction, extra.askQuestionAvailable)
}

const askQuestionToolName = "ask_question"

func askQuestionAvailableForTurn(req *turn.TurnRequest, plan *operationPlan) bool {
	if req == nil || req.PrincipalClass != principal.ClassOwner || req.WebOnly {
		return false
	}
	if !isInteractiveAskQuestionOrigin(req.Origin) {
		return false
	}
	return planExposesTool(plan, askQuestionToolName)
}

func isInteractiveAskQuestionOrigin(origin turn.Origin) bool {
	if origin == turn.OriginTerminal || origin == turn.OriginHTTP || origin == turn.OriginApp {
		return true
	}
	return origin.OnChannel(string(turn.OriginApp)) ||
		origin.OnChannel("telegram") ||
		origin.OnChannel("discord")
}

func planExposesTool(plan *operationPlan, name string) bool {
	if plan == nil {
		return false
	}
	if plan.coreNames[name] {
		return true
	}
	for _, t := range plan.core {
		if t != nil && t.Name() == name {
			return true
		}
	}
	if _, deferred := plan.authorizedDeferred[name]; deferred {
		return true
	}
	return plan.searchToolName == auratools.OperationSearchToolName && plan.visible != nil && plan.visible(name)
}

func buildAgent(name string, definition *auraagent.Definition, model llm.LLM, tools []Tool, gate BeforeToolCallback, ownerContext string, extra *turnContext) (*turnLoop, error) {
	if strings.TrimSpace(name) == "" {
		return nil, invalidArgument("agent name must not be empty")
	}
	if model == nil {
		return nil, invalidArgument("model must not be nil")
	}
	instruction := assembleSystemInstruction(definition, ownerContext, extra)
	var toolsets []Toolset
	if extra.plan != nil && extra.plan.toolset != nil {
		toolsets = append(toolsets, extra.plan.toolset)
	}
	var beforeModel []BeforeModelCallback
	if extra.checkEventsErr != nil {
		check := extra.checkEventsErr
		beforeModel = append(beforeModel, func(_ context.Context, _ *CallMeta, _ *llm.LLMRequest) (*llm.LLMResponse, error) {
			return nil, check()
		})
	}
	beforeModel = append(
		beforeModel,
		withUntrustedContextAndBudget(extra.blocks, extra.logger, extra.turnID, extra.sessionID, extra.budgetProvider),
	)
	if extra.microCompactor != nil {
		beforeModel = append(
			beforeModel,
			withMicroCompaction(extra.microCompactor, extra.microCompactObserver, extra.effectiveBudget, extra.sessionID),
		)
	}
	beforeModel = append(
		beforeModel,
		withToolImageAttachments(extra.toolImages),
		withLoopReflectionNudge(extra.toolBudget),
	)
	var isAuthorizedDeferred func(name string) bool
	var searchToolName string
	if extra.plan != nil && extra.plan.searchToolName != "" {
		searchToolName = extra.plan.searchToolName
		switch searchToolName {
		case auratools.ToolSearchToolName:
			if len(extra.plan.authorizedDeferred) > 0 {
				deferred := extra.plan.authorizedDeferred
				isAuthorizedDeferred = func(name string) bool {
					_, ok := deferred[name]
					return ok
				}
			}
		case auratools.OperationSearchToolName:
			if extra.plan.visible != nil {
				isAuthorizedDeferred = extra.plan.visible
			}
		}
	}
	var effortState *directEffortState
	if extra.directEffort != nil {
		effortState = &directEffortState{}
		beforeModel = append(beforeModel, withReasoningEffort(extra.directEffort, effortState))
	}
	return &turnLoop{
		agentName:               name,
		description:             definition.Description,
		instruction:             instruction,
		suppressDefaultIdentity: extra.auraCore != "",
		model:                   model,
		tools:                   tools,
		toolsets:                toolsets,
		beforeModel:             beforeModel,
		beforeTool:              gate,
		isAuthorizedDeferred:    isAuthorizedDeferred,
		searchToolName:          searchToolName,
		effortState:             effortState,
	}, nil
}

func (x *Executor) beforeTool(ctx context.Context, meta *CallMeta, t Tool, args map[string]any) (map[string]any, error) {
	if meta == nil {
		meta = &CallMeta{}
	}
	callCtx := ctx
	var callDeadline time.Time
	callKey := hookCallKey(callCtx, meta)
	if budget := turnToolBudgetFromContext(ctx); budget != nil {
		slot, _ := toolcall.From(ctx)
		decision, err := budget.check(ctx, slot, t.Name(), meta.FunctionCallID, args)
		if err != nil {
			return nil, err
		}
		if !decision.allowed {
			if state := turnHookStateFromContext(callCtx); state != nil {
				state.markToolSkipped(callKey)
			}
			return decision.refusal, nil
		}
		if !decision.softDeadline.IsZero() {
			callDeadline = decision.softDeadline
			if _, scoped := durable.TurnScopeFrom(ctx); !scoped || x.builtinsFor(t.Name()) == nil {
				var cancel context.CancelFunc
				callCtx, cancel = context.WithDeadline(ctx, decision.softDeadline)
				defer cancel()
			}
		}
	}
	var forceApprovalReason string
	if x.hooks != nil {
		access := turnAccessFromContext(callCtx)
		callID := cmp.Or(meta.FunctionCallID, meta.InvocationID)
		in := &hooks.PreToolInput{
			SessionID:     meta.SessionID,
			TurnID:        cmp.Or(turnIDFromContext(callCtx), meta.InvocationID),
			AgentID:       access.agentID,
			Origin:        string(access.origin),
			ToolName:      t.Name(),
			CallID:        callID,
			Arguments:     args,
			IsMutating:    x.isMutatingTool(t.Name()),
			WorkspaceRoot: effectiveHookWorkspaceRoot(callCtx),
		}
		dec, recs, hookErr := runPreToolHook(callCtx, x.hooks, in, callKey)
		if state := turnHookStateFromContext(callCtx); state != nil {
			state.appendRecords(callCtx, "pre:"+callKey, recs)
		}
		if hookErr != nil {
			return nil, hookErr
		}
		switch dec.Decision {
		case hooks.DecisionDeny:
			if state := turnHookStateFromContext(callCtx); state != nil {
				state.markToolSkipped(callKey)
			}
			return map[string]any{
				"error":           cmp.Or(dec.Reason, "tool call blocked by hook"),
				"blocked_by_hook": dec.HookID,
			}, nil
		case hooks.DecisionRequireApproval:
			forceApprovalReason = cmp.Or(dec.Reason, dec.HookID)
		}
	}
	if t.Name() == auratools.ToolSearchToolName || t.Name() == auratools.AutomationResultToolName {
		if forceApprovalReason != "" {
			return nil, codedError(turn.ErrorCodePolicyDenied, "tool call requires approval by hook: "+forceApprovalReason, nil)
		}
		if rt, ok := t.(RunnableTool); ok {
			return rt.Run(callCtx, meta, args)
		}
	}
	if x.builtinsFor(t.Name()) != nil {
		return x.executeBuiltinToolWithApproval(callCtx, meta, t.Name(), args, callDeadline, forceApprovalReason)
	}
	if forceApprovalReason != "" {
		return nil, codedError(turn.ErrorCodePolicyDenied, "tool call requires approval by hook: "+forceApprovalReason, nil)
	}
	if err := x.toolGate(callCtx, meta, t.Name(), args); err != nil {
		return nil, err
	}
	if rt, ok := t.(RunnableTool); ok {
		return rt.Run(callCtx, meta, args)
	}
	return args, nil
}

func (x *Executor) afterTool(ctx context.Context, meta *CallMeta, t Tool, args, out map[string]any) (map[string]any, error) {
	if meta == nil {
		meta = &CallMeta{}
	}
	callKey := hookCallKey(ctx, meta)
	state := turnHookStateFromContext(ctx)
	if state != nil && state.consumeToolSkipped(callKey) {
		return out, nil
	}
	wsRoot := effectiveHookWorkspaceRoot(ctx)
	isMutating := x.isMutatingTool(t.Name())
	if isMutating && state != nil {
		state.recordMutation(t.Name(), args, wsRoot)
	}
	if x.hooks == nil {
		return out, nil
	}
	access := turnAccessFromContext(ctx)
	callID := cmp.Or(meta.FunctionCallID, meta.InvocationID)
	in := &hooks.PostToolInput{
		SessionID:     meta.SessionID,
		TurnID:        cmp.Or(turnIDFromContext(ctx), meta.InvocationID),
		AgentID:       access.agentID,
		Origin:        string(access.origin),
		ToolName:      t.Name(),
		CallID:        callID,
		Arguments:     args,
		Result:        out,
		IsMutating:    isMutating,
		WorkspaceRoot: wsRoot,
	}
	dec, recs, err := runPostToolHook(ctx, x.hooks, in, callKey)
	if state != nil {
		state.appendRecords(ctx, "post:"+callKey, recs)
	}
	if err != nil {
		return nil, err
	}
	if len(dec.Bundles) > 0 {
		out["hook_diagnostics"] = dec.Bundles
	}
	return out, nil
}

func (x *Executor) verifyStop(ctx context.Context, meta *CallMeta, step, attempt, maxRetries int, finalText string) (StopVerifierOutcome, error) {
	if x.hooks == nil {
		return StopVerifierOutcome{}, nil
	}
	if meta == nil {
		meta = &CallMeta{}
	}
	state := turnHookStateFromContext(ctx)
	mutated, mutatedTools, changedPaths := state.mutationSnapshot()
	access := turnAccessFromContext(ctx)
	in := &hooks.StopInput{
		SessionID:     meta.SessionID,
		TurnID:        cmp.Or(turnIDFromContext(ctx), meta.InvocationID),
		AgentID:       access.agentID,
		Origin:        string(access.origin),
		Attempt:       attempt,
		MaxRetries:    maxRetries,
		Mutated:       mutated,
		MutatedTools:  mutatedTools,
		ChangedPaths:  changedPaths,
		FinalText:     finalText,
		WorkspaceRoot: effectiveHookWorkspaceRoot(ctx),
	}
	dec, recs, matched, err := runStopHook(ctx, x.hooks, in, step)
	if err != nil {
		if state != nil {
			state.appendRecords(ctx, fmt.Sprintf("stop:%06d", step), recs)
		}
		return StopVerifierOutcome{}, err
	}
	if !matched {
		return StopVerifierOutcome{}, nil
	}
	if dec.Decision == hooks.DecisionBlock && attempt > maxRetries {
		if len(recs) > 0 {
			recs[len(recs)-1].Exhausted = true
		} else {
			recs = append(recs, hooks.EvaluationRecord{
				HookID:    dec.HookID,
				Event:     string(hooks.EventStop),
				Decision:  hooks.DecisionBlock,
				Reason:    dec.Reason,
				Exhausted: true,
			})
		}
	}
	if state != nil {
		state.appendRecords(ctx, fmt.Sprintf("stop:%06d", step), recs)
	}
	if dec.Decision == hooks.DecisionBlock {
		return StopVerifierOutcome{
			Matched:  true,
			Block:    true,
			Feedback: formatStopVerifierFeedback(&dec, attempt, maxRetries),
		}, nil
	}
	return StopVerifierOutcome{Matched: true, Block: false}, nil
}

func (x *Executor) isMutatingTool(toolName string) bool {
	if _, def, found := x.lookupBuiltinDefinition(toolName); found {
		return def.StateChanging || def.Risk == auratools.RiskChange || def.Risk == auratools.RiskDestructive
	}
	return isKnownMutatingToolName(toolName)
}

type pinnedModelErrorAdapter struct {
	inner llm.LLM
	code  turn.ErrorCode
}

func (a *pinnedModelErrorAdapter) Name() string {
	return a.inner.Name()
}

func (a *pinnedModelErrorAdapter) Capabilities() (auramodel.Capabilities, bool) {
	if provider, ok := a.inner.(interface {
		Capabilities() (auramodel.Capabilities, bool)
	}); ok {
		return provider.Capabilities()
	}
	return auramodel.Capabilities{}, false
}

func (a *pinnedModelErrorAdapter) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		for resp, err := range a.inner.GenerateContent(ctx, req, stream) {
			if err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || fault.HasCode(err, halt.ErrorCodeAuraStopped) {
					yield(nil, err)
					return
				}
				yield(nil, codedError(a.code, "selected model is unavailable", err))
				return
			}
			if !yield(resp, nil) {
				return
			}
		}
	}
}
