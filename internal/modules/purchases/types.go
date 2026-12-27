package purchases

import (
	"encoding/json"
	"time"
)

const (
	OrderStatusPrepared             = "prepared"
	OrderStatusAwaitingApproval     = "awaiting_approval"
	OrderStatusApproved             = "approved"
	OrderStatusAwaitingVerification = "awaiting_verification"
	OrderStatusReconciling          = "reconciling"
	OrderStatusPaid                 = "paid"
	OrderStatusAbortedMismatch      = "aborted_mismatch"
	OrderStatusDeclined             = "declined"
	OrderStatusFailed               = "failed"
	OrderStatusCancelled            = "cancelled"
	OrderStatusRefunded             = "refunded"

	CheckoutModeConnector = "connector"
	CheckoutModeBrowser   = "browser"

	DeliveryStatusPending        = "pending"
	DeliveryStatusShipped        = "shipped"
	DeliveryStatusOutForDelivery = "out_for_delivery"
	DeliveryStatusDelivered      = "delivered"
	DeliveryStatusException      = "exception"
	DeliveryStatusReturned       = "returned"

	DisputeStatusNone            = "none"
	DisputeStatusAnomalyDetected = "anomaly_detected"
	DisputeStatusDraft           = "draft"
	DisputeStatusSubmitted       = "submitted"
	DisputeStatusResolved        = "resolved"

	AnomalySeverityNone    = ""
	AnomalySeverityWarning = "warning"
	AnomalySeverityUrgent  = "urgent"

	CardStatusActive  = "active"
	CardStatusUsed    = "used"
	CardStatusClosed  = "closed"
	CardStatusExpired = "expired"
	CardStatusFailed  = "failed"

	LedgerStateReserved = "reserved"
	LedgerStateSettled  = "settled"
	LedgerStateReleased = "released"
	LedgerStateRefunded = "refunded"

	DisputeKindReturn       = "return"
	DisputeKindDoubleCharge = "double_charge"
	DisputeKindOvercharge   = "overcharge"
	DisputeKindNotDelivered = "not_delivered"
	DisputeKindDamaged      = "damaged"
	DisputeKindOther        = "other"

	DisputeRecordDraft     = "draft"
	DisputeRecordSubmitted = "submitted"
	DisputeRecordResolved  = "resolved"
	DisputeRecordCancelled = "cancelled"

	TxStatusAuthorized = "authorized"
	TxStatusCaptured   = "captured"
	TxStatusSettled    = "settled"
	TxStatusDeclined   = "declined"
	TxStatusReversed   = "reversed"
	TxStatusRefunded   = "refunded"
)

type LineItem struct {
	Name           string `json:"name"`
	SKU            string `json:"sku,omitempty"`
	Quantity       int    `json:"quantity"`
	UnitPriceMinor int64  `json:"unit_price_minor"`
	TotalMinor     int64  `json:"total_minor"`
}

type Policy struct {
	OwnerID               string    `json:"owner_id"`
	BaseCurrency          string    `json:"base_currency"`
	PerPurchaseLimitMinor int64     `json:"per_purchase_limit_minor"`
	DailyLimitMinor       int64     `json:"daily_limit_minor"`
	MonthlyLimitMinor     int64     `json:"monthly_limit_minor"`
	DefaultToleranceBps   int       `json:"default_tolerance_bps"`
	AllowedCurrencies     []string  `json:"allowed_currencies"`
	BlockedMerchants      []string  `json:"blocked_merchants"`
	BlockedMCCs           []string  `json:"blocked_mccs"`
	Timezone              string    `json:"timezone"`
	UpdatedAt             time.Time `json:"updated_at"`
}

type SpendUsage struct {
	Currency              string `json:"currency"`
	Timezone              string `json:"timezone"`
	PerPurchaseLimitMinor int64  `json:"per_purchase_limit_minor"`
	DailyLimitMinor       int64  `json:"daily_limit_minor"`
	DailyUsedMinor        int64  `json:"daily_used_minor"`
	DailyRemainingMinor   int64  `json:"daily_remaining_minor"`
	MonthlyLimitMinor     int64  `json:"monthly_limit_minor"`
	MonthlyUsedMinor      int64  `json:"monthly_used_minor"`
	MonthlyRemainingMinor int64  `json:"monthly_remaining_minor"`
}

type ConstitutionCeiling struct {
	Active          bool   `json:"active"`
	Currency        string `json:"currency,omitempty"`
	MaxTxMinor      int64  `json:"max_tx_minor,omitempty"`
	MaxDailyMinor   int64  `json:"max_daily_minor,omitempty"`
	MaxMonthlyMinor int64  `json:"max_monthly_minor,omitempty"`
}

type PolicyWithUsage struct {
	Policy  Policy               `json:"policy"`
	Usage   SpendUsage           `json:"usage"`
	Ceiling *ConstitutionCeiling `json:"constitution_ceiling,omitempty"`
}

type Order struct {
	ID                     string     `json:"id"`
	OwnerID                string     `json:"owner_id"`
	SessionID              string     `json:"session_id,omitempty"`
	GoalID                 string     `json:"goal_id,omitempty"`
	Status                 string     `json:"status"`
	MerchantName           string     `json:"merchant_name"`
	MerchantDomain         string     `json:"merchant_domain"`
	MerchantMCC            string     `json:"merchant_mcc,omitempty"`
	CheckoutMode           string     `json:"checkout_mode"`
	CheckoutURL            string     `json:"checkout_url,omitempty"`
	ConnectorID            string     `json:"connector_id,omitempty"`
	Currency               string     `json:"currency"`
	SubtotalMinor          int64      `json:"subtotal_minor"`
	ShippingMinor          int64      `json:"shipping_minor"`
	TaxMinor               int64      `json:"tax_minor"`
	FeesMinor              int64      `json:"fees_minor"`
	TotalMinor             int64      `json:"total_minor"`
	ToleranceBps           int        `json:"tolerance_bps"`
	MaxChargeMinor         int64      `json:"max_charge_minor"`
	LineItems              []LineItem `json:"line_items"`
	ShippingAddressSummary string     `json:"shipping_address_summary,omitempty"`
	ShippingAddressHash    string     `json:"shipping_address_hash,omitempty"`
	EstimatedDelivery      string     `json:"estimated_delivery,omitempty"`
	ReturnPolicySummary    string     `json:"return_policy_summary,omitempty"`
	OrderDigest            string     `json:"order_digest"`
	Tainted                bool       `json:"tainted"`
	TaintSource            string     `json:"taint_source,omitempty"`
	ApprovalTokenID        string     `json:"approval_token_id,omitempty"`
	EffectIntentID         string     `json:"effect_intent_id,omitempty"`
	MerchantOrderRef       string     `json:"merchant_order_ref,omitempty"`
	DeliveryStatus         string     `json:"delivery_status"`
	TrackingNumber         string     `json:"tracking_number,omitempty"`
	TrackingCarrier        string     `json:"tracking_carrier,omitempty"`
	DisputeStatus          string     `json:"dispute_status"`
	AnomalySeverity        string     `json:"anomaly_severity,omitempty"`
	AnomalyCheckedAt       string     `json:"anomaly_checked_at,omitempty"`
	AnomalyAckAt           string     `json:"anomaly_ack_at,omitempty"`
	FailureCode            string     `json:"failure_code,omitempty"`
	ExpiresAt              time.Time  `json:"expires_at"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
}

type VirtualCard struct {
	ID             string    `json:"id"`
	OrderID        string    `json:"order_id"`
	Provider       string    `json:"provider"`
	ExternalCardID string    `json:"external_card_id"`
	Brand          string    `json:"brand"`
	Last4          string    `json:"last4"`
	ExpMonth       int       `json:"exp_month"`
	ExpYear        int       `json:"exp_year"`
	Currency       string    `json:"currency"`
	MaxChargeMinor int64     `json:"max_charge_minor"`
	Status         string    `json:"status"`
	CloseReason    string    `json:"close_reason,omitempty"`
	ExpiresAt      time.Time `json:"expires_at"`
	ClosedAt       time.Time `json:"closed_at,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

type SpendLedgerEntry struct {
	ID            string    `json:"id"`
	OwnerID       string    `json:"owner_id"`
	OrderID       string    `json:"order_id"`
	Currency      string    `json:"currency"`
	ReservedMinor int64     `json:"reserved_minor"`
	SettledMinor  int64     `json:"settled_minor"`
	State         string    `json:"state"`
	CreatedAt     time.Time `json:"created_at"`
	SettledAt     time.Time `json:"settled_at,omitempty"`
}

type Receipt struct {
	ID                 string          `json:"id"`
	OrderID            string          `json:"order_id"`
	IssuerTxID         string          `json:"issuer_tx_id,omitempty"`
	ChargedMinor       int64           `json:"charged_minor"`
	Currency           string          `json:"currency"`
	MerchantDescriptor string          `json:"merchant_descriptor,omitempty"`
	ActionReceiptID    string          `json:"action_receipt_id,omitempty"`
	ArtifactID         string          `json:"artifact_id,omitempty"`
	ReceiptJSON        json.RawMessage `json:"receipt_json"`
	RecordedAt         time.Time       `json:"recorded_at"`
}

type Dispute struct {
	ID              string          `json:"id"`
	OrderID         string          `json:"order_id"`
	Kind            string          `json:"kind"`
	Status          string          `json:"status"`
	Reason          string          `json:"reason"`
	EvidenceJSON    json.RawMessage `json:"evidence_json"`
	EffectIntentID  string          `json:"effect_intent_id,omitempty"`
	ExternalCaseRef string          `json:"external_case_ref,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

type OrderDetail struct {
	Order       Order        `json:"order"`
	VirtualCard *VirtualCard `json:"virtual_card,omitempty"`
	Receipt     *Receipt     `json:"receipt,omitempty"`
	Disputes    []Dispute    `json:"disputes,omitempty"`
}

type PurchaseApprovalCardPayload struct {
	OrderID                string     `json:"order_id"`
	OrderDigest            string     `json:"order_digest"`
	MerchantName           string     `json:"merchant_name"`
	MerchantDomain         string     `json:"merchant_domain"`
	MerchantMCC            string     `json:"merchant_mcc,omitempty"`
	CheckoutMode           string     `json:"checkout_mode"`
	Currency               string     `json:"currency"`
	SubtotalMinor          int64      `json:"subtotal_minor"`
	ShippingMinor          int64      `json:"shipping_minor"`
	TaxMinor               int64      `json:"tax_minor"`
	FeesMinor              int64      `json:"fees_minor"`
	TotalMinor             int64      `json:"total_minor"`
	MaxChargeMinor         int64      `json:"max_charge_minor"`
	CardTTLSeconds         int64      `json:"card_ttl_seconds"`
	LineItems              []LineItem `json:"line_items"`
	ShippingAddressSummary string     `json:"shipping_address_summary,omitempty"`
	EstimatedDelivery      string     `json:"estimated_delivery,omitempty"`
	ReturnPolicySummary    string     `json:"return_policy_summary,omitempty"`
	Tainted                bool       `json:"tainted"`
	TaintSource            string     `json:"taint_source,omitempty"`
	DailyLimitMinor        int64      `json:"daily_limit_minor"`
	DailyRemainingMinor    int64      `json:"daily_remaining_minor"`
	MonthlyLimitMinor      int64      `json:"monthly_limit_minor"`
	MonthlyRemainingMinor  int64      `json:"monthly_remaining_minor"`
	ExpiresAt              time.Time  `json:"expires_at"`
}

type PrepareOrderRequest struct {
	GoalID                 string     `json:"goal_id,omitempty"`
	MerchantName           string     `json:"merchant_name"`
	MerchantDomain         string     `json:"merchant_domain"`
	MerchantMCC            string     `json:"merchant_mcc,omitempty"`
	CheckoutURL            string     `json:"checkout_url,omitempty"`
	Currency               string     `json:"currency"`
	SubtotalMinor          int64      `json:"subtotal_minor"`
	ShippingMinor          int64      `json:"shipping_minor"`
	TaxMinor               int64      `json:"tax_minor"`
	FeesMinor              int64      `json:"fees_minor"`
	TotalMinor             int64      `json:"total_minor"`
	ToleranceBps           *int       `json:"tolerance_bps,omitempty"`
	LineItems              []LineItem `json:"line_items"`
	ShippingAddressSummary string     `json:"shipping_address_summary,omitempty"`
	ShippingAddressHash    string     `json:"shipping_address_hash,omitempty"`
	EstimatedDelivery      string     `json:"estimated_delivery,omitempty"`
	ReturnPolicySummary    string     `json:"return_policy_summary,omitempty"`
}

type CheckoutRequest struct {
	OrderID         string `json:"order_id"`
	OrderDigest     string `json:"order_digest"`
	ApprovalTokenID string `json:"approval_token_id,omitempty"`
	EffectIntentID  string `json:"effect_intent_id,omitempty"`
}

type MismatchDelta struct {
	ExpectedTotalMinor     int64  `json:"expected_total_minor"`
	ExpectedMaxChargeMinor int64  `json:"expected_max_charge_minor"`
	ObservedTotalMinor     int64  `json:"observed_total_minor"`
	ExpectedCurrency       string `json:"expected_currency"`
	ObservedCurrency       string `json:"observed_currency"`
	ExpectedDomain         string `json:"expected_domain"`
	ObservedDomain         string `json:"observed_domain"`
	OutOfStock             bool   `json:"out_of_stock,omitempty"`
	Reason                 string `json:"reason"`
}

type CheckoutResult struct {
	Order           Order          `json:"order"`
	VirtualCard     *VirtualCard   `json:"virtual_card,omitempty"`
	Receipt         *Receipt       `json:"receipt,omitempty"`
	ActionReceiptID string         `json:"action_receipt_id,omitempty"`
	Mismatch        *MismatchDelta `json:"mismatch,omitempty"`
}

type ReconcileResult struct {
	Order           Order    `json:"order"`
	Receipt         *Receipt `json:"receipt,omitempty"`
	Dispute         *Dispute `json:"dispute,omitempty"`
	Transactions    int      `json:"transactions"`
	TotalChargedMin int64    `json:"total_charged_minor"`
	SettledState    string   `json:"settled_state"`
}

type ListOrdersFilter struct {
	Status         string `json:"status,omitempty"`
	DeliveryStatus string `json:"delivery_status,omitempty"`
	GoalID         string `json:"goal_id,omitempty"`
	Limit          int    `json:"limit,omitempty"`
	Offset         int    `json:"offset,omitempty"`
}

type SetPolicyRequest struct {
	BaseCurrency          string   `json:"base_currency,omitempty"`
	PerPurchaseLimitMinor *int64   `json:"per_purchase_limit_minor,omitempty"`
	DailyLimitMinor       *int64   `json:"daily_limit_minor,omitempty"`
	MonthlyLimitMinor     *int64   `json:"monthly_limit_minor,omitempty"`
	DefaultToleranceBps   *int     `json:"default_tolerance_bps,omitempty"`
	AllowedCurrencies     []string `json:"allowed_currencies,omitempty"`
	BlockedMerchants      []string `json:"blocked_merchants,omitempty"`
	BlockedMCCs           []string `json:"blocked_mccs,omitempty"`
	Timezone              string   `json:"timezone,omitempty"`
}

type DraftDisputeRequest struct {
	OrderID  string         `json:"order_id"`
	Kind     string         `json:"kind"`
	Reason   string         `json:"reason"`
	Evidence map[string]any `json:"evidence,omitempty"`
}

type SubmitDisputeRequest struct {
	DisputeID      string `json:"dispute_id"`
	EffectIntentID string `json:"effect_intent_id,omitempty"`
}

type QuoteVerification struct {
	MerchantDomain string
	Currency       string
	TotalMinor     int64
	OutOfStock     bool
	LineItemsMatch bool
	MismatchReason string
}

type CheckoutConfirmation struct {
	MerchantOrderRef   string
	ChargedMinor       int64
	Currency           string
	IssuerTxID         string
	MerchantDescriptor string
	EstimatedDelivery  string
	RawSummary         string
	VerificationNeeded bool
	VerificationKind   string
	Ambiguous          bool
	Declined           bool
	DeclineReason      string
}

type DeliveryUpdate struct {
	DeliveryStatus  string
	TrackingNumber  string
	TrackingCarrier string
	Summary         string
	UpdatedAt       time.Time
}

type DeliveryObservation struct {
	OrderID        string
	MerchantName   string
	DeliveryStatus string
	DisputeStatus  string
	TrackingNumber string
	Carrier        string
	Priority       string
	Title          string
	Summary        string
	OccurredAt     time.Time
}
