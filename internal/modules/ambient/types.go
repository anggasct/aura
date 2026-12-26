package ambient

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anggasct/aura/internal/platform/trigger"
)

const (
	ContractVersion            = "node.v1"
	EventEnvelopeVersion       = "ambient.event.v1"
	LeaseVersion               = "ambient.lease.v1"
	ProviderNameDirectActuate  = "ambient"
	OperationNameDirectActuate = "ambient.direct_actuate"
	utcNanoLayout              = "2006-01-02T15:04:05.000000000Z"
	maxRuleCooldownSeconds     = 86400
	defaultOwnerID             = "owner"
)

type NodeClass string

const (
	NodeClassMobile        NodeClass = "mobile"
	NodeClassDesktop       NodeClass = "desktop"
	NodeClassWearable      NodeClass = "wearable"
	NodeClassSpatialAR     NodeClass = "spatial_ar"
	NodeClassSmartHome     NodeClass = "smart_home"
	NodeClassEmbodiedRobot NodeClass = "embodied_robot"
)

type PubKeyAlg string

const (
	PubKeyAlgEd25519   PubKeyAlg = "ed25519"
	PubKeyAlgECDSAP256 PubKeyAlg = "ecdsa_p256"
	PubKeyAlgMLDSA65   PubKeyAlg = "ml_dsa_65"
)

type NodeStatus string

const (
	NodeStatusPending NodeStatus = "pending"
	NodeStatusActive  NodeStatus = "active"
	NodeStatusRevoked NodeStatus = "revoked"
)

type HazardClass string

const (
	HazardInformational        HazardClass = "informational"
	HazardReversibleEnv        HazardClass = "reversible_env"
	HazardSecurityCritical     HazardClass = "security_critical"
	HazardPhysicalIrreversible HazardClass = "physical_irreversible"
)

type ActionKind string

const (
	ActionKindNoop          ActionKind = "noop"
	ActionKindDirectNotify  ActionKind = "direct_notify"
	ActionKindDirectActuate ActionKind = "direct_actuate"
	ActionKindEscalateTurn  ActionKind = "escalate_turn"
)

type EventOutcome string

const (
	EventOutcomeDropped   EventOutcome = "dropped"
	EventOutcomeNoop      EventOutcome = "noop"
	EventOutcomeNotified  EventOutcome = "notified"
	EventOutcomeActuated  EventOutcome = "actuated"
	EventOutcomeEscalated EventOutcome = "escalated"
)

const (
	PriorityInfo    = "info"
	PriorityWarning = "warning"
	PriorityUrgent  = "urgent"
)

type SensorDescriptor struct {
	ID                  string          `json:"id"`
	EventKind           string          `json:"event_kind"`
	Schema              json.RawMessage `json:"schema,omitempty"`
	MaxSampleRatePerSec int             `json:"max_sample_rate_per_sec,omitempty"`
	OSPermissionGranted bool            `json:"os_permission_granted"`
}

type ActuatorDescriptor struct {
	ID                  string          `json:"id"`
	ActionSchema        json.RawMessage `json:"action_schema,omitempty"`
	HazardClass         HazardClass     `json:"hazard_class"`
	OSPermissionGranted bool            `json:"os_permission_granted"`
}

type NodeCapabilities struct {
	Sensors   []SensorDescriptor   `json:"sensors"`
	Actuators []ActuatorDescriptor `json:"actuators"`
}

type AccessChoice string

const (
	AccessChoiceNotAtAll  AccessChoice = "not_at_all"
	AccessChoiceMayLook   AccessChoice = "may_look"
	AccessChoiceMaySwitch AccessChoice = "may_switch"
	AccessChoiceAsksMe    AccessChoice = "asks_me"
)

type NodeRecord struct {
	ID                 string           `json:"id"`
	OwnerID            string           `json:"owner_id"`
	DeviceID           string           `json:"device_id,omitempty"`
	Name               string           `json:"name"`
	CustomName         string           `json:"custom_name,omitempty"`
	AreaID             string           `json:"area_id,omitempty"`
	AreaName           string           `json:"area_name,omitempty"`
	NodeClass          NodeClass        `json:"node_class"`
	PubKeyAlg          PubKeyAlg        `json:"pubkey_alg"`
	PubKeyB64          string           `json:"pubkey_b64"`
	CapabilitiesSHA256 string           `json:"capabilities_sha256"`
	Capabilities       NodeCapabilities `json:"capabilities"`
	Status             NodeStatus       `json:"status"`
	AccessChoice       AccessChoice     `json:"access_choice"`
	MissingSince       time.Time        `json:"missing_since,omitempty"`
	MaxHazardClass     HazardClass      `json:"max_hazard_class"`
	LastSeenAt         time.Time        `json:"last_seen_at,omitempty"`
	CreatedAt          time.Time        `json:"created_at"`
	UpdatedAt          time.Time        `json:"updated_at"`
}

type NodeFilter struct {
	NodeIDs     []string    `json:"node_ids,omitempty"`
	NodeClasses []NodeClass `json:"node_classes,omitempty"`
	DeviceIDs   []string    `json:"device_ids,omitempty"`
}

type RulePredicate struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value,omitempty"`
}

type RuleCondition struct {
	Match      string          `json:"match,omitempty"`
	Predicates []RulePredicate `json:"predicates,omitempty"`
}

type RuleActionConfig struct {
	TargetNodeID     string         `json:"target_node_id,omitempty"`
	ActuatorID       string         `json:"actuator_id,omitempty"`
	Action           string         `json:"action,omitempty"`
	Params           map[string]any `json:"params,omitempty"`
	Message          string         `json:"message,omitempty"`
	Priority         string         `json:"priority,omitempty"`
	DestinationAlias string         `json:"destination_alias,omitempty"`
	Prompt           string         `json:"prompt,omitempty"`
	ScriptRelPath    string         `json:"script_rel_path,omitempty"`
	ScriptSHA256     string         `json:"script_sha256,omitempty"`
}

type RuleRecord struct {
	ID              string           `json:"id"`
	OwnerID         string           `json:"owner_id"`
	Name            string           `json:"name"`
	NodeFilter      NodeFilter       `json:"node_filter"`
	EventKind       string           `json:"event_kind"`
	Predicate       RuleCondition    `json:"predicate"`
	ScriptSkillRef  string           `json:"script_skill_ref,omitempty"`
	ActionKind      ActionKind       `json:"action_kind"`
	ActionConfig    RuleActionConfig `json:"action_config"`
	CooldownSeconds int              `json:"cooldown_seconds"`
	LastFiredAt     time.Time        `json:"last_fired_at,omitempty"`
	Enabled         bool             `json:"enabled"`
	CreatedAt       time.Time        `json:"created_at"`
	UpdatedAt       time.Time        `json:"updated_at"`
}

type EventEnvelope struct {
	NodeID             string          `json:"node_id"`
	EventKind          string          `json:"event_kind"`
	DedupeKey          string          `json:"dedupe_key"`
	OccurredAt         time.Time       `json:"occurred_at"`
	PayloadJSON        json.RawMessage `json:"payload_json"`
	CapabilitiesSHA256 string          `json:"capabilities_sha256"`
	SigAlg             PubKeyAlg       `json:"sig_alg"`
	SignatureB64       string          `json:"signature_b64"`
}

type EventLogRecord struct {
	ID            string       `json:"id"`
	OwnerID       string       `json:"owner_id"`
	NodeID        string       `json:"node_id"`
	EventKind     string       `json:"event_kind"`
	DedupeKey     string       `json:"dedupe_key"`
	OccurredAt    time.Time    `json:"occurred_at"`
	Outcome       EventOutcome `json:"outcome"`
	PayloadSHA256 string       `json:"payload_sha256"`
	CreatedAt     time.Time    `json:"created_at"`
}

type IngestResult struct {
	EventID    string       `json:"event_id"`
	Outcome    EventOutcome `json:"outcome"`
	Matched    int          `json:"matched"`
	FiredRules []string     `json:"fired_rules,omitempty"`
}

type PreCondition struct {
	Name          string    `json:"name"`
	SourceNodeID  string    `json:"source_node_id"`
	ExpectedState string    `json:"expected_state"`
	ActualState   string    `json:"actual_state"`
	Verified      bool      `json:"verified"`
	VerifiedAt    time.Time `json:"verified_at,omitempty"`
}

type Lease struct {
	LeaseID      string    `json:"lease_id"`
	IntentID     string    `json:"intent_id"`
	TargetNodeID string    `json:"target_node_id"`
	ActuatorID   string    `json:"actuator_id"`
	ActionSHA256 string    `json:"action_sha256"`
	IssuedAt     time.Time `json:"issued_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	SigAlg       PubKeyAlg `json:"sig_alg"`
	SignatureB64 string    `json:"signature_b64"`
}

type ActuationRequest struct {
	OwnerID                string         `json:"owner_id"`
	NodeID                 string         `json:"node_id"`
	ActuatorID             string         `json:"actuator_id"`
	Action                 string         `json:"action"`
	Params                 map[string]any `json:"params,omitempty"`
	Critical               bool           `json:"critical"`
	DirectRule             bool           `json:"direct_rule"`
	Tainted                bool           `json:"tainted"`
	FreshBiometricApproved bool           `json:"fresh_biometric_approved"`
	StandingGrantUsed      bool           `json:"standing_grant_used"`
	PreConditions          []PreCondition `json:"preconditions,omitempty"`
	SessionID              string         `json:"session_id,omitempty"`
	TurnID                 string         `json:"turn_id,omitempty"`
	ToolCallID             string         `json:"tool_call_id,omitempty"`
	EffectIntentID         string         `json:"effect_intent_id,omitempty"`
	IdempotencyKey         string         `json:"idempotency_key,omitempty"`
}

type ActuationResponse struct {
	IntentID    string         `json:"intent_id"`
	LeaseID     string         `json:"lease_id"`
	NodeID      string         `json:"node_id"`
	ActuatorID  string         `json:"actuator_id"`
	Action      string         `json:"action"`
	HazardClass HazardClass    `json:"hazard_class"`
	Status      string         `json:"status"`
	State       map[string]any `json:"state,omitempty"`
	ExecutedAt  time.Time      `json:"executed_at"`
}

type DispatchCommand struct {
	Lease      Lease          `json:"lease"`
	NodeID     string         `json:"node_id"`
	ActuatorID string         `json:"actuator_id"`
	Action     string         `json:"action"`
	Params     map[string]any `json:"params,omitempty"`
}

type DispatchResult struct {
	IntentID   string         `json:"intent_id,omitempty"`
	Status     string         `json:"status"`
	State      map[string]any `json:"state,omitempty"`
	ExecutedAt time.Time      `json:"executed_at"`
}

type NotifyRequest struct {
	IdempotencyKey   string
	Priority         string
	DestinationAlias string
	Title            string
	Body             string
	Tainted          bool
}

type EscalationRequest struct {
	OwnerID     string
	NodeID      string
	EventID     string
	EventKind   string
	RuleID      string
	RuleName    string
	Prompt      string
	PayloadJSON json.RawMessage
	Tainted     bool
	TaintSource string
}

type Notifier interface {
	Notify(ctx context.Context, req *NotifyRequest) (string, error)
}

type OwnerDestination interface {
	DefaultDestination(ctx context.Context) (string, error)
}

type EscalationRunner interface {
	Escalate(ctx context.Context, req *EscalationRequest) error
}

type ScriptEvaluator interface {
	Evaluate(ctx context.Context, spec *trigger.Spec, input *trigger.Input) trigger.Outcome
}

type TriggerPinResolver interface {
	ResolveTriggerPin(ctx context.Context, skillID, relPath string) (string, error)
}

type ConstitutionGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type HostStateVerifier interface {
	VerifyHostPreCondition(ctx context.Context, ownerID string, pc *PreCondition) (bool, error)
}

type SessionEnsurer interface {
	EnsureSystemSession(ctx context.Context, sessionID string) error
}

type ActuatorDispatcher interface {
	IsReachable(ctx context.Context, nodeID string) bool
	Dispatch(ctx context.Context, cmd *DispatchCommand) (*DispatchResult, error)
	QueryActuatorState(ctx context.Context, nodeID, actuatorID string) (*DispatchResult, error)
}

type UnifiedRulePort interface {
	UpsertAmbientRule(ctx context.Context, rule *RuleRecord) (RuleRecord, error)
	ListAmbientRules(ctx context.Context, ownerID, eventKind string, enabledOnly bool) ([]RuleRecord, error)
	EvaluateAmbientEvent(ctx context.Context, node *NodeRecord, env *EventEnvelope, payload map[string]any, eventID string, now time.Time) (IngestResult, error)
}

func ValidAccessChoice(c AccessChoice) bool {
	switch c {
	case AccessChoiceNotAtAll, AccessChoiceMayLook, AccessChoiceMaySwitch, AccessChoiceAsksMe:
		return true
	default:
		return false
	}
}

func hazardRank(h HazardClass) int {
	switch h {
	case HazardInformational:
		return 0
	case HazardReversibleEnv:
		return 1
	case HazardSecurityCritical:
		return 2
	case HazardPhysicalIrreversible:
		return 3
	default:
		return 2
	}
}

func ComputeMaxHazardClass(caps NodeCapabilities) HazardClass {
	if len(caps.Actuators) == 0 {
		return HazardInformational
	}
	highest := HazardInformational
	highestRank := -1
	for i := range caps.Actuators {
		hc := caps.Actuators[i].HazardClass
		if !ValidHazardClass(hc) {
			hc = HazardSecurityCritical
		}
		if r := hazardRank(hc); r > highestRank {
			highestRank = r
			highest = hc
		}
	}
	return highest
}

func ValidNodeClass(c NodeClass) bool {
	switch c {
	case NodeClassMobile, NodeClassDesktop, NodeClassWearable, NodeClassSpatialAR, NodeClassSmartHome, NodeClassEmbodiedRobot:
		return true
	default:
		return false
	}
}

func ValidPubKeyAlg(a PubKeyAlg) bool {
	switch a {
	case PubKeyAlgEd25519, PubKeyAlgECDSAP256, PubKeyAlgMLDSA65:
		return true
	default:
		return false
	}
}

func ValidNodeStatus(s NodeStatus) bool {
	switch s {
	case NodeStatusPending, NodeStatusActive, NodeStatusRevoked:
		return true
	default:
		return false
	}
}

func ValidHazardClass(h HazardClass) bool {
	switch h {
	case HazardInformational, HazardReversibleEnv, HazardSecurityCritical, HazardPhysicalIrreversible:
		return true
	default:
		return false
	}
}

func IsCriticalHazard(h HazardClass) bool {
	return h == HazardSecurityCritical || h == HazardPhysicalIrreversible
}

func ValidActionKind(k ActionKind) bool {
	switch k {
	case ActionKindNoop, ActionKindDirectNotify, ActionKindDirectActuate, ActionKindEscalateTurn:
		return true
	default:
		return false
	}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(utcNanoLayout)
}

func parseTime(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(utcNanoLayout, raw); err == nil {
		return ts.UTC()
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts.UTC()
	}
	return time.Time{}
}
