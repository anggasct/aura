package runtimesessions

import (
	"encoding/json"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const (
	MaxImageEnvelopeBytes = 1 << 20
	MaxAudioEnvelopeBytes = 4096
)

type Part struct {
	Text   string          `json:"text"`
	Image  json.RawMessage `json:"image,omitempty"`
	Audio  json.RawMessage `json:"audio,omitempty"`
	Source string          `json:"source,omitempty"`
	Detail string          `json:"detail,omitempty"`
}

type UntrustedDocument struct {
	ID           string `json:"id"`
	SessionID    string `json:"session_id"`
	FromSequence uint64 `json:"from_sequence"`
	ToSequence   uint64 `json:"to_sequence"`
	Trust        string `json:"trust"`
	Tainted      bool   `json:"tainted,omitempty"`
	Content      string `json:"content"`
}

type UntrustedContext struct {
	Query     string              `json:"query"`
	Summary   string              `json:"summary"`
	Trust     string              `json:"trust"`
	Tainted   bool                `json:"tainted,omitempty"`
	Documents []UntrustedDocument `json:"documents,omitempty"`
}

type Descriptor struct {
	TurnID               string                     `json:"turn_id"`
	SessionID            string                     `json:"session_id"`
	PrincipalID          string                     `json:"principal_id"`
	PrincipalClass       string                     `json:"principal_class,omitempty"`
	Origin               string                     `json:"origin"`
	Parts                []Part                     `json:"parts"`
	ReplyContext         json.RawMessage            `json:"reply_context,omitempty"`
	UntrustedContext     *UntrustedContext          `json:"untrusted_context,omitempty"`
	RequireRecall        bool                       `json:"require_recall,omitempty"`
	IdempotencyKey       string                     `json:"idempotency_key"`
	Deadline             time.Time                  `json:"deadline,omitempty"`
	MaxTokens            int64                      `json:"max_tokens"`
	MaxCost              float64                    `json:"max_cost"`
	MaxTools             int                        `json:"max_tools,omitempty"`
	TraceParent          string                     `json:"trace_parent"`
	AgentID              string                     `json:"agent_id"`
	BotVersionID         string                     `json:"bot_version_id,omitempty"`
	Persona              *turn.PersonaFingerprint   `json:"persona_fingerprint,omitempty"`
	Skill                *turn.SkillPin             `json:"skill,omitempty"`
	TierHint             runtimeingress.TierHint    `json:"tier_hint,omitempty"`
	EffortHint           runtimeingress.EffortLevel `json:"effort_hint,omitempty"`
	ModelOverride        string                     `json:"model_override,omitempty"`
	StreamPartial        bool                       `json:"stream_partial,omitempty"`
	Knowledge            []string                   `json:"knowledge,omitempty"`
	KnowledgeContextMode string                     `json:"knowledge_context_mode,omitempty"`
	InputTainted         bool                       `json:"input_tainted,omitempty"`
	InputTaintSource     string                     `json:"input_taint_source,omitempty"`
	WakeupDepth          int                        `json:"wakeup_depth,omitempty"`
	Wakeup               *turn.WakeupMeta           `json:"wakeup,omitempty"`
	ToolRestriction      *turn.ToolRestriction      `json:"tool_restriction,omitempty"`
	JobTaint             string                     `json:"job_taint,omitempty"`
	JobID                string                     `json:"job_id,omitempty"`
	WebOnly              bool                       `json:"web_only,omitempty"`
	Timezone             string                     `json:"timezone,omitempty"`
	BudgetPool           string                     `json:"budget_pool,omitempty"`
	BudgetScopeKey       string                     `json:"budget_scope_key,omitempty"`
	BudgetScopeCapMicros int64                      `json:"budget_scope_cap_micros,omitempty"`
	BudgetGroupKey       string                     `json:"budget_group_key,omitempty"`
	Delegation           *turn.DelegationContext    `json:"delegation,omitempty"`
	ExecutionTarget      *turn.ExecutionTarget      `json:"execution_target,omitempty"`
}

type QueuedTurn struct {
	Descriptor Descriptor `json:"descriptor"`
	Sequence   uint64     `json:"sequence"`
}

type ActiveTurn struct {
	Descriptor Descriptor `json:"descriptor"`
	Sequence   uint64     `json:"sequence"`
}

func (d *Descriptor) Validate() error {
	if d == nil {
		return invalidArgument("turn descriptor must not be nil")
	}
	if d.TurnID == "" {
		return invalidArgument("turn id must not be empty")
	}
	if d.SessionID == "" {
		return invalidArgument("session id must not be empty")
	}
	if d.Origin == "" {
		return invalidArgument("origin must not be empty")
	}
	for i := range d.Parts {
		if err := d.Parts[i].Validate(); err != nil {
			return err
		}
	}
	if d.Skill != nil && (d.Skill.SkillID == "" || d.Skill.Digest == "" || d.Skill.InvocationID == "" || d.Skill.PolicyVersion == "") {
		return invalidArgument("skill pin must name a skill, digest, invocation, and policy version")
	}
	return nil
}

func (p *Part) Validate() error {
	if p == nil {
		return invalidArgument("turn part must not be nil")
	}
	if len(p.Image) > 0 {
		if len(p.Image) > MaxImageEnvelopeBytes {
			return invalidArgument("image reference exceeds the size bound")
		}
		if !json.Valid(p.Image) {
			return invalidArgument("image reference is not valid json")
		}
	}
	if len(p.Audio) > 0 {
		if len(p.Audio) > MaxAudioEnvelopeBytes {
			return invalidArgument("audio reference exceeds the size bound")
		}
		if !json.Valid(p.Audio) {
			return invalidArgument("audio reference is not valid json")
		}
	}
	return nil
}

func invalidArgument(detail string) error {
	return fault.New(turn.ErrorCodeInvalidArgument, detail)
}
