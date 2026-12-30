package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
)

type Definition struct {
	ID              string
	Name            string
	IsBuiltin       bool
	IsCustomized    bool
	Enabled         bool
	ShowInChat      bool
	ToolsInherited  bool
	Description     string
	Instructions    string
	UseWhen         string
	BuiltInRules    string
	SoulFile        string
	ToolsPolicy     string
	Tools           []string
	CoreTools       []string
	RoutingTags     []string
	ModelRoute      string
	ReasoningEffort string
	PrivacyMode     string
	AdaptiveRouting *PersonaAdaptiveRouting
	MemoryScope     string
	Limits          Limits
	Audience        string
	Pairing         bool
	PrincipalTools  []string
	PublicTools     []string
	ApprovalTimeout time.Duration
	Messages        map[string]string
	GroupContext    string
	EvalDir         string
	Workflows       []string
	Plugins         []string
	EvalBehavior    *EvalBehavior

	Knowledge            []string
	PrincipalKnowledge   []string
	PublicKnowledge      []string
	KnowledgeContextMode string
	DelegatesTo          []string
	A2A                  *PersonaA2A
	Bot                  *PersonaBot

	bundle map[string]string
}

const (
	DefaultEvalMinScore   = 0.8
	DefaultEvalJudgeRoute = "auxiliary"
)

type EvalBehavior struct {
	Required            bool
	MinScore            float64
	JudgeRoute          string
	Schedule            string
	EnforceOnRegression bool
}

func audienceRank(audience string) int {
	switch audience {
	case AudiencePublic:
		return 2
	case AudienceTrusted:
		return 1
	default:
		return 0
	}
}

func classRank(class principal.Class) int {
	switch class {
	case principal.ClassOwner:
		return -1
	case principal.ClassPublic:
		return 2
	default:
		return 1
	}
}

func (d *Definition) Admits(class principal.Class) bool {
	return classRank(class) <= audienceRank(d.Audience)
}

func effectiveToolsPolicy(policy string, toolList []string, isBuiltin bool) string {
	switch policy {
	case ToolsPolicyNone, ToolsPolicyListed, ToolsPolicyAll:
		return policy
	}
	if len(toolList) > 0 {
		return ToolsPolicyListed
	}
	if isBuiltin {
		return ToolsPolicyListed
	}
	return ToolsPolicyAll
}

func validatePersonaToolsPolicy(policy string, toolList []string) (string, bool) {
	if !ValidToolsPolicy(policy) {
		return fmt.Sprintf("tools_policy must be %q, %q or %q", ToolsPolicyNone, ToolsPolicyListed, ToolsPolicyAll), false
	}
	if (policy == ToolsPolicyNone || policy == ToolsPolicyAll) && len(toolList) > 0 {
		return fmt.Sprintf("tools_policy %q cannot be combined with an explicit tools list", policy), false
	}
	return "", true
}

func resolveOverrideTools(override *Persona, isBuiltin bool, inherited []string) (policy string, resolved []string, toolsInherited bool) {
	if override == nil {
		return ToolsPolicyNone, nil, false
	}
	policy = override.EffectiveToolsPolicy(isBuiltin)
	switch policy {
	case ToolsPolicyNone, ToolsPolicyAll:
		return policy, nil, false
	case ToolsPolicyListed:
		if len(override.Tools) > 0 {
			return ToolsPolicyListed, append([]string(nil), override.Tools...), false
		}
		if isBuiltin && override.ToolsPolicy == "" {
			return ToolsPolicyListed, inherited, true
		}
		return ToolsPolicyListed, nil, false
	default:
		return ToolsPolicyNone, nil, false
	}
}

func (p *Persona) EffectiveToolsPolicy(isBuiltin bool) string {
	if p == nil {
		return ToolsPolicyNone
	}
	return effectiveToolsPolicy(p.ToolsPolicy, p.Tools, isBuiltin)
}

func (d *Definition) EffectiveToolsPolicy() string {
	if d == nil {
		return ToolsPolicyNone
	}
	return effectiveToolsPolicy(d.ToolsPolicy, d.Tools, false)
}

func (d *Definition) ToolCeiling(class principal.Class) (ceiling []string, restricted bool) {
	switch class {
	case principal.ClassOwner:
		if d.EffectiveToolsPolicy() != ToolsPolicyListed {
			return nil, false
		}
		return slices.Clone(d.Tools), false
	case principal.ClassPublic:
		return slices.Clone(d.PublicTools), true
	default:
		return slices.Clone(d.PrincipalTools), true
	}
}

func (d *Definition) ListedTools(class principal.Class) (allowed []string, ok bool) {
	if d == nil {
		return nil, false
	}
	if class == "" || class == principal.ClassOwner {
		switch d.EffectiveToolsPolicy() {
		case ToolsPolicyNone:
			return nil, false
		case ToolsPolicyAll:
			return nil, true
		case ToolsPolicyListed:
			if len(d.Tools) == 0 {
				return nil, false
			}
			return slices.Clone(d.Tools), true
		}
	}
	ceiling, restricted := d.ToolCeiling(class)
	if restricted && len(ceiling) == 0 {
		return nil, false
	}
	return ceiling, true
}

func (d *Definition) OffersPlainTool(class principal.Class, name string) bool {
	if class == "" {
		class = principal.ClassOwner
	}
	return d.AllowsTool(class, &tools.Definition{Name: name})
}

func (d *Definition) AllowsOptInTool(class principal.Class, name string, ownerEligible bool) bool {
	if d == nil || class == "" {
		return false
	}
	switch class {
	case principal.ClassOwner:
		if !ownerEligible || d.EffectiveToolsPolicy() != ToolsPolicyListed {
			return false
		}
		return slices.Contains(d.Tools, name)
	case principal.ClassTrusted, principal.ClassPublic:
		ceiling, _ := d.ToolCeiling(class)
		return slices.Contains(ceiling, name)
	default:
		return false
	}
}

func (d *Definition) AllowsTool(class principal.Class, tool *tools.Definition) bool {
	if d == nil || tool == nil {
		return false
	}
	if class == principal.ClassOwner && d.EffectiveToolsPolicy() == ToolsPolicyNone {
		return false
	}
	if tool.Channel == principal.ChannelEmail && class == principal.ClassPublic {
		return false
	}
	if tools.IsKnowledgeTool(tool.Name) {
		if len(d.KnowledgeFor(class)) == 0 {
			return false
		}
		if class == principal.ClassOwner {
			return true
		}
		ceiling, restricted := d.ToolCeiling(class)
		return restricted && tools.ListedInCeiling(ceiling, tool.Name, tool)
	}
	if tool.Plugin != nil {
		switch class {
		case principal.ClassOwner:
			return d.ListsPlugin(tool.Plugin.ID)
		case principal.ClassTrusted:
			if !d.ListsPlugin(tool.Plugin.ID) {
				return false
			}
			ceiling, _ := d.ToolCeiling(class)
			return tools.ListedInCeiling(ceiling, tool.Name, tool)
		default:
			return false
		}
	}
	switch class {
	case principal.ClassOwner:
		switch d.EffectiveToolsPolicy() {
		case ToolsPolicyNone:
			return false
		case ToolsPolicyListed:
			return tools.ListedInCeiling(d.Tools, tool.Name, tool)
		case ToolsPolicyAll:
			return tool.Server == "" && !tool.OptIn
		default:
			return false
		}
	case principal.ClassTrusted, principal.ClassPublic:
		ceiling, _ := d.ToolCeiling(class)
		return tools.ListedInCeiling(ceiling, tool.Name, tool)
	default:
		return false
	}
}

func (d *Definition) StepToolAllowed(class principal.Class, tool *tools.Definition) bool {
	if class == "" {
		return false
	}
	return d.AllowsTool(class, tool)
}

func (d *Definition) KnowledgeFor(class principal.Class) []string {
	switch class {
	case principal.ClassOwner:
		return slices.Clone(d.Knowledge)
	case principal.ClassTrusted:
		return slices.Clone(d.PrincipalKnowledge)
	case principal.ClassPublic:
		return slices.Clone(d.PublicKnowledge)
	default:
		return nil
	}
}

func (d *Definition) ListsPlugin(plugin string) bool {
	return slices.Contains(d.Plugins, plugin)
}

func (d *Definition) Message(key string) string {
	if !bundleOnlyMessages[key] {
		if text, ok := d.Messages[key]; ok {
			return text
		}
	}
	if text, ok := d.bundle[key]; ok {
		return text
	}
	return messageBundles[DefaultMessageLanguage][key]
}

func (d *Definition) FormatMessage(key string, pairs ...string) string {
	text := d.Message(key)
	if len(pairs) == 0 {
		return text
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

const (
	MemoryScopePersona = "persona"
	MemoryScopeShared  = "shared"
)

type Limits struct {
	TurnTimeout         time.Duration
	DefaultBudgetTokens int64
	BudgetTokens        int
}

type Fingerprint struct {
	AgentID     string
	SoulSHA256  string
	ToolsSHA256 string
	ModelRoute  string
}

func (d *Definition) Fingerprint() Fingerprint {
	policy := d.EffectiveToolsPolicy()
	var listed []string
	if policy == ToolsPolicyListed {
		listed = slices.Clone(d.Tools)
		slices.Sort(listed)
	}
	toolsText := "policy=" + policy
	if len(listed) > 0 {
		toolsText += "\n" + strings.Join(listed, "\n")
	}
	if len(d.Plugins) > 0 {
		plugins := slices.Clone(d.Plugins)
		slices.Sort(plugins)
		toolsText += "\nplugins=" + strings.Join(plugins, "\n")
	}
	if len(d.DelegatesTo) > 0 {
		delegates := slices.Clone(d.DelegatesTo)
		slices.Sort(delegates)
		toolsText += "\ndelegates_to=" + strings.Join(delegates, "\n")
	}
	return Fingerprint{
		AgentID:     d.ID,
		SoulSHA256:  sha256Hex(d.Instructions),
		ToolsSHA256: sha256Hex(toolsText),
		ModelRoute:  d.ModelRoute,
	}
}

func (d *Definition) EvalDigest() string {
	sorted := func(values []string) string {
		out := slices.Clone(values)
		slices.Sort(out)
		return fmt.Sprintf("%q", out)
	}
	keys := slices.Sorted(maps.Keys(d.Messages))
	messages := make([]string, 0, len(keys))
	for _, key := range keys {
		messages = append(messages, fmt.Sprintf("%q=%q", key, d.Messages[key]))
	}
	canonical := strings.Join([]string{
		fmt.Sprintf("soul=%q", d.Instructions),
		fmt.Sprintf("tools_policy=%q", d.EffectiveToolsPolicy()),
		"tools=" + sorted(d.Tools),
		"principal_tools=" + sorted(d.PrincipalTools),
		"public_tools=" + sorted(d.PublicTools),
		fmt.Sprintf("audience=%q", d.Audience),
		fmt.Sprintf("pairing=%t", d.Pairing),
		fmt.Sprintf("group_context=%q", d.GroupContext),
		fmt.Sprintf("model_route=%q", d.ModelRoute),
		"messages=" + strings.Join(messages, ","),
	}, "\n")
	if len(d.Workflows) > 0 {
		canonical += "\nworkflows=" + sorted(d.Workflows)
	}
	if len(d.Plugins) > 0 {
		canonical += "\nplugins=" + sorted(d.Plugins)
	}
	if len(d.Knowledge) > 0 {
		canonical += "\nknowledge=" + sorted(d.Knowledge)
	}
	if len(d.PrincipalKnowledge) > 0 {
		canonical += "\nprincipal_knowledge=" + sorted(d.PrincipalKnowledge)
	}
	if len(d.PublicKnowledge) > 0 {
		canonical += "\npublic_knowledge=" + sorted(d.PublicKnowledge)
	}
	if d.KnowledgeContextMode != "" {
		canonical += "\nknowledge_context_mode=" + d.KnowledgeContextMode
	}
	if len(d.DelegatesTo) > 0 {
		canonical += "\ndelegates_to=" + sorted(d.DelegatesTo)
	}
	if len(d.CoreTools) > 0 {
		canonical += "\ncore_tools=" + sorted(d.CoreTools)
	}
	if d.ReasoningEffort != "" {
		canonical += "\nreasoning_effort=" + d.ReasoningEffort
	}
	if d.PrivacyMode != "" {
		canonical += "\nprivacy_mode=" + d.PrivacyMode
	}
	return sha256Hex(canonical)
}

func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func (d *Definition) key() string {
	return d.ID
}

func (d *Definition) clone() Definition {
	return Definition{
		ID:              d.ID,
		Name:            d.Name,
		IsBuiltin:       d.IsBuiltin,
		IsCustomized:    d.IsCustomized,
		Enabled:         d.Enabled,
		ShowInChat:      d.ShowInChat,
		ToolsInherited:  d.ToolsInherited,
		Description:     d.Description,
		Instructions:    d.Instructions,
		UseWhen:         d.UseWhen,
		BuiltInRules:    d.BuiltInRules,
		SoulFile:        d.SoulFile,
		ToolsPolicy:     d.ToolsPolicy,
		Tools:           append([]string(nil), d.Tools...),
		CoreTools:       slices.Clone(d.CoreTools),
		RoutingTags:     append([]string(nil), d.RoutingTags...),
		ModelRoute:      d.ModelRoute,
		ReasoningEffort: d.ReasoningEffort,
		PrivacyMode:     d.PrivacyMode,
		AdaptiveRouting: cloneAdaptiveRouting(d.AdaptiveRouting),
		MemoryScope:     d.MemoryScope,
		Limits:          d.Limits,
		Audience:        d.Audience,
		Pairing:         d.Pairing,
		PrincipalTools:  slices.Clone(d.PrincipalTools),
		PublicTools:     slices.Clone(d.PublicTools),
		ApprovalTimeout: d.ApprovalTimeout,
		Messages:        maps.Clone(d.Messages),
		GroupContext:    d.GroupContext,
		EvalDir:         d.EvalDir,
		Workflows:       slices.Clone(d.Workflows),
		Plugins:         slices.Clone(d.Plugins),
		EvalBehavior:    d.EvalBehavior.clone(),

		Knowledge:            slices.Clone(d.Knowledge),
		PrincipalKnowledge:   slices.Clone(d.PrincipalKnowledge),
		PublicKnowledge:      slices.Clone(d.PublicKnowledge),
		KnowledgeContextMode: d.KnowledgeContextMode,
		DelegatesTo:          slices.Clone(d.DelegatesTo),
		A2A:                  clonePersonaA2A(d.A2A),
		Bot:                  clonePersonaBot(d.Bot),
		bundle:               d.bundle,
	}
}

func clonePersonaBot(b *PersonaBot) *PersonaBot {
	if b == nil {
		return nil
	}
	cp := *b
	return &cp
}

func (d *Definition) IsBot() bool {
	return d != nil && d.Audience != "" && d.Audience != AudienceOwner
}

func (d *Definition) OwnerAsVisitor() bool {
	return d != nil && d.IsBot() && d.Bot != nil && d.Bot.OwnerAsVisitor
}

func (d *Definition) AutoGoLiveSynced() bool {
	return d != nil && d.IsBot() && d.Bot != nil && d.Bot.AutoGoLiveSynced
}

func (d *Definition) BotMessagesPerPerson() int {
	if d != nil && d.Bot != nil && d.Bot.MessagesPerPerson > 0 {
		return d.Bot.MessagesPerPerson
	}
	return DefaultBotMessagesPerPerson
}

func (d *Definition) BotSpendPerDayMicros() int64 {
	if d != nil && d.Bot != nil && d.Bot.SpendPerDayMicros > 0 {
		return d.Bot.SpendPerDayMicros
	}
	return DefaultBotSpendPerDayMicros
}

func (d *Definition) BotFirstMessage() string {
	if d != nil && d.Bot != nil && strings.TrimSpace(d.Bot.FirstMessage) != "" {
		return strings.TrimSpace(d.Bot.FirstMessage)
	}
	return DefaultBotFirstMessage
}

func (d *Definition) HasExplicitDelegation() bool {
	return d != nil && !d.IsBot() && len(d.DelegatesTo) > 0
}

func (d *Definition) MayDelegateTo(targetID string) bool {
	if d == nil || d.IsBot() || len(d.DelegatesTo) == 0 {
		return false
	}
	trimmed := strings.TrimSpace(targetID)
	if trimmed == "" || trimmed == d.ID {
		return false
	}
	for _, entry := range d.DelegatesTo {
		if entry == "*" || entry == trimmed {
			return true
		}
	}
	return false
}

func cloneAdaptiveRouting(r *PersonaAdaptiveRouting) *PersonaAdaptiveRouting {
	if r == nil {
		return nil
	}
	copied := *r
	if r.Enabled != nil {
		enabled := *r.Enabled
		copied.Enabled = &enabled
	}
	return &copied
}

func clonePersonaA2A(a *PersonaA2A) *PersonaA2A {
	if a == nil {
		return nil
	}
	return &PersonaA2A{
		Expose: a.Expose,
		Skills: slices.Clone(a.Skills),
	}
}

func (d *Definition) ExposesA2A() bool {
	return d != nil && d.A2A != nil && d.A2A.Expose
}

func (b *EvalBehavior) clone() *EvalBehavior {
	if b == nil {
		return nil
	}
	cloned := *b
	return &cloned
}

func (d *Definition) supports(required []string) bool {
	for _, need := range required {
		if !slices.Contains(d.RoutingTags, need) {
			return false
		}
	}
	return true
}

func (d *Definition) unusedRoutingTagCount(required []string) int {
	unused := 0
	for _, declared := range d.RoutingTags {
		if !slices.Contains(required, declared) {
			unused++
		}
	}
	return unused
}
