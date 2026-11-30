package skills

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "skills"

	operationAccept   = "skills.accept"
	operationCreate   = "skills.create"
	operationDisable  = "skills.disable"
	operationDoctor   = "skills.doctor"
	operationList     = "skills.list"
	operationReject   = "skills.reject"
	operationReview   = "skills.review"
	operationShow     = "skills.show"
	operationValidate = "skills.validate"

	maxSkillIDBytes       = 256
	maxDigestBytes        = 128
	maxSkillNameBytes     = 64
	maxSkillDescBytes     = 1024
	maxSkillRootBytes     = 4096
	maxSkillReasonText    = 500
	maxCompatibilityBytes = 500
	maxLicenseBytes       = 256
	maxDraftFileCount     = 16
	maxDraftFilePathBytes = 128
	maxDraftFileBytes     = 64 << 10
	maxDraftTotalBytes    = 512 << 10
	maxRequestedCapCount  = 32
)

var (
	createScriptsParamSchema    = json.RawMessage(`{"type":"array","description":"Bundled scripts staged under scripts/ (max 16 files, 64 KiB each).","maxItems":16,"items":{"type":"object","properties":{"path":{"type":"string","minLength":1,"maxLength":128},"content":{"type":"string","minLength":1,"maxLength":65536}},"required":["path","content"],"additionalProperties":false}}`)
	createReferencesParamSchema = json.RawMessage(`{"type":"array","description":"Reference files staged under references/ (max 16 files, 64 KiB each).","maxItems":16,"items":{"type":"object","properties":{"path":{"type":"string","minLength":1,"maxLength":128},"content":{"type":"string","minLength":1,"maxLength":65536}},"required":["path","content"],"additionalProperties":false}}`)
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func skillIDParam() operation.Param {
	return operation.Param{
		Name:      "id",
		Kind:      operation.KindString,
		Summary:   "skill package id",
		Required:  true,
		Position:  1,
		MinLength: 1,
		MaxLength: maxSkillIDBytes,
	}
}

func Catalog() operation.Catalog {
	needs := []string{"skills"}
	return operation.Catalog{
		Group: operation.Group{Name: GroupName, Summary: "Inspect and review agent skills"},
		Descriptors: []operation.Descriptor{
			{
				ID:           operationAccept,
				Summary:      "Accept a quarantined skill with exact grants",
				Description:  "Promotes a quarantined skill package at its exact content digest to active with only the listed capability grants, or clears a recorded taint label when the owner re-accepts an active tainted skill at the same digest. On a conversation carrying untrusted content, acceptance records the taint source on the skill package so later turns activating it stay marked tainted.",
				Exposure:     operation.ExposureAgent,
				Risk:         operation.RiskTrustGrant,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewWithCode,
				TaintedGrant: operation.TaintedGrantLabels,
				Needs:        needs,
				Params: []operation.Param{
					skillIDParam(),
					{Name: "digest", Kind: operation.KindString, Summary: "exact content digest", Required: true, MinLength: 1, MaxLength: maxDigestBytes},
					{Name: "grant", Kind: operation.KindStrings, Summary: "granted capability"},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "name", "state", "digest", "granted", "accepted_taint_source"),
			},
			{
				ID:          operationCreate,
				Summary:     "Stage a new skill draft into quarantine",
				Description: "Stages a new skill draft with a SKILL.md manifest and optional instructions, scripts, references, and requested capabilities under the pending staging area and registers it in quarantine for review.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternal,
				Needs:       needs,
				Params: []operation.Param{
					{Name: "name", Kind: operation.KindString, Summary: "skill name", Required: true, MinLength: 1, MaxLength: maxSkillNameBytes},
					{Name: "description", Kind: operation.KindString, Summary: "skill description", Required: true, MinLength: 1, MaxLength: maxSkillDescBytes, Prompt: "describe the skill"},
					{Name: "instructions", Kind: operation.KindString, Summary: "skill markdown instructions body", MinLength: 1, MaxLength: maxInstructionRunes},
					{Name: "requested_capabilities", Kind: operation.KindStrings, Summary: "requested capabilities"},
					{Name: "compatibility", Kind: operation.KindString, Summary: "compatibility notes", MinLength: 1, MaxLength: maxCompatibilityBytes},
					{Name: "license", Kind: operation.KindString, Summary: "skill license", MinLength: 1, MaxLength: maxLicenseBytes},
					{Name: "scripts", Kind: operation.KindJSON, Summary: "bundled scripts under scripts/", Schema: createScriptsParamSchema},
					{Name: "references", Kind: operation.KindJSON, Summary: "reference files under references/", Schema: createReferencesParamSchema},
					{Name: "root", Kind: operation.KindString, Summary: "skill root (default: first configured root)", MinLength: 1, MaxLength: maxSkillRootBytes, Surfaces: []operation.Surface{operation.SurfaceCLI}},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "name", "state", "digest", "files", "scripts", "requested", "authored_taint_source"),
			},
			{
				ID:          operationDisable,
				Summary:     "Disable an active skill",
				Description: "Marks an active skill package as disabled so future turns cannot activate it.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       needs,
				Params:      []operation.Param{skillIDParam()},
				Output:      fieldsOutput(operation.OutputRecord, "id", "state"),
			},
			{
				ID:          operationDoctor,
				Summary:     "Report skill registry health",
				Description: "Reports every registered skill package with its state, content digest, origin, validation findings, and active name conflicts.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Needs:       needs,
				Output: operation.Output{
					Kind:   operation.OutputTable,
					Header: []operation.OutputField{{Name: "total"}, {Name: "conflicts"}},
					Fields: []operation.OutputField{
						{Name: "id"}, {Name: "name"}, {Name: "state"}, {Name: "digest"}, {Name: "origin"}, {Name: "findings"},
					},
				},
			},
			{
				ID:          operationList,
				Summary:     "List skill packages",
				Description: "Lists registered skill packages with their state, content digest, and origin scope, optionally filtered by lifecycle state.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Needs:       needs,
				Params: []operation.Param{
					{
						Name:    "state",
						Kind:    operation.KindEnum,
						Summary: "filter by state",
						Enum: []operation.EnumValue{
							{Value: StateQuarantined},
							{Value: StateActive},
							{Value: StateDisabled},
							{Value: StateRejected},
							{Value: StateConflict},
						},
					},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "name", "state", "digest", "origin"),
			},
			{
				ID:          operationReject,
				Summary:     "Reject a quarantined skill",
				Description: "Marks a quarantined skill package as rejected so it cannot be activated.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       needs,
				Params: []operation.Param{
					skillIDParam(),
					{Name: "reason", Kind: operation.KindString, Summary: "rejection reason", MaxLength: maxSkillReasonText},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "state", "reason"),
			},
			{
				ID:              operationReview,
				Summary:         "Show the review bundle for a quarantined skill",
				Description:     "Shows the review bundle for a quarantined skill package, including manifest metadata, requested capabilities, scripts, files, links, and validation findings. Bundle fields come from unreviewed skill files.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Needs:           needs,
				Params:          []operation.Param{skillIDParam()},
				Output: fieldsOutput(
					operation.OutputRecord,
					"id", "name", "state", "origin", "digest", "digest_changed",
					"description", "compatibility", "requested", "allowed_tools",
					"granted", "scripts", "script_details", "files", "links", "findings",
					"authored_taint_source",
				),
			},
			{
				ID:              operationShow,
				Summary:         "Show one skill package",
				Description:     "Shows metadata, capability grants, review timestamp, taint provenance, and validation findings for a registered skill package. Description and compatibility come from the skill manifest.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Needs:           needs,
				Params:          []operation.Param{skillIDParam()},
				Output: fieldsOutput(
					operation.OutputRecord,
					"id", "name", "state", "digest", "origin", "description",
					"compatibility", "requested", "granted", "reviewed_at",
					"accepted_taint_source", "findings",
				),
			},
			{
				ID:          operationValidate,
				Summary:     "Validate one skill package directory",
				Description: "Validates a skill package directory without registering it and reports its content digest and any validation findings.",
				Texts: []operation.SurfaceText{
					{Surface: operation.SurfaceCLI, Text: "Validates a skill package directory on this host without registering it and reports its content digest and any validation findings."},
					{Surface: operation.SurfaceAgent, Text: "Validates a skill package directory inside the workspace without registering it and reports its content digest and any validation findings."},
				},
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskRead,
				Commit:        operation.CommitNone,
				Surfaces:      []operation.Surface{operation.SurfaceCLI, operation.SurfaceAgent},
				SurfaceReason: "skill package directories are opened from the host CLI or agent workspace, not from chat",
				Needs:         needs,
				Params: []operation.Param{
					{
						Name:     "path",
						Kind:     operation.KindPath,
						Position: 1,
						Required: true,
						Summary:  "skill package directory",
						Texts: []operation.SurfaceText{
							{Surface: operation.SurfaceCLI, Text: "skill package directory path on this host"},
							{Surface: operation.SurfaceAgent, Text: "skill package directory path inside the workspace"},
						},
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "valid", "digest", "findings"),
			},
		},
	}
}
