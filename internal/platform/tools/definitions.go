package tools

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	MCPToolPrefix       = "mcp_"
	OperationToolPrefix = "aura_"

	OperationSearchToolName = "aura_operation_search"
	ToolSearchToolName      = "tool_search"
)

func IsOperationEntry(name string) bool {
	return strings.HasPrefix(name, OperationToolPrefix)
}

func IsMCPEntry(name string) bool {
	return strings.HasPrefix(name, MCPToolPrefix)
}

func MCPServerEntry(server string) string {
	return MCPToolPrefix + server
}

type PluginRef struct {
	ID          string
	Description string
}

const (
	PluginToolPrefix     = "plugin_"
	MaxPluginToolWireLen = 64
)

func IsPluginEntry(name string) bool {
	return strings.HasPrefix(name, PluginToolPrefix)
}

func PluginEntry(plugin string) string {
	return PluginToolPrefix + plugin
}

func PluginToolID(plugin, tool string) string {
	return plugin + "." + tool
}

func PluginToolWireName(plugin, tool string) string {
	return PluginToolPrefix + plugin + "_" + tool
}

func NamesPluginTool(entry, plugin string) bool {
	prefix := PluginEntry(plugin) + "_"
	return strings.HasPrefix(entry, prefix) && len(entry) > len(prefix)
}

func ListsPluginTool(entries []string, name, plugin string) bool {
	if slices.Contains(entries, name) {
		return true
	}
	return plugin != "" && slices.Contains(entries, PluginEntry(plugin))
}

func ListsTool(entries []string, name, server string) bool {
	if slices.Contains(entries, name) {
		return true
	}
	return server != "" && slices.Contains(entries, MCPServerEntry(server))
}

func ListedInCeiling(ceiling []string, name string, definition *Definition) bool {
	if definition.Plugin != nil {
		return ListsPluginTool(ceiling, name, definition.Plugin.ID)
	}
	return ListsTool(ceiling, name, definition.Server)
}

const (
	Version                  = "v1"
	KBSearchToolName         = "kb_search"
	KBReadToolName           = "kb_read"
	HandoffToolName          = "handoff_to_owner"
	AutomationResultToolName = "automation_result"
)

func IsKnowledgeTool(name string) bool {
	return name == KBSearchToolName || name == KBReadToolName
}

func Namespace(name, server, plugin, operation string) string {
	if server != "" {
		return server
	}
	if plugin != "" {
		return plugin
	}
	if operation != "" {
		if group, _, ok := strings.Cut(operation, "."); ok && group != "" {
			return group
		}
		return operation
	}
	if strings.HasPrefix(name, OperationToolPrefix) {
		rest := strings.TrimPrefix(name, OperationToolPrefix)
		if group, _, ok := strings.Cut(rest, "_"); ok && group != "" {
			return group
		}
	}
	return "builtin"
}

type ReadCachePolicy struct {
	Cacheable  bool
	Domain     string
	DefaultTTL time.Duration
}

type Definition struct {
	Name                    string
	Version                 string
	Channel                 string
	Server                  string
	Plugin                  *PluginRef
	Schema                  json.RawMessage
	RequiredCapabilities    []string
	RequiresApproval        bool
	Effectful               bool
	ExternalDispatch        bool
	DisableEffectRetry      bool
	IdempotentEffect        bool
	OptIn                   bool
	OwnerOptIn              bool
	ExternalSink            bool
	StateChanging           bool
	ReachesNetwork          bool
	NoStandingGrant         bool
	Orchestration           bool
	DurableWait             bool
	RepliesToRequester      bool
	ExactDisplay            bool
	Risk                    Risk
	ActionCategory          ActionCategory
	SafetyGroup             SafetyGroup
	Operation               string
	FreshApproval           bool
	ApprovalTTL             time.Duration
	PreviewUntilApply       bool
	TaintedGrant            TaintedGrant
	OwnerNotice             bool
	UntrustedOutput         bool
	OutputTaint             func(json.RawMessage) bool
	SinkRelief              *SinkRelief
	ReadCache               *ReadCachePolicy
	InvalidatesCacheDomains []string
	Description             string
	Display                 []string
	Validator               func(raw json.RawMessage) (json.RawMessage, error)
	EffectMetadata          func(sessionID, idempotencyKey string, arguments json.RawMessage) (map[string]string, error) `json:"-"`
}

type ActionCategory string

const (
	ActionCategoryNone             ActionCategory = ""
	ActionCategoryPurchase         ActionCategory = "purchase"
	ActionCategoryOutboundCall     ActionCategory = "outbound_call"
	ActionCategoryMessage          ActionCategory = "message"
	ActionCategoryPhysicalSecurity ActionCategory = "physical_security"
)

func (c ActionCategory) Valid() bool {
	switch c {
	case ActionCategoryNone, ActionCategoryPurchase, ActionCategoryOutboundCall, ActionCategoryMessage, ActionCategoryPhysicalSecurity:
		return true
	default:
		return false
	}
}

func IsPermanentL0ActionCategory(c ActionCategory) bool {
	switch c {
	case ActionCategoryPurchase, ActionCategoryOutboundCall, ActionCategoryMessage, ActionCategoryPhysicalSecurity:
		return true
	default:
		return false
	}
}

func InferPluginActionCategory(pluginID, toolName string, effect bool) ActionCategory {
	if !effect {
		return ActionCategoryNone
	}
	p := strings.ToLower(strings.TrimSpace(pluginID))
	t := strings.ToLower(strings.TrimSpace(toolName))
	if p == "" || t == "" {
		return ActionCategoryNone
	}
	isMessagingPlugin := p == "gmail" || p == "email" || p == "mail" ||
		p == "slack" || p == "telegram" || p == "discord" || p == "matrix" ||
		p == "sms" || p == "whatsapp" || p == "signal" || p == "imessage" ||
		p == "teams" || p == "messenger" ||
		strings.Contains(p, "mail") || strings.Contains(p, "messaging") || strings.Contains(p, "chat")
	if isMessagingPlugin && (t == "send" || t == "reply" || t == "post" || t == "message" || t == "dm" ||
		strings.HasPrefix(t, "send_") || strings.HasSuffix(t, "_send") ||
		strings.HasPrefix(t, "reply_") || strings.HasSuffix(t, "_reply") ||
		strings.HasPrefix(t, "post_") || strings.HasSuffix(t, "_post") ||
		strings.Contains(t, "send_message") || strings.Contains(t, "send_email")) {
		return ActionCategoryMessage
	}
	return ActionCategoryNone
}

func IsPermanentL0Target(target string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(target))
	if trimmed == "" {
		return false
	}
	switch trimmed {
	case "exec", "code_execute", "email_send", "a2a_delegate",
		"home.security-actuate", "aura_home_security_actuate",
		"ambient.actuate-critical", "aura_ambient_actuate_critical",
		"nodes.message.send", "aura_nodes_message_send",
		"purchases.checkout", "aura_purchases_checkout",
		"telephony.call-outbound", "aura_telephony_call_outbound":
		return true
	}
	for _, prefix := range []string{
		"reviewer.", "aura_reviewer_",
		"constitution.", "aura_constitution_",
		"limits.", "aura_limits_",
		"delegation.", "aura_delegation_",
		"federation.", "aura_federation_",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

func IsPermanentL0OperationClass(opClass string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(opClass))
	if trimmed == "" {
		return true
	}
	if IsPermanentL0Target(trimmed) {
		return true
	}
	if strings.HasPrefix(trimmed, "category:") {
		return IsPermanentL0ActionCategory(ActionCategory(strings.TrimPrefix(trimmed, "category:")))
	}
	if strings.HasSuffix(trimmed, ":"+string(RiskDestructive)) || strings.HasSuffix(trimmed, ":"+string(RiskTrustGrant)) || strings.HasSuffix(trimmed, ":l0") {
		return true
	}
	for _, prefix := range []string{
		"op:reviewer:",
		"op:constitution:",
		"op:limits:",
		"op:delegation:",
		"op:federation:",
		"tool:exec:",
		"tool:code_execute:",
		"tool:email_send:",
		"tool:a2a_delegate:",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

func IsPermanentL0Definition(def *Definition) bool {
	if def == nil {
		return true
	}
	if def.Risk == RiskTrustGrant || def.Risk == RiskDestructive {
		return true
	}
	if def.FreshApproval || def.PreviewUntilApply {
		return true
	}
	if IsPermanentL0ActionCategory(def.ActionCategory) {
		return true
	}
	if strings.TrimSpace(def.Channel) != "" {
		return true
	}
	if IsPermanentL0Target(def.Name) || IsPermanentL0Target(def.Operation) {
		return true
	}
	if def.Plugin != nil && IsPermanentL0ActionCategory(InferPluginActionCategory(def.Plugin.ID, strings.TrimPrefix(def.Name, PluginEntry(def.Plugin.ID)+"_"), def.Effectful || def.RequiresApproval)) {
		return true
	}
	return false
}

func CanonicalOperationClass(def *Definition) string {
	if def == nil {
		return ""
	}
	if def.ActionCategory != ActionCategoryNone {
		return "category:" + string(def.ActionCategory)
	}
	if strings.TrimSpace(def.Channel) != "" {
		return "category:" + string(ActionCategoryMessage)
	}
	if def.Plugin != nil {
		if inferred := InferPluginActionCategory(def.Plugin.ID, strings.TrimPrefix(def.Name, PluginEntry(def.Plugin.ID)+"_"), def.Effectful || def.RequiresApproval); inferred != ActionCategoryNone {
			return "category:" + string(inferred)
		}
	}
	if def.Operation != "" {
		group, _, _ := strings.Cut(def.Operation, ".")
		if def.FreshApproval || def.PreviewUntilApply {
			return "op:" + group + ":" + string(def.Risk) + ":l0"
		}
		return "op:" + group + ":" + string(def.Risk)
	}
	risk := def.Risk
	if risk == "" {
		if def.Effectful || def.StateChanging || def.ExternalSink {
			risk = RiskChange
		} else {
			risk = RiskRead
		}
	}
	if def.FreshApproval || def.PreviewUntilApply {
		return "tool:" + def.Name + ":" + string(risk) + ":l0"
	}
	return "tool:" + def.Name + ":" + string(risk)
}

type TaintedGrant string

const (
	TaintedGrantLabels TaintedGrant = "labels"
	TaintedGrantInert  TaintedGrant = "inert"
)

type SinkReliefKind string

const (
	SinkReliefLinkProvenance SinkReliefKind = "link_provenance"
	SinkReliefBoundedQuery   SinkReliefKind = "bounded_query"
)

type SinkRelief struct {
	Kind     SinkReliefKind
	Argument string
	MaxBytes int
}

func (d *Definition) IsExternalSink() bool {
	return d.ExternalSink || d.Channel != "" || d.Server != "" || d.Plugin != nil
}

func (d *Definition) RequiresTaintedApproval() bool {
	return d != nil && (d.IsExternalSink() || d.StateChanging)
}

func (d *Definition) ResultMayTaint() bool {
	return d != nil && (d.Server != "" || d.Plugin != nil || d.UntrustedOutput || d.OutputTaint != nil)
}

func (d *Definition) RunsAlone() bool {
	return d.Effectful || d.ExternalDispatch || d.Orchestration
}

func IsActingTool(def *Definition) bool {
	if def == nil {
		return true
	}
	if def.Name == "code_execute" {
		return true
	}
	return def.Effectful || def.StateChanging || def.ExternalDispatch
}

func IsForbiddenChildCapability(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "spawn_child", "wait_children", "message_child",
		"cc_start_run", "cc_spawn_worker", "cc_update_steps", "cc_verify_proposal", "cc_finish_run",
		"plan_submit", "plan_step", "plan_begin", "plan_finish",
		"ask_question", "todo_update", "handoff_to_owner":
		return true
	}
	return strings.HasPrefix(lower, "workflow_") ||
		strings.HasPrefix(lower, "aura_") ||
		strings.HasPrefix(lower, "staff.")
}

func IsLocalOrPrivateReadTool(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return true
	}
	switch lower {
	case "web_search", "web_fetch", "browser_navigate", "browser_screenshot", "browser_snapshot",
		"ask_coordinator", "tool_search", "aura_operation_search":
		return false
	default:
		if strings.HasPrefix(lower, "aura_staff_") {
			return false
		}
		return true
	}
}

func (d *Definition) IsReadCacheEligible() bool {
	if d == nil || d.ReadCache == nil || !d.ReadCache.Cacheable || strings.TrimSpace(d.ReadCache.Domain) == "" {
		return false
	}
	if d.Effectful || d.ExternalDispatch || d.StateChanging || d.RequiresApproval ||
		d.Orchestration || d.FreshApproval || d.NoStandingGrant ||
		d.PreviewUntilApply {
		return false
	}
	if d.Operation != "" && d.Risk != RiskRead {
		return false
	}
	return true
}

func (d *Definition) Key() string {
	return d.Name + "@" + d.Version
}

func (d *Definition) Validate(raw json.RawMessage) (json.RawMessage, error) {
	validated, err := d.validate(raw)
	if err != nil {
		return nil, err
	}
	if err := rejectAmbiguousKeys(raw); err != nil {
		return nil, err
	}
	return validated, nil
}

func (d *Definition) validate(raw json.RawMessage) (json.RawMessage, error) {
	if d.Validator == nil {
		return nil, fmt.Errorf("tool %q has no validator", d.Name)
	}
	return d.Validator(raw)
}
