package agent

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

var validID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

type InstructionOverlay struct {
	RevisionID  string
	OverlayText string
	UpdatedAt   time.Time
}

type Registry struct {
	mu               sync.RWMutex
	definitions      []Definition
	byID             map[string]int
	baseInstructions map[string]string
	overlays         map[string]InstructionOverlay
	bundle           map[string]string
	fallbackLanguage string
}

func newRegistry() *Registry {
	return &Registry{
		byID:             map[string]int{},
		baseInstructions: map[string]string{},
		overlays:         map[string]InstructionOverlay{},
	}
}

func (r *Registry) upsert(definition *Definition) {
	key := definition.key()
	r.baseInstructions[key] = definition.Instructions
	if index, ok := r.byID[key]; ok {
		r.definitions[index] = *definition
		return
	}
	r.byID[key] = len(r.definitions)
	r.definitions = append(r.definitions, *definition)
}

func composeInstructions(base, overlayText string) string {
	trimmedOverlay := strings.TrimSpace(overlayText)
	if trimmedOverlay == "" {
		return base
	}
	if strings.TrimSpace(base) == "" {
		return trimmedOverlay
	}
	return base + "\n\n" + trimmedOverlay
}

func (r *Registry) Lookup(id string) (Definition, bool) {
	if r == nil {
		return Definition{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	index, ok := r.byID[id]
	if !ok {
		return Definition{}, false
	}
	return r.definitions[index].clone(), true
}

func (r *Registry) ExposedA2APersonas() []Definition {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Definition
	for i := range r.definitions {
		if r.definitions[i].Enabled && r.definitions[i].ExposesA2A() {
			out = append(out, r.definitions[i].clone())
		}
	}
	slices.SortFunc(out, func(a, b Definition) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (r *Registry) BaseInstructions(id string) (string, bool) {
	if r == nil {
		return "", false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if _, ok := r.byID[id]; !ok {
		return "", false
	}
	return r.baseInstructions[id], true
}

func (r *Registry) InstructionOverlayFor(id string) (InstructionOverlay, bool) {
	if r == nil {
		return InstructionOverlay{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	ov, ok := r.overlays[id]
	return ov, ok
}

func (r *Registry) ApplyInstructionOverlay(agentID string, overlay InstructionOverlay) (Definition, error) {
	if r == nil {
		return Definition{}, codedError(ErrorCodeDefinitionInvalid, "agent registry must not be nil")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	index, ok := r.byID[agentID]
	if !ok {
		return Definition{}, codedError(ErrorCodeNotFound, fmt.Sprintf("agent %q is not registered", agentID))
	}
	if r.definitions[index].IsBot() {
		return Definition{}, codedError(ErrorCodePersonaInvalid, fmt.Sprintf("bot persona %q cannot receive live instruction overlays", agentID))
	}
	base := r.baseInstructions[agentID]
	composed := composeInstructions(base, overlay.OverlayText)
	if len(composed) > MaxSoulBytes {
		return Definition{}, codedError(ErrorCodeDefinitionInvalid, fmt.Sprintf("agent %q effective instructions exceed %d bytes", agentID, MaxSoulBytes))
	}
	r.definitions[index].Instructions = composed
	if strings.TrimSpace(overlay.OverlayText) == "" {
		delete(r.overlays, agentID)
	} else {
		r.overlays[agentID] = overlay
	}
	return r.definitions[index].clone(), nil
}

func (r *Registry) ClearInstructionOverlay(agentID string) (Definition, error) {
	if r == nil {
		return Definition{}, codedError(ErrorCodeDefinitionInvalid, "agent registry must not be nil")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	index, ok := r.byID[agentID]
	if !ok {
		return Definition{}, codedError(ErrorCodeNotFound, fmt.Sprintf("agent %q is not registered", agentID))
	}
	r.definitions[index].Instructions = r.baseInstructions[agentID]
	delete(r.overlays, agentID)
	return r.definitions[index].clone(), nil
}

func (r *Registry) CloneWithInstructionOverlay(agentID string, overlay InstructionOverlay) (*Registry, Definition, error) {
	if r == nil {
		return nil, Definition{}, codedError(ErrorCodeDefinitionInvalid, "agent registry must not be nil")
	}
	r.mu.RLock()
	clone := &Registry{
		definitions:      make([]Definition, len(r.definitions)),
		byID:             maps.Clone(r.byID),
		baseInstructions: maps.Clone(r.baseInstructions),
		overlays:         maps.Clone(r.overlays),
		bundle:           maps.Clone(r.bundle),
		fallbackLanguage: r.fallbackLanguage,
	}
	for i := range r.definitions {
		clone.definitions[i] = r.definitions[i].clone()
	}
	r.mu.RUnlock()
	def, err := clone.ApplyInstructionOverlay(agentID, overlay)
	if err != nil {
		return nil, Definition{}, err
	}
	return clone, def, nil
}

func (r *Registry) ReloadDefinitions(defs []Definition) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	nextDefs := make([]Definition, 0, len(defs))
	nextByID := make(map[string]int, len(defs))
	nextBase := make(map[string]string, len(defs))
	for i := range defs {
		d := defs[i].clone()
		key := d.key()
		nextBase[key] = d.Instructions
		if ov, ok := r.overlays[key]; ok {
			composed := composeInstructions(d.Instructions, ov.OverlayText)
			if len(composed) <= MaxSoulBytes {
				d.Instructions = composed
			}
		}
		if idx, exists := nextByID[key]; exists {
			nextDefs[idx] = d
		} else {
			nextByID[key] = len(nextDefs)
			nextDefs = append(nextDefs, d)
		}
	}
	for id := range r.overlays {
		if _, exists := nextByID[id]; !exists {
			delete(r.overlays, id)
		}
	}
	r.definitions = nextDefs
	r.byID = nextByID
	r.baseInstructions = nextBase
}

func (r *Registry) RecallScope(id string) ([]string, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	index, ok := r.byID[id]
	if !ok {
		return nil, false
	}
	if r.definitions[index].MemoryScope != MemoryScopeShared {
		return []string{id}, true
	}
	readable := make([]string, 0, len(r.definitions))
	for i := range r.definitions {
		if r.definitions[i].MemoryScope == MemoryScopeShared {
			readable = append(readable, r.definitions[i].ID)
		}
	}
	return readable, true
}

func (r *Registry) Definitions() []Definition {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]Definition, 0, len(r.definitions))
	for i := range r.definitions {
		result = append(result, r.definitions[i].clone())
	}
	return result
}

func (r *Registry) List() []Definition {
	return r.Definitions()
}

func (r *Registry) Resolve(required []string, preferID *string) (Definition, error) {
	if preferID != nil {
		definition, ok := r.Lookup(*preferID)
		if !ok {
			return Definition{}, codedError(ErrorCodeNotFound, fmt.Sprintf("agent %q is not registered", *preferID))
		}
		if !definition.Enabled {
			return Definition{}, codedError(ErrorCodePersonaInvalid, fmt.Sprintf("agent %q is disabled", *preferID))
		}
		return definition, nil
	}
	if r == nil {
		return Definition{}, codedError(ErrorCodeResolutionFailed, "agent registry is nil")
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	best := -1
	bestUnused := 0
	for index := range r.definitions {
		definition := &r.definitions[index]
		if !definition.Enabled || definition.ID == GeneralID || !definition.supports(required) {
			continue
		}
		unused := definition.unusedRoutingTagCount(required)
		if best < 0 || unused < bestUnused {
			best, bestUnused = index, unused
		}
	}
	if best < 0 {
		return Definition{}, codedError(ErrorCodeResolutionFailed, fmt.Sprintf("no agent covers required routing tags [%s]", strings.Join(required, ", ")))
	}
	return r.definitions[best].clone(), nil
}

// SpecialistsFor lists who the coordinator may hand work to: General first, then
// the owner's own personas by id. delegates_to narrows only the own personas.
func (r *Registry) SpecialistsFor(coordinatorID string) []Definition {
	if r == nil {
		return nil
	}
	coordID := cmp.Or(strings.TrimSpace(coordinatorID), DefaultID)
	r.mu.RLock()
	defer r.mu.RUnlock()
	coordIdx, ok := r.byID[coordID]
	if !ok || !r.definitions[coordIdx].Enabled || r.definitions[coordIdx].Audience != AudienceOwner {
		return nil
	}
	coord := &r.definitions[coordIdx]
	explicit := coord.HasExplicitDelegation()
	out := make([]Definition, 0, len(r.definitions))
	for i := range r.definitions {
		def := &r.definitions[i]
		if def.ID == coord.ID || def.ID == DefaultID || def.Audience != AudienceOwner || !def.Enabled {
			continue
		}
		if explicit && def.ID != GeneralID && !coord.MayDelegateTo(def.ID) {
			continue
		}
		out = append(out, def.clone())
	}
	slices.SortFunc(out, func(a, b Definition) int {
		return cmp.Or(cmp.Compare(generalRank(a.ID), generalRank(b.ID)), strings.Compare(a.ID, b.ID))
	})
	return out
}

func generalRank(id string) int {
	if id == GeneralID {
		return 0
	}
	return 1
}

// ResolveSpecialist picks the worker of one task. A named persona is used or
// refused, never replaced. Tags pick the closest own persona, and everything else
// goes to General.
func (r *Registry) ResolveSpecialist(coordinatorID string, required []string, preferID *string) (Definition, error) {
	if r == nil {
		return Definition{}, codedError(ErrorCodeResolutionFailed, "agent registry is nil")
	}
	coordID := cmp.Or(strings.TrimSpace(coordinatorID), DefaultID)
	specialists := r.SpecialistsFor(coordID)
	target := ""
	if preferID != nil {
		target = strings.TrimSpace(*preferID)
	}
	if target != "" {
		for i := range specialists {
			if specialists[i].ID == target {
				return specialists[i], nil
			}
		}
		def, exists := r.Lookup(target)
		switch {
		case !exists:
			return Definition{}, codedError(ErrorCodeNotFound, fmt.Sprintf("agent %q is not registered", target))
		case !def.Enabled && target == GeneralID:
			return Definition{}, errGeneralDisabled()
		case !def.Enabled:
			return Definition{}, codedError(ErrorCodePersonaInvalid, fmt.Sprintf("agent %q is disabled", target))
		}
		return Definition{}, codedError(ErrorCodePersonaInvalid, fmt.Sprintf("agent %q is not an eligible specialist for %q", target, coordID))
	}
	general := -1
	best := -1
	bestUnused := 0
	for index := range specialists {
		definition := &specialists[index]
		if definition.ID == GeneralID {
			general = index
			continue
		}
		if len(required) == 0 || !definition.supports(required) {
			continue
		}
		unused := definition.unusedRoutingTagCount(required)
		if best < 0 || unused < bestUnused {
			best, bestUnused = index, unused
		}
	}
	switch {
	case best >= 0:
		return specialists[best], nil
	case general >= 0:
		return specialists[general], nil
	}
	if def, exists := r.Lookup(GeneralID); exists && !def.Enabled {
		return Definition{}, errGeneralDisabled()
	}
	return Definition{}, codedError(ErrorCodeResolutionFailed, fmt.Sprintf("agent %q cannot hand work over", coordID))
}

func errGeneralDisabled() error {
	return codedError(ErrorCodeGeneralDisabled, "General is switched off and no persona of your own was named; do the work yourself")
}

func Build(overrides []Persona, knownTools []string, catalog []tools.Definition, modelRoutes []string, deploymentLanguage string) (*Registry, error) {
	return BuildWithMCP(overrides, knownTools, catalog, nil, modelRoutes, deploymentLanguage)
}

func BuildWithMCP(overrides []Persona, knownTools []string, catalog []tools.Definition, mcpServers, modelRoutes []string, deploymentLanguage string) (*Registry, error) {
	bundle, fallback := selectMessageBundle(deploymentLanguage)
	registry := newRegistry()
	registry.bundle = bundle
	registry.fallbackLanguage = fallback
	for index := range builtins {
		definition := builtins[index].clone()
		definition.MemoryScope = MemoryScopePersona
		definition.Name = cmp.Or(definition.Name, definition.ID)
		definition.Audience = AudienceOwner
		definition.GroupContext = GroupContextPerPrincipal
		definition.ToolsInherited = definition.ID != GeneralID
		switch definition.ID {
		case GeneralID:
			definition.BuiltInRules = GeneralRules
		case DefaultID:
			definition.BuiltInRules = CoreRules(definition.Name, true)
		}
		if definition.ID == DefaultID {
			definition.Tools = defaultMainTools(knownTools, catalog, AudienceOwner)
		}
		definition.bundle = bundle
		registry.upsert(&definition)
	}
	seen := make(map[string]struct{}, len(overrides))
	for index := range overrides {
		override, keep := AdoptRetired(&overrides[index], knownTools)
		if !keep {
			continue
		}
		definition, err := buildOverride(&override, index, knownTools, catalog, mcpServers, modelRoutes)
		if err != nil {
			return nil, err
		}
		if _, duplicate := seen[definition.ID]; duplicate {
			return nil, codedError(ErrorCodeDuplicateID, fmt.Sprintf("agents.definitions[%d].id: duplicate agent id %q", index, definition.ID))
		}
		seen[definition.ID] = struct{}{}
		definition.bundle = bundle
		registry.upsert(definition)
	}
	replaceRetiredDelegates(registry)
	if err := validateDelegationReferences(registry, overrides); err != nil {
		return nil, err
	}
	return registry, nil
}

// replaceRetiredDelegates points a delegates_to entry for a persona that no
// longer exists at General, so a list never becomes empty, which would mean everybody.
func replaceRetiredDelegates(registry *Registry) {
	for i := range registry.definitions {
		definition := &registry.definitions[i]
		var next []string
		for _, target := range definition.DelegatesTo {
			if _, exists := registry.byID[target]; !exists && IsRetiredBuiltinID(target) {
				target = GeneralID
			}
			if !slices.Contains(next, target) {
				next = append(next, target)
			}
		}
		definition.DelegatesTo = next
	}
}

func validateDelegationReferences(registry *Registry, overrides []Persona) error {
	for index := range overrides {
		override := &overrides[index]
		if len(override.DelegatesTo) == 0 {
			continue
		}
		field := fmt.Sprintf("agents.definitions[%d].delegates_to", index)
		def, ok := registry.Lookup(override.ID)
		if !ok {
			continue
		}
		if def.Audience != AudienceOwner {
			return codedError(ErrorCodePersonaInvalid, field+": only owner-audience personas may declare delegates_to")
		}
		for _, targetID := range def.DelegatesTo {
			if targetID == "*" {
				continue
			}
			target, exists := registry.Lookup(targetID)
			if !exists {
				return codedError(ErrorCodeDefinitionInvalid, fmt.Sprintf("%s: unknown specialist persona %q", field, targetID))
			}
			if target.Audience != AudienceOwner {
				return codedError(ErrorCodePersonaInvalid, fmt.Sprintf("%s: specialist persona %q must have audience %q", field, targetID, AudienceOwner))
			}
		}
	}
	return nil
}

func buildOverride(override *Persona, index int, knownTools []string, catalog []tools.Definition, mcpServers, modelRoutes []string) (*Definition, error) {
	field := fmt.Sprintf("agents.definitions[%d]", index)
	if strings.TrimSpace(override.ID) == "" {
		return nil, codedError(ErrorCodeDefinitionInvalid, field+".id must not be empty")
	}
	if !validID.MatchString(override.ID) {
		return nil, codedError(ErrorCodeDefinitionInvalid, field+".id must be lowercase letters, digits, '-' or '_', start with a letter, and be at most 64 characters")
	}
	definition := Definition{
		ID:              override.ID,
		Description:     override.Description,
		UseWhen:         strings.TrimSpace(override.UseWhen),
		ModelRoute:      override.ModelRoute,
		ReasoningEffort: override.ReasoningEffort,
		PrivacyMode:     override.PrivacyMode,
		AdaptiveRouting: cloneAdaptiveRouting(override.AdaptiveRouting),
		MemoryScope:     cmp.Or(override.MemoryScope, MemoryScopePersona),
		Limits: Limits{
			TurnTimeout:         time.Duration(override.Limits.TurnTimeout),
			DefaultBudgetTokens: override.Limits.DefaultBudgetTokens,
			BudgetTokens:        override.Limits.BudgetTokens,
		},
		Audience:        cmp.Or(override.Audience, AudienceOwner),
		Pairing:         override.Pairing,
		PrincipalTools:  slices.Clone(override.PrincipalTools),
		PublicTools:     slices.Clone(override.PublicTools),
		CoreTools:       slices.Clone(override.CoreTools),
		ApprovalTimeout: time.Duration(override.ApprovalTimeout),
		Messages:        maps.Clone(override.Messages),
		GroupContext:    cmp.Or(override.GroupContext, GroupContextPerPrincipal),
		EvalDir:         override.Evals.Dir,
		Workflows:       slices.Clone(override.Workflows),
		Plugins:         slices.Clone(override.Plugins),

		Knowledge:            slices.Clone(override.Knowledge),
		PrincipalKnowledge:   slices.Clone(override.PrincipalKnowledge),
		PublicKnowledge:      slices.Clone(override.PublicKnowledge),
		KnowledgeContextMode: override.KnowledgeContextMode,
		DelegatesTo:          slices.Clone(override.DelegatesTo),
	}
	if behavior := override.Evals.Behavior; behavior != nil {
		definition.EvalBehavior = &EvalBehavior{
			Required:            behavior.Required,
			MinScore:            cmp.Or(behavior.MinScore, DefaultEvalMinScore),
			JudgeRoute:          cmp.Or(behavior.JudgeRoute, DefaultEvalJudgeRoute),
			Schedule:            behavior.Schedule,
			EnforceOnRegression: behavior.EnforceOnRegression,
		}
	}
	if definition.MemoryScope != MemoryScopePersona && definition.MemoryScope != MemoryScopeShared {
		return nil, codedError(ErrorCodeDefinitionInvalid, fmt.Sprintf("%s.memory_scope must be %q or %q", field, MemoryScopePersona, MemoryScopeShared))
	}
	if definition.KnowledgeContextMode != "" && !turn.ValidKnowledgeContextMode(definition.KnowledgeContextMode) {
		return nil, codedError(ErrorCodeDefinitionInvalid, fmt.Sprintf("%s.knowledge_context_mode must be %q or %q", field, turn.KnowledgeContextModeAuto, turn.KnowledgeContextModeOnDemand))
	}
	if definition.ReasoningEffort != "" {
		if _, ok := runtimeingress.ParseEffortLevel(definition.ReasoningEffort); !ok {
			return nil, codedError(ErrorCodePersonaInvalid, field+`.reasoning_effort must be "auto", "off", "low", "medium", "high" or "max"`)
		}
	}
	if definition.PrivacyMode != "" && !validPrivacyMode(definition.PrivacyMode) {
		return nil, codedError(ErrorCodePersonaInvalid, field+`.privacy_mode must be "hybrid", "scrub_cloud" or "local_only"`)
	}
	if utf8.RuneCountInString(definition.UseWhen) > MaxUseWhenRunes || strings.ContainsFunc(definition.UseWhen, unicode.IsControl) {
		return nil, codedError(ErrorCodePersonaInvalid, fmt.Sprintf("%s.use_when must be one line of at most %d characters", field, MaxUseWhenRunes))
	}
	if override.ID == GeneralID {
		if err := validateGeneral(override, field); err != nil {
			return nil, err
		}
	}
	builtin, isBuiltin := builtinByID(override.ID)
	definition.IsBuiltin = isBuiltin
	definition.IsCustomized = isBuiltin
	definition.Enabled = true
	if override.Enabled != nil {
		if override.ID == DefaultID && !*override.Enabled {
			return nil, codedError(ErrorCodeDefinitionInvalid, field+".enabled: default persona \"main\" cannot be disabled")
		}
		definition.Enabled = *override.Enabled
	}
	if isBuiltin {
		definition.Name = builtin.Name
		definition.Description = cmp.Or(strings.TrimSpace(override.Description), builtin.Description)
		definition.Tools, _ = BuiltinToolsFor(override.ID, definition.Audience, knownTools, catalog)
		definition.Instructions = builtin.Instructions
		definition.ShowInChat = builtin.ShowInChat
	} else {
		definition.Instructions = override.Instructions
		definition.ShowInChat = true
	}
	if detail, ok := validatePersonaToolsPolicy(override.ToolsPolicy, override.Tools); !ok {
		return nil, codedError(ErrorCodePersonaInvalid, field+"."+detail)
	}
	if override.ShowInChat != nil {
		if override.ID == DefaultID && !*override.ShowInChat {
			return nil, codedError(ErrorCodeDefinitionInvalid, field+".show_in_chat: default persona \"main\" cannot be hidden from chat")
		}
		definition.ShowInChat = *override.ShowInChat
	}
	if strings.TrimSpace(override.Instructions) != "" {
		definition.Instructions = override.Instructions
	}
	if override.Soul != "" {
		definition.Instructions = override.Soul
		definition.SoulFile = override.SoulFile
	}
	definition.ToolsPolicy, definition.Tools, definition.ToolsInherited = resolveOverrideTools(override, isBuiltin && override.ID != GeneralID, definition.Tools)
	if override.ID == GeneralID {
		definition.ShowInChat = false
		definition.BuiltInRules = GeneralRules
		definition.Instructions = composeInstructions(GeneralRules, ownInstructions(override))
	}
	if path, detail := operationToolDefect(definition.Audience, &toolLists{listed: definition.Tools, principal: definition.PrincipalTools, public: definition.PublicTools}); path != "" {
		return nil, codedError(ErrorCodePersonaInvalid, field+"."+path+": "+detail)
	}
	definition.RoutingTags = append([]string(nil), override.RoutingTags...)
	definition.A2A = clonePersonaA2A(override.A2A)
	definition.Bot = clonePersonaBot(override.Bot)
	definition.Name = cmp.Or(override.Name, definition.Name, definition.ID)
	if override.ID == DefaultID {
		definition.BuiltInRules = CoreRules(definition.Name, true)
	}

	if !isBuiltin && strings.TrimSpace(definition.Instructions) == "" {
		return nil, codedError(ErrorCodeDefinitionInvalid, field+".instructions must not be empty")
	}
	if !isBuiltin && definition.Description == "" {
		return nil, codedError(ErrorCodeDefinitionInvalid, field+".description must not be empty")
	}
	for _, tool := range definition.Tools {
		if tools.IsMCPEntry(tool) {
			if !namesConfiguredMCPServer(tool, mcpServers) {
				return nil, codedError(ErrorCodePersonaInvalid, field+".tools: "+fmt.Sprintf("%q", tool)+" does not name a configured mcp server")
			}
			continue
		}
		if !slices.Contains(knownTools, tool) {
			if tools.IsOperationEntry(tool) {
				return nil, codedError(ErrorCodePersonaInvalid, field+".tools: an aura_ entry must name the discovery tool or a generated operation tool")
			}
			return nil, codedError(ErrorCodeUnknownTool, field+".tools: unknown tool "+fmt.Sprintf("%q", tool))
		}
	}
	if err := validateToolCeilings(&definition, field, knownTools, catalog, mcpServers); err != nil {
		return nil, err
	}
	seenRoutingTags := make([]string, 0, len(definition.RoutingTags))
	for _, tag := range definition.RoutingTags {
		if !knownRoutingTag(tag) {
			return nil, codedError(ErrorCodeUnknownRoutingTag, field+".routing_tags: unknown routing tag "+fmt.Sprintf("%q", tag))
		}
		if slices.Contains(seenRoutingTags, tag) {
			return nil, codedError(ErrorCodeDefinitionInvalid, field+".routing_tags: duplicate routing tag "+fmt.Sprintf("%q", tag))
		}
		seenRoutingTags = append(seenRoutingTags, tag)
	}
	if definition.ModelRoute != "" && !slices.Contains(modelRoutes, definition.ModelRoute) {
		return nil, codedError(ErrorCodeUnknownModelRoute, field+".model_route: unknown model route "+fmt.Sprintf("%q", definition.ModelRoute))
	}
	if definition.EvalBehavior != nil && !slices.Contains(modelRoutes, definition.EvalBehavior.JudgeRoute) {
		return nil, codedError(ErrorCodeUnknownModelRoute, field+".evals.behavior.judge_route: unknown model route "+fmt.Sprintf("%q", definition.EvalBehavior.JudgeRoute))
	}
	if definition.Limits.TurnTimeout < 0 {
		return nil, codedError(ErrorCodeDefinitionInvalid, field+".limits.turn_timeout must not be negative")
	}
	if definition.Limits.DefaultBudgetTokens < 0 {
		return nil, codedError(ErrorCodeDefinitionInvalid, field+".limits.default_budget_tokens must not be negative")
	}
	if len(definition.DelegatesTo) > 0 && definition.Audience != AudienceOwner {
		return nil, codedError(ErrorCodePersonaInvalid, field+".delegates_to: bots cannot delegate to workers")
	}
	if err := validateDelegatesTo(&definition, field); err != nil {
		return nil, err
	}
	return &definition, nil
}

func ownInstructions(override *Persona) string {
	return strings.TrimSpace(cmp.Or(override.Soul, override.Instructions))
}

// validateGeneral keeps the built-in worker an owner-only worker without memory,
// chat or an inbound binding.
func validateGeneral(override *Persona, field string) error {
	var problem string
	switch {
	case override.Audience != "" && override.Audience != AudienceOwner:
		problem = ".audience: General serves only the owner"
	case override.ShowInChat != nil && *override.ShowInChat:
		problem = ".show_in_chat: General is a worker, not a chat partner"
	case override.MemoryScope != "" && override.MemoryScope != MemoryScopePersona:
		problem = ".memory_scope: General has no shared memory"
	case len(override.DelegatesTo) > 0:
		problem = ".delegates_to: workers do not hand work over"
	case override.A2A != nil && override.A2A.Expose:
		problem = ".a2a: General cannot be reached from outside"
	case override.Bot != nil || override.Pairing:
		problem = ".bot: General cannot be a bot"
	default:
		return nil
	}
	return codedError(ErrorCodePersonaInvalid, field+problem)
}

func validateDelegatesTo(definition *Definition, field string) error {
	if len(definition.DelegatesTo) == 0 {
		return nil
	}
	path := field + ".delegates_to"
	seen := make(map[string]struct{}, len(definition.DelegatesTo))
	for _, entry := range definition.DelegatesTo {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" || trimmed != entry {
			return codedError(ErrorCodeDefinitionInvalid, path+": entry must not be empty or have surrounding whitespace")
		}
		if entry == "*" {
			if len(definition.DelegatesTo) > 1 {
				return codedError(ErrorCodeDefinitionInvalid, path+": wildcard \"*\" cannot be combined with explicit persona ids")
			}
			continue
		}
		if !validID.MatchString(entry) {
			return codedError(ErrorCodeDefinitionInvalid, fmt.Sprintf("%s: invalid persona id %q", path, entry))
		}
		if entry == definition.ID {
			return codedError(ErrorCodeDefinitionInvalid, fmt.Sprintf("%s: persona %q cannot delegate to itself", path, definition.ID))
		}
		if _, dup := seen[entry]; dup {
			return codedError(ErrorCodeDefinitionInvalid, fmt.Sprintf("%s: duplicate persona id %q", path, entry))
		}
		seen[entry] = struct{}{}
	}
	return nil
}

func inheritedTools(builtin []string, audience string) []string {
	inherited := make([]string, 0, len(builtin))
	for _, name := range builtin {
		if audience != AudienceOwner && tools.IsOperationEntry(name) {
			continue
		}
		inherited = append(inherited, name)
	}
	return inherited
}

func validateToolCeilings(definition *Definition, field string, knownTools []string, catalog []tools.Definition, mcpServers []string) error {
	var available []string
	switch definition.EffectiveToolsPolicy() {
	case ToolsPolicyAll:
		available = knownTools
	case ToolsPolicyListed:
		available = definition.Tools
	case ToolsPolicyNone:
		available = nil
	}
	if len(definition.Knowledge) > 0 {
		available = slices.Clone(available)
		for _, kbTool := range []string{tools.KBSearchToolName, tools.KBReadToolName} {
			if !slices.Contains(available, kbTool) {
				available = append(available, kbTool)
			}
		}
	}
	for _, tool := range definition.PrincipalTools {
		if tools.IsPluginEntry(tool) {
			if !namesListedPlugin(tool, definition.Plugins) {
				return codedError(ErrorCodePersonaInvalid, fmt.Sprintf("%s.principal_tools: %q does not name a plugin the persona lists", field, tool))
			}
			continue
		}
		if !listedInTools(tool, available, mcpServers) {
			return codedError(ErrorCodePersonaInvalid, fmt.Sprintf("%s.principal_tools: %q is not one of the persona's tools", field, tool))
		}
	}
	for _, tool := range definition.PublicTools {
		if tools.IsPluginEntry(tool) {
			return codedError(ErrorCodePersonaInvalid, fmt.Sprintf("%s.public_tools: %q is a plugin tool and plugin tools are never available to public principals", field, tool))
		}
		if tools.IsMCPEntry(tool) {
			return codedError(ErrorCodePersonaInvalid, fmt.Sprintf("%s.public_tools: %q is an mcp tool and mcp tools are never available to public principals", field, tool))
		}
		if !slices.Contains(available, tool) {
			return codedError(ErrorCodePersonaInvalid, fmt.Sprintf("%s.public_tools: %q is not one of the persona's tools", field, tool))
		}
		if isEffectful(tool, catalog) {
			return codedError(ErrorCodePersonaInvalid, fmt.Sprintf("%s.public_tools: %q is an effect-tier tool", field, tool))
		}
	}
	return nil
}

func isEffectful(name string, catalog []tools.Definition) bool {
	for i := range catalog {
		if catalog[i].Name == name {
			return catalog[i].Effectful
		}
	}
	return true
}

func (d *Definition) AllowsPrincipalTool(toolName, server string) bool {
	return tools.ListsTool(d.PrincipalTools, toolName, server)
}

func listedInTools(entry string, available, servers []string) bool {
	if slices.Contains(available, entry) {
		return true
	}
	if !tools.IsMCPEntry(entry) {
		return false
	}
	for _, server := range servers {
		serverEntry := tools.MCPServerEntry(server)
		if strings.HasPrefix(entry, serverEntry+"_") && len(entry) > len(serverEntry)+1 && slices.Contains(available, serverEntry) {
			return true
		}
	}
	return false
}

func namesConfiguredMCPServer(entry string, servers []string) bool {
	for _, server := range servers {
		serverEntry := tools.MCPServerEntry(server)
		if entry == serverEntry || (strings.HasPrefix(entry, serverEntry+"_") && len(entry) > len(serverEntry)+1) {
			return true
		}
	}
	return false
}

func namesListedPlugin(entry string, plugins []string) bool {
	for _, plugin := range plugins {
		if entry == tools.PluginEntry(plugin) || tools.NamesPluginTool(entry, plugin) {
			return true
		}
	}
	return false
}
