package turn

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type PartSource = runtimeingress.PartSource

const (
	PartSourceRelayed         = runtimeingress.PartSourceRelayed
	PartSourceAttachment      = runtimeingress.PartSourceAttachment
	PartSourceVoiceTranscript = runtimeingress.PartSourceVoiceTranscript
	PartSourceInboxContext    = runtimeingress.PartSourceInboxContext
)

type TaintSource string

const (
	TaintSourceOrigin             TaintSource = "origin"
	TaintSourceClientHistory      TaintSource = "client_history"
	TaintSourceWorkflowInput      TaintSource = "workflow_input"
	TaintSourceParentChild        TaintSource = "parent_child"
	TaintSourceExecBackground     TaintSource = "exec_background"
	TaintSourceScheduleOrigin     TaintSource = "schedule_origin"
	TaintSourceWebOnly            TaintSource = "web_only"
	TaintSourceKnowledgeScope     TaintSource = "knowledge_scope"
	TaintSourceRelayedInput       TaintSource = "relayed_input"
	TaintSourceAttachment         TaintSource = "attachment"
	TaintSourceVoiceTranscript    TaintSource = "voice_transcript"
	TaintSourceOtherPrincipal     TaintSource = "other_principal"
	TaintSourceSession            TaintSource = "session"
	TaintSourceKnowledge          TaintSource = "knowledge"
	TaintSourceRecall             TaintSource = "recall"
	TaintSourceSkill              TaintSource = "skill"
	TaintSourceWorkspace          TaintSource = "workspace"
	TaintSourceToolResult         TaintSource = "tool_result"
	TaintSourceLegacy             TaintSource = "legacy"
	TaintSourceTriggerPayload     TaintSource = "trigger_payload"
	TaintSourceProactive          TaintSource = "proactive"
	TaintSourceSelfImprove        TaintSource = "self_improve"
	TaintSourceStaffClarification TaintSource = "staff_clarification"
	TaintSourceStaffGroup         TaintSource = "staff_group"
	TaintSourceLiveVision         TaintSource = "live_vision"
	TaintSourceA2AInbound         TaintSource = "a2a_inbound"
	TaintSourceA2APeerResponse    TaintSource = "a2a_peer_response"
	TaintSourceSmartHome          TaintSource = "smart_home"
	TaintSourceAmbient            TaintSource = "ambient_node"
	TaintSourceCanvasInteraction  TaintSource = "canvas_interaction"
	TaintSourceMCPApp             TaintSource = "mcp_app"
	TaintSourceTelephonyCallee    TaintSource = "telephony_callee"
	TaintSourceDesktop            TaintSource = "desktop"
	TaintSourceInboxUpdate        TaintSource = "inbox_update"
)

const MaxTaintDetailBytes = 120

// retiredTaintSources names stored sources whose feature no longer exists, with
// the source that is treated the same way. A stored mark never loses its effect.
var retiredTaintSources = map[TaintSource]TaintSource{
	"command_center": TaintSourceParentChild,
}

// CurrentTaintSource returns the source that stands for a stored one.
func CurrentTaintSource(source TaintSource) TaintSource {
	if current, retired := retiredTaintSources[source]; retired {
		return current
	}
	return source
}

type TaintMark struct {
	Source     TaintSource
	Detail     string
	Principal  string
	AtSequence int64
}

func (m TaintMark) Label() string {
	return boundedDetail(m.label())
}

func (m TaintMark) label() string {
	switch m.Source {
	case TaintSourceOrigin:
		if Origin(m.Detail).OnChannel(string(OriginWebhook)) {
			return "a webhook"
		}
		if m.Detail == "" {
			return "a turn from an unknown origin"
		}
		return "a turn started by " + tools.EscapeDisplayText(m.Detail)
	case TaintSourceClientHistory:
		return "HTTP client history"
	case TaintSourceWorkflowInput:
		return "a workflow step"
	case TaintSourceParentChild:
		return "parent conversation"
	case TaintSourceExecBackground:
		return "a background exec job"
	case TaintSourceScheduleOrigin:
		return "a schedule created in a conversation with untrusted content"
	case TaintSourceWebOnly:
		return "a web-only scheduled run"
	case TaintSourceKnowledgeScope:
		return "knowledge attached to this persona"
	case TaintSourceRelayedInput:
		return "a forwarded or quoted message"
	case TaintSourceAttachment:
		return "an attachment"
	case TaintSourceVoiceTranscript:
		return "a voice transcript"
	case TaintSourceOtherPrincipal:
		return "a message from someone else in this conversation"
	case TaintSourceSession:
		inner := CurrentTaintSource(TaintSource(m.Detail))
		if inner == "" || inner == TaintSourceSession {
			return "earlier in this conversation: content from outside your control"
		}
		return "earlier in this conversation: " + TaintMark{Source: inner}.label()
	case TaintSourceKnowledge:
		if m.Detail == "" {
			return "knowledge passages"
		}
		return "knowledge passages from " + tools.EscapeDisplayText(m.Detail)
	case TaintSourceRecall:
		return "recalled memory"
	case TaintSourceSkill:
		return "a skill accepted in a conversation with untrusted content"
	case TaintSourceWorkspace:
		return "a workspace file written while a conversation held untrusted content"
	case TaintSourceToolResult:
		return toolResultLabel(m.Detail)
	case TaintSourceLegacy:
		return "content this conversation held before taint tracking"
	case TaintSourceTriggerPayload:
		return "a trigger pre-check script payload"
	case TaintSourceProactive:
		return "a proactive background check"
	case TaintSourceSelfImprove:
		return "a self-improvement cycle"
	case TaintSourceStaffClarification:
		return "a specialist clarification question"
	case TaintSourceStaffGroup:
		return "a team task result"
	case TaintSourceLiveVision:
		return "live vision input"
	case TaintSourceA2AInbound:
		return "an inbound A2A federation task"
	case TaintSourceA2APeerResponse:
		return "an external A2A peer response"
	case TaintSourceSmartHome:
		return "a smart home device state or event"
	case TaintSourceAmbient:
		return "an ambient device or spatial node event"
	case TaintSourceCanvasInteraction:
		return "an interactive canvas panel"
	case TaintSourceMCPApp:
		return "a sandboxed MCP app"
	case TaintSourceTelephonyCallee:
		return "a telephony callee"
	case TaintSourceDesktop:
		if m.Detail != "" {
			return "desktop screen content from " + tools.EscapeDisplayText(m.Detail)
		}
		return "desktop screen or accessibility content"
	case TaintSourceInboxUpdate:
		return "an inbox update with content from outside your control"
	default:
		return "content from outside your control"
	}
}

func toolResultHasHostAttribution(toolName string) bool {
	switch toolName {
	case "web_fetch", "browser_navigate", "browser_screenshot", "browser_click", "browser_fill":
		return true
	default:
		return false
	}
}

func toolResultLabel(detail string) string {
	toolName, host, hasHost := strings.Cut(strings.TrimSpace(detail), " ")
	if toolName == "" {
		return "a tool result"
	}
	shownTool := tools.EscapeDisplayText(toolName)
	if toolResultHasHostAttribution(toolName) && hasHost {
		host = strings.TrimSpace(host)
		if ascii, err := idna.Lookup.ToASCII(host); err == nil && ascii != "" {
			return "a " + shownTool + " result from " + tools.EscapeDisplayText(strings.ToLower(ascii))
		}
		return "a " + shownTool + " result"
	}
	return "a " + shownTool + " result"
}

func boundedDetail(detail string) string {
	if len(detail) <= MaxTaintDetailBytes {
		return detail
	}
	cut := MaxTaintDetailBytes
	for cut > 0 && !utf8.RuneStart(detail[cut]) {
		cut--
	}
	return strings.ToValidUTF8(detail[:cut], "")
}

func IsValidTaintSource(source TaintSource) bool {
	switch source {
	case TaintSourceOrigin,
		TaintSourceClientHistory,
		TaintSourceWorkflowInput,
		TaintSourceParentChild,
		TaintSourceExecBackground,
		TaintSourceScheduleOrigin,
		TaintSourceWebOnly,
		TaintSourceKnowledgeScope,
		TaintSourceRelayedInput,
		TaintSourceAttachment,
		TaintSourceVoiceTranscript,
		TaintSourceOtherPrincipal,
		TaintSourceSession,
		TaintSourceKnowledge,
		TaintSourceRecall,
		TaintSourceSkill,
		TaintSourceWorkspace,
		TaintSourceToolResult,
		TaintSourceLegacy,
		TaintSourceTriggerPayload,
		TaintSourceProactive,
		TaintSourceSelfImprove,
		TaintSourceStaffClarification,
		TaintSourceStaffGroup,
		TaintSourceLiveVision,
		TaintSourceA2AInbound,
		TaintSourceA2APeerResponse,
		TaintSourceSmartHome,
		TaintSourceAmbient,
		TaintSourceCanvasInteraction,
		TaintSourceMCPApp,
		TaintSourceTelephonyCallee,
		TaintSourceDesktop,
		TaintSourceInboxUpdate:
		return true
	default:
		return false
	}
}

func IsRequestTaintSource(source TaintSource) bool {
	switch source {
	case TaintSourceOrigin,
		TaintSourceClientHistory,
		TaintSourceWorkflowInput,
		TaintSourceParentChild,
		TaintSourceExecBackground,
		TaintSourceScheduleOrigin,
		TaintSourceWebOnly,
		TaintSourceKnowledgeScope,
		TaintSourceRelayedInput,
		TaintSourceAttachment,
		TaintSourceVoiceTranscript,
		TaintSourceTriggerPayload,
		TaintSourceProactive,
		TaintSourceSelfImprove,
		TaintSourceStaffClarification,
		TaintSourceStaffGroup,
		TaintSourceLiveVision,
		TaintSourceA2AInbound,
		TaintSourceSmartHome,
		TaintSourceAmbient,
		TaintSourceCanvasInteraction,
		TaintSourceMCPApp,
		TaintSourceTelephonyCallee,
		TaintSourceDesktop,
		TaintSourceInboxUpdate:
		return true
	default:
		return false
	}
}

type taintEventPayload struct {
	Source     TaintSource `json:"source"`
	Detail     string      `json:"detail,omitempty"`
	Principal  string      `json:"principal,omitempty"`
	AtSequence int64       `json:"at_sequence,omitempty"`
}

func EncodeTaintMark(mark TaintMark) (json.RawMessage, error) {
	payload := taintEventPayload{
		Source:     mark.Source,
		Detail:     boundedDetail(mark.Detail),
		Principal:  mark.Principal,
		AtSequence: mark.AtSequence,
	}
	return json.Marshal(payload)
}

func DecodeTaintMark(raw json.RawMessage) (TaintMark, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return TaintMark{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var payload taintEventPayload
	if err := dec.Decode(&payload); err != nil {
		return TaintMark{}, false
	}
	payload.Source = CurrentTaintSource(payload.Source)
	if !IsValidTaintSource(payload.Source) {
		return TaintMark{}, false
	}
	if payload.AtSequence < 0 {
		return TaintMark{}, false
	}
	return TaintMark{
		Source:     payload.Source,
		Detail:     boundedDetail(payload.Detail),
		Principal:  payload.Principal,
		AtSequence: payload.AtSequence,
	}, true
}

func (r *TurnRequest) AdmissionTaint() (TaintMark, bool) {
	switch {
	case r == nil:
		return TaintMark{Source: TaintSourceOrigin}, true
	case r.Origin == OriginProactive:
		if r.InputTainted && r.InputTaintSource != "" && IsValidTaintSource(r.InputTaintSource) {
			return TaintMark{Source: r.InputTaintSource}, true
		}
		return TaintMark{Source: TaintSourceProactive}, true
	case r.Origin == OriginSelfImprove:
		return TaintMark{Source: TaintSourceSelfImprove}, true
	case !authoredInputOrigin(r.Origin):
		return TaintMark{Source: TaintSourceOrigin, Detail: boundedDetail(string(r.Origin))}, true
	case r.UntrustedContext != nil:
		return TaintMark{Source: TaintSourceClientHistory}, true
	case r.InputTainted:
		if r.InputTaintSource != "" && IsValidTaintSource(r.InputTaintSource) {
			return TaintMark{Source: r.InputTaintSource}, true
		}
		if r.Origin == OriginChild || r.WakeupDepth > 0 {
			return TaintMark{Source: TaintSourceParentChild}, true
		}
		return TaintMark{Source: TaintSourceWorkflowInput}, true
	case r.JobTaint != "":
		return TaintMark{Source: TaintSourceScheduleOrigin, Detail: boundedDetail(r.JobID)}, true
	case r.WebOnly:
		return TaintMark{Source: TaintSourceWebOnly, Detail: boundedDetail(r.JobID)}, true
	case r.PrincipalClass != principal.ClassOwner && len(r.Knowledge) > 0:
		return TaintMark{Source: TaintSourceKnowledgeScope}, true
	}
	for i := range r.Parts {
		if r.Parts[i].Source == PartSourceRelayed {
			return TaintMark{Source: TaintSourceRelayedInput, Detail: boundedDetail(r.Parts[i].Detail)}, true
		}
	}
	for i := range r.Parts {
		if r.Parts[i].Source == PartSourceVoiceTranscript || len(r.Parts[i].Audio) > 0 {
			return TaintMark{Source: TaintSourceVoiceTranscript, Detail: boundedDetail(r.Parts[i].Detail)}, true
		}
	}
	for i := range r.Parts {
		if r.Parts[i].Source == PartSourceAttachment {
			return TaintMark{Source: TaintSourceAttachment, Detail: boundedDetail(r.Parts[i].Detail)}, true
		}
	}
	return TaintMark{}, false
}

func WebOnlyRestriction() *ToolRestriction {
	return &ToolRestriction{Allowed: []string{"web_search", "web_fetch"}}
}
