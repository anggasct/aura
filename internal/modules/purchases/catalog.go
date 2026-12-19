package purchases

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	GroupName = "purchases"

	OperationPrepare       = "purchases.prepare"
	OperationCheckout      = "purchases.checkout"
	OperationList          = "purchases.list"
	OperationShow          = "purchases.show"
	OperationReconcile     = "purchases.reconcile"
	OperationPolicyShow    = "purchases.policy.show"
	OperationPolicySet     = "purchases.policy.set"
	OperationDisputeDraft  = "purchases.dispute.draft"
	OperationDisputeSubmit = "purchases.dispute.submit"
)

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Prepare, approve, execute, and reconcile owner-approved purchases with single-use virtual cards",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:       OperationPrepare,
				Summary:  "Validate and freeze an immutable purchase order snapshot awaiting owner biometric approval",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "merchant_name", Kind: operation.KindString, Summary: "merchant display name", Required: true, MinLength: 1, MaxLength: 160},
					{Name: "merchant_domain", Kind: operation.KindString, Summary: "merchant HTTPS domain", Required: true, MinLength: 1, MaxLength: 255},
					{Name: "merchant_mcc", Kind: operation.KindString, Summary: "optional 4-digit merchant category code", MaxLength: 8},
					{Name: "checkout_url", Kind: operation.KindString, Summary: "checkout HTTPS URL when no connector exists", MaxLength: 2048},
					{Name: "currency", Kind: operation.KindString, Summary: "3-letter ISO-4217 currency code", Required: true, MinLength: 3, MaxLength: 3},
					{Name: "subtotal_minor", Kind: operation.KindInteger, Summary: "subtotal in minor units", Required: true},
					{Name: "shipping_minor", Kind: operation.KindInteger, Summary: "shipping cost in minor units"},
					{Name: "tax_minor", Kind: operation.KindInteger, Summary: "tax amount in minor units"},
					{Name: "fees_minor", Kind: operation.KindInteger, Summary: "additional fees in minor units"},
					{Name: "total_minor", Kind: operation.KindInteger, Summary: "total amount in minor units", Required: true},
					{Name: "tolerance_bps", Kind: operation.KindInteger, Summary: "optional cap tolerance in basis points (0..500)"},
					{Name: "line_items", Kind: operation.KindJSON, Summary: "JSON array of order line items", Required: true, Schema: json.RawMessage(`{"type":"array"}`)},
					{Name: "shipping_address_summary", Kind: operation.KindString, Summary: "human-readable delivery destination summary", MaxLength: 512},
					{Name: "estimated_delivery", Kind: operation.KindString, Summary: "estimated delivery window", MaxLength: 128},
					{Name: "return_policy_summary", Kind: operation.KindString, Summary: "merchant return policy summary", MaxLength: 512},
					{Name: "goal_id", Kind: operation.KindString, Summary: "optional associated goal id", MaxLength: 64},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
						{Name: "order_digest"},
						{Name: "merchant_name"},
						{Name: "merchant_domain"},
						{Name: "currency"},
						{Name: "total_minor"},
						{Name: "max_charge_minor"},
						{Name: "checkout_mode"},
						{Name: "expires_at"},
					},
				},
			},
			{
				ID:              OperationCheckout,
				Summary:         "Execute a prepared purchase after biometric owner approval using a single-use virtual card",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				ActionCategory:  tools.ActionCategoryPurchase,
				Commit:          operation.CommitExternal,
				FreshApproval:   true,
				Preview:         true,
				Confirmation:    operation.ConfirmPreviewUntilApply,
				Sink:            true,
				ReachesNetwork:  true,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "order_id", Kind: operation.KindString, Summary: "prepared order id", Required: true, Position: 1, MinLength: 1, MaxLength: 64},
					{Name: "order_digest", Kind: operation.KindString, Summary: "immutable 64-hex SHA-256 order digest", Required: true, Position: 2, MinLength: 64, MaxLength: 64},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "order"},
						{Name: "virtual_card"},
						{Name: "receipt"},
						{Name: "action_receipt_id"},
					},
				},
			},
			{
				ID:       OperationList,
				Summary:  "List owner purchase orders with optional status, delivery, or goal filters",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "status", Kind: operation.KindString, Summary: "filter by order status", MaxLength: 32},
					{Name: "delivery_status", Kind: operation.KindString, Summary: "filter by delivery status", MaxLength: 32},
					{Name: "goal_id", Kind: operation.KindString, Summary: "filter by goal id", MaxLength: 64},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum orders to return"},
					{Name: "offset", Kind: operation.KindInteger, Summary: "pagination offset"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "status"},
						{Name: "merchant_name"},
						{Name: "currency"},
						{Name: "total_minor"},
						{Name: "delivery_status"},
						{Name: "created_at"},
					},
				},
			},
			{
				ID:       OperationShow,
				Summary:  "Show purchase order details, virtual card summary, receipt, and delivery status",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "order_id", Kind: operation.KindString, Summary: "order id", Required: true, Position: 1, MinLength: 1, MaxLength: 64},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "order"},
						{Name: "virtual_card"},
						{Name: "receipt"},
						{Name: "disputes"},
					},
				},
			},
			{
				ID:             OperationReconcile,
				Summary:        "Reconcile a pending purchase order against card issuer transactions",
				Exposure:       operation.ExposureOwner,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternalIdempotent,
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "order_id", Kind: operation.KindString, Summary: "order id to reconcile", Required: true, Position: 1, MinLength: 1, MaxLength: 64},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "order"},
						{Name: "settled_state"},
						{Name: "transactions"},
						{Name: "total_charged_minor"},
					},
				},
			},
			{
				ID:       OperationPolicyShow,
				Summary:  "Show owner spend limits, remaining daily/monthly capacity, and merchant/MCC blocklists",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "policy"},
						{Name: "usage"},
					},
				},
			},
			{
				ID:            OperationPolicySet,
				Summary:       "Update owner purchase spend limits, tolerance, allowed currencies, and blocklists",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				TaintedGrant:  "",
				Params: []operation.Param{
					{Name: "base_currency", Kind: operation.KindString, Summary: "base 3-letter ISO-4217 currency", MaxLength: 3},
					{Name: "per_purchase_limit_minor", Kind: operation.KindInteger, Summary: "per-purchase cap in minor units"},
					{Name: "daily_limit_minor", Kind: operation.KindInteger, Summary: "daily cap in minor units"},
					{Name: "monthly_limit_minor", Kind: operation.KindInteger, Summary: "monthly cap in minor units"},
					{Name: "default_tolerance_bps", Kind: operation.KindInteger, Summary: "default cap tolerance in basis points (0..500)"},
					{Name: "allowed_currencies", Kind: operation.KindStrings, Summary: "allowed 3-letter currency codes"},
					{Name: "blocked_merchants", Kind: operation.KindStrings, Summary: "blocked merchant domains"},
					{Name: "blocked_mccs", Kind: operation.KindStrings, Summary: "blocked merchant category codes"},
					{Name: "timezone", Kind: operation.KindString, Summary: "IANA timezone for daily/monthly spend windows", MaxLength: 64},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "base_currency"},
						{Name: "per_purchase_limit_minor"},
						{Name: "daily_limit_minor"},
						{Name: "monthly_limit_minor"},
						{Name: "timezone"},
					},
				},
			},
			{
				ID:       OperationDisputeDraft,
				Summary:  "Draft a return or dispute dossier referencing the order and signed receipt",
				Exposure: operation.ExposureAgent,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "order_id", Kind: operation.KindString, Summary: "order id", Required: true, Position: 1, MinLength: 1, MaxLength: 64},
					{Name: "kind", Kind: operation.KindEnum, Summary: "dispute category", Required: true, Enum: []operation.EnumValue{
						{Value: DisputeKindReturn},
						{Value: DisputeKindDoubleCharge},
						{Value: DisputeKindOvercharge},
						{Value: DisputeKindNotDelivered},
						{Value: DisputeKindDamaged},
						{Value: DisputeKindOther},
					}},
					{Name: "reason", Kind: operation.KindString, Summary: "concise reason for return or dispute", Required: true, MinLength: 1, MaxLength: 2000},
					{Name: "evidence", Kind: operation.KindJSON, Summary: "optional structured evidence object", Schema: json.RawMessage(`{"type":"object"}`)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "order_id"},
						{Name: "kind"},
						{Name: "status"},
					},
				},
			},
			{
				ID:              OperationDisputeSubmit,
				Summary:         "Submit a drafted return or dispute dossier after explicit owner approval",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternal,
				FreshApproval:   true,
				Preview:         true,
				Confirmation:    operation.ConfirmPreviewUntilApply,
				Sink:            true,
				ReachesNetwork:  true,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "dispute_id", Kind: operation.KindString, Summary: "drafted dispute id", Required: true, Position: 1, MinLength: 1, MaxLength: 64},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "order_id"},
						{Name: "status"},
						{Name: "external_case_ref"},
					},
				},
			},
		},
	}
}
