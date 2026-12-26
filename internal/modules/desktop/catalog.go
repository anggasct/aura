package desktop

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "desktop"

	OpSessionStart = "desktop.session.start"
	OpSessionStop  = "desktop.session.stop"
	OpInspect      = "desktop.inspect"
	OpScreenshot   = "desktop.screenshot"
	OpNavigate     = "desktop.navigate"
	OpActBatch     = "desktop.act-batch"
	OpType         = "desktop.type"
	OpTypeSecret   = "desktop.type-secret"
	OpCommit       = "desktop.commit"
	OpPolicySet    = "desktop.policy.set"
	OpPolicyRevoke = "desktop.policy.revoke"
	OpAudit        = "desktop.audit"
	OpSkillCompile = "desktop.skill.compile"
	OpPanicAll     = "desktop.panic-all"
)

var actBatchStepsSchema = json.RawMessage(`{"type":"array","minItems":1,"maxItems":5,"items":{"type":"object","required":["action_kind"],"additionalProperties":false,"properties":{"action_kind":{"type":"string","enum":["focus","click","type","scroll","key"]},"node_ref_id":{"type":"string","maxLength":64},"text":{"type":"string","maxLength":1024},"key_combo":{"type":"string","maxLength":64},"scroll_delta_x":{"type":"integer","minimum":-2000,"maximum":2000},"scroll_delta_y":{"type":"integer","minimum":-2000,"maximum":2000}}}}`)

func recordOutput(names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: operation.OutputRecord, Fields: fields}
}

func int64Ptr(v int64) *int64 { return &v }

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Operate virtual or opt-in desktop GUIs safely",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          OpSessionStart,
				Summary:     "Start an isolated virtual or opt-in live desktop session",
				Description: "Starts an isolated Linux virtual desktop by default, or requests a freshly approved opt-in live DeviceNode lease.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternalIdempotent,
				Params: []operation.Param{
					{
						Name:    "target",
						Kind:    operation.KindEnum,
						Summary: "desktop target (virtual or node)",
						Enum:    []operation.EnumValue{{Value: string(TargetVirtual)}, {Value: string(TargetNode)}},
					},
					{
						Name:    "mode",
						Kind:    operation.KindEnum,
						Summary: "desktop session mode (guide, copilot, or background)",
						Enum:    []operation.EnumValue{{Value: string(ModeGuide)}, {Value: string(ModeCopilot)}, {Value: string(ModeBackground)}},
					},
					{
						Name:      "talk_session_id",
						Kind:      operation.KindString,
						MaxLength: 128,
						Summary:   "optional talk session id bound to this desktop session",
					},
					{
						Name:      "device_id",
						Kind:      operation.KindString,
						MaxLength: 128,
						Summary:   "paired desktop device id when target is node",
					},
					{
						Name:      "resolution",
						Kind:      operation.KindString,
						MaxLength: 32,
						Summary:   "virtual display resolution WxH",
					},
				},
				Output: recordOutput("session_id", "target_kind", "device_id", "state", "max_steps"),
			},
			{
				ID:          OpSessionStop,
				Summary:     "Stop an active desktop session",
				Description: "Tears down the virtual desktop cgroup or releases the live node lease.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternalIdempotent,
				Params: []operation.Param{
					{
						Name:      "session_id",
						Kind:      operation.KindString,
						Required:  true,
						MaxLength: 128,
						Summary:   "desktop session id",
					},
				},
				Output: recordOutput("session_id", "state"),
			},
			{
				ID:               OpInspect,
				Summary:          "Inspect desktop accessibility tree",
				Description:      "Returns a bounded accessibility snapshot with password values redacted.",
				Exposure:         operation.ExposureAgent,
				Risk:             operation.RiskRead,
				Commit:           operation.CommitNone,
				ExternalDispatch: true,
				UntrustedOutput:  true,
				Params: []operation.Param{
					{
						Name:      "session_id",
						Kind:      operation.KindString,
						Required:  true,
						MaxLength: 128,
						Summary:   "desktop session id",
					},
				},
				Output: recordOutput("focused_app_id", "focused_window", "node_count", "truncated", "snapshot"),
			},
			{
				ID:               OpScreenshot,
				Summary:          "Capture password-masked desktop screenshot",
				Description:      "Captures a password-masked PNG screenshot into ArtifactStore.",
				Exposure:         operation.ExposureAgent,
				Risk:             operation.RiskRead,
				Commit:           operation.CommitNone,
				ExternalDispatch: true,
				UntrustedOutput:  true,
				Params: []operation.Param{
					{
						Name:      "session_id",
						Kind:      operation.KindString,
						Required:  true,
						MaxLength: 128,
						Summary:   "desktop session id",
					},
				},
				Output: recordOutput("artifact_id", "width", "height", "perceptual", "masked_count"),
			},
			{
				ID:              OpNavigate,
				Summary:         "Perform non-commit desktop navigation",
				Description:     "Performs non-commit focus, scroll, hover, or navigation clicks verified against the accessibility tree.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternal,
				FreshApproval:   true,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "session_id", Kind: operation.KindString, Required: true, MaxLength: 128, Summary: "desktop session id"},
					{Name: "action_kind", Kind: operation.KindString, Required: true, MaxLength: 64, Summary: "navigation action kind (click, focus, hover, scroll, key)"},
					{Name: "node_ref_id", Kind: operation.KindString, MaxLength: 64, Summary: "accessibility node ref id"},
					{Name: "x", Kind: operation.KindInteger, Minimum: int64Ptr(0), Maximum: int64Ptr(8192), Summary: "x coordinate"},
					{Name: "y", Kind: operation.KindInteger, Minimum: int64Ptr(0), Maximum: int64Ptr(8192), Summary: "y coordinate"},
					{Name: "key_combo", Kind: operation.KindString, MaxLength: 64, Summary: "non-commit key combination"},
					{Name: "scroll_delta_x", Kind: operation.KindInteger, Minimum: int64Ptr(-2000), Maximum: int64Ptr(2000), Summary: "horizontal scroll delta"},
					{Name: "scroll_delta_y", Kind: operation.KindInteger, Minimum: int64Ptr(-2000), Maximum: int64Ptr(2000), Summary: "vertical scroll delta"},
				},
				Output: recordOutput("session_id", "status"),
			},
			{
				ID:              OpActBatch,
				Summary:         "Execute a verified micro-batch of non-commit desktop steps",
				Description:     "Executes 1 to 5 pre-screened non-commit focus, click, type, scroll, or key steps with inter-step accessibility re-verification.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternal,
				FreshApproval:   true,
				Sink:            true,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "session_id", Kind: operation.KindString, Required: true, MaxLength: 128, Summary: "desktop session id"},
					{Name: "expected_app_id", Kind: operation.KindString, Required: true, MaxLength: 256, Summary: "expected focused application id"},
					{Name: "expected_snapshot_hash", Kind: operation.KindString, Required: true, MaxLength: 16, Summary: "16-hex accessibility snapshot hash"},
					{Name: "steps", Kind: operation.KindJSON, Required: true, Schema: actBatchStepsSchema, Summary: "ordered list of 1 to 5 non-commit desktop steps"},
				},
				Output: recordOutput("session_id", "executed_count", "halted_reason", "ax_diff", "post_snapshot_hash"),
			},
			{
				ID:              OpType,
				Summary:         "Type non-secret text into desktop field",
				Description:     "Types screened non-secret text into a verified non-password accessibility element.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternal,
				FreshApproval:   true,
				Sink:            true,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "session_id", Kind: operation.KindString, Required: true, MaxLength: 128, Summary: "desktop session id"},
					{Name: "node_ref_id", Kind: operation.KindString, Required: true, MaxLength: 64, Summary: "target accessibility node ref id"},
					{Name: "text", Kind: operation.KindString, Required: true, MaxLength: 4096, Summary: "non-secret text to type"},
				},
				Output: recordOutput("session_id", "status"),
			},
			{
				ID:              OpTypeSecret,
				Summary:         "Inject vault secret into password field",
				Description:     "Resolves a vault:// reference on the host and injects it into a verified password field after fresh owner approval.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternal,
				FreshApproval:   true,
				Sink:            true,
				Preview:         true,
				Confirmation:    operation.ConfirmPreviewUntilApply,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "session_id", Kind: operation.KindString, Required: true, MaxLength: 128, Summary: "desktop session id"},
					{Name: "node_ref_id", Kind: operation.KindString, Required: true, MaxLength: 64, Summary: "target password field node ref id"},
					{Name: "secret_ref", Kind: operation.KindString, Required: true, MaxLength: 128, Summary: "vault:// secret reference"},
				},
				Output: recordOutput("session_id", "status"),
			},
			{
				ID:              OpCommit,
				Summary:         "Execute consequential desktop commit action",
				Description:     "Executes a commit-tier desktop click, shortcut, or form submission after fresh owner approval with screenshot crosshair.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskDestructive,
				Commit:          operation.CommitExternal,
				FreshApproval:   true,
				Sink:            true,
				Preview:         true,
				Confirmation:    operation.ConfirmPreviewUntilApply,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "session_id", Kind: operation.KindString, Required: true, MaxLength: 128, Summary: "desktop session id"},
					{Name: "action_kind", Kind: operation.KindString, Required: true, MaxLength: 64, Summary: "commit action kind (click, double_click, key, submit)"},
					{Name: "node_ref_id", Kind: operation.KindString, MaxLength: 64, Summary: "target accessibility node ref id"},
					{Name: "x", Kind: operation.KindInteger, Minimum: int64Ptr(0), Maximum: int64Ptr(8192), Summary: "x coordinate"},
					{Name: "y", Kind: operation.KindInteger, Minimum: int64Ptr(0), Maximum: int64Ptr(8192), Summary: "y coordinate"},
					{Name: "key_combo", Kind: operation.KindString, MaxLength: 64, Summary: "key combination"},
				},
				Output: recordOutput("session_id", "status"),
			},
			{
				ID:            OpPolicySet,
				Summary:       "Configure live desktop device allowlist policy",
				Description:   "Sets allowed applications, panic hotkey, and pinned manifest digest for a paired desktop device.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "device_id", Kind: operation.KindString, Required: true, MaxLength: 128, Summary: "paired desktop device id"},
					{Name: "allowed_apps", Kind: operation.KindStrings, Required: true, Summary: "exact allowed application identifiers"},
					{Name: "sensitive_apps", Kind: operation.KindStrings, Summary: "exact sensitive application identifiers always masked"},
					{Name: "builtin_denylist_enabled", Kind: operation.KindBoolean, Summary: "enable built-in password manager and incognito masking (default true)"},
					{Name: "manifest_sha256", Kind: operation.KindString, Required: true, MaxLength: 64, Summary: "64-hex capability manifest digest"},
					{Name: "panic_hotkey", Kind: operation.KindString, MaxLength: 64, Summary: "local panic abort hotkey"},
				},
				Output: recordOutput("device_id", "owner_enabled", "allowed_apps", "sensitive_apps", "builtin_denylist_enabled", "manifest_sha256"),
			},
			{
				ID:          OpPolicyRevoke,
				Summary:     "Revoke live desktop device policy immediately",
				Description: "Immediately disables live desktop control for a device and aborts any active session.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "device_id", Kind: operation.KindString, Required: true, MaxLength: 128, Summary: "paired desktop device id"},
				},
				Output: recordOutput("device_id", "revoked"),
			},
			{
				ID:          OpAudit,
				Summary:     "Inspect immutable desktop action audit trail",
				Description: "Returns ordered desktop action audit entries and linked before/after screenshot artifact IDs.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "session_id", Kind: operation.KindString, Required: true, MaxLength: 128, Summary: "desktop session id"},
					{Name: "limit", Kind: operation.KindInteger, Minimum: int64Ptr(1), Maximum: int64Ptr(500), Summary: "maximum entries to return"},
				},
				Output: recordOutput("session_id", "entries"),
			},
			{
				ID:          OpSkillCompile,
				Summary:     "Compile a completed desktop session into a quarantined Aura skill",
				Description: "Compiles sanitized accessibility locators from a completed desktop session into a quarantined skill draft with SKILL.md and references/workflow.json.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       []string{"skills"},
				Params: []operation.Param{
					{Name: "session_id", Kind: operation.KindString, Required: true, MaxLength: 128, Summary: "completed desktop session id"},
					{Name: "skill_name", Kind: operation.KindString, Required: true, MaxLength: 64, Summary: "lowercase skill slug without consecutive hyphens"},
					{Name: "description", Kind: operation.KindString, MaxLength: 256, Summary: "optional short description for the compiled skill"},
					{Name: "force_new", Kind: operation.KindBoolean, Summary: "allow compiling a new skill even if this session was already compiled"},
				},
				Output: recordOutput("skill_id", "quarantine_status", "step_count", "parameterized_inputs", "requires_commit_steps", "already_compiled"),
			},
			{
				ID:          OpPanicAll,
				Summary:     "Immediately abort all active virtual and remote live desktop sessions",
				Description: "Transactionally marks all non-terminal desktop sessions panic-aborted, tears down virtual desktops, and broadcasts signed abort frames to active remote desktop nodes.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "reason", Kind: operation.KindString, MaxLength: 256, Summary: "optional reason recorded in session audit"},
				},
				Output: recordOutput("aborted_session_ids", "aborted_count"),
			},
		},
	}
}
