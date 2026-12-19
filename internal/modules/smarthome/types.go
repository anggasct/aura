package smarthome

import (
	"context"
	"encoding/json"
	"time"
)

type HazardClass string

const (
	HazardInformational        HazardClass = "informational"
	HazardReversibleEnv        HazardClass = "reversible_env"
	HazardSecurityCritical     HazardClass = "security_critical"
	HazardPhysicalIrreversible HazardClass = "physical_irreversible"
)

type EntityStatus string

const (
	EntityStatusPending EntityStatus = "pending"
	EntityStatusAllowed EntityStatus = "allowed"
	EntityStatusRevoked EntityStatus = "revoked"
)

type AccessMode string

const (
	AccessModeNone     AccessMode = "none"
	AccessModeReadOnly AccessMode = "read_only"
	AccessModeControl  AccessMode = "control"
)

type RuleActionKind string

const (
	ActionKindNoop          RuleActionKind = "noop"
	ActionKindDirectNotify  RuleActionKind = "direct_notify"
	ActionKindDirectActuate RuleActionKind = "direct_actuate"
	ActionKindEscalateTurn  RuleActionKind = "escalate_turn"
)

type EventOutcome string

const (
	OutcomeDropped   EventOutcome = "dropped"
	OutcomeNoop      EventOutcome = "noop"
	OutcomeNotified  EventOutcome = "notified"
	OutcomeActuated  EventOutcome = "actuated"
	OutcomeEscalated EventOutcome = "escalated"
)

type PresenceKind string

const (
	PresenceHome    PresenceKind = "home"
	PresenceAway    PresenceKind = "away"
	PresenceUnknown PresenceKind = "unknown"
)

const (
	DefaultNodeID   = "smarthome:ha"
	NodeClassHome   = "smart_home"
	ContractVersion = "node.v1"
	EventSchemaKind = "ambient.event.v1"
	EventKindState  = "state_changed"
	EventKindSec    = "security_alert"
	EventKindLeak   = "leak_detected"
	EventKindPres   = "presence_changed"
	EventKindEnergy = "energy_threshold"
	PriorityInfo    = "info"
	PriorityWarning = "warning"
	PriorityUrgent  = "urgent"
)

type BridgeInfo struct {
	Version    string `json:"version"`
	UnitSystem string `json:"unit_system"`
	Timezone   string `json:"timezone,omitempty"`
}

type EntitySnapshot struct {
	EntityID      string         `json:"entity_id"`
	Domain        string         `json:"domain"`
	DeviceClass   string         `json:"device_class,omitempty"`
	AreaID        string         `json:"area_id,omitempty"`
	AreaName      string         `json:"area_name,omitempty"`
	FriendlyName  string         `json:"friendly_name,omitempty"`
	State         string         `json:"state"`
	Attributes    map[string]any `json:"attributes,omitempty"`
	LastChangedAt time.Time      `json:"last_changed_at,omitempty"`
	LastUpdatedAt time.Time      `json:"last_updated_at,omitempty"`
}

type ServiceCall struct {
	Domain   string         `json:"domain"`
	Service  string         `json:"service"`
	EntityID string         `json:"entity_id"`
	Data     map[string]any `json:"data,omitempty"`
}

type StateChangeEvent struct {
	EntityID    string          `json:"entity_id"`
	OldState    *EntitySnapshot `json:"old_state,omitempty"`
	NewState    *EntitySnapshot `json:"new_state,omitempty"`
	OccurredAt  time.Time       `json:"occurred_at"`
	InitialSync bool            `json:"initial_sync,omitempty"`
}

type HomeBridge interface {
	Probe(ctx context.Context) (BridgeInfo, error)
	ListEntities(ctx context.Context) ([]EntitySnapshot, error)
	GetEntityState(ctx context.Context, entityID string) (EntitySnapshot, error)
	CallService(ctx context.Context, call *ServiceCall) ([]EntitySnapshot, error)
	Subscribe(ctx context.Context, onEvent func(context.Context, *StateChangeEvent), onState func(online bool, reason string)) error
}

type AmbientEventFrame struct {
	NodeID        string         `json:"node_id"`
	EntityID      string         `json:"entity_id"`
	AreaID        string         `json:"area_id,omitempty"`
	Domain        string         `json:"domain"`
	HazardClass   HazardClass    `json:"hazard_class"`
	EventKind     string         `json:"event_kind"`
	OldState      string         `json:"old_state,omitempty"`
	NewState      string         `json:"new_state"`
	DedupeKey     string         `json:"dedupe_key"`
	PayloadSHA256 string         `json:"payload_sha256"`
	Attributes    map[string]any `json:"attributes,omitempty"`
	OccurredAt    time.Time      `json:"occurred_at"`
	Untrusted     bool           `json:"untrusted"`
}

type EntityRecord struct {
	EntityID           string         `json:"entity_id"`
	Domain             string         `json:"domain"`
	DeviceClass        string         `json:"device_class,omitempty"`
	AreaID             string         `json:"area_id,omitempty"`
	AreaName           string         `json:"area_name,omitempty"`
	FriendlyName       string         `json:"friendly_name,omitempty"`
	Status             EntityStatus   `json:"status"`
	AccessMode         AccessMode     `json:"access_mode"`
	HazardFloor        HazardClass    `json:"hazard_floor"`
	HazardClass        HazardClass    `json:"hazard_class"`
	LastState          string         `json:"last_state,omitempty"`
	LastAttributesJSON string         `json:"last_attributes_json,omitempty"`
	LastAttributes     map[string]any `json:"last_attributes,omitempty"`
	LastChangedAt      time.Time      `json:"last_changed_at,omitempty"`
	SyncedAt           time.Time      `json:"synced_at"`
	ApprovedAt         time.Time      `json:"approved_at,omitempty"`
	ApprovedBy         string         `json:"approved_by,omitempty"`
	UpdatedAt          time.Time      `json:"updated_at"`
}

type EntityListFilter struct {
	AreaID         string
	Domain         string
	HazardClass    HazardClass
	State          string
	IncludePending bool
	IncludeRevoked bool
	Limit          int
}

type RuleEntityFilter struct {
	EntityIDs   []string      `json:"entity_ids,omitempty"`
	Areas       []string      `json:"areas,omitempty"`
	Domains     []string      `json:"domains,omitempty"`
	HazardClass []HazardClass `json:"hazard_classes,omitempty"`
}

type RulePredicate struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value,omitempty"`
}

type RuleCondition struct {
	Match            string          `json:"match,omitempty"`
	Predicates       []RulePredicate `json:"predicates,omitempty"`
	Presence         PresenceKind    `json:"presence,omitempty"`
	LocalTimeBetween string          `json:"local_time_between,omitempty"`
	Timezone         string          `json:"timezone,omitempty"`
}

type RuleActionConfig struct {
	Priority         string         `json:"priority,omitempty"`
	Title            string         `json:"title,omitempty"`
	Message          string         `json:"message,omitempty"`
	DestinationAlias string         `json:"destination_alias,omitempty"`
	TargetEntityID   string         `json:"target_entity_id,omitempty"`
	Domain           string         `json:"domain,omitempty"`
	Service          string         `json:"service,omitempty"`
	Data             map[string]any `json:"data,omitempty"`
	JudgePrompt      string         `json:"judge_prompt,omitempty"`
}

type RuleRecord struct {
	ID              string           `json:"id"`
	OwnerID         string           `json:"owner_id"`
	Name            string           `json:"name"`
	Priority        int              `json:"priority"`
	EntityFilter    RuleEntityFilter `json:"entity_filter"`
	EventKind       string           `json:"event_kind"`
	Predicate       RuleCondition    `json:"predicate"`
	ScriptSkillRef  string           `json:"script_skill_ref,omitempty"`
	ScriptRelPath   string           `json:"script_rel_path,omitempty"`
	ScriptSHA256    string           `json:"script_sha256,omitempty"`
	ActionKind      RuleActionKind   `json:"action_kind"`
	ActionConfig    RuleActionConfig `json:"action_config"`
	CooldownSeconds int              `json:"cooldown_seconds"`
	DebounceSeconds int              `json:"debounce_seconds"`
	Enabled         bool             `json:"enabled"`
	LastFiredAt     time.Time        `json:"last_fired_at,omitempty"`
	FireCount       int64            `json:"fire_count"`
	CreatedAt       time.Time        `json:"created_at"`
	UpdatedAt       time.Time        `json:"updated_at"`
}

type EventLogRecord struct {
	ID            string       `json:"id"`
	NodeID        string       `json:"node_id"`
	EntityID      string       `json:"entity_id"`
	EventKind     string       `json:"event_kind"`
	DedupeKey     string       `json:"dedupe_key"`
	Outcome       EventOutcome `json:"outcome"`
	RuleID        string       `json:"rule_id,omitempty"`
	PayloadSHA256 string       `json:"payload_sha256"`
	OccurredAt    time.Time    `json:"occurred_at"`
	CreatedAt     time.Time    `json:"created_at"`
}

type EntityOverride struct {
	EntityID      string    `json:"entity_id"`
	Reason        string    `json:"reason,omitempty"`
	OverriddenBy  string    `json:"overridden_by"`
	OverrideUntil time.Time `json:"override_until"`
	CreatedAt     time.Time `json:"created_at"`
}

type OverriddenRuleSummary struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	PausedUntil time.Time `json:"paused_until"`
}

type ActionReceipt struct {
	IdempotencyKey     string    `json:"idempotency_key"`
	OperationID        string    `json:"operation_id"`
	EntityID           string    `json:"entity_id"`
	Domain             string    `json:"domain"`
	Service            string    `json:"service"`
	PreCallState       string    `json:"pre_call_state"`
	ExpectedState      string    `json:"expected_state"`
	PreCallLastChanged time.Time `json:"pre_call_last_changed,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
}

type PresenceState struct {
	Status    PresenceKind `json:"status"`
	Source    string       `json:"source"`
	UpdatedAt time.Time    `json:"updated_at,omitempty"`
}

type PresenceUpdate struct {
	Status    PresenceKind `json:"status"`
	Source    string       `json:"source"`
	UpdatedAt time.Time    `json:"updated_at,omitempty"`
}

type NodeSensorDescriptor struct {
	EntityID    string      `json:"entity_id"`
	AreaID      string      `json:"area_id,omitempty"`
	Domain      string      `json:"domain"`
	DeviceClass string      `json:"device_class,omitempty"`
	HazardClass HazardClass `json:"hazard_class"`
}

type NodeActuatorDescriptor struct {
	EntityID    string      `json:"entity_id"`
	AreaID      string      `json:"area_id,omitempty"`
	Domain      string      `json:"domain"`
	DeviceClass string      `json:"device_class,omitempty"`
	HazardClass HazardClass `json:"hazard_class"`
	AccessMode  AccessMode  `json:"access_mode"`
}

type NodeContractSnapshot struct {
	SchemaVersion      string                   `json:"schema_version"`
	NodeID             string                   `json:"node_id"`
	NodeClass          string                   `json:"node_class"`
	Online             bool                     `json:"online"`
	Sensors            []NodeSensorDescriptor   `json:"sensors"`
	Actuators          []NodeActuatorDescriptor `json:"actuators"`
	CapabilitiesSHA256 string                   `json:"capabilities_sha256"`
	GeneratedAt        time.Time                `json:"generated_at"`
}

type BridgeStatus struct {
	Online       bool      `json:"online"`
	AuthFailed   bool      `json:"auth_failed"`
	Reason       string    `json:"reason,omitempty"`
	OfflineSince time.Time `json:"offline_since,omitempty"`
	LastSyncAt   time.Time `json:"last_sync_at,omitempty"`
	HAVersion    string    `json:"ha_version,omitempty"`
}

type ActuateResult struct {
	EntityID        string                  `json:"entity_id"`
	Domain          string                  `json:"domain"`
	Service         string                  `json:"service"`
	State           string                  `json:"state,omitempty"`
	OverriddenRules []OverriddenRuleSummary `json:"overridden_rules,omitempty"`
	RawResponse     json.RawMessage         `json:"raw_response,omitempty"`
}
