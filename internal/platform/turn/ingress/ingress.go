package runtimeingress

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

type TierHint string

const (
	TierHintAuto TierHint = ""
	TierHintEdge TierHint = "edge"
	TierHintFast TierHint = "fast"
	TierHintDeep TierHint = "deep"
)

func ParseTierHint(raw string) (TierHint, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return TierHintAuto, true
	case string(TierHintEdge):
		return TierHintEdge, true
	case string(TierHintFast):
		return TierHintFast, true
	case string(TierHintDeep):
		return TierHintDeep, true
	default:
		return TierHintAuto, false
	}
}

type EffortLevel string

const (
	EffortAuto   EffortLevel = ""
	EffortOff    EffortLevel = "off"
	EffortLow    EffortLevel = "low"
	EffortMedium EffortLevel = "medium"
	EffortHigh   EffortLevel = "high"
	EffortMax    EffortLevel = "max"
)

func ParseEffortLevel(raw string) (EffortLevel, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return EffortAuto, true
	case string(EffortOff):
		return EffortOff, true
	case string(EffortLow):
		return EffortLow, true
	case string(EffortMedium):
		return EffortMedium, true
	case string(EffortHigh):
		return EffortHigh, true
	case string(EffortMax):
		return EffortMax, true
	default:
		return EffortAuto, false
	}
}

type PartSource string

const (
	PartSourceRelayed         PartSource = "relayed"
	PartSourceAttachment      PartSource = "attachment"
	PartSourceVoiceTranscript PartSource = "voice_transcript"
	PartSourceInboxContext    PartSource = "inbox_context"
)

type InputPart struct {
	Text   string          `json:"text"`
	Image  json.RawMessage `json:"image,omitempty"`
	Audio  json.RawMessage `json:"audio,omitempty"`
	Source PartSource      `json:"source,omitempty"`
	Detail string          `json:"detail,omitempty"`
}

type IngressEnvelope struct {
	Source               string
	AgentID              string
	BotVersionID         string
	ExternalID           string
	PrincipalID          string
	PrincipalClass       string
	ConversationID       string
	ReplyContext         json.RawMessage
	Parts                []InputPart
	ReceivedAt           time.Time
	TraceParent          string
	Skill                *SkillPin
	TierHint             TierHint
	EffortHint           EffortLevel
	BudgetScopeKey       string
	BudgetScopeCapMicros int64
}

type SkillPin struct {
	SkillID       string `json:"skill_id"`
	Digest        string `json:"digest"`
	InvocationID  string `json:"invocation_id"`
	PolicyVersion string `json:"policy_version"`
}

func SessionKey(agentID, source, conversationID string) string {
	return agentID + "/" + source + "/" + conversationID
}

type TurnRef struct {
	TurnID       string
	SessionID    string
	Replayed     bool
	Steered      bool
	SteerID      string
	TargetTurnID string
}

type IngressSink interface {
	Accept(ctx context.Context, env *IngressEnvelope) (TurnRef, error)
}
