package nodes

import (
	"encoding/json"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	GroupName = "nodes"

	opCapabilityEnable  = "nodes.capability.enable"
	opCapabilityPolicy  = "nodes.capability.policy"
	opCapabilityDisable = "nodes.capability.disable"
	opWorkspaceApprove  = "nodes.workspace.approve"
	opWorkspaceDisable  = "nodes.workspace.disable"
	opPanic             = "nodes.panic"
	opResume            = "nodes.resume"
	opAudit             = "nodes.audit"
	opList              = "nodes.list"
	opCapture           = "nodes.capture"
	opSense             = "nodes.sense"
	opQuery             = "nodes.query"
	opCalendarWrite     = "nodes.calendar.write"
	opMessageSend       = "nodes.message.send"
	opCommand           = "nodes.command"
	opDelete            = "nodes.delete"
)

func int64Ptr(v int64) *int64 { return &v }

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func capabilityEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: CapCameraCapture},
		{Value: CapScreenSnapshot},
		{Value: CapLocationCurrent},
		{Value: CapLocationPlaces},
		{Value: CapNotificationsRelay},
		{Value: CapContactsSearch},
		{Value: CapCalendarRead},
		{Value: CapCalendarWrite},
		{Value: CapMessagesSearch},
		{Value: CapMessagesSend},
		{Value: CapCallsSearch},
		{Value: CapHealthSummary},
		{Value: CapCommandsDevice},
		{Value: CapCommandsDesktopAction},
		{Value: CapAudioMeetingCapture},
		{Value: CapRemoteWorkspaceRead},
		{Value: CapRemoteWorkspaceWrite},
		{Value: CapRemoteExec},
		{Value: CapRemoteBrowserDesktop},
		{Value: CapLocalVisionGrounder},
	}
}

func policyEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: PolicyAskEachTime},
		{Value: PolicyWhileInUse},
		{Value: PolicyAllowed},
	}
}

func isStrictNumericHealthData(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false
	}
	for k, v := range obj {
		switch k {
		case "days":
			arr, ok := v.([]any)
			if !ok {
				return false
			}
			for _, elem := range arr {
				dayObj, ok := elem.(map[string]any)
				if !ok {
					return false
				}
				for dk, dv := range dayObj {
					switch dk {
					case "date":
						if _, ok := dv.(string); !ok {
							return false
						}
					case "metrics":
						m, ok := dv.(map[string]any)
						if !ok {
							return false
						}
						for _, mv := range m {
							if _, ok := mv.(float64); !ok {
								return false
							}
						}
					default:
						if _, ok := dv.(float64); !ok {
							return false
						}
					}
				}
			}
		case "metrics":
			m, ok := v.(map[string]any)
			if !ok {
				return false
			}
			for _, mv := range m {
				if _, ok := mv.(float64); !ok {
					return false
				}
			}
		case "date", "period":
			if _, ok := v.(string); !ok {
				return false
			}
		default:
			if _, ok := v.(float64); !ok {
				return false
			}
		}
	}
	return true
}

func isCleanLocationData(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false
	}
	for k, v := range obj {
		switch k {
		case "lat", "lng", "latitude", "longitude", "accuracy_m", "altitude_m":
			if _, ok := v.(float64); !ok {
				return false
			}
		case "timestamp", "owner_place":
			if _, ok := v.(string); !ok {
				return false
			}
		case "external_poi":
			b, ok := v.(bool)
			if !ok || b {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func senseResultTaint(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var payload struct {
		Kind        string          `json:"kind"`
		ExternalPOI bool            `json:"external_poi"`
		POIText     string          `json:"poi_text"`
		Address     string          `json:"address"`
		Data        json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return true
	}
	if payload.ExternalPOI || strings.TrimSpace(payload.POIText) != "" || strings.TrimSpace(payload.Address) != "" {
		return true
	}
	switch payload.Kind {
	case "health_summary":
		return !isStrictNumericHealthData(payload.Data)
	case "location":
		return !isCleanLocationData(payload.Data)
	default:
		return true
	}
}

func commandResultTaint(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var payload struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return true
	}
	return payload.Action == "clipboard_read" || payload.Action == "desktop_action"
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Use paired phone and desktop device capabilities",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:            opCapabilityEnable,
				Summary:       "Enable a capability on a paired device node",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "device_id", Kind: operation.KindString, Summary: "paired device id", Required: true, Position: 1, MinLength: 12, MaxLength: 12},
					{Name: "capability", Kind: operation.KindEnum, Summary: "capability id", Required: true, Position: 2, Enum: capabilityEnumValues()},
					{Name: "policy", Kind: operation.KindEnum, Summary: "capability policy", Enum: policyEnumValues()},
					{Name: "config", Kind: operation.KindJSON, Summary: "capability configuration JSON", Schema: json.RawMessage(`{"type":"object"}`)},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "capability_id", "owner_enabled", "policy", "manifest_sha256"),
			},
			{
				ID:            opCapabilityPolicy,
				Summary:       "Update policy or config for a device node capability",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "device_id", Kind: operation.KindString, Summary: "paired device id", Required: true, Position: 1, MinLength: 12, MaxLength: 12},
					{Name: "capability", Kind: operation.KindEnum, Summary: "capability id", Required: true, Position: 2, Enum: capabilityEnumValues()},
					{Name: "policy", Kind: operation.KindEnum, Summary: "capability policy", Required: true, Position: 3, Enum: policyEnumValues()},
					{Name: "config", Kind: operation.KindJSON, Summary: "capability configuration JSON", Schema: json.RawMessage(`{"type":"object"}`)},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "capability_id", "owner_enabled", "policy", "manifest_sha256"),
			},
			{
				ID:       opCapabilityDisable,
				Summary:  "Immediately disable a capability on a paired device node",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "device_id", Kind: operation.KindString, Summary: "paired device id", Required: true, Position: 1, MinLength: 12, MaxLength: 12},
					{Name: "capability", Kind: operation.KindEnum, Summary: "capability id", Required: true, Position: 2, Enum: capabilityEnumValues()},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "capability_id", "owner_enabled"),
			},
			{
				ID:            opWorkspaceApprove,
				Summary:       "Approve a declared workspace root on a paired remote execution node",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "device_id", Kind: operation.KindString, Summary: "paired device id", Required: true, Position: 1, MinLength: 12, MaxLength: 12},
					{Name: "alias", Kind: operation.KindString, Summary: "workspace alias", Required: true, Position: 2, MinLength: 1, MaxLength: 64},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "workspace_alias", "owner_enabled", "manifest_sha256"),
			},
			{
				ID:       opWorkspaceDisable,
				Summary:  "Immediately disable an approved workspace on a paired device node",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "device_id", Kind: operation.KindString, Summary: "paired device id", Required: true, Position: 1, MinLength: 12, MaxLength: 12},
					{Name: "alias", Kind: operation.KindString, Summary: "workspace alias", Required: true, Position: 2, MinLength: 1, MaxLength: 64},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "workspace_alias", "owner_enabled"),
			},
			{
				ID:       opPanic,
				Summary:  "Immediately halt remote execution and abort active tasks on a paired device node",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "device_id", Kind: operation.KindString, Summary: "paired device id", Required: true, Position: 1, MinLength: 12, MaxLength: 12},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "panic_halted"),
			},
			{
				ID:            opResume,
				Summary:       "Resume remote execution on a panic-halted device node after fresh owner approval",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "device_id", Kind: operation.KindString, Summary: "paired device id", Required: true, Position: 1, MinLength: 12, MaxLength: 12},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "panic_halted"),
			},
			{
				ID:              opAudit,
				Summary:         "List recent device node capability usage logs",
				Exposure:        operation.ExposureOwner,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "device_id", Kind: operation.KindString, Summary: "optional device id filter", MaxLength: 64},
					{Name: "capability", Kind: operation.KindEnum, Summary: "optional capability filter", Enum: capabilityEnumValues()},
					{Name: "status", Kind: operation.KindEnum, Summary: "optional status filter", Enum: []operation.EnumValue{
						{Value: UsageStatusDispatched},
						{Value: UsageStatusSucceeded},
						{Value: UsageStatusDenied},
						{Value: UsageStatusTimedOut},
						{Value: UsageStatusDeviceOffline},
						{Value: UsageStatusUnknown},
						{Value: UsageStatusFailed},
					}},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum rows", Minimum: int64Ptr(1), Maximum: int64Ptr(200), Default: json.RawMessage(`50`)},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "device_id", "capability_id", "action", "status", "visible_indicator", "requested_at"),
			},
			{
				ID:       opList,
				Summary:  "List paired device nodes and enabled capabilities",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "all", Kind: operation.KindBoolean, Summary: "include offline or disabled capabilities", Surfaces: []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat}},
				},
				Output: fieldsOutput(operation.OutputRecord, "nodes"),
			},
			{
				ID:               opCapture,
				Summary:          "Capture a photo, short clip, or screen snapshot on a paired device",
				Exposure:         operation.ExposureAgent,
				Risk:             operation.RiskRead,
				Commit:           operation.CommitNone,
				ExternalDispatch: true,
				UntrustedOutput:  true,
				Params: []operation.Param{
					{Name: "kind", Kind: operation.KindEnum, Summary: "capture kind", Required: true, Position: 1, Enum: []operation.EnumValue{{Value: "photo"}, {Value: "clip"}, {Value: "screen"}}},
					{Name: "device_id", Kind: operation.KindString, Summary: "optional target device id", MaxLength: 64},
					{Name: "camera", Kind: operation.KindEnum, Summary: "camera lens", Enum: []operation.EnumValue{{Value: "rear"}, {Value: "front"}}},
					{Name: "duration_seconds", Kind: operation.KindInteger, Summary: "clip duration in seconds", Minimum: int64Ptr(1), Maximum: int64Ptr(15)},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "kind", "artifact_id", "media_type", "size_bytes", "sha256"),
			},
			{
				ID:               opSense,
				Summary:          "Read current location or daily health summary from a paired device",
				Exposure:         operation.ExposureAgent,
				Risk:             operation.RiskRead,
				Commit:           operation.CommitNone,
				ExternalDispatch: true,
				ResultTaint:      senseResultTaint,
				Params: []operation.Param{
					{Name: "kind", Kind: operation.KindEnum, Summary: "sense kind", Required: true, Position: 1, Enum: []operation.EnumValue{{Value: "location"}, {Value: "health_summary"}}},
					{Name: "device_id", Kind: operation.KindString, Summary: "optional target device id", MaxLength: 64},
					{Name: "metrics", Kind: operation.KindStrings, Summary: "health metrics allowlist"},
					{Name: "days", Kind: operation.KindInteger, Summary: "number of days for health summary", Minimum: int64Ptr(1), Maximum: int64Ptr(30)},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "kind", "data"),
			},
			{
				ID:               opQuery,
				Summary:          "Search contacts, calendar, messages, calls, or notifications on a device",
				Exposure:         operation.ExposureAgent,
				Risk:             operation.RiskRead,
				Commit:           operation.CommitNone,
				ExternalDispatch: true,
				UntrustedOutput:  true,
				Params: []operation.Param{
					{Name: "kind", Kind: operation.KindEnum, Summary: "query kind", Required: true, Position: 1, Enum: []operation.EnumValue{
						{Value: "contacts"},
						{Value: "calendar"},
						{Value: "messages"},
						{Value: "calls"},
						{Value: "notifications"},
					}},
					{Name: "device_id", Kind: operation.KindString, Summary: "optional target device id", MaxLength: 64},
					{Name: "query", Kind: operation.KindString, Summary: "search query", MaxLength: 256},
					{Name: "from", Kind: operation.KindString, Summary: "optional start RFC3339 timestamp", MaxLength: 64},
					{Name: "to", Kind: operation.KindString, Summary: "optional end RFC3339 timestamp", MaxLength: 64},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum results", Minimum: int64Ptr(1), Maximum: int64Ptr(25), Default: json.RawMessage(`10`)},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "kind", "items"),
			},
			{
				ID:       opCalendarWrite,
				Summary:  "Create or update a calendar event on a paired device",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitExternal,
				Params: []operation.Param{
					{Name: "mode", Kind: operation.KindEnum, Summary: "create or update", Required: true, Position: 1, Enum: []operation.EnumValue{{Value: "create"}, {Value: "update"}}},
					{Name: "title", Kind: operation.KindString, Summary: "event title", Required: true, Position: 2, MinLength: 1, MaxLength: 200},
					{Name: "start_at", Kind: operation.KindString, Summary: "RFC3339 start timestamp", Required: true, MinLength: 1, MaxLength: 64},
					{Name: "end_at", Kind: operation.KindString, Summary: "RFC3339 end timestamp", Required: true, MinLength: 1, MaxLength: 64},
					{Name: "device_id", Kind: operation.KindString, Summary: "optional target device id", MaxLength: 64},
					{Name: "event_id", Kind: operation.KindString, Summary: "event id for update", MaxLength: 128},
					{Name: "calendar_id", Kind: operation.KindString, Summary: "target calendar id", MaxLength: 128},
					{Name: "location", Kind: operation.KindString, Summary: "event location", MaxLength: 256},
					{Name: "notes", Kind: operation.KindString, Summary: "event notes", MaxLength: 2000},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "event_id", "status"),
			},
			{
				ID:             opMessageSend,
				Summary:        "Send a message through a paired phone with explicit owner approval",
				Exposure:       operation.ExposureAgent,
				Risk:           operation.RiskChange,
				ActionCategory: tools.ActionCategoryMessage,
				Commit:         operation.CommitExternal,
				FreshApproval:  true,
				Sink:           true,
				Preview:        true,
				Confirmation:   operation.ConfirmPreviewUntilApply,
				Display:        []string{"device_id", "recipient", "text"},
				Params: []operation.Param{
					{Name: "recipient", Kind: operation.KindString, Summary: "message recipient", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "text", Kind: operation.KindString, Summary: "exact message text", Required: true, Position: 2, MinLength: 1, MaxLength: 2000},
					{Name: "device_id", Kind: operation.KindString, Summary: "optional target device id", MaxLength: 64},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "recipient", "status"),
			},
			{
				ID:            opCommand,
				Summary:       "Run a device command or owner-defined desktop named action",
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskChange,
				Commit:        operation.CommitExternal,
				FreshApproval: true,
				ResultTaint:   commandResultTaint,
				Params: []operation.Param{
					{Name: "action", Kind: operation.KindEnum, Summary: "device command action", Required: true, Position: 1, Enum: []operation.EnumValue{
						{Value: "alarm_set"},
						{Value: "timer_set"},
						{Value: "reminder_create"},
						{Value: "open_url"},
						{Value: "open_app"},
						{Value: "find_device_ring"},
						{Value: "clipboard_read"},
						{Value: "clipboard_write"},
						{Value: "desktop_action"},
					}},
					{Name: "device_id", Kind: operation.KindString, Summary: "optional target device id", MaxLength: 64},
					{Name: "desktop_action_id", Kind: operation.KindString, Summary: "desktop named action id", MaxLength: 128},
					{Name: "params", Kind: operation.KindJSON, Summary: "action parameters JSON", Schema: json.RawMessage(`{"type":"object"}`)},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "action", "data"),
			},
			{
				ID:            opDelete,
				Summary:       "Delete a calendar event or reminder on a paired device",
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskDestructive,
				Commit:        operation.CommitExternal,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Display:       []string{"device_id", "kind", "item_id"},
				Params: []operation.Param{
					{Name: "kind", Kind: operation.KindEnum, Summary: "item kind to delete", Required: true, Position: 1, Enum: []operation.EnumValue{{Value: "calendar_event"}, {Value: "reminder"}}},
					{Name: "item_id", Kind: operation.KindString, Summary: "item identifier", Required: true, Position: 2, MinLength: 1, MaxLength: 128},
					{Name: "device_id", Kind: operation.KindString, Summary: "optional target device id", MaxLength: 64},
				},
				Output: fieldsOutput(operation.OutputRecord, "device_id", "kind", "item_id", "deleted"),
			},
		},
	}
}
