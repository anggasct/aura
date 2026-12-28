package harness

import (
	"context"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"log/slog"
	"maps"
	"slices"
	"strings"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type OperationSurface interface {
	Describe(input *operation.DescriptionInput) (string, error)
}

type historyReader interface {
	CurrentEvents(sessionID string) ([]*llm.Event, error)
}

type operationPlan struct {
	core               []Tool
	coreNames          map[string]bool
	authorizedDeferred map[string]Tool
	deferredMeta       map[string]deferredToolMeta
	searchToolName     string
	maxHydrated        int
	autoHydrateLimit   int
	kind               operation.TurnKind
	description        string
	toolset            Toolset
	history            historyReader
	visible            func(name string) bool
}

type operationPlanKey struct{}

func withOperationPlan(ctx context.Context, plan *operationPlan) context.Context {
	return context.WithValue(ctx, operationPlanKey{}, plan)
}

func operationPlanFrom(ctx context.Context) *operationPlan {
	plan, _ := ctx.Value(operationPlanKey{}).(*operationPlan)
	return plan
}

func (x *Executor) turnKind(origin turn.Origin) operation.TurnKind {
	return operation.TurnKindOf(origin)
}

func (x *Executor) binding() *operationBinding {
	if x.operations == nil {
		return nil
	}
	return x.operations.bound.Load()
}

func (x *Executor) isOperationTool(name string) bool {
	binding := x.binding()
	return binding != nil && binding.owns(name)
}

func (x *Executor) generatesOperation(name string) bool {
	binding := x.binding()
	return binding != nil && binding.generates(name)
}

func (x *Executor) builtinsFor(name string) BuiltinToolExecutor {
	if binding := x.binding(); binding != nil && binding.owns(name) {
		return binding.executor
	}
	return x.builtins
}

func (x *Executor) listedOperationTools(definition *auraagent.Definition, class principal.Class, origin turn.Origin, extra *turnContext, allowed []string) []Tool {
	binding := x.binding()
	if binding == nil || !x.ownerTurn(definition, class, origin) {
		return nil
	}
	var defByName map[string]BuiltinToolDefinition
	if extra != nil && extra.restriction != nil && binding.executor != nil {
		defs := binding.executor.Definitions()
		defByName = make(map[string]BuiltinToolDefinition, len(defs))
		for i := range defs {
			defByName[defs[i].Name] = defs[i]
		}
	}
	var listed []Tool
	for _, name := range binding.order {
		if !slices.Contains(allowed, name) {
			continue
		}
		if extra != nil && extra.restriction != nil {
			if def, ok := defByName[name]; ok {
				if !allowsBuiltinUnderRestriction(&def, extra.restriction) {
					continue
				}
			} else if extra.restriction.HasAllowedWhitelist() && !slices.Contains(extra.restriction.Allowed, name) {
				continue
			}
		}
		listed = append(listed, binding.tools[name])
	}
	return listed
}

func (x *Executor) WithholdableTools() []string {
	snap := x.snapshotOrCurrent(nil)
	var names []string
	for _, t := range snap.tools {
		name := t.Name()
		_, plugin := snap.pluginTools[name]
		_, external := snap.externalServers[name]
		_, channel := snap.channelTools[name]
		if plugin || external || channel || auratools.IsKnowledgeTool(name) {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (x *Executor) ownerTurn(definition *auraagent.Definition, class principal.Class, origin turn.Origin) bool {
	return class == principal.ClassOwner && definition.Audience == auraagent.AudienceOwner && origin != "" && origin != turn.OriginChild && origin != turn.OriginWorkflow && origin != turn.OriginProactive && origin != turn.OriginSelfImprove
}

type planInput struct {
	definition *auraagent.Definition
	req        *turn.TurnRequest
	extra      *turnContext
}

func (x *Executor) planOperations(ctx context.Context, in *planInput) *operationPlan {
	plan := x.planSurface(ctx, in)
	x.offerResultTools(plan, in.extra.restriction)
	return plan
}

func (x *Executor) offerResultTools(plan *operationPlan, restriction *turn.ToolRestriction) {
	binding := x.binding()
	if plan == nil || binding == nil || restriction == nil {
		return
	}
	for _, name := range restriction.ResultTools {
		tool, ok := binding.tools[name]
		if !ok || slices.ContainsFunc(plan.core, func(t Tool) bool { return t.Name() == name }) {
			continue
		}
		plan.core = append(plan.core, tool)
		if plan.coreNames != nil {
			plan.coreNames[name] = true
		}
	}
}

func (x *Executor) planSurface(ctx context.Context, in *planInput) *operationPlan {
	definition, req, extra := in.definition, in.req, in.extra
	authorized := x.toolsFor(definition, req.PrincipalClass, req.Origin, extra)
	cfg := x.effectiveDeferredDiscovery()
	if cfg.Enabled && len(authorized) > cfg.Threshold {
		return x.planUnifiedDeferred(ctx, in, authorized, cfg)
	}
	plan := &operationPlan{kind: x.turnKind(req.Origin), core: authorized}
	binding := x.binding()
	if binding == nil || extra.restriction != nil || !x.ownerTurn(definition, req.PrincipalClass, req.Origin) {
		return plan
	}
	allowed, ok := definition.ListedTools(req.PrincipalClass)
	if !ok || !slices.ContainsFunc(allowed, auratools.IsOperationEntry) {
		return plan
	}
	tracked := turnAccessFromContext(ctx).contentTaintTracked
	searchOffered := slices.ContainsFunc(plan.core, func(t Tool) bool { return t.Name() == auratools.OperationSearchToolName })
	description, err := binding.surface.Describe(&operation.DescriptionInput{
		Turn:     operation.Turn{Origin: req.Origin, Kind: plan.kind, ContentTaintTracked: tracked},
		Search:   searchOffered,
		Listed:   namesOf(plan.core),
		Withheld: x.withheldTools(plan.core),
	})
	if err != nil {
		x.logger.WarnContext(ctx, "operation description unavailable", "component", "turn", "turn_id", req.TurnID, "error", err)
		plan.core = slices.DeleteFunc(plan.core, func(t Tool) bool { return x.isOperationTool(t.Name()) })
		return plan
	}
	plan.description = description
	if searchOffered && extra.history != nil {
		plan.searchToolName = auratools.OperationSearchToolName
		plan.maxHydrated = cfg.MaxHydratedPerTurn
		plan.history = extra.history
		plan.visible = binding.generates
		plan.toolset = &operationToolset{plan: plan, core: plan.core, binding: binding, logger: x.logger, turnID: req.TurnID}
	}
	return plan
}

func (x *Executor) planUnifiedDeferred(ctx context.Context, in *planInput, authorized []Tool, cfg DeferredDiscoveryConfig) *operationPlan {
	definition, req, extra := in.definition, in.req, in.extra
	snap := x.snapshotOrCurrent(extra)
	binding := x.binding()

	personaCore := make(map[string]bool, len(definition.CoreTools))
	for _, name := range definition.CoreTools {
		personaCore[name] = true
	}

	opSearchAuthorized := false
	core := make([]Tool, 0, len(authorized))
	coreNames := make(map[string]bool)
	deferred := make(map[string]Tool)
	deferredMeta := make(map[string]deferredToolMeta)

	for _, t := range authorized {
		if t == nil {
			continue
		}
		name := t.Name()
		if name == auratools.OperationSearchToolName {
			opSearchAuthorized = true
			continue
		}
		if name == auratools.ToolSearchToolName {
			continue
		}
		if personaCore[name] || (isDefaultCoreTool(name) && !isToolDeferred(t)) {
			if !coreNames[name] {
				core = append(core, t)
				coreNames[name] = true
			}
			continue
		}
		if _, exists := deferred[name]; !exists {
			deferred[name] = t
			if m, ok := snap.deferredMeta[name]; ok {
				deferredMeta[name] = m
			} else if binding != nil {
				if m, ok := binding.meta[name]; ok {
					deferredMeta[name] = m
				}
			}
		}
	}

	plan := &operationPlan{
		kind:               x.turnKind(req.Origin),
		core:               core,
		coreNames:          coreNames,
		authorizedDeferred: deferred,
		deferredMeta:       deferredMeta,
		maxHydrated:        cfg.MaxHydratedPerTurn,
		autoHydrateLimit:   cfg.AutoHydrateLimit,
	}

	if binding != nil && extra.restriction == nil && x.ownerTurn(definition, req.PrincipalClass, req.Origin) {
		allowed, ok := definition.ListedTools(req.PrincipalClass)
		if ok && slices.ContainsFunc(allowed, auratools.IsOperationEntry) {
			if opSearchAuthorized {
				for _, name := range binding.order {
					if !binding.generates(name) || coreNames[name] {
						continue
					}
					opTool := binding.tools[name]
					if personaCore[name] || (isDefaultCoreTool(name) && !isToolDeferred(opTool)) {
						plan.core = append(plan.core, opTool)
						coreNames[name] = true
						continue
					}
					if _, exists := deferred[name]; !exists {
						deferred[name] = opTool
						if m, ok := binding.meta[name]; ok {
							deferredMeta[name] = m
						}
					}
				}
			}
			tracked := turnAccessFromContext(ctx).contentTaintTracked
			searchToolName := ""
			if len(deferred) > 0 {
				searchToolName = auratools.ToolSearchToolName
			}
			description, err := binding.surface.Describe(&operation.DescriptionInput{
				Turn:           operation.Turn{Origin: req.Origin, Kind: plan.kind, ContentTaintTracked: tracked},
				Search:         opSearchAuthorized && len(deferred) > 0,
				SearchToolName: searchToolName,
				Listed:         namesOf(authorized),
				Withheld:       x.withheldTools(authorized),
			})
			if err != nil {
				x.logger.WarnContext(ctx, "operation description unavailable", "component", "turn", "turn_id", req.TurnID, "error", err)
				plan.core = slices.DeleteFunc(plan.core, func(t Tool) bool { return x.isOperationTool(t.Name()) })
				for name := range deferred {
					if x.isOperationTool(name) {
						delete(deferred, name)
						delete(deferredMeta, name)
					}
				}
			} else {
				plan.description = description
			}
		}
	}

	sortToolsByName(plan.core)

	if len(plan.authorizedDeferred) == 0 {
		return plan
	}

	searchTool, err := newToolSearchTool(plan)
	if err != nil {
		x.logger.WarnContext(ctx, "tool_search initialization unavailable", "component", "turn", "turn_id", req.TurnID, "error", err)
		return plan
	}
	plan.core = append(plan.core, searchTool)
	sortToolsByName(plan.core)
	plan.coreNames[auratools.ToolSearchToolName] = true
	plan.searchToolName = auratools.ToolSearchToolName
	plan.history = extra.history
	plan.visible = func(name string) bool {
		_, ok := plan.authorizedDeferred[name]
		return ok
	}
	if extra.history != nil {
		plan.toolset = &unifiedDeferredToolset{plan: plan, logger: x.logger, turnID: req.TurnID}
	}
	return plan
}

func (x *Executor) withheldTools(offered []Tool) []string {
	names := namesOf(offered)
	return slices.DeleteFunc(x.WithholdableTools(), func(name string) bool { return slices.Contains(names, name) })
}

func namesOf(tools []Tool) []string {
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name())
	}
	return names
}

func (p *operationPlan) effectiveSearchToolName() string {
	if p != nil && p.searchToolName != "" {
		return p.searchToolName
	}
	return auratools.OperationSearchToolName
}

func (p *operationPlan) effectiveMaxHydrated() int {
	if p != nil && p.maxHydrated > 0 {
		return p.maxHydrated
	}
	return operation.MaxLoaded
}

func (p *operationPlan) loadedNow(sessionID string) ([]string, error) {
	if p == nil {
		return nil, invalidArgument("operation plan must not be nil")
	}
	if p.history == nil || p.visible == nil {
		return nil, nil
	}
	events, err := p.history.CurrentEvents(sessionID)
	if err != nil {
		return nil, err
	}
	return recordedLoadsByCallFor(events, p.effectiveSearchToolName(), p.effectiveMaxHydrated(), p.visible, nil).ordered, nil
}

func (p *operationPlan) offeredNames() []string {
	names := namesOf(p.core)
	slices.Sort(names)
	return names
}

type loadedHistory struct {
	ordered        []string
	searchCallIDs  map[string]struct{}
	loadedByCallID map[string][]string
}

func recordedLoads(events []*llm.Event, visible func(name string) bool) []string {
	return recordedLoadsByCall(events, visible, nil).ordered
}

func recordedLoadsByCall(events []*llm.Event, visible, excludeCore func(name string) bool) loadedHistory {
	return recordedLoadsByCallFor(events, auratools.OperationSearchToolName, operation.MaxLoaded, visible, excludeCore)
}

func recordedLoadsByCallFor(events []*llm.Event, searchToolName string, maxLoaded int, visible, excludeCore func(name string) bool) loadedHistory {
	if searchToolName == "" {
		searchToolName = auratools.OperationSearchToolName
	}
	if maxLoaded <= 0 {
		maxLoaded = operation.MaxLoaded
	}
	searchCallIDs := map[string]struct{}{}
	loadedByCallID := map[string][]string{}
	var ordered []string
	for _, ev := range events {
		if ev == nil || ev.Content == nil {
			continue
		}
		for _, part := range ev.Content.Parts {
			switch {
			case part == nil:
			case part.FunctionCall != nil && ev.Author != userAuthor && part.FunctionCall.Name == searchToolName && strings.HasPrefix(part.FunctionCall.ID, callIDPrefix):
				searchCallIDs[part.FunctionCall.ID] = struct{}{}
			case part.FunctionResponse != nil && part.FunctionResponse.Name == searchToolName:
				if _, recorded := searchCallIDs[part.FunctionResponse.ID]; !recorded {
					continue
				}
				if len(ordered) >= maxLoaded {
					continue
				}
				var names []string
				if searchToolName == auratools.OperationSearchToolName {
					names = operation.RecordedLoads(part.FunctionResponse.Response)
				} else {
					names = recordedToolSearchLoads(part.FunctionResponse.Response)
				}
				for _, name := range names {
					if len(ordered) >= maxLoaded {
						break
					}
					if visible(name) && (excludeCore == nil || !excludeCore(name)) && !slices.Contains(ordered, name) {
						ordered = append(ordered, name)
						loadedByCallID[part.FunctionResponse.ID] = append(loadedByCallID[part.FunctionResponse.ID], name)
					}
				}
			}
		}
	}
	return loadedHistory{
		ordered:        ordered,
		searchCallIDs:  searchCallIDs,
		loadedByCallID: loadedByCallID,
	}
}

type deferredOperationModel struct {
	inner          llm.LLM
	plan           *operationPlan
	coreNames      map[string]bool
	catalog        []*llm.FunctionDeclaration
	sessionID      string
	searchToolName string
	maxHydrated    int
}

func withDeferredOperations(inner llm.LLM, plan *operationPlan, binding *operationBinding, sessionID string) llm.LLM {
	if inner == nil || plan == nil || plan.history == nil || plan.visible == nil || sessionID == "" {
		return inner
	}
	coreNames := make(map[string]bool, len(plan.core))
	for _, t := range plan.core {
		coreNames[t.Name()] = true
	}
	searchToolName := plan.effectiveSearchToolName()
	var catalog []*llm.FunctionDeclaration
	if searchToolName == auratools.ToolSearchToolName {
		for _, name := range slices.Sorted(maps.Keys(plan.authorizedDeferred)) {
			if coreNames[name] {
				continue
			}
			provider, ok := plan.authorizedDeferred[name].(declarationProvider)
			if !ok {
				continue
			}
			if decl := provider.Declaration(); decl != nil {
				catalog = append(catalog, decl)
			}
		}
	} else {
		if binding == nil {
			return inner
		}
		for _, name := range binding.order {
			if !binding.generates(name) || coreNames[name] {
				continue
			}
			provider, ok := binding.tools[name].(declarationProvider)
			if !ok {
				continue
			}
			if decl := provider.Declaration(); decl != nil {
				catalog = append(catalog, decl)
			}
		}
	}
	if len(catalog) == 0 {
		return inner
	}
	return &deferredOperationModel{
		inner:          inner,
		plan:           plan,
		coreNames:      coreNames,
		catalog:        catalog,
		sessionID:      sessionID,
		searchToolName: searchToolName,
		maxHydrated:    plan.effectiveMaxHydrated(),
	}
}

func (d *deferredOperationModel) Name() string { return d.inner.Name() }

func (d *deferredOperationModel) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	if events, err := d.plan.history.CurrentEvents(d.sessionID); err == nil {
		hist := recordedLoadsByCallFor(events, d.searchToolName, d.maxHydrated, d.plan.visible, func(name string) bool { return d.coreNames[name] })
		ctx = auramodel.WithDeferredTools(ctx, &auramodel.DeferredTools{
			SearchToolName: d.searchToolName,
			Catalog:        d.catalog,
			SearchCallIDs:  hist.searchCallIDs,
			LoadedByCallID: hist.loadedByCallID,
		})
	}
	return d.inner.GenerateContent(ctx, req, stream)
}

type operationToolset struct {
	plan    *operationPlan
	core    []Tool
	binding *operationBinding
	logger  *slog.Logger
	turnID  string
}

func (s *operationToolset) Name() string { return "aura_operations" }

func (s *operationToolset) Tools(ctx context.Context, sessionID string) ([]Tool, error) {
	names, err := s.plan.loadedNow(sessionID)
	if err != nil {
		s.logger.WarnContext(ctx, "operation toolset unavailable", "component", "turn", "turn_id", s.turnID, "error", fmt.Errorf("read the session history: %w", err))
		return nil, nil
	}
	loaded := make([]Tool, 0, len(names))
	for _, name := range names {
		if slices.ContainsFunc(s.core, func(t Tool) bool { return t.Name() == name }) {
			continue
		}
		if found, ok := s.binding.tools[name]; ok {
			loaded = append(loaded, found)
		}
	}
	return loaded, nil
}

func (x *Executor) withSearchScope(ctx context.Context, sessionID string, access *turnAccess) (context.Context, error) {
	plan := operationPlanFrom(ctx)
	if plan == nil || plan.toolset == nil {
		return nil, codedError(turn.ErrorCodePolicyDenied, "the discovery tool is not offered on this turn", nil)
	}
	loaded, err := plan.loadedNow(sessionID)
	if err != nil {
		return nil, codedError(turn.ErrorCodeRuntimeInternal, "the loaded operations cannot be read", err)
	}
	return operation.WithSearchScope(ctx, &operation.SearchScope{
		Kind:                plan.kind,
		ContentTaintTracked: access.contentTaintTracked,
		Offered:             plan.offeredNames(),
		Loaded:              loaded,
		MaxLoaded:           plan.effectiveMaxHydrated(),
	}), nil
}
