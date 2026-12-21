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

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
)

type AdaptiveRouteOptions struct {
	Name              string
	EdgeRouteName     string
	EdgeRoute         ModelRoute
	EdgeAdapter       llm.LLM
	FastRouteName     string
	FastRoute         ModelRoute
	FastAdapter       llm.LLM
	DeepRouteName     string
	DeepRoute         ModelRoute
	DeepAdapter       llm.LLM
	Definitions       map[string]Definition
	Providers         map[string]ProviderPreset
	Circuits          *CircuitManager
	Policy            AdaptiveConfig
	PrivacyMode       string
	GlobalEgressScrub bool
	Logger            *slog.Logger
	Observer          func(ctx context.Context, decision AdaptiveDecision)
	EffortObserver    func(ctx context.Context, decision EffortDecision)
}

type AdaptiveRouteAdapter struct {
	name                  string
	edgeRouteName         string
	edgeRoute             ModelRoute
	edgeAdapter           llm.LLM
	fastRouteName         string
	fastRoute             ModelRoute
	fastAdapter           llm.LLM
	deepRouteName         string
	deepRoute             ModelRoute
	deepAdapter           llm.LLM
	definitions           map[string]Definition
	providers             map[string]ProviderPreset
	circuits              *CircuitManager
	shortPromptRunes      int
	maxHistoryMsgs        int
	escalateToolIter      int
	escalateOnFail        bool
	offlineFallbackToEdge bool
	privacyMode           string
	globalEgressScrub     bool
	forceDeepTools        map[string]bool
	forceDeepOrigins      map[string]bool
	effortPolicy          *EffortPolicyConfig
	logger                *slog.Logger
	observer              func(ctx context.Context, decision AdaptiveDecision)
	effortObserver        func(ctx context.Context, decision EffortDecision)
}

func NewAdaptiveRouteAdapter(opts *AdaptiveRouteOptions) (*AdaptiveRouteAdapter, error) {
	if opts == nil {
		return nil, newError(ErrorCodeInvalidArgument, "", "", "adaptive route options must not be nil")
	}
	effectivePrivacy := ResolvePrivacyMode(opts.GlobalEgressScrub, opts.PrivacyMode)
	if effectivePrivacy != PrivacyModeLocalOnly && (opts.FastAdapter == nil || opts.DeepAdapter == nil) {
		return nil, newError(ErrorCodeInvalidArgument, "", "", "adaptive route requires both fast and deep adapters")
	}
	name := opts.Name
	if name == "" {
		name = opts.DeepRouteName
		if name == "" {
			name = opts.EdgeRouteName
		}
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
		name:                  name,
		edgeRouteName:         opts.EdgeRouteName,
		edgeRoute:             opts.EdgeRoute,
		edgeAdapter:           opts.EdgeAdapter,
		fastRouteName:         opts.FastRouteName,
		fastRoute:             opts.FastRoute,
		fastAdapter:           opts.FastAdapter,
		deepRouteName:         opts.DeepRouteName,
		deepRoute:             opts.DeepRoute,
		deepAdapter:           opts.DeepAdapter,
		definitions:           opts.Definitions,
		providers:             opts.Providers,
		circuits:              opts.Circuits,
		shortPromptRunes:      opts.Policy.EffectiveShortPromptRunes(),
		maxHistoryMsgs:        opts.Policy.EffectiveMaxFastHistoryMessages(),
		escalateToolIter:      opts.Policy.EffectiveEscalateOnToolIteration(),
		escalateOnFail:        opts.Policy.EffectiveEscalateOnFastFailure(),
		offlineFallbackToEdge: opts.Policy.OfflineFallbackToEdge,
		privacyMode:           opts.PrivacyMode,
		globalEgressScrub:     opts.GlobalEgressScrub,
		forceDeepTools:        forceTools,
		forceDeepOrigins:      forceOrigins,
		effortPolicy:          opts.Policy.Effort,
		logger:                opts.Logger,
		observer:              opts.Observer,
		effortObserver:        opts.EffortObserver,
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
	if a.deepAdapter != nil {
		if provider, ok := a.deepAdapter.(interface{ Capabilities() (Capabilities, bool) }); ok {
			if caps, ok := provider.Capabilities(); ok {
				return caps, true
			}
		}
		if caps, ok := routeCapabilities(a.deepRoute, a.definitions); ok {
			return caps, true
		}
	}
	if a.edgeAdapter != nil {
		if provider, ok := a.edgeAdapter.(interface{ Capabilities() (Capabilities, bool) }); ok {
			if caps, ok := provider.Capabilities(); ok {
				return caps, true
			}
		}
		if caps, ok := routeCapabilities(a.edgeRoute, a.definitions); ok {
			return caps, true
		}
	}
	return Capabilities{}, false
}

func (a *AdaptiveRouteAdapter) SupportsVision() bool {
	if a == nil {
		return false
	}
	return adapterSupportsVision(a.edgeAdapter, a.edgeRoute, a.definitions) ||
		adapterSupportsVision(a.fastAdapter, a.fastRoute, a.definitions) ||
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

func (a *AdaptiveRouteAdapter) effectivePrivacyMode(ctx context.Context) string {
	hints := AdaptiveHintsFromContext(ctx)
	return ResolvePrivacyMode(a.globalEgressScrub, a.privacyMode, hints.PrivacyMode)
}

func (a *AdaptiveRouteAdapter) Decide(ctx context.Context, req *llm.LLMRequest) AdaptiveDecision {
	hints := AdaptiveHintsFromContext(ctx)
	if a.effectivePrivacyMode(ctx) == PrivacyModeLocalOnly {
		_, routeName, _, _ := a.selectLocalOnlyAdapter()
		if routeName == "" {
			routeName = a.edgeRouteName
		}
		return AdaptiveDecision{Tier: TierHintEdge, Route: routeName, Reason: AdaptiveReasonEdgeLocalOnly}
	}
	if hints.TierHint == TierHintEdge && a.edgeAdapter != nil && !a.edgeCircuitsAllOpen() {
		return AdaptiveDecision{Tier: TierHintEdge, Route: a.edgeRouteName, Reason: AdaptiveReasonOwnerOverrideEdge}
	}
	if a.offlineFallbackToEdge && a.edgeAdapter != nil && !a.edgeCircuitsAllOpen() && a.deepCircuitsAllOpen() && (a.fastAdapter == nil || a.fastCircuitsAllOpen()) {
		return AdaptiveDecision{Tier: TierHintEdge, Route: a.edgeRouteName, Reason: AdaptiveReasonEdgeOfflineFailover, Escalated: true}
	}
	if !a.fastSatisfiesCapabilities(req) {
		return AdaptiveDecision{Tier: TierHintDeep, Route: a.deepRouteName, Reason: AdaptiveReasonCapabilityGate}
	}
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
		if a.effectivePrivacyMode(reqCtx) == PrivacyModeLocalOnly {
			a.generateLocalOnly(reqCtx, req, stream, yield)
			return
		}
		hints := AdaptiveHintsFromContext(reqCtx)
		decision := a.decideForStep(reqCtx, req, hints.StepSignals)
		if decision.Tier == TierHintEdge && a.edgeAdapter != nil {
			hints.StepSignals.LatchDecision(decision)
			edgeEffort := a.resolveEffort(reqCtx, req, decision, adapterSupportsReasoning(a.edgeAdapter, a.edgeRoute, a.definitions), true)
			edgeReq := a.prepareEffortRequest(req, edgeEffort)
			edgeCtx := WithEffortDecision(reqCtx, edgeEffort)
			a.emitDecision(reqCtx, decision)
			a.emitEffortDecision(reqCtx, edgeEffort)
			a.streamFrom(edgeCtx, a.edgeAdapter, edgeReq, stream, decision, edgeEffort, a.edgeRoute, yield)
			return
		}
		if decision.Tier == TierHintDeep {
			hints.StepSignals.LatchDecision(decision)
			effortDecision := a.resolveEffort(reqCtx, req, decision, a.deepSupportsReasoning(), false)
			deepReq := a.prepareEffortRequest(req, effortDecision)
			deepCtx := WithEffortDecision(reqCtx, effortDecision)
			a.streamDeepWithOfflineEdgeFallback(reqCtx, deepCtx, deepReq, stream, decision, effortDecision, yield)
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
			hints.StepSignals.LatchDecision(escalated)
			deepEffort := a.resolveEffort(reqCtx, req, escalated, a.deepSupportsReasoning(), false)
			deepReq := a.prepareEffortRequest(req, deepEffort)
			deepCtx := WithEffortDecision(reqCtx, deepEffort)
			a.streamDeepWithOfflineEdgeFallback(reqCtx, deepCtx, deepReq, stream, escalated, deepEffort, yield)
			return
		}

		if !emittedPartial && fastErr != nil && a.canFallbackToEdge(fastErr) {
			a.failoverToEdge(reqCtx, req, stream, yield)
			return
		}

		hints.StepSignals.LatchDecision(decision)
		if fastEffort.Escalated {
			if sig := hints.StepSignals; sig != nil {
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

func (a *AdaptiveRouteAdapter) generateLocalOnly(ctx context.Context, req *llm.LLMRequest, stream bool, yield func(*llm.LLMResponse, error) bool) {
	adapter, routeName, route, ok := a.selectLocalOnlyAdapter()
	if !ok || adapter == nil {
		yield(nil, newError(ErrorCodeLocalModelUnavailable, a.name, "", "no healthy local model is available for local_only privacy_mode"))
		return
	}
	decision := AdaptiveDecision{Tier: TierHintEdge, Route: routeName, Reason: AdaptiveReasonEdgeLocalOnly}
	effortDecision := a.resolveEffort(ctx, req, decision, adapterSupportsReasoning(adapter, route, a.definitions), true)
	localReq := a.prepareEffortRequest(req, effortDecision)
	localCtx := WithEffortDecision(ctx, effortDecision)
	a.emitDecision(ctx, decision)
	a.emitEffortDecision(ctx, effortDecision)

	emittedPartial := false
	for resp, err := range adapter.GenerateContent(localCtx, localReq, stream) {
		if err != nil {
			if !emittedPartial && !fault.HasCode(err, ErrorCodeLocalModelUnavailable) && !fault.HasCode(err, ErrorCodePrivacyLocalRedirectBlock) {
				err = codedError(ErrorCodeLocalModelUnavailable, err, "local_only model unavailable")
			}
			yield(resp, err)
			return
		}
		if resp != nil && resp.Partial {
			emittedPartial = true
		}
		if resp != nil && !resp.Partial {
			resp = stampAdaptiveResponse(resp, decision, effortDecision, route)
		}
		if !yield(resp, nil) {
			return
		}
	}
}

func (a *AdaptiveRouteAdapter) streamDeepWithOfflineEdgeFallback(
	reqCtx context.Context,
	deepCtx context.Context,
	deepReq *llm.LLMRequest,
	stream bool,
	decision AdaptiveDecision,
	effortDecision EffortDecision,
	yield func(*llm.LLMResponse, error) bool,
) {
	if !a.offlineFallbackToEdge || a.edgeAdapter == nil || a.edgeCircuitsAllOpen() {
		a.emitDecision(reqCtx, decision)
		a.emitEffortDecision(reqCtx, effortDecision)
		a.streamFrom(deepCtx, a.deepAdapter, deepReq, stream, decision, effortDecision, a.deepRoute, yield)
		return
	}

	emittedPartial := false
	var finalResp *llm.LLMResponse
	var deepErr error
	for resp, err := range a.deepAdapter.GenerateContent(deepCtx, deepReq, stream) {
		if err != nil {
			deepErr = err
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
	if !emittedPartial && deepErr != nil && a.canFallbackToEdge(deepErr) {
		a.failoverToEdge(reqCtx, deepReq, stream, yield)
		return
	}
	a.emitDecision(reqCtx, decision)
	a.emitEffortDecision(reqCtx, effortDecision)
	if deepErr != nil {
		var errResp *llm.LLMResponse
		if finalResp != nil {
			errResp = stampAdaptiveResponse(finalResp, decision, effortDecision, a.deepRoute)
		}
		yield(errResp, deepErr)
		return
	}
	if finalResp != nil {
		yield(stampAdaptiveResponse(finalResp, decision, effortDecision, a.deepRoute), nil)
	}
}

func (a *AdaptiveRouteAdapter) failoverToEdge(ctx context.Context, req *llm.LLMRequest, stream bool, yield func(*llm.LLMResponse, error) bool) {
	edgeDecision := AdaptiveDecision{
		Tier:      TierHintEdge,
		Route:     a.edgeRouteName,
		Reason:    AdaptiveReasonEdgeOfflineFailover,
		Escalated: true,
	}
	edgeEffort := a.resolveEffort(ctx, req, edgeDecision, adapterSupportsReasoning(a.edgeAdapter, a.edgeRoute, a.definitions), true)
	edgeReq := a.prepareEffortRequest(req, edgeEffort)
	edgeCtx := WithEffortDecision(ctx, edgeEffort)
	a.emitDecision(ctx, edgeDecision)
	a.emitEffortDecision(ctx, edgeEffort)
	a.streamFrom(edgeCtx, a.edgeAdapter, edgeReq, stream, edgeDecision, edgeEffort, a.edgeRoute, yield)
}

func (a *AdaptiveRouteAdapter) canFallbackToEdge(err error) bool {
	if !a.offlineFallbackToEdge || a.edgeAdapter == nil || a.edgeCircuitsAllOpen() {
		return false
	}
	return isOfflineFailoverError(err)
}

func isNonEscalatablePrivacyError(err error) bool {
	if err == nil {
		return false
	}
	if fault.HasCode(err, ErrorCodePrivacyLocalRedirectBlock) ||
		fault.HasCode(err, ErrorCodeLocalModelUnavailable) ||
		fault.HasCode(err, egress.ErrorCodeEgressDenied) {
		return true
	}
	var rawCode interface{ FaultCode() string }
	if errors.As(err, &rawCode) && strings.HasPrefix(rawCode.FaultCode(), "privacy_") {
		return true
	}
	return strings.Contains(err.Error(), "privacy_")
}

func isOfflineFailoverError(err error) bool {
	if err == nil || isNonEscalatablePrivacyError(err) {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if fault.HasCode(err, ErrorCodeConnectionFailed) ||
		fault.HasCode(err, ErrorCodeFallbackExhausted) ||
		fault.HasCode(err, ErrorCodeOverloaded) ||
		fault.HasCode(err, ErrorCodeDeadlineExceeded) ||
		errors.Is(err, ErrConnectionFailed) ||
		errors.Is(err, ErrOverloaded) {
		return true
	}
	class := ClassifyError(err)
	return class == ErrorClassTransient || class == ErrorClassOverloaded
}

func (a *AdaptiveRouteAdapter) selectLocalOnlyAdapter() (llm.LLM, string, ModelRoute, bool) {
	if a.edgeAdapter != nil && a.isLocalAdapter(a.edgeAdapter, a.edgeRoute) && !a.edgeCircuitsAllOpen() {
		return a.edgeAdapter, a.edgeRouteName, a.edgeRoute, true
	}
	if a.fastAdapter != nil && a.isLocalAdapter(a.fastAdapter, a.fastRoute) && !a.fastCircuitsAllOpen() {
		return a.fastAdapter, a.fastRouteName, a.fastRoute, true
	}
	if a.deepAdapter != nil && a.isLocalAdapter(a.deepAdapter, a.deepRoute) && !a.deepCircuitsAllOpen() {
		return a.deepAdapter, a.deepRouteName, a.deepRoute, true
	}
	return nil, "", ModelRoute{}, false
}

func (a *AdaptiveRouteAdapter) isLocalAdapter(adapter llm.LLM, route ModelRoute) bool {
	if len(route.Candidates) > 0 {
		for _, candidate := range route.Candidates {
			def, ok := a.definitions[candidate]
			if !ok || def.Capabilities.EffectiveEgressZone() != EgressZoneLocal {
				return false
			}
		}
		return true
	}
	if provider, ok := adapter.(interface{ Capabilities() (Capabilities, bool) }); ok {
		if caps, found := provider.Capabilities(); found {
			return caps.EffectiveEgressZone() == EgressZoneLocal
		}
	}
	return false
}

func (a *AdaptiveRouteAdapter) edgeCircuitsAllOpen() bool {
	return a.routeCircuitsAllOpen(a.edgeRoute)
}

func (a *AdaptiveRouteAdapter) deepCircuitsAllOpen() bool {
	return a.routeCircuitsAllOpen(a.deepRoute)
}

func (a *AdaptiveRouteAdapter) routeCircuitsAllOpen(route ModelRoute) bool {
	if a.circuits == nil || len(route.Candidates) == 0 {
		return false
	}
	checked := 0
	for _, candidate := range route.Candidates {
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

func (a *AdaptiveRouteAdapter) decideForStep(ctx context.Context, req *llm.LLMRequest, signals *EffortStepSignals) AdaptiveDecision {
	if latched, ok := signals.LatchedDecision(); ok {
		switch latched.Tier {
		case TierHintFast:
			if a.fastSatisfiesCapabilities(req) && !a.fastCircuitsAllOpen() {
				return latched
			}
		case TierHintEdge:
			if a.edgeAdapter != nil && !a.edgeCircuitsAllOpen() {
				return latched
			}
		case TierHintDeep:
			return latched
		}
	}
	return a.Decide(ctx, req)
}

func isSyntheticUserPartText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	return strings.HasPrefix(trimmed, "[runtime_loop_nudge") ||
		strings.HasPrefix(trimmed, "[untrusted recall evidence") ||
		strings.HasPrefix(trimmed, "[untrusted_knowledge") ||
		strings.HasPrefix(trimmed, "[untrusted profile context") ||
		strings.HasPrefix(trimmed, "[untrusted_skill_context") ||
		strings.HasPrefix(trimmed, "[context_budget")
}

func isFreshUserTurnContent(c *llm.Content) bool {
	if c == nil {
		return false
	}
	if c.Role != "" && c.Role != llm.RoleUser {
		return false
	}
	for _, p := range c.Parts {
		if p == nil || p.FunctionResponse != nil {
			continue
		}
		if p.InlineData != nil || p.FileData != nil {
			return true
		}
		if p.Text != "" && !p.Thought && !isSyntheticUserPartText(p.Text) {
			return true
		}
	}
	return false
}

func currentTurnStartIndex(contents []*llm.Content) int {
	for i := len(contents) - 1; i >= 0; i-- {
		if isFreshUserTurnContent(contents[i]) {
			return i
		}
	}
	return 0
}

func inspectToolHistory(contents []*llm.Content, forceDeepTools map[string]bool) (toolRounds int, hasComplexTool bool) {
	start := currentTurnStartIndex(contents)
	for _, content := range contents[start:] {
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
			if p == nil || p.Thought || p.FunctionResponse != nil || p.Text == "" || isSyntheticUserPartText(p.Text) {
				continue
			}
			b.WriteString(p.Text)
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
	if err == nil || isNonEscalatablePrivacyError(err) {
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
