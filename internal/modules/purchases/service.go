package purchases

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ConstitutionSpendCeilingPort interface {
	SpendCeiling(ctx context.Context, ownerID string) (ConstitutionCeiling, error)
}

const (
	postSettlementSweepInterval = 4 * time.Hour
	postSettlementSweepWindow   = 14 * 24 * time.Hour
)

type ServiceDeps struct {
	Config           Config
	Store            *Store
	Issuer           VirtualCardIssuerPort
	Connectors       []MerchantCheckoutPort
	Browser          IsolatedBrowserPort
	ReceiptEmitter   ReceiptEmitterPort
	EffectReconciler EffectReconcilerPort
	Notifier         OwnerNotifierPort
	DisputeSubmitter DisputeSubmitPort
	Ceiling          ConstitutionSpendCeilingPort
	OnChange         func(ctx context.Context)
	Clock            Clock
	Logger           *slog.Logger
}

type Service struct {
	cfg              Config
	store            *Store
	issuer           VirtualCardIssuerPort
	connectors       []MerchantCheckoutPort
	browser          IsolatedBrowserPort
	receiptEmitter   ReceiptEmitterPort
	effectReconciler EffectReconcilerPort
	notifier         OwnerNotifierPort
	disputeSubmitter DisputeSubmitPort
	ceiling          ConstitutionSpendCeilingPort
	onChange         func(ctx context.Context)
	clock            Clock
	logger           *slog.Logger
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "store is required")
	}
	clk := deps.Clock
	if clk == nil {
		clk = realClock{}
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	cfg := deps.Config
	if time.Duration(cfg.OrderTTL) <= 0 {
		cfg.OrderTTL = Default().OrderTTL
	}
	if time.Duration(cfg.Issuer.CardTTL) <= 0 {
		cfg.Issuer.CardTTL = Default().Issuer.CardTTL
	}
	if time.Duration(cfg.Issuer.ReconcileGrace) <= 0 {
		cfg.Issuer.ReconcileGrace = Default().Issuer.ReconcileGrace
	}
	if time.Duration(cfg.VerificationTimeout) <= 0 {
		cfg.VerificationTimeout = Default().VerificationTimeout
	}
	if time.Duration(cfg.SweepInterval) <= 0 {
		cfg.SweepInterval = Default().SweepInterval
	}
	return &Service{
		cfg:              cfg,
		store:            deps.Store,
		issuer:           deps.Issuer,
		connectors:       slices.Clone(deps.Connectors),
		browser:          deps.Browser,
		receiptEmitter:   deps.ReceiptEmitter,
		effectReconciler: deps.EffectReconciler,
		notifier:         deps.Notifier,
		disputeSubmitter: deps.DisputeSubmitter,
		ceiling:          deps.Ceiling,
		onChange:         deps.OnChange,
		clock:            clk,
		logger:           logger,
	}, nil
}

func (s *Service) Enabled() bool {
	return s != nil && s.cfg.Enabled
}

func (s *Service) RequireBiometricAppApproval() bool {
	return s == nil || s.cfg.RequireBiometricAppApproval
}

func (s *Service) PrepareOrder(ctx context.Context, ownerID, sessionID string, tainted bool, taintSource string, req *PrepareOrderRequest) (Order, error) {
	if !s.cfg.Enabled {
		return Order{}, errorf(ErrorCodeDisabled, "purchases module is disabled")
	}
	if req == nil {
		return Order{}, errorf(ErrorCodeInvalidArgument, "prepare order request is required")
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), "owner")
	merchantName := strings.TrimSpace(req.MerchantName)
	if merchantName == "" || len(merchantName) > 160 {
		return Order{}, errorf(ErrorCodeInvalidArgument, "merchant_name must be 1..160 characters")
	}
	merchantDomain, err := NormalizeMerchantDomain(req.MerchantDomain)
	if err != nil {
		return Order{}, err
	}
	checkoutURL, err := ValidateCheckoutURL(req.CheckoutURL, merchantDomain)
	if err != nil {
		return Order{}, err
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if len(currency) != 3 {
		return Order{}, errorf(ErrorCodeInvalidArgument, "currency must be a 3-letter ISO-4217 code")
	}
	if req.SubtotalMinor < 0 || req.ShippingMinor < 0 || req.TaxMinor < 0 || req.FeesMinor < 0 || req.TotalMinor <= 0 {
		return Order{}, errorf(ErrorCodeInvalidArgument, "order monetary amounts must be non-negative and total_minor must be positive")
	}
	componentSum, err := sumOrderComponents(req.SubtotalMinor, req.ShippingMinor, req.TaxMinor, req.FeesMinor)
	if err != nil {
		return Order{}, err
	}
	if componentSum != req.TotalMinor {
		return Order{}, errorf(ErrorCodeInvalidArgument, "total_minor %d does not equal subtotal+shipping+tax+fees (%d)", req.TotalMinor, componentSum)
	}
	if len(req.LineItems) == 0 {
		return Order{}, errorf(ErrorCodeInvalidArgument, "at least one line item is required")
	}
	for i := range req.LineItems {
		item := req.LineItems[i]
		if strings.TrimSpace(item.Name) == "" || item.Quantity <= 0 || item.UnitPriceMinor < 0 || item.TotalMinor < 0 {
			return Order{}, errorf(ErrorCodeInvalidArgument, "line item %d has invalid name, quantity, or price", i)
		}
	}

	now := s.clock.Now().UTC()
	policy, err := s.store.GetPolicy(ctx, ownerID, now)
	if err != nil {
		return Order{}, err
	}
	if err := validateOrderAgainstPolicy(&policy, merchantDomain, strings.TrimSpace(req.MerchantMCC), currency); err != nil {
		return Order{}, err
	}
	toleranceBps := policy.DefaultToleranceBps
	if req.ToleranceBps != nil {
		toleranceBps = *req.ToleranceBps
	}
	maxCharge, err := ComputeMaxChargeMinor(req.TotalMinor, toleranceBps)
	if err != nil {
		return Order{}, err
	}
	if err := s.preCheckSpendLimits(ctx, ownerID, &policy, currency, maxCharge, now); err != nil {
		return Order{}, err
	}

	checkoutMode := CheckoutModeBrowser
	connectorID := ""
	if conn := s.findConnector(merchantDomain, ""); conn != nil {
		checkoutMode = CheckoutModeConnector
		connectorID = conn.ConnectorID()
	} else if checkoutURL == "" {
		return Order{}, errorf(ErrorCodeInvalidArgument, "checkout_url is required when no merchant connector is available")
	}

	shippingSummary := strings.TrimSpace(req.ShippingAddressSummary)
	shippingHash := strings.TrimSpace(req.ShippingAddressHash)
	if shippingHash == "" && shippingSummary != "" {
		sum := sha256.Sum256([]byte(shippingSummary))
		shippingHash = hex.EncodeToString(sum[:])
	}
	order := Order{
		ID:                     newID("ord"),
		OwnerID:                ownerID,
		SessionID:              strings.TrimSpace(sessionID),
		GoalID:                 strings.TrimSpace(req.GoalID),
		Status:                 OrderStatusPrepared,
		MerchantName:           merchantName,
		MerchantDomain:         merchantDomain,
		MerchantMCC:            strings.TrimSpace(req.MerchantMCC),
		CheckoutMode:           checkoutMode,
		CheckoutURL:            checkoutURL,
		ConnectorID:            connectorID,
		Currency:               currency,
		SubtotalMinor:          req.SubtotalMinor,
		ShippingMinor:          req.ShippingMinor,
		TaxMinor:               req.TaxMinor,
		FeesMinor:              req.FeesMinor,
		TotalMinor:             req.TotalMinor,
		ToleranceBps:           toleranceBps,
		MaxChargeMinor:         maxCharge,
		LineItems:              slices.Clone(req.LineItems),
		ShippingAddressSummary: shippingSummary,
		ShippingAddressHash:    shippingHash,
		EstimatedDelivery:      strings.TrimSpace(req.EstimatedDelivery),
		ReturnPolicySummary:    strings.TrimSpace(req.ReturnPolicySummary),
		Tainted:                tainted,
		TaintSource:            strings.TrimSpace(taintSource),
		DeliveryStatus:         DeliveryStatusPending,
		DisputeStatus:          DisputeStatusNone,
		ExpiresAt:              now.Add(time.Duration(s.cfg.OrderTTL)),
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	digest, err := ComputeOrderDigest(&order)
	if err != nil {
		return Order{}, err
	}
	order.OrderDigest = digest
	if err := s.store.CreateOrder(ctx, &order); err != nil {
		return Order{}, err
	}
	s.logger.InfoContext(ctx, "purchase order prepared",
		"component", "purchases",
		"order_id", order.ID,
		"merchant_domain", order.MerchantDomain,
		"currency", order.Currency,
		"total_minor", order.TotalMinor,
		"max_charge_minor", order.MaxChargeMinor,
		"checkout_mode", order.CheckoutMode,
		"tainted", order.Tainted,
	)
	return order, nil
}

func (s *Service) BuildApprovalPayload(ctx context.Context, ownerID, orderID, orderDigest string) (PurchaseApprovalCardPayload, string, error) {
	if !s.cfg.Enabled {
		return PurchaseApprovalCardPayload{}, "", errorf(ErrorCodeDisabled, "purchases module is disabled")
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), "owner")
	order, found, err := s.store.GetOrder(ctx, ownerID, strings.TrimSpace(orderID))
	if err != nil {
		return PurchaseApprovalCardPayload{}, "", err
	}
	if !found {
		return PurchaseApprovalCardPayload{}, "", errorf(ErrorCodeOrderNotFound, "purchase order not found")
	}
	now := s.clock.Now().UTC()
	if order.Status == OrderStatusReconciling {
		return PurchaseApprovalCardPayload{}, "", errorf(ErrorCodeReconciliationPending, "purchase order is awaiting issuer reconciliation")
	}
	if order.Status != OrderStatusPrepared {
		return PurchaseApprovalCardPayload{}, "", errorf(ErrorCodeOrderMismatch, "purchase order is not in prepared state")
	}
	if !now.Before(order.ExpiresAt) {
		return PurchaseApprovalCardPayload{}, "", errorf(ErrorCodeOrderExpired, "purchase order has expired")
	}
	if strings.TrimSpace(orderDigest) != order.OrderDigest {
		return PurchaseApprovalCardPayload{}, "", errorf(ErrorCodeOrderMismatch, "order_digest mismatch")
	}
	policy, err := s.store.GetPolicy(ctx, ownerID, now)
	if err != nil {
		return PurchaseApprovalCardPayload{}, "", err
	}
	usage, err := s.store.ComputeSpendUsage(ctx, ownerID, &policy, now)
	if err != nil {
		return PurchaseApprovalCardPayload{}, "", err
	}
	cardTTL := min(time.Duration(s.cfg.Issuer.CardTTL), maxCardTTL)
	payload := PurchaseApprovalCardPayload{
		OrderID:                order.ID,
		OrderDigest:            order.OrderDigest,
		MerchantName:           order.MerchantName,
		MerchantDomain:         order.MerchantDomain,
		MerchantMCC:            order.MerchantMCC,
		CheckoutMode:           order.CheckoutMode,
		Currency:               order.Currency,
		SubtotalMinor:          order.SubtotalMinor,
		ShippingMinor:          order.ShippingMinor,
		TaxMinor:               order.TaxMinor,
		FeesMinor:              order.FeesMinor,
		TotalMinor:             order.TotalMinor,
		MaxChargeMinor:         order.MaxChargeMinor,
		CardTTLSeconds:         int64(cardTTL.Seconds()),
		LineItems:              order.LineItems,
		ShippingAddressSummary: order.ShippingAddressSummary,
		EstimatedDelivery:      order.EstimatedDelivery,
		ReturnPolicySummary:    order.ReturnPolicySummary,
		Tainted:                order.Tainted,
		TaintSource:            order.TaintSource,
		DailyLimitMinor:        usage.DailyLimitMinor,
		DailyRemainingMinor:    usage.DailyRemainingMinor,
		MonthlyLimitMinor:      usage.MonthlyLimitMinor,
		MonthlyRemainingMinor:  usage.MonthlyRemainingMinor,
		ExpiresAt:              order.ExpiresAt,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return PurchaseApprovalCardPayload{}, "", fmt.Errorf("encode purchase approval card payload: %w", err)
	}
	return payload, string(encoded), nil
}

func (s *Service) Checkout(ctx context.Context, ownerID string, req *CheckoutRequest) (CheckoutResult, error) {
	if !s.cfg.Enabled {
		return CheckoutResult{}, errorf(ErrorCodeDisabled, "purchases module is disabled")
	}
	if req == nil || strings.TrimSpace(req.OrderID) == "" || strings.TrimSpace(req.OrderDigest) == "" {
		return CheckoutResult{}, errorf(ErrorCodeInvalidArgument, "order_id and order_digest are required")
	}
	if s.issuer == nil {
		return CheckoutResult{}, errorf(ErrorCodeCardIssueFailed, "virtual card issuer is not configured")
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), "owner")
	order, found, err := s.store.GetOrder(ctx, ownerID, strings.TrimSpace(req.OrderID))
	if err != nil {
		return CheckoutResult{}, err
	}
	if !found {
		return CheckoutResult{}, errorf(ErrorCodeOrderNotFound, "purchase order not found")
	}
	if order.Status == OrderStatusReconciling {
		return CheckoutResult{}, errorf(ErrorCodeReconciliationPending, "purchase order is pending issuer reconciliation; blind retry is forbidden")
	}
	if order.Status != OrderStatusPrepared && order.Status != OrderStatusApproved {
		return CheckoutResult{}, errorf(ErrorCodeOrderMismatch, "purchase order cannot be checked out in status %s", order.Status)
	}
	now := s.clock.Now().UTC()
	if !now.Before(order.ExpiresAt) {
		return CheckoutResult{}, errorf(ErrorCodeOrderExpired, "purchase order has expired")
	}
	recomputed, err := ComputeOrderDigest(&order)
	if err != nil || recomputed != order.OrderDigest || strings.TrimSpace(req.OrderDigest) != order.OrderDigest {
		return CheckoutResult{}, errorf(ErrorCodeOrderMismatch, "order_digest does not match approved order")
	}
	policy, err := s.store.GetPolicy(ctx, ownerID, now)
	if err != nil {
		return CheckoutResult{}, err
	}
	if err := validateOrderAgainstPolicy(&policy, order.MerchantDomain, order.MerchantMCC, order.Currency); err != nil {
		return CheckoutResult{}, err
	}
	ceilingVal, hasCeiling, err := s.loadConstitutionCeiling(ctx, ownerID)
	if err != nil {
		return CheckoutResult{}, err
	}
	var ceiling *ConstitutionCeiling
	if hasCeiling {
		ceiling = &ceilingVal
	}

	if _, err := s.store.ReserveSpendAtomicWithCeiling(ctx, newID("led"), ownerID, order.ID, order.Currency, order.MaxChargeMinor, ceiling, now); err != nil {
		return CheckoutResult{}, err
	}
	spendSettled := false
	keepReservation := false
	defer func() {
		if !spendSettled && !keepReservation {
			_ = s.store.ReleaseSpend(context.WithoutCancel(ctx), order.ID, s.clock.Now().UTC())
		}
	}()

	cardTTL := min(time.Duration(s.cfg.Issuer.CardTTL), maxCardTTL)
	var allowedMCCs []string
	if order.MerchantMCC != "" {
		allowedMCCs = []string{order.MerchantMCC}
	}
	issued, err := s.issuer.IssueCard(ctx, &IssueCardRequest{
		IdempotencyKey:     "vcard:" + order.ID + ":" + order.OrderDigest[:16],
		OrderID:            order.ID,
		Currency:           order.Currency,
		SpendingLimitMinor: order.MaxChargeMinor,
		MaxAuthorizations:  1,
		AllowedMCCs:        allowedMCCs,
		BlockedMCCs:        slices.Clone(policy.BlockedMCCs),
		MerchantDomain:     order.MerchantDomain,
		MerchantName:       order.MerchantName,
		ExpiresAt:          now.Add(cardTTL),
	})
	if err != nil {
		_ = s.store.UpdateOrderState(ctx, order.ID, OrderStatusFailed, string(ErrorCodeCardIssueFailed), req.ApprovalTokenID, req.EffectIntentID, "", now)
		return CheckoutResult{}, wrapError(ErrorCodeCardIssueFailed, "failed to issue single-use virtual card", err)
	}
	if issued.Credentials != nil {
		defer issued.Credentials.Zero()
	}

	cardRecord := VirtualCard{
		ID:             newID("vc"),
		OrderID:        order.ID,
		Provider:       cmp.Or(issued.Provider, s.issuer.ProviderName()),
		ExternalCardID: issued.ExternalCardID,
		Brand:          issued.Brand,
		Last4:          issued.Last4,
		ExpMonth:       issued.ExpMonth,
		ExpYear:        issued.ExpYear,
		Currency:       cmp.Or(issued.Currency, order.Currency),
		MaxChargeMinor: order.MaxChargeMinor,
		Status:         CardStatusActive,
		ExpiresAt:      issued.ExpiresAt.UTC(),
		CreatedAt:      now,
	}
	if err := s.store.CreateVirtualCard(ctx, &cardRecord); err != nil {
		_ = s.issuer.CloseCard(context.WithoutCancel(ctx), issued.ExternalCardID, "store_failed")
		return CheckoutResult{}, err
	}

	closeReason := "checkout_aborted"
	finalCardStatus := CardStatusClosed
	defer func() {
		closeCtx := context.WithoutCancel(ctx)
		_ = s.issuer.CloseCard(closeCtx, issued.ExternalCardID, closeReason)
		_ = s.store.MarkVirtualCardStatus(closeCtx, cardRecord.ID, finalCardStatus, closeReason, s.clock.Now().UTC())
	}()

	var conf *CheckoutConfirmation
	var mismatch *MismatchDelta
	var execErr error

	if conn := s.findConnector(order.MerchantDomain, order.ConnectorID); conn != nil {
		conf, mismatch, execErr = s.executeConnectorCheckout(ctx, conn, &order, issued)
	} else {
		conf, mismatch, execErr = s.executeBrowserCheckout(ctx, &order, issued)
	}

	finishedAt := s.clock.Now().UTC()
	if mismatch != nil {
		closeReason = "aborted_mismatch"
		_ = s.store.UpdateOrderState(ctx, order.ID, OrderStatusAbortedMismatch, string(ErrorCodeOrderMismatch), req.ApprovalTokenID, req.EffectIntentID, "", finishedAt)
		order.Status = OrderStatusAbortedMismatch
		order.FailureCode = string(ErrorCodeOrderMismatch)
		return CheckoutResult{
			Order:       order,
			VirtualCard: &cardRecord,
			Mismatch:    mismatch,
		}, execErr
	}
	if execErr != nil {
		closeReason = "checkout_error"
		failCode := string(ErrorCodeCheckoutFailed)
		if fault.HasCode(execErr, ErrorCodeVerificationRequired) {
			failCode = string(ErrorCodeVerificationRequired)
		}
		_ = s.store.UpdateOrderState(ctx, order.ID, OrderStatusFailed, failCode, req.ApprovalTokenID, req.EffectIntentID, "", finishedAt)
		return CheckoutResult{}, execErr
	}
	if conf == nil || conf.Ambiguous {
		closeReason = "ambiguous_reconciling"
		keepReservation = true
		_ = s.store.UpdateOrderState(ctx, order.ID, OrderStatusReconciling, string(ErrorCodeReconciliationPending), req.ApprovalTokenID, req.EffectIntentID, "", finishedAt)
		order.Status = OrderStatusReconciling
		return CheckoutResult{
			Order:       order,
			VirtualCard: &cardRecord,
		}, errorf(ErrorCodeReconciliationPending, "checkout outcome is ambiguous; awaiting issuer reconciliation")
	}
	if conf.Declined {
		closeReason = "card_declined"
		_ = s.store.UpdateOrderState(ctx, order.ID, OrderStatusDeclined, string(ErrorCodeCardDeclined), req.ApprovalTokenID, req.EffectIntentID, "", finishedAt)
		return CheckoutResult{}, errorf(ErrorCodeCardDeclined, "virtual card was declined: %s", scrubCardData(conf.DeclineReason, issued.Credentials))
	}

	chargedMinor := conf.ChargedMinor
	if chargedMinor <= 0 {
		chargedMinor = order.TotalMinor
	}
	closeReason = "checkout_completed"
	finalCardStatus = CardStatusUsed
	if err := s.store.SettleSpend(ctx, order.ID, chargedMinor, finishedAt); err != nil {
		return CheckoutResult{}, err
	}
	spendSettled = true

	receipt, actionReceiptID, err := s.recordPaidSettlement(ctx, &order, req.ApprovalTokenID, req.EffectIntentID, conf.MerchantOrderRef, conf.IssuerTxID, chargedMinor, cmp.Or(conf.Currency, order.Currency), conf.MerchantDescriptor, scrubCardData(conf.RawSummary, issued.Credentials), finishedAt)
	if err != nil {
		return CheckoutResult{}, err
	}
	order.Status = OrderStatusPaid
	order.MerchantOrderRef = conf.MerchantOrderRef
	order.ApprovalTokenID = req.ApprovalTokenID
	order.EffectIntentID = req.EffectIntentID
	cardRecord.Status = CardStatusUsed
	s.logger.InfoContext(ctx, "purchase checkout paid",
		"component", "purchases",
		"order_id", order.ID,
		"merchant_domain", order.MerchantDomain,
		"charged_minor", chargedMinor,
		"currency", order.Currency,
		"action_receipt_id", actionReceiptID,
	)
	return CheckoutResult{
		Order:           order,
		VirtualCard:     &cardRecord,
		Receipt:         &receipt,
		ActionReceiptID: actionReceiptID,
	}, nil
}

func (s *Service) executeConnectorCheckout(ctx context.Context, conn MerchantCheckoutPort, order *Order, card *IssuedCard) (*CheckoutConfirmation, *MismatchDelta, error) {
	quote, err := conn.VerifyQuote(ctx, order)
	if err != nil {
		return nil, nil, errorf(ErrorCodeCheckoutFailed, "%s", scrubCardData("verify merchant quote: "+err.Error(), card.Credentials))
	}
	if quote == nil {
		return nil, nil, errorf(ErrorCodeCheckoutFailed, "merchant quote verification returned empty response")
	}
	if delta := checkQuoteAgainstOrder(order, quote); delta != nil {
		return nil, delta, errorf(ErrorCodeOrderMismatch, "merchant quote mismatch: %s", delta.Reason)
	}
	conf, err := conn.SubmitPayment(ctx, order, card)
	if err != nil {
		return &CheckoutConfirmation{
			Ambiguous:  true,
			RawSummary: scrubCardData(err.Error(), card.Credentials),
		}, nil, nil
	}
	if conf != nil {
		conf.RawSummary = scrubCardData(conf.RawSummary, card.Credentials)
		conf.DeclineReason = scrubCardData(conf.DeclineReason, card.Credentials)
	}
	return conf, nil, nil
}

func checkQuoteAgainstOrder(order *Order, quote *QuoteVerification) *MismatchDelta {
	obsDomain := strings.ToLower(strings.TrimSpace(quote.MerchantDomain))
	obsCurrency := strings.ToUpper(strings.TrimSpace(quote.Currency))
	delta := &MismatchDelta{
		ExpectedTotalMinor:     order.TotalMinor,
		ExpectedMaxChargeMinor: order.MaxChargeMinor,
		ObservedTotalMinor:     quote.TotalMinor,
		ExpectedCurrency:       order.Currency,
		ObservedCurrency:       obsCurrency,
		ExpectedDomain:         order.MerchantDomain,
		ObservedDomain:         obsDomain,
		OutOfStock:             quote.OutOfStock,
	}
	if quote.OutOfStock {
		delta.Reason = cmp.Or(strings.TrimSpace(quote.MismatchReason), "item out of stock")
		return delta
	}
	if obsDomain != order.MerchantDomain {
		delta.Reason = "merchant domain mismatch"
		return delta
	}
	if obsCurrency != order.Currency {
		delta.Reason = "currency mismatch"
		return delta
	}
	if !quote.LineItemsMatch {
		delta.Reason = cmp.Or(strings.TrimSpace(quote.MismatchReason), "line items mismatch")
		return delta
	}
	if quote.TotalMinor <= 0 || quote.TotalMinor > order.MaxChargeMinor {
		delta.Reason = fmt.Sprintf("live total %d exceeds approved max_charge_minor %d", quote.TotalMinor, order.MaxChargeMinor)
		return delta
	}
	return nil
}

func (s *Service) recordPaidSettlement(
	ctx context.Context,
	order *Order,
	approvalTokenID, effectIntentID, merchantOrderRef, issuerTxID string,
	chargedMinor int64,
	currency, merchantDescriptor, summary string,
	settledAt time.Time,
) (Receipt, string, error) {
	actionReceiptID := ""
	if s.receiptEmitter != nil {
		intentID := cmp.Or(strings.TrimSpace(effectIntentID), strings.TrimSpace(order.EffectIntentID), "purchase:"+order.ID)
		recID, err := s.receiptEmitter.EmitPurchaseReceipt(ctx, order.OwnerID, intentID, order.OrderDigest, "succeeded", settledAt)
		if err != nil {
			return Receipt{}, "", fmt.Errorf("emit signed purchase receipt: %w", err)
		}
		actionReceiptID = recID
	}
	receiptPayload, err := json.Marshal(struct {
		OrderID            string     `json:"order_id"`
		OrderDigest        string     `json:"order_digest"`
		MerchantName       string     `json:"merchant_name"`
		MerchantDomain     string     `json:"merchant_domain"`
		MerchantOrderRef   string     `json:"merchant_order_ref,omitempty"`
		IssuerTxID         string     `json:"issuer_tx_id,omitempty"`
		ApprovalTokenID    string     `json:"approval_token_id,omitempty"`
		EffectIntentID     string     `json:"effect_intent_id,omitempty"`
		ActionReceiptID    string     `json:"action_receipt_id,omitempty"`
		ChargedMinor       int64      `json:"charged_minor"`
		Currency           string     `json:"currency"`
		MerchantDescriptor string     `json:"merchant_descriptor,omitempty"`
		LineItems          []LineItem `json:"line_items"`
		Summary            string     `json:"summary,omitempty"`
		SettledAt          time.Time  `json:"settled_at"`
	}{
		OrderID:            order.ID,
		OrderDigest:        order.OrderDigest,
		MerchantName:       order.MerchantName,
		MerchantDomain:     order.MerchantDomain,
		MerchantOrderRef:   merchantOrderRef,
		IssuerTxID:         issuerTxID,
		ApprovalTokenID:    cmp.Or(approvalTokenID, order.ApprovalTokenID),
		EffectIntentID:     cmp.Or(effectIntentID, order.EffectIntentID),
		ActionReceiptID:    actionReceiptID,
		ChargedMinor:       chargedMinor,
		Currency:           currency,
		MerchantDescriptor: merchantDescriptor,
		LineItems:          order.LineItems,
		Summary:            summary,
		SettledAt:          settledAt,
	})
	if err != nil {
		return Receipt{}, "", fmt.Errorf("encode purchase receipt json: %w", err)
	}
	receipt := Receipt{
		ID:                 newID("rcpt"),
		OrderID:            order.ID,
		IssuerTxID:         issuerTxID,
		ChargedMinor:       chargedMinor,
		Currency:           currency,
		MerchantDescriptor: merchantDescriptor,
		ActionReceiptID:    actionReceiptID,
		ReceiptJSON:        receiptPayload,
		RecordedAt:         settledAt,
	}
	if err := s.store.CreateReceipt(ctx, &receipt); err != nil {
		return Receipt{}, "", err
	}
	if err := s.store.UpdateOrderState(ctx, order.ID, OrderStatusPaid, "", approvalTokenID, effectIntentID, merchantOrderRef, settledAt); err != nil {
		return Receipt{}, "", err
	}
	return receipt, actionReceiptID, nil
}

func (s *Service) ReconcileOrder(ctx context.Context, ownerID, orderID string) (ReconcileResult, error) {
	if s.issuer == nil {
		return ReconcileResult{}, errorf(ErrorCodeCheckoutFailed, "virtual card issuer is not configured")
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), "owner")
	order, found, err := s.store.GetOrder(ctx, ownerID, strings.TrimSpace(orderID))
	if err != nil {
		return ReconcileResult{}, err
	}
	if !found {
		return ReconcileResult{}, errorf(ErrorCodeOrderNotFound, "purchase order not found")
	}
	card, hasCard, err := s.store.GetVirtualCardByOrder(ctx, order.ID)
	if err != nil {
		return ReconcileResult{}, err
	}
	if !hasCard {
		return ReconcileResult{}, errorf(ErrorCodeOrderMismatch, "no virtual card found for purchase order")
	}

	txs, err := s.issuer.ListCardTransactions(ctx, card.ExternalCardID)
	if err != nil {
		return ReconcileResult{}, wrapError(ErrorCodeCheckoutFailed, "query issuer transactions failed", err)
	}
	activeTxs, totalCharged, sumErr := sumActiveCardTransactions(txs)
	if sumErr != nil {
		return ReconcileResult{}, sumErr
	}

	now := s.clock.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	if len(activeTxs) > 1 || totalCharged > order.MaxChargeMinor {
		return s.flagOrderAnomaly(ctx, &order, &card, activeTxs, totalCharged, AnomalySeverityUrgent, now, nowStr)
	}
	if len(activeTxs) == 1 && totalCharged > order.TotalMinor {
		if order.Status == OrderStatusReconciling {
			tx := activeTxs[0]
			if err := s.store.SettleSpend(ctx, order.ID, tx.AmountMinor, now); err != nil {
				return ReconcileResult{}, err
			}
			receipt, _, err := s.recordPaidSettlement(ctx, &order, order.ApprovalTokenID, order.EffectIntentID, order.MerchantOrderRef, tx.ExternalTxID, tx.AmountMinor, cmp.Or(tx.Currency, order.Currency), tx.MerchantDescriptor, "settled via issuer reconciliation", now)
			if err != nil {
				return ReconcileResult{}, err
			}
			if s.effectReconciler != nil && order.EffectIntentID != "" {
				_ = s.effectReconciler.ResolveEffect(ctx, order.EffectIntentID, true, receipt.ReceiptJSON, "")
			}
			order.Status = OrderStatusPaid
		}
		return s.flagOrderAnomaly(ctx, &order, &card, activeTxs, totalCharged, AnomalySeverityWarning, now, nowStr)
	}

	if len(activeTxs) == 1 {
		tx := activeTxs[0]
		if err := s.store.SettleSpend(ctx, order.ID, tx.AmountMinor, now); err != nil {
			return ReconcileResult{}, err
		}
		receipt, _, err := s.recordPaidSettlement(ctx, &order, order.ApprovalTokenID, order.EffectIntentID, order.MerchantOrderRef, tx.ExternalTxID, tx.AmountMinor, cmp.Or(tx.Currency, order.Currency), tx.MerchantDescriptor, "settled via issuer reconciliation", now)
		if err != nil {
			return ReconcileResult{}, err
		}
		if s.effectReconciler != nil && order.EffectIntentID != "" {
			_ = s.effectReconciler.ResolveEffect(ctx, order.EffectIntentID, true, receipt.ReceiptJSON, "")
		}
		_ = s.store.MarkOrderAnomalyChecked(ctx, order.ID, nowStr)
		order.Status = OrderStatusPaid
		order.AnomalyCheckedAt = nowStr
		return ReconcileResult{
			Order:           order,
			Receipt:         &receipt,
			Transactions:    1,
			TotalChargedMin: tx.AmountMinor,
			SettledState:    OrderStatusPaid,
		}, nil
	}

	graceAnchor := card.ExpiresAt
	if !card.ClosedAt.IsZero() && card.ClosedAt.Before(graceAnchor) {
		graceAnchor = card.ClosedAt
	}
	reconcileGrace := time.Duration(s.cfg.Issuer.ReconcileGrace)
	cardTerminal := card.Status == CardStatusClosed || card.Status == CardStatusExpired
	if cardTerminal && !now.Before(graceAnchor.Add(reconcileGrace)) {
		if err := s.store.ReleaseSpend(ctx, order.ID, now); err != nil {
			return ReconcileResult{}, err
		}
		if err := s.store.UpdateOrderState(ctx, order.ID, OrderStatusFailed, string(ErrorCodeCheckoutFailed), "", "", "", now); err != nil {
			return ReconcileResult{}, err
		}
		if s.effectReconciler != nil && order.EffectIntentID != "" {
			_ = s.effectReconciler.ResolveEffect(ctx, order.EffectIntentID, false, nil, string(ErrorCodeCheckoutFailed))
		}
		order.Status = OrderStatusFailed
		return ReconcileResult{
			Order:        order,
			Transactions: 0,
			SettledState: OrderStatusFailed,
		}, nil
	}

	return ReconcileResult{
		Order:        order,
		Transactions: 0,
		SettledState: OrderStatusReconciling,
	}, nil
}

func (s *Service) ReconcileAndSweep(ctx context.Context) error {
	now := s.clock.Now().UTC()
	if s.issuer != nil {
		expiredCards, err := s.store.ListExpiredActiveCards(ctx, now, 100)
		if err != nil {
			return err
		}
		for i := range expiredCards {
			card := expiredCards[i]
			if closeErr := s.issuer.CloseCard(ctx, card.ExternalCardID, "expired_sweep"); closeErr != nil {
				s.logger.WarnContext(ctx, "failed to close expired virtual card",
					"component", "purchases",
					"card_id", card.ID,
					"error", closeErr.Error(),
				)
				continue
			}
			_ = s.store.MarkVirtualCardStatus(ctx, card.ID, CardStatusExpired, "expired_sweep", now)
		}
		reconciling, err := s.store.ListReconcilingOrders(ctx, 100)
		if err != nil {
			return err
		}
		for i := range reconciling {
			if _, rErr := s.ReconcileOrder(ctx, reconciling[i].OwnerID, reconciling[i].ID); rErr != nil {
				s.logger.WarnContext(ctx, "reconcile order failed during sweep",
					"component", "purchases",
					"order_id", reconciling[i].ID,
					"error", rErr.Error(),
				)
			}
		}
		if _, sErr := s.RunPostSettlementAnomalySweep(ctx); sErr != nil {
			s.logger.WarnContext(ctx, "post-settlement anomaly sweep failed",
				"component", "purchases",
				"error", sErr.Error(),
			)
		}
	}
	return nil
}

func (s *Service) flagOrderAnomaly(
	ctx context.Context,
	order *Order,
	card *VirtualCard,
	activeTxs []CardTransaction,
	totalCharged int64,
	severity string,
	now time.Time,
	nowStr string,
) (ReconcileResult, error) {
	if order.DisputeStatus == DisputeStatusAnomalyDetected && order.AnomalySeverity == severity {
		_ = s.store.MarkOrderAnomalyChecked(ctx, order.ID, nowStr)
		order.AnomalyCheckedAt = nowStr
		disputes, _ := s.store.ListDisputesByOrder(ctx, order.ID)
		var existing *Dispute
		if len(disputes) > 0 {
			existing = &disputes[0]
		}
		return ReconcileResult{
			Order:           *order,
			Dispute:         existing,
			Transactions:    len(activeTxs),
			TotalChargedMin: totalCharged,
			SettledState:    DisputeStatusAnomalyDetected,
		}, nil
	}
	kind := DisputeKindOvercharge
	reason := fmt.Sprintf("issuer reported charge %d exceeding approved total %d", totalCharged, order.TotalMinor)
	if severity == AnomalySeverityUrgent {
		reason = fmt.Sprintf("issuer reported charge %d exceeding approved cap %d", totalCharged, order.MaxChargeMinor)
		if len(activeTxs) > 1 {
			kind = DisputeKindDoubleCharge
			reason = fmt.Sprintf("issuer reported %d charges totaling %d on single-use virtual card", len(activeTxs), totalCharged)
		}
	}
	evidence, encErr := json.Marshal(struct {
		OrderID        string            `json:"order_id"`
		ExternalCardID string            `json:"external_card_id"`
		TotalMinor     int64             `json:"total_minor"`
		MaxChargeMinor int64             `json:"max_charge_minor"`
		TotalCharged   int64             `json:"total_charged_minor"`
		Severity       string            `json:"severity"`
		Transactions   []CardTransaction `json:"transactions"`
	}{
		OrderID:        order.ID,
		ExternalCardID: card.ExternalCardID,
		TotalMinor:     order.TotalMinor,
		MaxChargeMinor: order.MaxChargeMinor,
		TotalCharged:   totalCharged,
		Severity:       severity,
		Transactions:   activeTxs,
	})
	if encErr != nil {
		return ReconcileResult{}, fmt.Errorf("encode anomaly evidence: %w", encErr)
	}
	disputes, _ := s.store.ListDisputesByOrder(ctx, order.ID)
	var dispute Dispute
	reused := false
	for i := range disputes {
		if disputes[i].Status == DisputeRecordDraft && disputes[i].Kind == kind {
			dispute = disputes[i]
			reused = true
			break
		}
	}
	if !reused {
		dispute = Dispute{
			ID:           newID("dsp"),
			OrderID:      order.ID,
			Kind:         kind,
			Status:       DisputeRecordDraft,
			Reason:       reason,
			EvidenceJSON: evidence,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		if err := s.store.CreateDispute(ctx, &dispute); err != nil {
			return ReconcileResult{}, err
		}
	}
	if err := s.store.UpdateOrderAnomaly(ctx, order.ID, DisputeStatusAnomalyDetected, severity, nowStr, now); err != nil {
		return ReconcileResult{}, err
	}
	if order.Status == OrderStatusReconciling {
		_ = s.store.SettleSpend(ctx, order.ID, totalCharged, now)
		_ = s.store.UpdateOrderState(ctx, order.ID, OrderStatusPaid, string(ErrorCodeAnomalyDetected), "", "", "", now)
		order.Status = OrderStatusPaid
	}
	order.DisputeStatus = DisputeStatusAnomalyDetected
	order.AnomalySeverity = severity
	order.AnomalyCheckedAt = nowStr
	if s.notifier != nil {
		priority := "warning"
		title := "Settled charge slightly above estimate for " + order.MerchantName
		if severity == AnomalySeverityUrgent {
			priority = "urgent"
			title = "Purchase charge anomaly detected for " + order.MerchantName
		}
		_ = s.notifier.NotifyOwner(ctx, &OwnerNotification{
			IdempotencyKey: "purchase:anomaly:" + order.ID + ":" + severity,
			Priority:       priority,
			Title:          title,
			Body:           reason,
			OrderID:        order.ID,
			Kind:           DisputeStatusAnomalyDetected,
		})
	}
	s.notifyChange(ctx)
	return ReconcileResult{
		Order:           *order,
		Dispute:         &dispute,
		Transactions:    len(activeTxs),
		TotalChargedMin: totalCharged,
		SettledState:    DisputeStatusAnomalyDetected,
	}, nil
}

func (s *Service) RunPostSettlementAnomalySweep(ctx context.Context) (int, error) {
	if s.issuer == nil {
		return 0, nil
	}
	now := s.clock.Now().UTC()
	minCreated := now.Add(-postSettlementSweepWindow)
	checkedBefore := now.Add(-postSettlementSweepInterval)
	orders, err := s.store.ListPaidOrdersForAnomalySweep(ctx, minCreated, checkedBefore, 100)
	if err != nil {
		return 0, err
	}
	flagged := 0
	for i := range orders {
		o := orders[i]
		card, hasCard, cErr := s.store.GetVirtualCardByOrder(ctx, o.ID)
		if cErr != nil || !hasCard {
			continue
		}
		txs, tErr := s.issuer.ListCardTransactions(ctx, card.ExternalCardID)
		if tErr != nil {
			s.logger.WarnContext(ctx, "post-settlement issuer lookup failed", "component", "purchases", "order_id", o.ID, "error", tErr.Error())
			continue
		}
		activeTxs, totalCharged, sumErr := sumActiveCardTransactions(txs)
		if sumErr != nil {
			s.logger.WarnContext(ctx, "post-settlement issuer transaction sum rejected", "component", "purchases", "order_id", o.ID, "error", sumErr.Error())
			continue
		}
		nowStr := now.Format(time.RFC3339Nano)
		switch {
		case len(activeTxs) > 1 || totalCharged > o.MaxChargeMinor:
			alreadyFlagged := o.DisputeStatus == DisputeStatusAnomalyDetected && o.AnomalySeverity == AnomalySeverityUrgent
			if _, fErr := s.flagOrderAnomaly(ctx, &o, &card, activeTxs, totalCharged, AnomalySeverityUrgent, now, nowStr); fErr == nil && !alreadyFlagged {
				flagged++
			}
		case len(activeTxs) == 1 && totalCharged > o.TotalMinor:
			alreadyFlagged := o.DisputeStatus == DisputeStatusAnomalyDetected && o.AnomalySeverity == AnomalySeverityWarning
			if _, fErr := s.flagOrderAnomaly(ctx, &o, &card, activeTxs, totalCharged, AnomalySeverityWarning, now, nowStr); fErr == nil && !alreadyFlagged {
				flagged++
			}
		default:
			_ = s.store.MarkOrderAnomalyChecked(ctx, o.ID, nowStr)
		}
	}
	return flagged, nil
}

func (s *Service) AcknowledgeAnomaly(ctx context.Context, ownerID, orderID string) (Order, error) {
	ownerID = cmp.Or(strings.TrimSpace(ownerID), "owner")
	orderID = strings.TrimSpace(orderID)
	if orderID == "" {
		return Order{}, errorf(ErrorCodeInvalidArgument, "order_id is required")
	}
	order, found, err := s.store.GetOrder(ctx, ownerID, orderID)
	if err != nil {
		return Order{}, err
	}
	if !found {
		return Order{}, errorf(ErrorCodeOrderNotFound, "purchase order not found")
	}
	now := s.clock.Now().UTC()
	ackAt := now.Format(time.RFC3339Nano)
	if err := s.store.AckOrderAnomaly(ctx, order.ID, ackAt, now); err != nil {
		return Order{}, err
	}
	order.DisputeStatus = DisputeStatusResolved
	order.AnomalyAckAt = ackAt
	order.UpdatedAt = now
	s.notifyChange(ctx)
	return order, nil
}

func (s *Service) notifyChange(ctx context.Context) {
	if s != nil && s.onChange != nil {
		s.onChange(ctx)
	}
}

func isActiveChargeTxStatus(status string) bool {
	return status == TxStatusAuthorized || status == TxStatusCaptured || status == TxStatusSettled
}

func sumActiveCardTransactions(txs []CardTransaction) ([]CardTransaction, int64, error) {
	var activeTxs []CardTransaction
	var totalCharged int64
	for i := range txs {
		tx := &txs[i]
		if !isActiveChargeTxStatus(tx.Status) {
			continue
		}
		if tx.AmountMinor < 0 {
			return nil, 0, errorf(ErrorCodeCheckoutFailed, "issuer reported negative transaction amount %d", tx.AmountMinor)
		}
		if math.MaxInt64-totalCharged < tx.AmountMinor {
			return nil, 0, errorf(ErrorCodeCheckoutFailed, "issuer transaction total overflows int64")
		}
		activeTxs = append(activeTxs, *tx)
		totalCharged += tx.AmountMinor
	}
	return activeTxs, totalCharged, nil
}

func (s *Service) loadConstitutionCeiling(ctx context.Context, ownerID string) (ConstitutionCeiling, bool, error) {
	if s == nil {
		return ConstitutionCeiling{}, false, errorf(ErrorCodeInvalidArgument, "purchases service is nil")
	}
	if s.ceiling == nil {
		return ConstitutionCeiling{}, false, nil
	}
	c, err := s.ceiling.SpendCeiling(ctx, ownerID)
	if err != nil {
		return ConstitutionCeiling{}, false, wrapError(ErrorCodeConstitutionCeilingExceeded, "failed to verify signed constitution spend ceiling", err)
	}
	if !c.Active {
		return ConstitutionCeiling{}, false, nil
	}
	return c, true, nil
}

func checkPolicyAgainstConstitutionCeiling(ceiling *ConstitutionCeiling, policy *Policy) error {
	if ceiling == nil || !ceiling.Active {
		return nil
	}
	if ceiling.Currency != "" && !strings.EqualFold(policy.BaseCurrency, ceiling.Currency) {
		return errorf(ErrorCodeConstitutionCeilingExceeded, "purchase base currency %s does not match signed limit currency %s", policy.BaseCurrency, ceiling.Currency)
	}
	if ceiling.MaxTxMinor > 0 && policy.PerPurchaseLimitMinor > ceiling.MaxTxMinor {
		return errorf(ErrorCodeConstitutionCeilingExceeded, "per-purchase limit %d exceeds signed constitution ceiling %d", policy.PerPurchaseLimitMinor, ceiling.MaxTxMinor)
	}
	if ceiling.MaxDailyMinor > 0 && policy.DailyLimitMinor > ceiling.MaxDailyMinor {
		return errorf(ErrorCodeConstitutionCeilingExceeded, "daily limit %d exceeds signed constitution ceiling %d", policy.DailyLimitMinor, ceiling.MaxDailyMinor)
	}
	if ceiling.MaxMonthlyMinor > 0 && policy.MonthlyLimitMinor > ceiling.MaxMonthlyMinor {
		return errorf(ErrorCodeConstitutionCeilingExceeded, "monthly limit %d exceeds signed constitution ceiling %d", policy.MonthlyLimitMinor, ceiling.MaxMonthlyMinor)
	}
	return nil
}

func checkOrderAgainstConstitutionCeiling(ceiling *ConstitutionCeiling, currency string, maxChargeMinor, dailyUsed, monthlyUsed int64) error {
	if ceiling == nil || !ceiling.Active {
		return nil
	}
	if ceiling.Currency != "" && !strings.EqualFold(strings.TrimSpace(currency), ceiling.Currency) {
		return errorf(ErrorCodeConstitutionCeilingExceeded, "order currency %s does not match signed limit currency %s", currency, ceiling.Currency)
	}
	if ceiling.MaxTxMinor > 0 && maxChargeMinor > ceiling.MaxTxMinor {
		return errorf(ErrorCodeConstitutionCeilingExceeded, "order max charge %d exceeds signed constitution per-purchase ceiling %d", maxChargeMinor, ceiling.MaxTxMinor)
	}
	if ceiling.MaxDailyMinor > 0 && (math.MaxInt64-dailyUsed < maxChargeMinor || dailyUsed+maxChargeMinor > ceiling.MaxDailyMinor) {
		return errorf(ErrorCodeConstitutionCeilingExceeded, "order max charge %d exceeds signed constitution daily ceiling %d", maxChargeMinor, ceiling.MaxDailyMinor)
	}
	if ceiling.MaxMonthlyMinor > 0 && (math.MaxInt64-monthlyUsed < maxChargeMinor || monthlyUsed+maxChargeMinor > ceiling.MaxMonthlyMinor) {
		return errorf(ErrorCodeConstitutionCeilingExceeded, "order max charge %d exceeds signed constitution monthly ceiling %d", maxChargeMinor, ceiling.MaxMonthlyMinor)
	}
	return nil
}

func IsPolicyLoosening(existing *Policy, req *SetPolicyRequest) bool {
	if existing == nil || req == nil {
		return true
	}
	if req.PerPurchaseLimitMinor != nil && *req.PerPurchaseLimitMinor > existing.PerPurchaseLimitMinor {
		return true
	}
	if req.DailyLimitMinor != nil && *req.DailyLimitMinor > existing.DailyLimitMinor {
		return true
	}
	if req.MonthlyLimitMinor != nil && *req.MonthlyLimitMinor > existing.MonthlyLimitMinor {
		return true
	}
	if req.DefaultToleranceBps != nil && *req.DefaultToleranceBps > existing.DefaultToleranceBps {
		return true
	}
	if req.BaseCurrency != "" && !strings.EqualFold(strings.TrimSpace(req.BaseCurrency), existing.BaseCurrency) {
		return true
	}
	if req.AllowedCurrencies != nil {
		for _, c := range req.AllowedCurrencies {
			norm := strings.ToUpper(strings.TrimSpace(c))
			if norm != "" && !slices.Contains(existing.AllowedCurrencies, norm) {
				return true
			}
		}
	}
	if req.BlockedMerchants != nil {
		next := make([]string, 0, len(req.BlockedMerchants))
		for _, m := range req.BlockedMerchants {
			if norm := strings.ToLower(strings.TrimSpace(m)); norm != "" {
				next = append(next, norm)
			}
		}
		for _, old := range existing.BlockedMerchants {
			if !slices.Contains(next, strings.ToLower(strings.TrimSpace(old))) {
				return true
			}
		}
	}
	if req.BlockedMCCs != nil {
		next := make([]string, 0, len(req.BlockedMCCs))
		for _, mcc := range req.BlockedMCCs {
			if norm := strings.TrimSpace(mcc); norm != "" {
				next = append(next, norm)
			}
		}
		for _, old := range existing.BlockedMCCs {
			if !slices.Contains(next, strings.TrimSpace(old)) {
				return true
			}
		}
	}
	return false
}

func (s *Service) ListOrders(ctx context.Context, ownerID string, filter ListOrdersFilter) ([]Order, error) {
	ownerID = cmp.Or(strings.TrimSpace(ownerID), "owner")
	return s.store.ListOrders(ctx, ownerID, filter)
}

func (s *Service) GetOrderDetail(ctx context.Context, ownerID, orderID string) (OrderDetail, error) {
	ownerID = cmp.Or(strings.TrimSpace(ownerID), "owner")
	order, found, err := s.store.GetOrder(ctx, ownerID, strings.TrimSpace(orderID))
	if err != nil {
		return OrderDetail{}, err
	}
	if !found {
		return OrderDetail{}, errorf(ErrorCodeOrderNotFound, "purchase order not found")
	}
	detail := OrderDetail{Order: order}
	if card, ok, err := s.store.GetVirtualCardByOrder(ctx, order.ID); err == nil && ok {
		detail.VirtualCard = &card
	}
	if receipt, ok, err := s.store.GetReceiptByOrder(ctx, order.ID); err == nil && ok {
		detail.Receipt = &receipt
	}
	if disputes, err := s.store.ListDisputesByOrder(ctx, order.ID); err == nil {
		detail.Disputes = disputes
	}
	return detail, nil
}

func (s *Service) GetPolicyWithUsage(ctx context.Context, ownerID string) (PolicyWithUsage, error) {
	ownerID = cmp.Or(strings.TrimSpace(ownerID), "owner")
	now := s.clock.Now().UTC()
	policy, err := s.store.GetPolicy(ctx, ownerID, now)
	if err != nil {
		return PolicyWithUsage{}, err
	}
	usage, err := s.store.ComputeSpendUsage(ctx, ownerID, &policy, now)
	if err != nil {
		return PolicyWithUsage{}, err
	}
	var ceiling *ConstitutionCeiling
	if c, ok, cErr := s.loadConstitutionCeiling(ctx, ownerID); cErr == nil && ok {
		ceiling = &c
	}
	return PolicyWithUsage{Policy: policy, Usage: usage, Ceiling: ceiling}, nil
}

func (s *Service) SetPolicy(ctx context.Context, ownerID string, tainted bool, req *SetPolicyRequest) (Policy, error) {
	if tainted {
		return Policy{}, errorf(ErrorCodePolicyDenied, "purchase policy cannot be modified during a tainted session")
	}
	if req == nil {
		return Policy{}, errorf(ErrorCodeInvalidArgument, "policy update request is required")
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), "owner")
	now := s.clock.Now().UTC()
	policy, err := s.store.GetPolicy(ctx, ownerID, now)
	if err != nil {
		return Policy{}, err
	}
	policy.OwnerID = ownerID
	if req.BaseCurrency != "" {
		c := strings.ToUpper(strings.TrimSpace(req.BaseCurrency))
		if len(c) != 3 {
			return Policy{}, errorf(ErrorCodeInvalidArgument, "base_currency must be a 3-letter ISO-4217 code")
		}
		policy.BaseCurrency = c
	}
	if req.PerPurchaseLimitMinor != nil {
		if *req.PerPurchaseLimitMinor < 0 {
			return Policy{}, errorf(ErrorCodeInvalidArgument, "per_purchase_limit_minor must be non-negative")
		}
		policy.PerPurchaseLimitMinor = *req.PerPurchaseLimitMinor
	}
	if req.DailyLimitMinor != nil {
		if *req.DailyLimitMinor < 0 {
			return Policy{}, errorf(ErrorCodeInvalidArgument, "daily_limit_minor must be non-negative")
		}
		policy.DailyLimitMinor = *req.DailyLimitMinor
	}
	if req.MonthlyLimitMinor != nil {
		if *req.MonthlyLimitMinor < 0 {
			return Policy{}, errorf(ErrorCodeInvalidArgument, "monthly_limit_minor must be non-negative")
		}
		policy.MonthlyLimitMinor = *req.MonthlyLimitMinor
	}
	if req.DefaultToleranceBps != nil {
		if *req.DefaultToleranceBps < 0 || *req.DefaultToleranceBps > 500 {
			return Policy{}, errorf(ErrorCodeInvalidArgument, "default_tolerance_bps must be between 0 and 500")
		}
		policy.DefaultToleranceBps = *req.DefaultToleranceBps
	}
	if req.AllowedCurrencies != nil {
		currencies := make([]string, 0, len(req.AllowedCurrencies))
		for _, c := range req.AllowedCurrencies {
			norm := strings.ToUpper(strings.TrimSpace(c))
			if len(norm) != 3 {
				return Policy{}, errorf(ErrorCodeInvalidArgument, "allowed_currencies must contain 3-letter ISO-4217 codes")
			}
			if !slices.Contains(currencies, norm) {
				currencies = append(currencies, norm)
			}
		}
		policy.AllowedCurrencies = currencies
	}
	if req.BlockedMerchants != nil {
		merchants := make([]string, 0, len(req.BlockedMerchants))
		for _, m := range req.BlockedMerchants {
			norm := strings.ToLower(strings.TrimSpace(m))
			if norm != "" && !slices.Contains(merchants, norm) {
				merchants = append(merchants, norm)
			}
		}
		policy.BlockedMerchants = merchants
	}
	if req.BlockedMCCs != nil {
		mccs := make([]string, 0, len(req.BlockedMCCs))
		for _, mcc := range req.BlockedMCCs {
			norm := strings.TrimSpace(mcc)
			if norm != "" && !slices.Contains(mccs, norm) {
				mccs = append(mccs, norm)
			}
		}
		policy.BlockedMCCs = mccs
	}
	if req.Timezone != "" {
		tz := strings.TrimSpace(req.Timezone)
		if _, tzErr := time.LoadLocation(tz); tzErr != nil {
			return Policy{}, errorf(ErrorCodeInvalidArgument, "invalid IANA timezone")
		}
		policy.Timezone = tz
	}
	if ceilingVal, hasCeiling, err := s.loadConstitutionCeiling(ctx, ownerID); err != nil {
		return Policy{}, err
	} else if hasCeiling {
		if err := checkPolicyAgainstConstitutionCeiling(&ceilingVal, &policy); err != nil {
			return Policy{}, err
		}
	}
	policy.UpdatedAt = now
	if err := s.store.UpsertPolicy(ctx, &policy); err != nil {
		return Policy{}, err
	}
	s.notifyChange(ctx)
	return policy, nil
}

func (s *Service) DraftDispute(ctx context.Context, ownerID string, req *DraftDisputeRequest) (Dispute, error) {
	if req == nil || strings.TrimSpace(req.OrderID) == "" || strings.TrimSpace(req.Reason) == "" {
		return Dispute{}, errorf(ErrorCodeInvalidArgument, "order_id and reason are required")
	}
	if !isValidDisputeKind(req.Kind) {
		return Dispute{}, errorf(ErrorCodeInvalidArgument, "invalid dispute kind")
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), "owner")
	order, found, err := s.store.GetOrder(ctx, ownerID, strings.TrimSpace(req.OrderID))
	if err != nil {
		return Dispute{}, err
	}
	if !found {
		return Dispute{}, errorf(ErrorCodeOrderNotFound, "purchase order not found")
	}
	evidenceMap := map[string]any{
		"order_id":        order.ID,
		"order_digest":    order.OrderDigest,
		"merchant_name":   order.MerchantName,
		"merchant_domain": order.MerchantDomain,
	}
	if receipt, ok, rErr := s.store.GetReceiptByOrder(ctx, order.ID); rErr == nil && ok {
		evidenceMap["issuer_tx_id"] = receipt.IssuerTxID
		evidenceMap["action_receipt_id"] = receipt.ActionReceiptID
		evidenceMap["charged_minor"] = receipt.ChargedMinor
		evidenceMap["currency"] = receipt.Currency
	}
	for k, v := range req.Evidence {
		evidenceMap[k] = v
	}
	evidenceJSON, err := json.Marshal(evidenceMap)
	if err != nil {
		return Dispute{}, fmt.Errorf("encode dispute evidence: %w", err)
	}
	now := s.clock.Now().UTC()
	dispute := Dispute{
		ID:           newID("dsp"),
		OrderID:      order.ID,
		Kind:         req.Kind,
		Status:       DisputeRecordDraft,
		Reason:       strings.TrimSpace(req.Reason),
		EvidenceJSON: evidenceJSON,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.store.CreateDispute(ctx, &dispute); err != nil {
		return Dispute{}, err
	}
	if order.DisputeStatus == DisputeStatusNone {
		_ = s.store.UpdateOrderDisputeStatus(ctx, order.ID, DisputeStatusDraft, now)
	}
	return dispute, nil
}

func (s *Service) SubmitDispute(ctx context.Context, ownerID string, req *SubmitDisputeRequest) (Dispute, error) {
	if req == nil || strings.TrimSpace(req.DisputeID) == "" {
		return Dispute{}, errorf(ErrorCodeInvalidArgument, "dispute_id is required")
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), "owner")
	dispute, found, err := s.store.GetDispute(ctx, strings.TrimSpace(req.DisputeID))
	if err != nil {
		return Dispute{}, err
	}
	if !found {
		return Dispute{}, errorf(ErrorCodeOrderNotFound, "purchase dispute not found")
	}
	if dispute.Status != DisputeRecordDraft {
		return Dispute{}, errorf(ErrorCodeOrderMismatch, "dispute is not in draft state")
	}
	order, ok, err := s.store.GetOrder(ctx, ownerID, dispute.OrderID)
	if err != nil {
		return Dispute{}, err
	}
	if !ok {
		return Dispute{}, errorf(ErrorCodeOrderNotFound, "purchase order not found")
	}
	if s.disputeSubmitter == nil {
		return Dispute{}, errorf(ErrorCodeCheckoutFailed, "dispute submission adapter is not configured")
	}
	ref, subErr := s.disputeSubmitter.SubmitDispute(ctx, &order, &dispute)
	if subErr != nil {
		return Dispute{}, errorf(ErrorCodeCheckoutFailed, "submit dispute failed: %s", scrubCardData(subErr.Error(), nil))
	}
	externalCaseRef := strings.TrimSpace(ref)
	if externalCaseRef == "" {
		return Dispute{}, errorf(ErrorCodeCheckoutFailed, "dispute submission returned empty case reference")
	}
	now := s.clock.Now().UTC()
	if err := s.store.UpdateDisputeStatus(ctx, dispute.ID, DisputeRecordSubmitted, req.EffectIntentID, externalCaseRef, now); err != nil {
		return Dispute{}, err
	}
	if err := s.store.UpdateOrderDisputeStatus(ctx, order.ID, DisputeStatusSubmitted, now); err != nil {
		return Dispute{}, err
	}
	dispute.Status = DisputeRecordSubmitted
	dispute.EffectIntentID = req.EffectIntentID
	dispute.ExternalCaseRef = externalCaseRef
	dispute.UpdatedAt = now
	return dispute, nil
}

func (s *Service) ObserveDeliveries(ctx context.Context, since time.Time) ([]DeliveryObservation, error) {
	orders, err := s.store.ListActiveDeliveries(ctx, 100)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now().UTC()
	var observations []DeliveryObservation
	for i := range orders {
		o := orders[i]
		if o.DisputeStatus == DisputeStatusAnomalyDetected && o.UpdatedAt.After(since) {
			observations = append(observations, DeliveryObservation{
				OrderID:        o.ID,
				MerchantName:   o.MerchantName,
				DeliveryStatus: o.DeliveryStatus,
				DisputeStatus:  o.DisputeStatus,
				Priority:       "urgent",
				Title:          "Charge anomaly on " + o.MerchantName,
				Summary:        "Single-use virtual card reported an unexpected charge; dispute draft created.",
				OccurredAt:     o.UpdatedAt,
			})
		}
		conn := s.findConnector(o.MerchantDomain, o.ConnectorID)
		if conn == nil || o.MerchantOrderRef == "" {
			continue
		}
		upd, uErr := conn.FetchDeliveryStatus(ctx, o.MerchantOrderRef)
		if uErr != nil || upd == nil || upd.DeliveryStatus == "" {
			continue
		}
		changed := upd.DeliveryStatus != o.DeliveryStatus || (upd.TrackingNumber != "" && upd.TrackingNumber != o.TrackingNumber)
		if !changed {
			continue
		}
		if err := s.store.UpdateOrderDelivery(ctx, o.ID, upd.DeliveryStatus, upd.TrackingNumber, upd.TrackingCarrier, now); err != nil {
			continue
		}
		priority := "info"
		if upd.DeliveryStatus == DeliveryStatusException {
			priority = "warning"
		}
		occ := upd.UpdatedAt
		if occ.IsZero() {
			occ = now
		}
		observations = append(observations, DeliveryObservation{
			OrderID:        o.ID,
			MerchantName:   o.MerchantName,
			DeliveryStatus: upd.DeliveryStatus,
			DisputeStatus:  o.DisputeStatus,
			TrackingNumber: cmp.Or(upd.TrackingNumber, o.TrackingNumber),
			Carrier:        cmp.Or(upd.TrackingCarrier, o.TrackingCarrier),
			Priority:       priority,
			Title:          fmt.Sprintf("%s order %s", o.MerchantName, strings.ReplaceAll(upd.DeliveryStatus, "_", " ")),
			Summary:        cmp.Or(strings.TrimSpace(upd.Summary), fmt.Sprintf("Delivery status updated to %s.", upd.DeliveryStatus)),
			OccurredAt:     occ,
		})
	}
	return observations, nil
}

func (s *Service) findConnector(merchantDomain, connectorID string) MerchantCheckoutPort {
	for _, conn := range s.connectors {
		if connectorID != "" && conn.ConnectorID() == connectorID {
			return conn
		}
	}
	for _, conn := range s.connectors {
		if conn.SupportsDomain(merchantDomain) {
			return conn
		}
	}
	return nil
}

func (s *Service) preCheckSpendLimits(ctx context.Context, ownerID string, policy *Policy, currency string, maxChargeMinor int64, now time.Time) error {
	if policy.PerPurchaseLimitMinor <= 0 || policy.DailyLimitMinor <= 0 || policy.MonthlyLimitMinor <= 0 {
		return errorf(ErrorCodeLimitExceeded, "purchase spend limits are not configured")
	}
	if maxChargeMinor > policy.PerPurchaseLimitMinor {
		return errorf(ErrorCodeLimitExceeded, "order max charge %d exceeds per-purchase limit %d", maxChargeMinor, policy.PerPurchaseLimitMinor)
	}
	usage, err := s.store.ComputeSpendUsage(ctx, ownerID, policy, now)
	if err != nil {
		return err
	}
	if maxChargeMinor > usage.DailyRemainingMinor {
		return errorf(ErrorCodeLimitExceeded, "order max charge %d exceeds remaining daily limit %d", maxChargeMinor, usage.DailyRemainingMinor)
	}
	if maxChargeMinor > usage.MonthlyRemainingMinor {
		return errorf(ErrorCodeLimitExceeded, "order max charge %d exceeds remaining monthly limit %d", maxChargeMinor, usage.MonthlyRemainingMinor)
	}
	if ceilingVal, hasCeiling, err := s.loadConstitutionCeiling(ctx, ownerID); err != nil {
		return err
	} else if hasCeiling {
		if err := checkOrderAgainstConstitutionCeiling(&ceilingVal, currency, maxChargeMinor, usage.DailyUsedMinor, usage.MonthlyUsedMinor); err != nil {
			return err
		}
	}
	return nil
}

func validateOrderAgainstPolicy(policy *Policy, merchantDomain, merchantMCC, currency string) error {
	if len(policy.AllowedCurrencies) > 0 && !slices.Contains(policy.AllowedCurrencies, currency) {
		return errorf(ErrorCodePolicyDenied, "currency %s is not in allowed_currencies", currency)
	}
	for _, blocked := range policy.BlockedMerchants {
		b := strings.ToLower(strings.TrimSpace(blocked))
		if b != "" && (merchantDomain == b || strings.HasSuffix(merchantDomain, "."+b)) {
			return errorf(ErrorCodePolicyDenied, "merchant %s is blocked by purchase policy", merchantDomain)
		}
	}
	if merchantMCC != "" && slices.Contains(policy.BlockedMCCs, merchantMCC) {
		return errorf(ErrorCodePolicyDenied, "merchant category %s is blocked by purchase policy", merchantMCC)
	}
	return nil
}

func isValidDisputeKind(kind string) bool {
	switch kind {
	case DisputeKindReturn, DisputeKindDoubleCharge, DisputeKindOvercharge, DisputeKindNotDelivered, DisputeKindDamaged, DisputeKindOther:
		return true
	default:
		return false
	}
}

func newID(prefix string) string {
	return prefix + "_" + strings.ToLower(rand.Text())[:16]
}

func sumOrderComponents(parts ...int64) (int64, error) {
	var total int64
	for _, p := range parts {
		if p < 0 {
			return 0, errorf(ErrorCodeInvalidArgument, "order monetary component must be non-negative")
		}
		if math.MaxInt64-total < p {
			return 0, errorf(ErrorCodeInvalidArgument, "order monetary components overflow")
		}
		total += p
	}
	return total, nil
}
