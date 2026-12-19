package delegation

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	OperationGrantsList    = "delegation.grants-list"
	OperationGrantIssue    = "delegation.grant-issue"
	OperationRevoke        = "delegation.revoke"
	OperationReceiptsList  = "delegation.receipts-list"
	OperationReceiptVerify = "delegation.receipt-verify"

	maxDelegationIDBytes = 128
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
			Summary: "Manage delegated agent grants, ephemeral tokens, and signed action receipts",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          OperationGrantsList,
				Summary:     "List delegated capability grants",
				Description: "Lists active or historical delegated capability grants issued for the owner.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:    "include_revoked",
						Kind:    operation.KindBoolean,
						Summary: "include revoked grants in the listing",
					},
					{
						Name:    "limit",
						Kind:    operation.KindInteger,
						Minimum: new(int64(1)),
						Maximum: new(int64(500)),
						Summary: "maximum number of grants to return",
					},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "actor_id", "audience", "scopes", "depth", "tainted", "expires_at", "revoked_at"),
			},
			{
				ID:            OperationGrantIssue,
				Summary:       "Issue a scoped delegated capability grant",
				Description:   "Issues a short-lived, audience-attenuated delegated capability grant with optional parent attenuation and monotonic taint inheritance.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{
						Name:      "actor_id",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: 1,
						MaxLength: maxDelegationIDBytes,
						Summary:   "target actor receiving the delegated grant",
					},
					{
						Name:      "audience",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: 1,
						MaxLength: 256,
						Summary:   "single target audience URI for the grant",
					},
					{
						Name:     "scopes",
						Kind:     operation.KindStrings,
						Required: true,
						Summary:  "attenuated capability scopes granted",
					},
					{
						Name:      "task_id",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: 1,
						MaxLength: maxDelegationIDBytes,
						Summary:   "task identifier binding this delegation",
					},
					{
						Name:      "parent_grant_id",
						Kind:      operation.KindString,
						MaxLength: maxDelegationIDBytes,
						Summary:   "optional parent grant id to attenuate from",
					},
					{
						Name:    "ttl",
						Kind:    operation.KindDuration,
						Summary: "grant lifetime (defaults to delegation.default_token_ttl)",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "actor_id", "audience", "scopes", "task_id", "depth", "tainted", "expires_at"),
			},
			{
				ID:             OperationRevoke,
				Summary:        "Revoke a delegated grant and its descendant subtree",
				Description:    "Atomically revokes a delegated grant, all descendant child grants, and all issued capability tokens, cancelling active proxy requests and triggering best-effort RFC 7009 revocation.",
				Exposure:       operation.ExposureOwner,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitTransactional,
				ReachesNetwork: true,
				Params: []operation.Param{
					{
						Name:      "grant_id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxDelegationIDBytes,
						Summary:   "delegation grant identifier to revoke",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "grant_id", "revoked_grant_ids", "revoked_tokens", "revoked_at"),
			},
			{
				ID:          OperationReceiptsList,
				Summary:     "List signed action receipts",
				Description: "Lists canonical signed action receipts recorded for settled delegated or external actions.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:      "grant_id",
						Kind:      operation.KindString,
						MaxLength: maxDelegationIDBytes,
						Summary:   "optional grant id filter",
					},
					{
						Name:    "limit",
						Kind:    operation.KindInteger,
						Minimum: new(int64(1)),
						Maximum: new(int64(500)),
						Summary: "maximum number of receipts to return",
					},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "effect_intent_id", "grant_id", "outcome", "sig_alg", "signer_key_id", "settled_at"),
			},
			{
				ID:          OperationReceiptVerify,
				Summary:     "Verify a signed action receipt offline",
				Description: "Verifies the RFC 8785 canonical signature of an action receipt against a key-ring bundle or the active store key ring.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:      "receipt_id",
						Kind:      operation.KindString,
						MaxLength: maxDelegationIDBytes,
						Summary:   "stored action receipt id or effect intent id to verify",
					},
					{
						Name:    "receipt_json",
						Kind:    operation.KindJSON,
						Schema:  json.RawMessage(`{"type":"object"}`),
						Summary: "optional self-contained action receipt JSON for offline verification",
					},
					{
						Name:    "key_ring_json",
						Kind:    operation.KindJSON,
						Schema:  json.RawMessage(`{"type":"object"}`),
						Summary: "optional self-contained key-ring bundle JSON mapping signer_key_id to key epoch",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "valid", "receipt_id", "effect_intent_id", "sig_alg", "signer_key_id"),
			},
		},
	}
}
