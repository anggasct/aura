package constitution

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "constitution"

	operationShow            = "constitution.show"
	operationSet             = "constitution.set"
	operationHalt            = "constitution.halt"
	operationResume          = "constitution.resume"
	operationTrustStatus     = "constitution.trust-status"
	operationTrustPromote    = "constitution.trust-promote"
	operationEstateConfigure = "constitution.estate-configure"
	operationEstateCheckin   = "constitution.estate-checkin"
	operationEstateRecover   = "constitution.estate-recover"
)

func recordOutput(names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: operation.OutputRecord, Fields: fields}
}

func tableOutput(names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: operation.OutputTable, Fields: fields}
}

func Catalog() operation.Catalog {
	minK := int64(2)
	maxN := int64(10)
	minDeadMan := int64(0)
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Owner constitution and estate",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationShow,
				Summary:     "Show the active signed Owner Constitution and halt status",
				Description: "Verifies the hash-chained Owner Constitution and trust anchor, returning the active document, version, signer metadata, and halt status.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: recordOutput(
					"owner_id",
					"version",
					"document_sha256",
					"sig_alg",
					"signer_key_id",
					"halted",
					"halt_event_id",
					"challenge_nonce",
					"document",
					"estate",
					"created_at",
				),
			},
			{
				ID:            operationSet,
				Summary:       "Sign and append a new Owner Constitution version",
				Description:   "Canonicalizes, hash-chains, signs (or verifies an explicit owner signature on), and persists a new constitution.v1 version while updating the out-of-DB 0600 trust anchor.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "document", Kind: operation.KindJSON, Required: true, Schema: json.RawMessage(`{"type":"object"}`), Summary: "constitution.v1 JSON document"},
					{Name: "sig_alg", Kind: operation.KindString, Summary: "signature algorithm (ed25519, ecdsa_p256, ml_dsa_65)"},
					{Name: "signer_key_id", Kind: operation.KindString, Summary: "owner signing key id"},
					{Name: "signature_b64", Kind: operation.KindString, Summary: "optional external owner signature over canonical payload"},
					{Name: "immediate", Kind: operation.KindBoolean, Default: json.RawMessage(`false`), Surfaces: []operation.Surface{operation.SurfaceCLI}, Summary: "apply a loosening change immediately on the local host terminal CLI without waiting 24 hours"},
				},
				Output: recordOutput(
					"owner_id",
					"version",
					"prev_version_sha256",
					"document_sha256",
					"sig_alg",
					"signer_key_id",
					"created_at",
					"status",
					"pending_change_id",
					"effective_at",
				),
			},
			{
				ID:          operationHalt,
				Summary:     "Activate emergency kill-switch halt and cancel in-flight runs",
				Description: "Appends an immutable halt event to the halt ledger, updates the 0600 trust anchor, blocks tool/schedule/proactive/delegation/ambient execution, and cancels in-flight durable runs, exec jobs, and child runs.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "reason", Kind: operation.KindString, Summary: "audit reason for activating halt"},
				},
				Output: recordOutput(
					"event_id",
					"seq",
					"event_kind",
					"challenge_nonce",
					"reason",
					"durable_runs_cancelled",
					"exec_jobs_cancelled",
					"child_runs_cancelled",
					"created_at",
				),
			},
			{
				ID:            operationResume,
				Summary:       "Resume operations after verifying an owner biometric signature",
				Description:   "Verifies an owner biometric signature over (owner_id, halt_event_id, challenge_nonce), appends an immutable resume event, and updates the 0600 trust anchor.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "halt_event_id", Kind: operation.KindString, Required: true, Summary: "active halt event id"},
					{Name: "challenge_nonce", Kind: operation.KindString, Required: true, Summary: "challenge nonce from the active halt event"},
					{Name: "sig_alg", Kind: operation.KindString, Summary: "signature algorithm"},
					{Name: "signer_key_id", Kind: operation.KindString, Summary: "owner signer key id"},
					{Name: "signature_b64", Kind: operation.KindString, Summary: "base64 owner signature over resume challenge"},
					{Name: "reason", Kind: operation.KindString, Summary: "optional audit reason"},
				},
				Output: recordOutput(
					"event_id",
					"seq",
					"event_kind",
					"halt_event_id",
					"signer_key_id",
					"sig_alg",
					"created_at",
				),
			},
			{
				ID:          operationTrustStatus,
				Summary:     "List graduated trust ladder levels and signature verification status",
				Description: "Returns per-operation-class trust ladder state (L0-L2), clean run counts, violation counts, and fail-closed signature verification status.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: tableOutput(
					"operation_class",
					"stored_level",
					"effective_level",
					"constitution_version",
					"clean_runs",
					"violation_count",
					"promoted_at",
					"signature_valid",
				),
			},
			{
				ID:            operationTrustPromote,
				Summary:       "Promote an operation class on the graduated trust ladder",
				Description:   "Promotes an eligible operation class to L1 or L2 after verifying clean-run thresholds, zero violations, replay benchmark pass, and an owner cryptographic signature bound to the active constitution version.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "operation_class", Kind: operation.KindString, Required: true, Summary: "operation class to promote"},
					{
						Name:     "target_level",
						Kind:     operation.KindEnum,
						Required: true,
						Summary:  "target trust level",
						Enum: []operation.EnumValue{
							{Value: TrustLevelL1},
							{Value: TrustLevelL2},
						},
					},
					{Name: "replay_passed", Kind: operation.KindBoolean, Required: true, Summary: "whether the replay benchmark passed"},
					{Name: "sig_alg", Kind: operation.KindString, Summary: "signature algorithm"},
					{Name: "signer_key_id", Kind: operation.KindString, Summary: "owner signer key id"},
					{Name: "signature_b64", Kind: operation.KindString, Summary: "owner signature bound to active constitution version"},
					{Name: "promoted_at", Kind: operation.KindString, Summary: "RFC3339 timestamp included in the signed promotion payload"},
				},
				Output: recordOutput(
					"owner_id",
					"operation_class",
					"level",
					"constitution_version",
					"clean_runs",
					"promoted_at",
					"sig_alg",
					"signer_key_id",
				),
			},
			{
				ID:            operationEstateConfigure,
				Summary:       "Configure signed digital estate policy and generate Shamir shares",
				Description:   "Creates a signed estate policy bound to the active constitution, wraps only preserve_circles DEKs under a fresh estate_preserve_kek, and splits it into authenticated aura-share.v1 Shamir GF(256) envelopes.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "threshold_k", Kind: operation.KindInteger, Required: true, Minimum: &minK, Maximum: &maxN, Summary: "quorum threshold k (2..n)"},
					{Name: "total_n", Kind: operation.KindInteger, Required: true, Minimum: &minK, Maximum: &maxN, Summary: "total number of trustee shares n (k..10)"},
					{Name: "dead_man_window_days", Kind: operation.KindInteger, Minimum: &minDeadMan, Summary: "inactivity window in days (0 disables, or >= 14)"},
					{Name: "preserve_circles", Kind: operation.KindStrings, Summary: "circles to preserve and wrap under estate_preserve_kek"},
					{Name: "shred_circles", Kind: operation.KindStrings, Summary: "circles to destroy on verified estate recovery"},
					{
						Name:    "post_mortem_simulation",
						Kind:    operation.KindEnum,
						Summary: "post-mortem persona simulation policy",
						Enum: []operation.EnumValue{
							{Value: PostMortemForbid},
							{Value: PostMortemArchiveOnly},
						},
					},
					{Name: "sig_alg", Kind: operation.KindString, Summary: "signature algorithm"},
					{Name: "signer_key_id", Kind: operation.KindString, Summary: "owner signer key id"},
					{Name: "signature_b64", Kind: operation.KindString, Summary: "optional external owner signature over canonical estate policy"},
				},
				Output: recordOutput(
					"owner_id",
					"constitution_version",
					"threshold_k",
					"total_n",
					"dead_man_window_days",
					"preserve_circles",
					"shred_circles",
					"post_mortem_simulation",
					"policy_sha256",
					"key_check_tag_b64",
					"shares",
				),
			},
			{
				ID:            operationEstateCheckin,
				Summary:       "Confirm owner check-in and reset estate dead-man challenge",
				Description:   "Verifies owner check-in against any active estate challenge nonce while in idle or challenge_pending state, resets dead_man_state to idle, and updates last_checkin_at.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "challenge_nonce", Kind: operation.KindString, Summary: "active dead-man challenge nonce when dead_man_state is challenge_pending"},
				},
				Output: recordOutput(
					"owner_id",
					"dead_man_state",
					"last_checkin_at",
					"next_checkin_due_at",
				),
			},
			{
				ID:            operationEstateRecover,
				Summary:       "Execute k-of-n trustee estate recovery, export preserved circles, and shred private circles",
				Description:   "Verifies k authenticated aura-share.v1 envelopes against the signed estate policy and AES-256-GCM key_check_tag_b64 before exporting preserve_circles, destroying shred_circles DEKs and tombstoning resources, and halting the agent.",
				Exposure:      operation.ExposureHost,
				Risk:          operation.RiskDestructive,
				Commit:        operation.CommitExternal,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "shares", Kind: operation.KindJSON, Required: true, Schema: json.RawMessage(`{"type":"array","items":{"type":"object"}}`), Summary: "JSON array of k aura-share.v1 share envelopes"},
					{Name: "export_path", Kind: operation.KindString, Summary: "optional destination path for preserve_circles archive export"},
				},
				Output: recordOutput(
					"owner_id",
					"policy_sha256",
					"post_mortem_simulation",
					"preserved_circles",
					"shredded_circles",
					"tombstoned_resources",
					"export_output",
					"halt_event_id",
					"dead_man_state",
				),
			},
		},
	}
}

func LimitsCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    LimitsGroupName,
			Summary: "Translate and inspect signed owner limits",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          OperationLimitsUnderstand,
				Summary:     "Translate a plain-language limit into a structured checkable clause",
				Description: "Parses an owner-written safety rule into one of the five mechanically checkable limit kinds and returns a deterministic confirmation sentence without modifying limits.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "text", Kind: operation.KindString, Required: true, Position: 1, Rest: true, MinLength: 1, MaxLength: maxUnderstandInputBytes, Summary: "plain-language limit sentence"},
					{Name: "timezone", Kind: operation.KindString, MaxLength: 64, Summary: "optional IANA timezone for quiet hours"},
					{Name: "currency", Kind: operation.KindString, MaxLength: 8, Summary: "optional ISO-4217 currency code for spend limits"},
				},
				Output: recordOutput(
					"checkable",
					"kind",
					"sentence",
					"change_kind",
					"timelock_hours",
					"proposed_document",
					"reason",
					"suggested_instruction",
				),
			},
		},
	}
}
