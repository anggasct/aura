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

type AccessChoice string

const (
	AccessChoiceNotAtAll  AccessChoice = "not_at_all"
	AccessChoiceMayLook   AccessChoice = "may_look"
	AccessChoiceMaySwitch AccessChoice = "may_switch"
	AccessChoiceAsksMe    AccessChoice = "asks_me"
)

type TriggerKind string

const (
	TriggerKindStateChanged TriggerKind = "state_changed"
	TriggerKindAmbientEvent TriggerKind = "ambient_event"
	TriggerKindDurationHold TriggerKind = "duration_hold"
	TriggerKindSolar        TriggerKind = "solar"
	TriggerKindSchedule     TriggerKind = "schedule"
)

type RuleSourceOrigin string

const (
	RuleSourceSmartHome RuleSourceOrigin = "smarthome"
	RuleSourceAmbient   RuleSourceOrigin = "ambient"
	RuleSourceUnified   RuleSourceOrigin = "unified"
)

const (
	UnassignedRoomID   = "_other"
	UnassignedRoomName = "Other"
)

type BridgeInfo struct {
	Version      string   `json:"version"`
	LocationName string   `json:"location_name,omitempty"`
	UnitSystem   string   `json:"unit_system"`
	Timezone     string   `json:"timezone,omitempty"`
	Latitude     *float64 `json:"latitude,omitempty"`
	Longitude    *float64 `json:"longitude,omitempty"`
}

type EventContext struct {
	ID       string `json:"id,omitempty"`
	UserID   string `json:"user_id,omitempty"`
	ParentID string `json:"parent_id,omitempty"`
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
	Context       EventContext   `json:"context,omitempty"`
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
	Context     EventContext    `json:"context,omitempty"`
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
	CustomName         string         `json:"custom_name,omitempty"`
	Status             EntityStatus   `json:"status"`
	AccessMode         AccessMode     `json:"access_mode"`
	HazardFloor        HazardClass    `json:"hazard_floor"`
	HazardClass        HazardClass    `json:"hazard_class"`
	LastState          string         `json:"last_state,omitempty"`
	LastAttributesJSON string         `json:"last_attributes_json,omitempty"`
	LastAttributes     map[string]any `json:"last_attributes,omitempty"`
	LastChangedAt      time.Time      `json:"last_changed_at,omitempty"`
	MissingSince       time.Time      `json:"missing_since,omitempty"`
	Available          bool           `json:"available"`
	SceneLastUsedAt    time.Time      `json:"scene_last_used_at,omitempty"`
	SceneUseCount      int64          `json:"scene_use_count"`
	SyncedAt           time.Time      `json:"synced_at"`
	ApprovedAt         time.Time      `json:"approved_at,omitempty"`
	ApprovedBy         string         `json:"approved_by,omitempty"`
	UpdatedAt          time.Time      `json:"updated_at"`
}

func (e *EntityRecord) DisplayName() string {
	if e == nil {
		return ""
	}
	if e.CustomName != "" {
		return e.CustomName
	}
	if e.FriendlyName != "" {
		return e.FriendlyName
	}
	return e.EntityID
}

type EntityListFilter struct {
	AreaID         string
	Domain         string
	HazardClass    HazardClass
	State          string
	IncludePending bool
	IncludeRevoked bool
	IncludeMissing bool
	Limit          int
	Unlimited      bool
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

type ComfortLimitDetails struct {
	MinC       float64 `json:"min_c"`
	MaxC       float64 `json:"max_c"`
	Unit       string  `json:"unit"`
	MinDisplay float64 `json:"min_display"`
	MaxDisplay float64 `json:"max_display"`
}

type ConnectionMeta struct {
	HAVersion         string    `json:"ha_version"`
	HALocationName    string    `json:"ha_location_name"`
	HAUnitSystem      string    `json:"ha_unit_system"`
	OwnerUnitOverride string    `json:"owner_unit_override"`
	HATimezone        string    `json:"ha_timezone"`
	HALatitude        *float64  `json:"ha_latitude,omitempty"`
	HALongitude       *float64  `json:"ha_longitude,omitempty"`
	DisconnectedAt    time.Time `json:"disconnected_at,omitempty"`
	LastSyncAt        time.Time `json:"last_sync_at,omitempty"`
	UpdatedAt         time.Time `json:"updated_at"`
}

func (m *ConnectionMeta) EffectiveUnit() string {
	if m == nil {
		return "°C"
	}
	if m.OwnerUnitOverride != "" {
		return normalizeUnit(m.OwnerUnitOverride)
	}
	if m.HAUnitSystem != "" {
		return normalizeUnit(m.HAUnitSystem)
	}
	return "°C"
}

type DiscoveryCandidate struct {
	URL              string `json:"url"`
	IP               string `json:"ip"`
	Port             int    `json:"port"`
	Scheme           string `json:"scheme"`
	LocationName     string `json:"location_name,omitempty"`
	Version          string `json:"version,omitempty"`
	CleartextWarning bool   `json:"cleartext_warning"`
}

type ConnectionProbeResult struct {
	OK               bool   `json:"ok"`
	HAVersion        string `json:"ha_version,omitempty"`
	LocationName     string `json:"location_name,omitempty"`
	UnitSystem       string `json:"unit_system,omitempty"`
	Timezone         string `json:"timezone,omitempty"`
	EntityCount      int    `json:"entity_count"`
	CleartextWarning bool   `json:"cleartext_warning"`
	ErrorCode        string `json:"error_code,omitempty"`
	Message          string `json:"message,omitempty"`
}

type ConnectRequest struct {
	BaseURL           string `json:"base_url"`
	Token             string `json:"token,omitempty"`
	TLSCAPEM          string `json:"tls_ca_pem,omitempty"`
	OwnerUnitOverride string `json:"owner_unit_override,omitempty"`
}

type ConnectResult struct {
	Connected    bool   `json:"connected"`
	HAVersion    string `json:"ha_version,omitempty"`
	LocationName string `json:"location_name,omitempty"`
	UnitSystem   string `json:"unit_system,omitempty"`
	SyncedCount  int    `json:"synced_count"`
}

type DisconnectResult struct {
	Disconnected   bool      `json:"disconnected"`
	RetentionUntil time.Time `json:"retention_until"`
}

type SkippedReviewThing struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Reason      string `json:"reason"`
}

type BulkRoomChoiceResult struct {
	Updated           []string             `json:"updated"`
	SkippedForReview  []SkippedReviewThing `json:"skipped_for_review"`
	LockedCameraCount int                  `json:"locked_camera_count"`
}

type CommandExpected struct {
	State      string         `json:"state,omitempty"`
	Attributes map[string]any `json:"attributes,omitempty"`
}

type CommandAccepted struct {
	CommandID  string          `json:"command_id"`
	IntentID   string          `json:"intent_id"`
	EntityID   string          `json:"entity_id"`
	Expected   CommandExpected `json:"expected"`
	DeadlineAt time.Time       `json:"deadline_at"`
}

type CheckEntityResult struct {
	ID            string    `json:"id"`
	Available     bool      `json:"available"`
	LastState     string    `json:"last_state"`
	LastChangedAt time.Time `json:"last_changed_at,omitempty"`
	CheckedAt     time.Time `json:"checked_at"`
}

type CrossEntityCondition struct {
	EntityID string `json:"entity_id"`
	Op       string `json:"op"`
	Value    string `json:"value,omitempty"`
}

type HomeRuleTriggerConfig struct {
	EntityFilter    RuleEntityFilter `json:"entity_filter,omitempty"`
	EventKind       string           `json:"event_kind,omitempty"`
	NodeFilter      json.RawMessage  `json:"node_filter,omitempty"`
	EntityID        string           `json:"entity_id,omitempty"`
	Op              string           `json:"op,omitempty"`
	Value           string           `json:"value,omitempty"`
	DurationSeconds int              `json:"duration_seconds,omitempty"`
	SolarEvent      string           `json:"solar_event,omitempty"`
	OffsetMinutes   int              `json:"offset_minutes,omitempty"`
	TimeOfDay       string           `json:"time_of_day,omitempty"`
	DaysOfWeek      []int            `json:"days_of_week,omitempty"`
	Timezone        string           `json:"timezone,omitempty"`
}

type HomeRuleConditions struct {
	Match            string                 `json:"match,omitempty"`
	Predicates       []RulePredicate        `json:"predicates,omitempty"`
	Presence         PresenceKind           `json:"presence,omitempty"`
	LocalTimeBetween string                 `json:"local_time_between,omitempty"`
	Timezone         string                 `json:"timezone,omitempty"`
	CrossEntities    []CrossEntityCondition `json:"cross_entities,omitempty"`
}

type HomeRuleAction struct {
	ActionKind     RuleActionKind   `json:"action_kind"`
	ActionConfig   RuleActionConfig `json:"action_config,omitempty"`
	TargetSource   string           `json:"target_source,omitempty"`
	TargetNodeID   string           `json:"target_node_id,omitempty"`
	ActuatorID     string           `json:"actuator_id,omitempty"`
	ActuatorAction string           `json:"actuator_action,omitempty"`
	ActuatorParams map[string]any   `json:"actuator_params,omitempty"`
}

type HomeRule struct {
	ID                      string                `json:"id"`
	OwnerID                 string                `json:"owner_id"`
	Name                    string                `json:"name"`
	SourceOrigin            RuleSourceOrigin      `json:"source_origin"`
	Priority                int                   `json:"priority"`
	StopOnMatch             bool                  `json:"stop_on_match"`
	TriggerKind             TriggerKind           `json:"trigger_kind"`
	TriggerConfig           HomeRuleTriggerConfig `json:"trigger_config"`
	Conditions              HomeRuleConditions    `json:"conditions"`
	ScriptSkillRef          string                `json:"script_skill_ref,omitempty"`
	ScriptRelPath           string                `json:"script_rel_path,omitempty"`
	ScriptSHA256            string                `json:"script_sha256,omitempty"`
	Actions                 []HomeRuleAction      `json:"actions"`
	CooldownSeconds         int                   `json:"cooldown_seconds"`
	DebounceSeconds         int                   `json:"debounce_seconds"`
	OverrideCooldownSeconds int                   `json:"override_cooldown_seconds"`
	UrgentNightRing         bool                  `json:"urgent_night_ring"`
	Enabled                 bool                  `json:"enabled"`
	PausedReason            string                `json:"paused_reason,omitempty"`
	LastRunAt               time.Time             `json:"last_run_at,omitempty"`
	LastOutcome             string                `json:"last_outcome,omitempty"`
	LastSkipReason          string                `json:"last_skip_reason,omitempty"`
	FireCount               int64                 `json:"fire_count"`
	CreatedAt               time.Time             `json:"created_at"`
	UpdatedAt               time.Time             `json:"updated_at"`
}

type PendingTimer struct {
	RuleID        string    `json:"rule_id"`
	EntityID      string    `json:"entity_id"`
	ConditionHash string    `json:"condition_hash"`
	StartedAt     time.Time `json:"started_at"`
	DueAt         time.Time `json:"due_at"`
}

type RuleTryOutcome struct {
	ActionIndex int    `json:"action_index"`
	ActionKind  string `json:"action_kind"`
	Outcome     string `json:"outcome"`
	Error       string `json:"error,omitempty"`
}

type RuleDraftResult struct {
	Draft    HomeRule `json:"draft"`
	Warnings []string `json:"warnings"`
}

type HomeAlert struct {
	ID             string    `json:"id"`
	EntityID       string    `json:"entity_id"`
	DisplayName    string    `json:"display_name"`
	RoomID         string    `json:"room_id,omitempty"`
	RoomName       string    `json:"room_name,omitempty"`
	Kind           string    `json:"kind"`
	Message        string    `json:"message"`
	Since          time.Time `json:"since"`
	AcknowledgedAt time.Time `json:"acknowledged_at,omitempty"`
}

type HomeEvent struct {
	Kind       string               `json:"kind"`
	EntityID   string               `json:"entity_id,omitempty"`
	Entity     *EntityRecord        `json:"entity,omitempty"`
	Command    *HomeCommandEvent    `json:"command,omitempty"`
	Connection *HomeConnectionEvent `json:"connection,omitempty"`
	Override   *HomeOverrideEvent   `json:"override,omitempty"`
	RuleID     string               `json:"rule_id,omitempty"`
	NewCount   *int                 `json:"new_count,omitempty"`
	Alert      *HomeAlert           `json:"alert,omitempty"`
}

type HomeCommandEvent struct {
	CommandID    string `json:"command_id"`
	Status       string `json:"status"`
	CurrentState string `json:"current_state,omitempty"`
}

type HomeConnectionEvent struct {
	Online       bool   `json:"online"`
	Reason       string `json:"reason,omitempty"`
	OfflineSince string `json:"offline_since,omitempty"`
}

type HomeOverrideEvent struct {
	EntityID string `json:"entity_id"`
	Active   bool   `json:"active"`
	Reason   string `json:"reason,omitempty"`
	Until    string `json:"until,omitempty"`
}

type HomeEventSink interface {
	PublishHomeEvent(ownerID string, evt *HomeEvent)
}

type AmbientActuationResult struct {
	IntentID string         `json:"intent_id"`
	LeaseID  string         `json:"lease_id"`
	Status   string         `json:"status"`
	State    map[string]any `json:"state,omitempty"`
}

type AmbientActuatorPort interface {
	DirectActuate(ctx context.Context, ownerID, nodeID, actuatorID, action string, params map[string]any, idempotencyKey string) (AmbientActuationResult, error)
}

type SecretPersistence interface {
	SetSecret(ctx context.Context, name, value string) error
	DeleteSecret(ctx context.Context, name string) error
}

type ConfigPersistence interface {
	PersistSmartHomeConnection(ctx context.Context, enabled bool, baseURL, tokenRef, tlsCAFile string) error
}

type RuleDrafter interface {
	DraftHomeRule(ctx context.Context, prompt string) (string, error)
}

type TelephonyDialer interface {
	IsConfigured() bool
	CallOwnerForAlert(ctx context.Context, ownerID string, alert *HomeAlert) (string, error)
}
