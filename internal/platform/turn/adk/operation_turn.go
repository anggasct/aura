package runtimeadk

import (
	"context"
	"fmt"
	"iter"
	"log/slog"
	"slices"
	"strings"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"

	"google.golang.org/adk/v2/agent"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"
)

type OperationSurface interface {
	Describe(input *operation.DescriptionInput) (string, error)
}

type historyReader interface {
	CurrentEvents(sessionID string) ([]*session.Event, error)
}

type operationPlan struct {
	core        []tool.Tool
	kind        operation.TurnKind
	description string
	toolset     tool.Toolset
	history     historyReader
	visible     func(name string) bool
}

type operationPlanKey struct{}

func withOperationPlan(ctx context.Context, plan *operationPlan) context.Context {
	return context.WithValue(ctx, operationPlanKey{}, plan)
}

func operationPlanFrom(ctx context.Context) *operationPlan {
	plan, _ := ctx.Value(operationPlanKey{}).(*operationPlan)
	return plan
}

func (x *ADKExecutor) turnKind(origin turn.Origin) operation.TurnKind {
	return operation.TurnKindOf(origin)
}

func (x *ADKExecutor) binding() *operationBinding {
	if x.operations == nil {
		return nil
	}
	return x.operations.bound.Load()
}

func (x *ADKExecutor) isOperationTool(name string) bool {
	binding := x.binding()
	return binding != nil && binding.owns(name)
}

func (x *ADKExecutor) generatesOperation(name string) bool {
	binding := x.binding()
	return binding != nil && binding.generates(name)
}

func (x *ADKExecutor) builtinsFor(name string) BuiltinToolExecutor {
	if binding := x.binding(); binding != nil && binding.owns(name) {
		return binding.executor
	}
	return x.builtins
}

func (x *ADKExecutor) listedOperationTools(definition *auraagent.Definition, class principal.Class, origin turn.Origin, extra *turnContext, allowed []string) []tool.Tool {
	binding := x.binding()
	if binding == nil || !x.ownerTurn(definition, class, origin) {
		return nil
	}
	var riskByName map[string]auratools.Risk
	if extra != nil && extra.restriction != nil && (extra.restriction.DenyDestructive || extra.restriction.DenyTrustGrant) && binding.executor != nil {
		defs := binding.executor.Definitions()
		riskByName = make(map[string]auratools.Risk, len(defs))
		for i := range defs {
			riskByName[defs[i].Name] = defs[i].Risk
		}
	}
	var listed []tool.Tool
	for _, name := range binding.order {
		if !slices.Contains(allowed, name) {
			continue
		}
		if extra != nil && extra.restriction != nil {
			if !slices.Contains(extra.restriction.Allowed, name) {
				continue
			}
			if risk, ok := riskByName[name]; ok {
				if extra.restriction.DenyDestructive && risk == auratools.RiskDestructive {
					continue
				}
				if extra.restriction.DenyTrustGrant && risk == auratools.RiskTrustGrant {
					continue
				}
			}
		}
		listed = append(listed, binding.tools[name])
	}
	return listed
}

func (x *ADKExecutor) WithholdableTools() []string {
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

func (x *ADKExecutor) ownerTurn(definition *auraagent.Definition, class principal.Class, origin turn.Origin) bool {
	return class == principal.ClassOwner && definition.Audience == auraagent.AudienceOwner && origin != "" && origin != turn.OriginChild && origin != turn.OriginWorkflow && origin != turn.OriginProactive
}

type planInput struct {
	definition *auraagent.Definition
	req        *turn.TurnRequest
	extra      *turnContext
}

func (x *ADKExecutor) planOperations(ctx context.Context, in *planInput) *operationPlan {
	definition, req, extra := in.definition, in.req, in.extra
	plan := &operationPlan{kind: x.turnKind(req.Origin), core: x.toolsFor(definition, req.PrincipalClass, req.Origin, extra)}
	binding := x.binding()
	if binding == nil || extra.restriction != nil || !x.ownerTurn(definition, req.PrincipalClass, req.Origin) {
		return plan
	}
	allowed, ok := definition.ListedTools(req.PrincipalClass)
	if !ok || !slices.ContainsFunc(allowed, auratools.IsOperationEntry) {
		return plan
	}
	tracked := turnAccessFromContext(ctx).contentTaintTracked
	searchOffered := slices.ContainsFunc(plan.core, func(t tool.Tool) bool { return t.Name() == auratools.OperationSearchToolName })
	description, err := binding.surface.Describe(&operation.DescriptionInput{
		Turn:     operation.Turn{Origin: req.Origin, Kind: plan.kind, ContentTaintTracked: tracked},
		Search:   searchOffered,
		Listed:   namesOf(plan.core),
		Withheld: x.withheldTools(plan.core),
	})
	if err != nil {
		x.logger.WarnContext(ctx, "operation description unavailable", "component", "turn", "turn_id", req.TurnID, "error", err)
		plan.core = slices.DeleteFunc(plan.core, func(t tool.Tool) bool { return x.isOperationTool(t.Name()) })
		return plan
	}
	plan.description = description
	if searchOffered && extra.history != nil {
		plan.history = extra.history
		plan.visible = binding.generates
		plan.toolset = &operationToolset{plan: plan, core: plan.core, binding: binding, logger: x.logger, turnID: req.TurnID}
	}
	return plan
}

func (x *ADKExecutor) withheldTools(offered []tool.Tool) []string {
	names := namesOf(offered)
	return slices.DeleteFunc(x.WithholdableTools(), func(name string) bool { return slices.Contains(names, name) })
}

func namesOf(tools []tool.Tool) []string {
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name())
	}
	return names
}

func (p *operationPlan) loadedNow(sessionID string) ([]string, error) {
	if p == nil || p.history == nil || p.visible == nil {
		return nil, nil
	}
	events, err := p.history.CurrentEvents(sessionID)
	if err != nil {
		return nil, err
	}
	return recordedLoads(events, p.visible), nil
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

func recordedLoads(events []*session.Event, visible func(name string) bool) []string {
	return recordedLoadsByCall(events, visible, nil).ordered
}

func recordedLoadsByCall(events []*session.Event, visible, excludeCore func(name string) bool) loadedHistory {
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
			case part.FunctionCall != nil && ev.Author != userAuthor && part.FunctionCall.Name == auratools.OperationSearchToolName && strings.HasPrefix(part.FunctionCall.ID, callIDPrefix):
				searchCallIDs[part.FunctionCall.ID] = struct{}{}
			case part.FunctionResponse != nil && part.FunctionResponse.Name == auratools.OperationSearchToolName:
				if _, recorded := searchCallIDs[part.FunctionResponse.ID]; !recorded {
					continue
				}
				if len(ordered) >= operation.MaxLoaded {
					continue
				}
				for _, name := range operation.RecordedLoads(part.FunctionResponse.Response) {
					if len(ordered) >= operation.MaxLoaded {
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
	inner     adkmodel.LLM
	plan      *operationPlan
	coreNames map[string]bool
	catalog   []*genai.FunctionDeclaration
	sessionID string
}

func withDeferredOperations(inner adkmodel.LLM, plan *operationPlan, binding *operationBinding, sessionID string) adkmodel.LLM {
	if inner == nil || plan == nil || plan.history == nil || plan.visible == nil || binding == nil || sessionID == "" {
		return inner
	}
	coreNames := make(map[string]bool, len(plan.core))
	for _, t := range plan.core {
		coreNames[t.Name()] = true
	}
	var catalog []*genai.FunctionDeclaration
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
	if len(catalog) == 0 {
		return inner
	}
	return &deferredOperationModel{
		inner:     inner,
		plan:      plan,
		coreNames: coreNames,
		catalog:   catalog,
		sessionID: sessionID,
	}
}

func (d *deferredOperationModel) Name() string { return d.inner.Name() }

func (d *deferredOperationModel) GenerateContent(ctx context.Context, req *adkmodel.LLMRequest, stream bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	if events, err := d.plan.history.CurrentEvents(d.sessionID); err == nil {
		hist := recordedLoadsByCall(events, d.plan.visible, func(name string) bool { return d.coreNames[name] })
		ctx = auramodel.WithDeferredTools(ctx, &auramodel.DeferredTools{
			SearchToolName: auratools.OperationSearchToolName,
			Catalog:        d.catalog,
			SearchCallIDs:  hist.searchCallIDs,
			LoadedByCallID: hist.loadedByCallID,
		})
	}
	return d.inner.GenerateContent(ctx, req, stream)
}

type operationToolset struct {
	plan    *operationPlan
	core    []tool.Tool
	binding *operationBinding
	logger  *slog.Logger
	turnID  string
}

func (s *operationToolset) Name() string { return "aura_operations" }

func (s *operationToolset) Tools(ctx agent.ReadonlyContext) ([]tool.Tool, error) {
	names, err := s.plan.loadedNow(ctx.SessionID())
	if err != nil {
		s.logger.WarnContext(ctx, "operation toolset unavailable", "component", "turn", "turn_id", s.turnID, "error", fmt.Errorf("read the session history: %w", err))
		return nil, nil
	}
	loaded := make([]tool.Tool, 0, len(names))
	for _, name := range names {
		if slices.ContainsFunc(s.core, func(t tool.Tool) bool { return t.Name() == name }) {
			continue
		}
		if found, ok := s.binding.tools[name]; ok {
			loaded = append(loaded, found)
		}
	}
	return loaded, nil
}

func (x *ADKExecutor) withSearchScope(ctx context.Context, sessionID string, access *turnAccess) (context.Context, error) {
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
	}), nil
}
