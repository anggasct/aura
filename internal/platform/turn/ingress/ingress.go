package runtimeingress

import (
	"context"
	"encoding/json"
	"time"
)

type PartSource string

const (
	PartSourceRelayed    PartSource = "relayed"
	PartSourceAttachment PartSource = "attachment"
)

type InputPart struct {
	Text   string
	Image  json.RawMessage `json:"image,omitempty"`
	Source PartSource      `json:"source,omitempty"`
	Detail string          `json:"detail,omitempty"`
}

type IngressEnvelope struct {
	Source         string
	AgentID        string
	ExternalID     string
	PrincipalID    string
	PrincipalClass string
	ConversationID string
	ReplyContext   json.RawMessage
	Parts          []InputPart
	ReceivedAt     time.Time
	TraceParent    string
	Skill          *SkillPin
	TierHint       string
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
	TurnID    string
	SessionID string
	Replayed  bool
}

type IngressSink interface {
	Accept(ctx context.Context, env *IngressEnvelope) (TurnRef, error)
}
