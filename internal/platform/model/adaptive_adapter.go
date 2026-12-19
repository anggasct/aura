package model

import (
	"context"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
)

type AdaptiveRouteOptions struct {
	Name           string
	FastRouteName  string
	FastRoute      ModelRoute
	FastAdapter    llm.LLM
	DeepRouteName  string
	DeepRoute      ModelRoute
	DeepAdapter    llm.LLM
	Definitions    map[string]Definition
	Providers      map[string]ProviderPreset
	Circuits       *CircuitManager
	Policy         AdaptiveConfig
	Logger         *slog.Logger
	Observer       func(ctx context.Context, decision AdaptiveDecision)
	EffortObserver func(ctx context.Context, decision EffortDecision)
}

type AdaptiveRouteAdapter struct {
	name             string
	fastRouteName    string
	fastRoute        ModelRoute
	fastAdapter      llm.LLM
	deepRouteName    string
	deepRoute        ModelRoute
	deepAdapter      llm.LLM
	definitions      map[string]Definition
	providers        map[string]ProviderPreset
	circuits         *CircuitManager
	shortPromptRunes int
	maxHistoryMsgs   int
	escalateToolIter int
	escalateOnFail   bool
	forceDeepTools   map[string]bool
	forceDeepOrigins map[string]bool
	effortPolicy     *EffortPolicyConfig
	logger           *slog.Logger
	observer         func(ctx context.Context, decision AdaptiveDecision)
	effortObserver   func(ctx context.Context, decision EffortDecision)
}

func NewAdaptiveRouteAdapter(opts *AdaptiveRouteOptions) (*AdaptiveRouteAdapter, error) {
	if opts == nil {
		return nil, newError(ErrorCodeInvalidArgument, "", "", "adaptive route options must not be nil")
	}
	if opts.FastAdapter == nil || opts.DeepAdapter == nil {
		return nil, newError(ErrorCodeInvalidArgument, "", "", "adaptive route requires both fast and deep adapters")
	}
	name := opts.Name
	if name == "" {
		name = opts.DeepRouteName
	}
	forceTools := make(map[string]bool)
	for _, t := range opts.Policy.EffectiveForceDeepTools() {
		forceTools[t] = true
	}
	forceOrigins := make(map[string]bool)
	for _, o := range opts.Policy.EffectiveForceDeepOrigins() {
		forceOrigins[o] = true
	}
	return &AdaptiveRouteAdapter{
		name:             name,
		fastRouteName:    opts.FastRouteName,
		fastRoute:        opts.FastRoute,
		fastAdapter:      opts.FastAdapter,
		deepRouteName:    opts.DeepRouteName,
		deepRoute:        opts.DeepRoute,
		deepAdapter:      opts.DeepAdapter,
		definitions:      opts.Definitions,
		providers:        opts.Providers,
		circuits:         opts.Circuits,
		shortPromptRunes: opts.Policy.EffectiveShortPromptRunes(),
		maxHistoryMsgs:   opts.Policy.EffectiveMaxFastHistoryMessages(),
		escalateToolIter: opts.Policy.EffectiveEscalateOnToolIteration(),
		escalateOnFail:   opts.Policy.EffectiveEscalateOnFastFailure(),
		forceDeepTools:   forceTools,
		forceDeepOrigins: forceOrigins,
		effortPolicy:     opts.Policy.Effort,
		logger:           opts.Logger,
		observer:         opts.Observer,
		effortObserver:   opts.EffortObserver,
	}, nil
}

func (a *AdaptiveRouteAdapter) Name() string {
	if a == nil {
		return ""
	}
	return a.name
}

func (a *AdaptiveRouteAdapter) Capabilities() (Capabilities, bool) {
	if a == nil {
		return Capabilities{}, false
	}
	if provider, ok := a.deepAdapter.(interface{ Capabilities() (Capabilities, bool) }); ok {
		if caps, ok := provider.Capabilities(); ok {
			return caps, true
		}
	}
	return routeCapabilities(a.deepRoute, a.definitions)
}

func (a *AdaptiveRouteAdapter) SupportsVision() bool {
	if a == nil {
		return false
	}
	return adapterSupportsVision(a.fastAdapter, a.fastRoute, a.definitions) ||
		adapterSupportsVision(a.deepAdapter, a.deepRoute, a.definitions)
}

func adapterSupportsVision(adapter llm.LLM, route ModelRoute, definitions map[string]Definition) bool {
	if adapter != nil {
		if checker, ok := adapter.(interface{ SupportsVision() bool }); ok {
			return checker.SupportsVision()
		}
		if provider, ok := adapter.(interface{ Capabilities() (Capabilities, bool) }); ok {
			if caps, found := provider.Capabilities(); found {
				return caps.Vision
			}
		}
	}
	return routeSupportsVision(route, definitions)
}

func (a *AdaptiveRouteAdapter) Decide(ctx context.Context, req *llm.LLMRequest) AdaptiveDecision {
	if !a.fastSatisfiesCapabilities(req) {
		return AdaptiveDecision{Tier: TierHintDeep, Route: a.deepRouteName, Reason: AdaptiveReasonCapabilityGate}
	}
	hints := AdaptiveHintsFromContext(ctx)
	if (hints.EffortHint == EffortHigh || hints.EffortHint == EffortMax) && !a.fastSupportsReasoning() {
		return AdaptiveDecision{Tier: TierHintDeep, Route: a.deepRouteName, Reason: AdaptiveReasonEffortOverride}
	}
	if hints.TierHint == TierHintDeep {
		return AdaptiveDecision{Tier: TierHintDeep, Route: a.deepRouteName, Reason: AdaptiveReasonOwnerOverrideDeep}
	}
	if a.fastCircuitsAllOpen() {
		return AdaptiveDecision{Tier: TierHintDeep, Route: a.deepRouteName, Reason: AdaptiveReasonFastCircuitOpen}
	}
	if hints.TierHint == TierHintFast {
		return AdaptiveDecision{Tier: TierHintFast, Route: a.fastRouteName, Reason: AdaptiveReasonOwnerOverrideFast}
	}
	if hints.Origin != "" && a.forceDeepOrigins[hints.Origin] {
		return AdaptiveDecision{Tier: TierHintDeep, Route: a.deepRouteName, Reason: AdaptiveReasonOriginDeep}
	}
	if hints.HasSkillPin {
		return AdaptiveDecision{Tier: TierHintDeep, Route: a.deepRouteName, Reason: AdaptiveReasonSkillActive}
	}
	if req != nil {
		toolRounds, hasComplexTool := inspectToolHistory(req.Contents, a.forceDeepTools)
		if toolRounds >= a.escalateToolIter {
			return AdaptiveDecision{Tier: TierHintDeep, Route: a.deepRouteName, Reason: AdaptiveReasonToolIterationEscalate}
		}
		if hasComplexTool {
			return AdaptiveDecision{Tier: TierHintDeep, Route: a.deepRouteName, Reason: AdaptiveReasonComplexToolActive}
		}
		if len(req.Contents) > a.maxHistoryMsgs {
			return AdaptiveDecision{Tier: TierHintDeep, Route: a.deepRouteName, Reason: AdaptiveReasonHistoryDepth}
		}
		if isComplexLatestUserPrompt(req.Contents, a.shortPromptRunes) {
			return AdaptiveDecision{Tier: TierHintDeep, Route: a.deepRouteName, Reason: AdaptiveReasonPromptComplexity}
		}
	}
	return AdaptiveDecision{Tier: TierHintFast, Route: a.fastRouteName, Reason: AdaptiveReasonSimpleTurn}
}

func (a *AdaptiveRouteAdapter) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		reqCtx, budget, err := a.ensureSharedBudget(ctx)
		if err != nil {
			yield(nil, err)
			return
		}
		decision := a.Decide(reqCtx, req)
		if decision.Tier == TierHintDeep {
			effortDecision := a.resolveEffort(reqCtx, req, decision, a.deepSupportsReasoning(), false)
			deepReq := a.prepareEffortRequest(req, effortDecision)
			deepCtx := WithEffortDecision(reqCtx, effortDecision)
			a.emitDecision(reqCtx, decision)
			a.emitEffortDecision(reqCtx, effortDecision)
			a.streamFrom(deepCtx, a.deepAdapter, deepReq, stream, decision, effortDecision, a.deepRoute, yield)
			return
		}

		fastEffort := a.resolveEffort(reqCtx, req, decision, a.fastSupportsReasoning(), true)
		fastReq := a.prepareEffortRequest(req, fastEffort)
		fastCtx := WithEffortDecision(reqCtx, fastEffort)

		emittedPartial := false
		var finalResp *llm.LLMResponse
		var fastErr error
		for resp, err := range a.fastAdapter.GenerateContent(fastCtx, fastReq, stream) {
			if err != nil {
				fastErr = err
				break
			}
			if resp == nil {
				continue
			}
			if resp.Partial {
				emittedPartial = true
				if !yield(resp, nil) {
					return
				}
				continue
			}
			finalResp = resp
		}

		shouldEscalate := a.escalateOnFail &&
			!emittedPartial &&
			((fastErr != nil && isEscalatableFastError(fastErr)) || (fastErr == nil && isMalformedOrEmptyResponse(finalResp))) &&
			(budget == nil || (budget.CheckActive(reqCtx) == nil && budget.CanAttempt(reqCtx) == nil))

		if shouldEscalate {
			escalated := AdaptiveDecision{
				Tier:      TierHintDeep,
				Route:     a.deepRouteName,
				Reason:    AdaptiveReasonFastFailureEscalated,
				Escalated: true,
			}
			deepEffort := a.resolveEffort(reqCtx, req, escalated, a.deepSupportsReasoning(), false)
			deepReq := a.prepareEffortRequest(req, deepEffort)
			deepCtx := WithEffortDecision(reqCtx, deepEffort)
			a.emitDecision(reqCtx, escalated)
			a.emitEffortDecision(reqCtx, deepEffort)
			a.streamFrom(deepCtx, a.deepAdapter, deepReq, stream, escalated, deepEffort, a.deepRoute, yield)
			return
		}

		if fastEffort.Escalated {
			if sig := AdaptiveHintsFromContext(reqCtx).StepSignals; sig != nil {
				sig.RaiseFloor(fastEffort.Level, fastEffort.Reason)
			}
		}
		a.emitDecision(reqCtx, decision)
		a.emitEffortDecision(reqCtx, fastEffort)
		if fastErr != nil {
			var errResp *llm.LLMResponse
			if finalResp != nil {
				errResp = stampAdaptiveResponse(finalResp, decision, fastEffort, a.fastRoute)
			}
			yield(errResp, fastErr)
			return
		}
		if finalResp != nil {
			yield(stampAdaptiveResponse(finalResp, decision, fastEffort, a.fastRoute), nil)
		}
	}
}

func (a *AdaptiveRouteAdapter) ensureSharedBudget(ctx context.Context) (context.Context, *InvocationBudget, error) {
	if existing := BudgetFromContext(ctx); existing != nil {
		return ctx, existing, nil
	}
	fastAttempts := a.fastRoute.MaxProviderAttempts
	if fastAttempts <= 0 {
		fastAttempts = max(len(a.fastRoute.Candidates), 1)
	}
	deepAttempts := a.deepRoute.MaxProviderAttempts
	if deepAttempts <= 0 {
		deepAttempts = DefaultModelRouteMaxProviderAttempts
	}
	delayBudget := time.Duration(a.deepRoute.RetryDelayBudget)
	if delayBudget <= 0 {
		delayBudget = DefaultModelRouteRetryDelayBudget
	}
	budget, err := NewInvocationBudget(BudgetParams{
		MaxAttempts:      fastAttempts + deepAttempts,
		RetryDelayBudget: delayBudget,
		CostCeilingUSD:   a.deepRoute.CostBudgetUSD,
	})
	if err != nil {
		return ctx, nil, err
	}
	return WithInvocationBudget(ctx, budget), budget, nil
}

func (a *AdaptiveRouteAdapter) streamFrom(
	ctx context.Context,
	adapter llm.LLM,
	req *llm.LLMRequest,
	stream bool,
	decision AdaptiveDecision,
	effort EffortDecision,
	route ModelRoute,
	yield func(*llm.LLMResponse, error) bool,
) {
	for resp, err := range adapter.GenerateContent(ctx, req, stream) {
		if err != nil {
			yield(resp, err)
			return
		}
		if resp != nil && !resp.Partial {
			resp = stampAdaptiveResponse(resp, decision, effort, route)
		}
		if !yield(resp, nil) {
			return
		}
	}
}

func (a *AdaptiveRouteAdapter) emitEffortDecision(ctx context.Context, decision EffortDecision) {
	if a.effortObserver != nil {
		a.effortObserver(ctx, decision)
	}
}

func (a *AdaptiveRouteAdapter) fastSupportsReasoning() bool {
	return adapterSupportsReasoning(a.fastAdapter, a.fastRoute, a.definitions)
}

func (a *AdaptiveRouteAdapter) deepSupportsReasoning() bool {
	return adapterSupportsReasoning(a.deepAdapter, a.deepRoute, a.definitions)
}

func adapterSupportsReasoning(adapter llm.LLM, route ModelRoute, definitions map[string]Definition) bool {
	if adapter != nil {
		if provider, ok := adapter.(interface{ Capabilities() (Capabilities, bool) }); ok {
			if caps, found := provider.Capabilities(); found {
				return caps.Reasoning
			}
		}
	}
	if caps, found := routeCapabilities(route, definitions); found {
		return caps.Reasoning
	}
	return false
}

func (a *AdaptiveRouteAdapter) resolveEffort(ctx context.Context, req *llm.LLMRequest, decision AdaptiveDecision, reasoningSupported, skipCommitFloor bool) EffortDecision {
	hints := AdaptiveHintsFromContext(ctx)
	var hasComplexTool, complexPrompt bool
	if req != nil {
		_, hasComplexTool = inspectToolHistory(req.Contents, a.forceDeepTools)
		complexPrompt = isComplexLatestUserPrompt(req.Contents, a.shortPromptRunes)
	}
	return ResolveEffort(&EffortResolveInput{
		EffortHint:              hints.EffortHint,
		PersonaEffort:           hints.PersonaEffort,
		Policy:                  a.effortPolicy,
		Tier:                    decision.Tier,
		FastFailureEscalated:    decision.Reason == AdaptiveReasonFastFailureEscalated,
		ComplexPrompt:           complexPrompt,
		HasSkillPin:             hints.HasSkillPin,
		ForceDeepOrigin:         hints.Origin != "" && a.forceDeepOrigins[hints.Origin],
		HasComplexTool:          hasComplexTool,
		EscalateOnToolIteration: a.escalateToolIter,
		Signals:                 hints.StepSignals,
		ReasoningSupported:      reasoningSupported,
		SkipCommitFloor:         skipCommitFloor,
	})
}

func (a *AdaptiveRouteAdapter) prepareEffortRequest(req *llm.LLMRequest, decision EffortDecision) *llm.LLMRequest {
	if req == nil || decision.Reason == EffortReasonCapabilityDisabled {
		return req
	}
	var budgets map[string]int32
	if a.effortPolicy != nil {
		budgets = a.effortPolicy.Budgets
	}
	tc := ThinkingConfigForEffort(decision.Level, budgets)
	if tc == nil {
		return req
	}
	return cloneRequestWithThinking(req, tc)
}

func (a *AdaptiveRouteAdapter) emitDecision(ctx context.Context, decision AdaptiveDecision) {
	if a.observer != nil {
		a.observer(ctx, decision)
	}
	if a.logger != nil {
		a.logger.DebugContext(ctx, "adaptive model route selected",
			"component", "model",
			"tier", string(decision.Tier),
			"route", decision.Route,
			"reason", decision.Reason,
			"escalated", decision.Escalated,
		)
	}
}

func (a *AdaptiveRouteAdapter) fastSatisfiesCapabilities(req *llm.LLMRequest) bool {
	if len(a.fastRoute.Candidates) == 0 {
		return true
	}
	pred := PredicateForRequest(req)
	if est := estimateRequestTokens(req); est > 0 {
		pred.MinContextTokens = max(pred.MinContextTokens, est)
	}
	for _, candidate := range a.fastRoute.Candidates {
		def, ok := a.definitions[candidate]
		if !ok {
			continue
		}
		if ValidateCandidate(candidate, &def, &pred) == nil {
			return true
		}
	}
	return false
}

func (a *AdaptiveRouteAdapter) fastCircuitsAllOpen() bool {
	if a.circuits == nil || len(a.fastRoute.Candidates) == 0 {
		return false
	}
	checked := 0
	for _, candidate := range a.fastRoute.Candidates {
		def, ok := a.definitions[candidate]
		if !ok {
			continue
		}
		checked++
		if a.circuits.canAllow(a.circuitKeyFor(candidate, &def)) {
			return false
		}
	}
	return checked > 0
}

func (a *AdaptiveRouteAdapter) circuitKeyFor(candidate string, def *Definition) string {
	baseURL := def.BaseURL
	models := Config{Providers: a.providers}
	if resolved, err := models.ResolveDefinition(def); err == nil {
		baseURL = resolved.BaseURL
	}
	return FormatCircuitKey(candidate, baseURL)
}

func estimateRequestTokens(req *llm.LLMRequest) int {
	if req == nil {
		return 0
	}
	totalBytes := 0
	if req.Config != nil && req.Config.SystemInstruction != nil {
		for _, p := range req.Config.SystemInstruction.Parts {
			if p != nil {
				totalBytes += len(p.Text)
			}
		}
	}
	for _, c := range req.Contents {
		if c == nil {
			continue
		}
		for _, p := range c.Parts {
			if p == nil {
				continue
			}
			totalBytes += len(p.Text)
		}
	}
	if totalBytes == 0 {
		return 0
	}
	return (totalBytes / 4) + 256
}

func inspectToolHistory(contents []*llm.Content, forceDeepTools map[string]bool) (toolRounds int, hasComplexTool bool) {
	for _, content := range contents {
		if content == nil {
			continue
		}
		sawResp := false
		for _, part := range content.Parts {
			if part == nil {
				continue
			}
			if part.FunctionResponse != nil {
				sawResp = true
			}
			if part.FunctionCall != nil && forceDeepTools[part.FunctionCall.Name] {
				hasComplexTool = true
			}
		}
		if sawResp {
			toolRounds++
		}
	}
	return toolRounds, hasComplexTool
}

func isComplexLatestUserPrompt(contents []*llm.Content, maxRunes int) bool {
	for i := len(contents) - 1; i >= 0; i-- {
		c := contents[i]
		if c == nil || (c.Role != "" && c.Role != llm.RoleUser) {
			continue
		}
		var b strings.Builder
		for _, p := range c.Parts {
			if p != nil && p.Text != "" {
				b.WriteString(p.Text)
			}
		}
		text := b.String()
		if text == "" {
			continue
		}
		if utf8.RuneCountInString(text) > maxRunes || strings.Contains(text, "```") {
			return true
		}
		return false
	}
	return false
}

func isEscalatableFastError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if fault.HasCode(err, ErrorCodeDeadlineExceeded) || fault.HasCode(err, ErrorCodeBudgetExceeded) {
		return false
	}
	return true
}

func isMalformedOrEmptyResponse(resp *llm.LLMResponse) bool {
	if resp == nil {
		return true
	}
	if resp.Content == nil || len(resp.Content.Parts) == 0 {
		return true
	}
	hasUseful := false
	for _, p := range resp.Content.Parts {
		if p == nil {
			continue
		}
		if p.FunctionCall != nil {
			if strings.TrimSpace(p.FunctionCall.Name) == "" {
				return true
			}
			hasUseful = true
			continue
		}
		if strings.TrimSpace(p.Text) != "" || p.InlineData != nil || p.FileData != nil {
			hasUseful = true
		}
	}
	return !hasUseful
}

func stampAdaptiveResponse(resp *llm.LLMResponse, decision AdaptiveDecision, effort EffortDecision, route ModelRoute) *llm.LLMResponse {
	if resp == nil {
		return nil
	}
	cloned := *resp
	meta := make(map[string]any, len(resp.CustomMetadata)+7)
	maps.Copy(meta, resp.CustomMetadata)
	existingModelDefID, _ := meta["model_definition_id"].(string)
	if strings.TrimSpace(existingModelDefID) == "" && len(route.Candidates) == 1 && strings.TrimSpace(route.Candidates[0]) != "" {
		meta["model_definition_id"] = route.Candidates[0]
	}
	meta["adaptive_tier"] = string(decision.Tier)
	meta["adaptive_reason"] = decision.Reason
	meta["adaptive_escalated"] = decision.Escalated
	meta["effort_level"] = string(effort.Level)
	meta["effort_reason"] = effort.Reason
	meta["effort_escalated"] = effort.Escalated
	cloned.CustomMetadata = meta
	return &cloned
}

func SingleCandidateRoute(candidate string) ModelRoute {
	return ModelRoute{
		Candidates:          slices.Clone([]string{candidate}),
		MaxProviderAttempts: DefaultModelRouteMaxProviderAttempts,
	}
}
