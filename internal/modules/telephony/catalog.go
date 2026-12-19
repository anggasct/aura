package telephony

import (
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	GroupName = "telephony"

	opStatus       = "telephony.status"
	opConfigure    = "telephony.configure"
	opCallOwner    = "telephony.call-owner"
	opCallOutbound = "telephony.call-outbound"
	opCalls        = "telephony.calls"
	opTranscript   = "telephony.transcript"
	opHangup       = "telephony.hangup"
	opTakeover     = "telephony.takeover"
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage two-direction voice telephony calls, disclosure policies, and live call controls",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          opStatus,
				Summary:     "Show telephony configuration, provider status, and active call count",
				Description: "Reports telephony enabled state, configured provider, active call count, and persisted owner preferences without exposing secrets.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: fieldsOutput(
					operation.OutputRecord,
					"enabled",
					"active_calls",
					"provider_configured",
					"provider_name",
					"owner_phone_e164",
					"app_call_ring_timeout_sec",
					"pstn_fallback_enabled",
					"quiet_hours_bypass_urgent",
					"default_provider_id",
					"caller_id_e164",
					"disclosure_name",
					"recording_mode",
					"recording_consent",
					"max_call_duration_sec",
					"max_call_usd_micros",
					"monthly_budget_usd_micros",
				),
			},
			{
				ID:          opConfigure,
				Summary:     "Update persisted telephony owner preferences and safety limits",
				Description: "Updates owner phone number, PSTN fallback, quiet-hours bypass, caller ID, disclosure name, recording policy, and duration/budget caps.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "owner_phone_e164", Kind: operation.KindString, Summary: "owner E.164 fallback phone number"},
					{Name: "app_call_ring_timeout_sec", Kind: operation.KindInteger, Summary: "seconds to ring app before PSTN fallback (10-60)"},
					{Name: "pstn_fallback_enabled", Kind: operation.KindBoolean, Summary: "enable one-shot PSTN fallback when app ring times out"},
					{Name: "quiet_hours_bypass_urgent", Kind: operation.KindBoolean, Summary: "allow urgent owner calls during quiet hours"},
					{Name: "default_provider_id", Kind: operation.KindString, Summary: "default telephony provider identifier"},
					{Name: "caller_id_e164", Kind: operation.KindString, Summary: "verified outbound caller ID in E.164 format"},
					{Name: "disclosure_name", Kind: operation.KindString, Summary: "owner display name spoken in AI disclosure"},
					{
						Name:    "recording_mode",
						Kind:    operation.KindEnum,
						Summary: "call recording policy",
						Enum: []operation.EnumValue{
							{Value: string(RecordingOff)},
							{Value: string(RecordingAnnounceAndRecord)},
						},
					},
					{
						Name:    "recording_consent",
						Kind:    operation.KindEnum,
						Summary: "recording consent mode",
						Enum: []operation.EnumValue{
							{Value: string(ConsentAnnounced)},
							{Value: string(ConsentExplicitVerbal)},
						},
					},
					{Name: "max_call_duration_sec", Kind: operation.KindInteger, Summary: "maximum call duration in seconds (30-3600)"},
					{Name: "max_call_usd_micros", Kind: operation.KindInteger, Summary: "maximum per-call spend in USD micros"},
					{Name: "monthly_budget_usd_micros", Kind: operation.KindInteger, Summary: "monthly telephony spend cap in USD micros"},
				},
				Output: fieldsOutput(
					operation.OutputRecord,
					"owner_id",
					"owner_phone_e164",
					"app_call_ring_timeout_sec",
					"pstn_fallback_enabled",
					"quiet_hours_bypass_urgent",
					"default_provider_id",
					"caller_id_e164",
					"disclosure_name",
					"recording_mode",
					"recording_consent",
					"max_call_duration_sec",
					"max_call_usd_micros",
					"monthly_budget_usd_micros",
				),
			},
			{
				ID:             opCallOwner,
				Summary:        "Place an app-native call to the owner with optional PSTN fallback",
				Description:    "Rings the owner in Aura Mobile via incoming-call push first, falling back once to PSTN only when configured and unanswered.",
				Exposure:       operation.ExposureAgent,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternal,
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "reason", Kind: operation.KindString, Required: true, Summary: "concise reason for calling the owner"},
					{Name: "urgent", Kind: operation.KindBoolean, Summary: "mark call as urgent for quiet-hours policy evaluation"},
				},
				Output: fieldsOutput(
					operation.OutputRecord,
					"id",
					"direction",
					"transport",
					"state",
					"duration_seconds",
					"cost_micros",
				),
			},
			{
				ID:              opCallOutbound,
				Summary:         "Place an owner-approved outbound phone call to a third party",
				Description:     "Dials a third-party E.164 phone number under an explicit CallBrief after fresh owner biometric approval, enforcing mandatory AI disclosure and zero-tool callee isolation.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				ActionCategory:  tools.ActionCategoryOutboundCall,
				Commit:          operation.CommitExternal,
				FreshApproval:   true,
				Preview:         true,
				Confirmation:    operation.ConfirmPreviewUntilApply,
				Sink:            true,
				ReachesNetwork:  true,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "callee_name", Kind: operation.KindString, Required: true, Summary: "name of person or business being called"},
					{Name: "callee_number_e164", Kind: operation.KindString, Required: true, Summary: "destination phone number in E.164 format"},
					{Name: "purpose", Kind: operation.KindString, Required: true, Summary: "clear purpose of the call"},
					{Name: "allowed_commitments", Kind: operation.KindStrings, Summary: "explicit commitments Aura may make on the call"},
					{Name: "forbidden_actions", Kind: operation.KindStrings, Summary: "actions Aura must refuse during the call"},
					{Name: "shareable_owner_facts", Kind: operation.KindStrings, Summary: "owner facts permitted to share with the callee"},
					{Name: "voicemail_policy", Kind: operation.KindString, Summary: "behavior when voicemail answers"},
					{Name: "max_duration_seconds", Kind: operation.KindInteger, Summary: "maximum call duration in seconds"},
					{Name: "recording_mode", Kind: operation.KindString, Summary: "optional override for recording mode"},
				},
				Output: fieldsOutput(
					operation.OutputRecord,
					"id",
					"direction",
					"transport",
					"state",
					"callee_name",
					"callee_number_e164",
					"brief_sha256",
				),
			},
			{
				ID:          opCalls,
				Summary:     "List recent telephony calls for the owner",
				Description: "Returns recent Aura-to-Owner and outbound third-party calls ordered newest first.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum number of calls to return (1-200)"},
				},
				Output: fieldsOutput(
					operation.OutputTable,
					"id",
					"direction",
					"transport",
					"state",
					"callee_name",
					"callee_number_e164",
					"duration_seconds",
					"cost_micros",
				),
			},
			{
				ID:              opTranscript,
				Summary:         "Read transcript turns for a telephony call",
				Description:     "Returns ordered transcript turns for a call with speaker attribution and callee taint flags.",
				Exposure:        operation.ExposureOwner,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "call_id", Kind: operation.KindString, Required: true, Summary: "telephony call identifier"},
				},
				Output: fieldsOutput(
					operation.OutputTable,
					"seq",
					"speaker",
					"text",
					"tainted",
					"occurred_at",
				),
			},
			{
				ID:             opHangup,
				Summary:        "Terminate an active telephony call immediately",
				Description:    "Hangs up an active owner or outbound call and settles usage reservations.",
				Exposure:       operation.ExposureOwner,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternalIdempotent,
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "call_id", Kind: operation.KindString, Required: true, Summary: "telephony call identifier"},
				},
				Output: fieldsOutput(
					operation.OutputRecord,
					"id",
					"state",
					"termination_reason",
					"duration_seconds",
				),
			},
			{
				ID:             opTakeover,
				Summary:        "Take over an active outbound call directly as the owner",
				Description:    "Atomically detaches Aura's realtime voice session and bridges owner full-duplex audio directly to the callee.",
				Exposure:       operation.ExposureOwner,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternalIdempotent,
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "call_id", Kind: operation.KindString, Required: true, Summary: "telephony call identifier"},
				},
				Output: fieldsOutput(
					operation.OutputRecord,
					"id",
					"state",
				),
			},
		},
	}
}
