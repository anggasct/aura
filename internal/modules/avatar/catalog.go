package avatar

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "avatar"

	operationListPresets   = "avatar.list-presets"
	operationGet           = "avatar.get"
	operationSet           = "avatar.set"
	operationClear         = "avatar.clear"
	operationRecordConsent = "avatar.record-consent"
	operationRevokeConsent = "avatar.revoke-consent"
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func rigManifestSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","description":"Declarative avatar_rig.v1 manifest JSON (max 32 KiB)."}`)
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage per-persona animated avatar presence and likeness consent records",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationListPresets,
				Summary:     "List built-in non-deceptive avatar presets and accent tokens",
				Description: "Returns the curated built-in procedural and vector avatar presets with default rig manifests and accent palettes.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: fieldsOutput(
					operation.OutputTable,
					"id",
					"name",
					"description",
					"kind",
					"default_accent",
					"default_scope",
					"default_quality",
				),
			},
			{
				ID:          operationGet,
				Summary:     "Fetch the effective avatar profile for a persona",
				Description: "Returns the configured or default avatar profile and rig manifest for the specified persona agent ID.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:      "agent_id",
						Kind:      operation.KindString,
						Required:  true,
						Summary:   "persona agent identifier",
						MinLength: 1,
						MaxLength: MaxAgentIDBytes,
					},
				},
				Output: fieldsOutput(
					operation.OutputRecord,
					"agent_id",
					"preset_id",
					"display_scope",
					"render_quality",
					"accent_token",
					"likeness_class",
					"consent_id",
					"rig_manifest",
					"version",
					"updated_at",
				),
			},
			{
				ID:          operationSet,
				Summary:     "Configure a persona avatar preset, scope, quality, accent, or rig manifest",
				Description: "Updates a persona avatar profile after validating the avatar_rig.v1 manifest and enforcing the signed-consent anti-impersonation gate for real-person likenesses.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "agent_id",
						Kind:      operation.KindString,
						Required:  true,
						Summary:   "persona agent identifier",
						MinLength: 1,
						MaxLength: MaxAgentIDBytes,
					},
					{
						Name:    "preset_id",
						Kind:    operation.KindEnum,
						Summary: "built-in or stylized avatar preset",
						Enum: []operation.EnumValue{
							{Value: PresetObsidianOrb},
							{Value: PresetCyanPrism},
							{Value: PresetTacticalHalo},
							{Value: PresetGeometricGlyph},
							{Value: PresetMinimalWaveform},
							{Value: PresetCustomStylized},
							{Value: PresetNone},
						},
					},
					{
						Name:    "display_scope",
						Kind:    operation.KindEnum,
						Summary: "surfaces where the avatar renders",
						Enum: []operation.EnumValue{
							{Value: DisplayScopeOff},
							{Value: DisplayScopeTalkOnly},
							{Value: DisplayScopeTalkAndHome},
						},
					},
					{
						Name:    "render_quality",
						Kind:    operation.KindEnum,
						Summary: "on-device rendering quality preference",
						Enum: []operation.EnumValue{
							{Value: RenderQualityAuto},
							{Value: RenderQualityStandard},
							{Value: RenderQualityMinimal},
						},
					},
					{
						Name:    "accent_token",
						Kind:    operation.KindEnum,
						Summary: "semantic accent color token",
						Enum: []operation.EnumValue{
							{Value: AccentElectricCyan},
							{Value: AccentObsidianSilver},
							{Value: AccentEmeraldPulse},
							{Value: AccentAmberSignal},
							{Value: AccentVioletPrism},
						},
					},
					{
						Name:    "likeness_class",
						Kind:    operation.KindEnum,
						Summary: "synthetic AI or real-person likeness classification",
						Enum: []operation.EnumValue{
							{Value: LikenessSyntheticAI},
							{Value: LikenessRealPerson},
						},
					},
					{
						Name:      "consent_id",
						Kind:      operation.KindString,
						Summary:   "active signed consent record ID when likeness_class is real_person",
						MaxLength: 64,
					},
					{
						Name:    "rig_manifest",
						Kind:    operation.KindJSON,
						Summary: "declarative avatar_rig.v1 manifest object",
						Schema:  rigManifestSchema(),
					},
				},
				Output: fieldsOutput(
					operation.OutputRecord,
					"agent_id",
					"preset_id",
					"display_scope",
					"render_quality",
					"accent_token",
					"likeness_class",
					"consent_id",
					"rig_manifest",
					"version",
					"updated_at",
				),
			},
			{
				ID:          operationClear,
				Summary:     "Reset a persona avatar to the default preset or disable it",
				Description: "Resets the persona avatar profile to obsidian_orb (default) or disables it with preset none.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "agent_id",
						Kind:      operation.KindString,
						Required:  true,
						Summary:   "persona agent identifier",
						MinLength: 1,
						MaxLength: MaxAgentIDBytes,
					},
					{
						Name:    "mode",
						Kind:    operation.KindEnum,
						Summary: "reset target: default or none",
						Enum: []operation.EnumValue{
							{Value: "default"},
							{Value: "none"},
						},
					},
				},
				Output: fieldsOutput(
					operation.OutputRecord,
					"agent_id",
					"preset_id",
					"display_scope",
					"version",
					"updated_at",
				),
			},
			{
				ID:          operationRecordConsent,
				Summary:     "Record cryptographically signed and biometric-verified likeness consent",
				Description: "Verifies the paired owner device signature and biometric step-up flag before persisting a signed likeness consent record.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:     "subject_type",
						Kind:     operation.KindEnum,
						Required: true,
						Summary:  "whether consent covers the owner or a consented third party",
						Enum: []operation.EnumValue{
							{Value: SubjectSelfOwner},
							{Value: SubjectConsentedThirdParty},
						},
					},
					{
						Name:      "subject_label",
						Kind:      operation.KindString,
						Required:  true,
						Summary:   "human-readable label for the consented subject",
						MinLength: 1,
						MaxLength: MaxSubjectLabelRunes,
					},
					{
						Name:      "consent_statement_sha256",
						Kind:      operation.KindString,
						Required:  true,
						Summary:   "64-character lowercase hex SHA-256 of the signed consent statement",
						MinLength: 64,
						MaxLength: 64,
					},
					{
						Name:      "owner_device_id",
						Kind:      operation.KindString,
						Required:  true,
						Summary:   "paired owner device ID that signed the consent statement",
						MinLength: 1,
						MaxLength: 128,
					},
					{
						Name:     "owner_signature_alg",
						Kind:     operation.KindEnum,
						Required: true,
						Summary:  "device signature algorithm",
						Enum: []operation.EnumValue{
							{Value: SigAlgEd25519},
							{Value: SigAlgECDSAP256},
						},
					},
					{
						Name:      "owner_signature_format",
						Kind:      operation.KindString,
						Summary:   "optional signature encoding format (ed25519, asn1_der, or p1363)",
						MaxLength: 16,
					},
					{
						Name:      "owner_signature_b64",
						Kind:      operation.KindString,
						Required:  true,
						Summary:   "base64-encoded signature over the canonical consent message",
						MinLength: 1,
						MaxLength: 512,
					},
					{
						Name:      "challenge_nonce",
						Kind:      operation.KindString,
						Required:  true,
						Summary:   "server-issued single-use step-up challenge nonce",
						MinLength: 32,
						MaxLength: 128,
					},
					{
						Name:      "signed_at",
						Kind:      operation.KindString,
						Required:  true,
						Summary:   "RFC3339 UTC timestamp bound into the signed consent message",
						MinLength: 10,
						MaxLength: 64,
					},
					{
						Name:     "biometric_verified",
						Kind:     operation.KindBoolean,
						Required: true,
						Summary:  "whether owner biometric step-up was verified",
					},
				},
				Output: fieldsOutput(
					operation.OutputRecord,
					"id",
					"subject_type",
					"subject_label",
					"consent_statement_sha256",
					"owner_device_id",
					"owner_signature_alg",
					"biometric_verified",
					"granted_at",
				),
			},
			{
				ID:          operationRevokeConsent,
				Summary:     "Revoke likeness consent and atomically revert dependent persona avatars",
				Description: "Marks a consent record revoked and resets every persona profile referencing it back to obsidian_orb within the same transaction.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "consent_id",
						Kind:      operation.KindString,
						Required:  true,
						Summary:   "consent record identifier to revoke",
						MinLength: 1,
						MaxLength: 64,
					},
				},
				Output: fieldsOutput(
					operation.OutputRecord,
					"id",
					"revoked_at",
					"reset_agent_ids",
				),
			},
		},
	}
}
