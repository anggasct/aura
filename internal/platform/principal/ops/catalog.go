package principalops

import (
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	APIKeyGroupName    = "apikey"
	GrantsGroupName    = "grants"
	OwnerGroupName     = "owner"
	PairingGroupName   = "pairing"
	PrincipalGroupName = "principal"

	operationAPIKeyCreate    = "apikey.create"
	operationAPIKeyList      = "apikey.list"
	operationAPIKeyRevoke    = "apikey.revoke"
	operationGrantsList      = "grants.list"
	operationGrantsRevoke    = "grants.revoke"
	operationOwnerRekey      = "owner.rekey"
	operationOwnerWhoami     = "owner.whoami"
	operationPairingApprove  = "pairing.approve"
	operationPairingClear    = "pairing.clear-pending"
	operationPairingDeny     = "pairing.deny"
	operationPairingList     = "pairing.list"
	operationPairingRevoke   = "pairing.revoke"
	operationPrincipalForget = "principal.forget"
	operationPrincipalList   = "principal.list"
	operationPrincipalShow   = "principal.show"

	maxIDBytes = 128
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func pairingChannelParam() operation.Param {
	return operation.Param{
		Name:     "channel",
		Kind:     operation.KindEnum,
		Required: true,
		Position: 1,
		Summary:  "messenger channel",
		Enum: []operation.EnumValue{
			{Value: principal.ChannelDiscord},
			{Value: principal.ChannelTelegram},
		},
	}
}

func Catalogs() []operation.Catalog {
	return []operation.Catalog{
		APIKeyCatalog(),
		GrantsCatalog(),
		OwnerCatalog(),
		PairingCatalog(),
		PrincipalCatalog(),
	}
}

func APIKeyCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    APIKeyGroupName,
			Summary: "Manage API keys for the HTTP chat channel",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationAPIKeyCreate,
				Summary:     "Create an API key and print it once",
				Description: "Issues a new HTTP chat API key bound to a persona and principal class, storing only its SHA-256 digest and printing the plaintext key once.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskTrustGrant,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "persona",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: 1,
						MaxLength: maxIDBytes,
						Summary:   "persona the key talks to",
					},
					{
						Name:     "class",
						Kind:     operation.KindEnum,
						Required: true,
						Summary:  "principal class of the key",
						Enum: []operation.EnumValue{
							{Value: string(principal.ClassTrusted)},
							{Value: string(principal.ClassPublic)},
							{Value: string(principal.ClassOwner)},
						},
					},
					{
						Name:      "label",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: 1,
						MaxLength: principal.APIKeyLabelMaxLength,
						Summary:   "operator note that identifies the key",
					},
					{
						Name:    "confirm_owner",
						Kind:    operation.KindBoolean,
						Summary: "acknowledge that an owner key bypasses guest gates",
					},
					{
						Name:    "scopes",
						Kind:    operation.KindStrings,
						Summary: "optional access scopes granted to this key",
					},
					{
						Name:    "max_rpm",
						Kind:    operation.KindInteger,
						Minimum: new(int64(0)),
						Summary: "optional per-key requests per minute cap",
					},
					{
						Name:      "daily_budget_usd",
						Kind:      operation.KindString,
						MaxLength: 32,
						Summary:   "optional per-key daily budget in USD",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "key", Secret: true},
						{Name: "persona"},
						{Name: "class"},
						{Name: "label"},
						{Name: "scopes"},
						{Name: "max_rpm"},
						{Name: "daily_budget_micros"},
						{Name: "note"},
					},
				},
			},
			{
				ID:          operationAPIKeyList,
				Summary:     "List API keys without their secrets",
				Description: "Lists all HTTP chat API keys with their persona, class, label, creation time, and revocation time.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      fieldsOutput(operation.OutputTable, "id", "persona", "class", "label", "scopes", "max_rpm", "daily_budget_micros", "created", "revoked"),
			},
			{
				ID:          operationAPIKeyRevoke,
				Summary:     "Revoke an API key",
				Description: "Revokes one HTTP chat API key idempotently by id.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "key_id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxIDBytes,
						Summary:   "api key id",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "revoked", "already_revoked"),
			},
		},
	}
}

func GrantsCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GrantsGroupName,
			Summary: "Inspect and revoke owner standing grants",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationGrantsList,
				Summary:     "List active standing grants",
				Description: "Lists unexpired, unrevoked standing grants, optionally filtered by principal id.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:      "principal",
						Kind:      operation.KindString,
						MaxLength: maxIDBytes,
						Summary:   "only grants for this principal id",
					},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "principal", "persona", "tool", "expires"),
			},
			{
				ID:          operationGrantsRevoke,
				Summary:     "End a standing grant immediately",
				Description: "Revokes one active standing grant by id and records an owner audit action.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxIDBytes,
						Summary:   "standing grant id",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "revoked"),
			},
		},
	}
}

func OwnerCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    OwnerGroupName,
			Summary: "Inspect the owner principal and migrate owner keys",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:           operationOwnerRekey,
				Summary:      "Move historical owner rows to canonical principal ids",
				Description:  "Previews or applies migrating historical owner session, memory, and profile rows to the canonical owner principal id.",
				Exposure:     operation.ExposureHost,
				Risk:         operation.RiskDestructive,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewUntilApply,
				Output:       fieldsOutput(operation.OutputRecord, "sessions", "memory_documents", "profile_facts", "profile_fact_conflicts"),
			},
			{
				ID:          operationOwnerWhoami,
				Summary:     "Show the canonical owner id and mapped channel identities",
				Description: "Reports the canonical owner principal id and counts of configured channel identities mapped to it.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      fieldsOutput(operation.OutputRecord, "owner", "terminal", "identities"),
			},
		},
	}
}

func PairingCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    PairingGroupName,
			Summary: "Approve and manage DM pairing requests",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationPairingApprove,
				Summary:     "Grant trusted access to a pending pairing request",
				Description: "Approves a pending DM pairing request by opaque request id or by channel and pairing code, granting trusted access to that sender and answering their first message when present.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskTrustGrant,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:     "channel",
						Kind:     operation.KindEnum,
						Position: 1,
						Summary:  "messenger channel (required with code)",
						Enum: []operation.EnumValue{
							{Value: principal.ChannelDiscord},
							{Value: principal.ChannelTelegram},
						},
					},
					{
						Name:      "code",
						Kind:      operation.KindString,
						Position:  2,
						MinLength: 1,
						MaxLength: 64,
						Summary:   "pending pairing code",
					},
					{
						Name:      "id",
						Kind:      operation.KindString,
						MinLength: 1,
						MaxLength: maxIDBytes,
						Summary:   "opaque pending pairing request id",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "principal", "account", "channel", "bot"),
			},
			{
				ID:          operationPairingClear,
				Summary:     "Drop every pending pairing request",
				Description: "Deletes all pending DM pairing requests, or only the pending requests for one principal when principal is provided.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "principal",
						Kind:      operation.KindString,
						MaxLength: maxIDBytes,
						Summary:   "optional principal id to clear",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "cleared"),
			},
			{
				ID:          operationPairingDeny,
				Summary:     "Deny a pending pairing request by id",
				Description: "Deletes one pending DM pairing request by opaque request id, and optionally blocks the requester from messaging the bot again.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxIDBytes,
						Summary:   "opaque pending pairing request id",
					},
					{
						Name:    "block",
						Kind:    operation.KindBoolean,
						Summary: "also block this person from the bot",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "principal", "account", "bot", "blocked"),
			},
			{
				ID:              operationPairingList,
				Summary:         "List pending pairing requests",
				Description:     "Lists all unexpired pending DM pairing requests.",
				Exposure:        operation.ExposureOwner,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Output:          fieldsOutput(operation.OutputTable, "account", "principal", "expires", "id", "bot", "display_name", "username", "first_message"),
			},
			{
				ID:          operationPairingRevoke,
				Summary:     "Revoke a principal's paired trusted access",
				Description: "Revokes all paired trusted access grants for a principal on Discord or Telegram.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					pairingChannelParam(),
					{
						Name:      "principal",
						Kind:      operation.KindString,
						Required:  true,
						Position:  2,
						MinLength: 1,
						MaxLength: maxIDBytes,
						Summary:   "channel user id or namespaced principal id",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "principal", "accounts"),
			},
		},
	}
}

func PrincipalCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    PrincipalGroupName,
			Summary: "Inspect and erase people who talk to your personas",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:           operationPrincipalForget,
				Summary:      "Erase a trusted or public principal's data",
				Description:  "Previews or erases a trusted or public principal's sessions, memory, grants, pairing rows, and workflow runs.",
				Exposure:     operation.ExposureOwner,
				Risk:         operation.RiskDestructive,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewUntilApply,
				Needs:        []string{"workflows"},
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxIDBytes,
						Summary:   "namespaced principal id such as discord:<user id>",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "principal", "cancelled_runs", "lines"),
			},
			{
				ID:          operationPrincipalList,
				Summary:     "List trusted and public principals",
				Description: "Lists trusted and public principals with their access sources, session counts, and last activity.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:    "class",
						Kind:    operation.KindEnum,
						Summary: "filter by trusted or public class",
						Enum: []operation.EnumValue{
							{Value: string(principal.ClassTrusted)},
							{Value: string(principal.ClassPublic)},
						},
					},
				},
				Output: fieldsOutput(operation.OutputTable, "principal", "class", "access", "sessions", "last_active"),
			},
			{
				ID:          operationPrincipalShow,
				Summary:     "Show one principal's access and activity",
				Description: "Shows one trusted or public principal's class, access sources, standing grants, pending pairings, sessions, and last activity.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxIDBytes,
						Summary:   "namespaced principal id",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "principal", "class", "access", "standing_grants", "pending_pairing", "sessions", "last_active"),
			},
		},
	}
}
