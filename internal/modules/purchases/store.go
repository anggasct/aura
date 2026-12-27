package purchases

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "database is required")
	}
	return &Store{db: db}, nil
}

func defaultPolicy(ownerID string, now time.Time) Policy {
	return Policy{
		OwnerID:               ownerID,
		BaseCurrency:          "USD",
		PerPurchaseLimitMinor: 0,
		DailyLimitMinor:       0,
		MonthlyLimitMinor:     0,
		DefaultToleranceBps:   200,
		AllowedCurrencies:     []string{"USD"},
		BlockedMerchants:      []string{},
		BlockedMCCs:           []string{},
		Timezone:              "UTC",
		UpdatedAt:             now.UTC(),
	}
}

func (s *Store) GetPolicy(ctx context.Context, ownerID string, now time.Time) (Policy, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT owner_id, base_currency, per_purchase_limit_minor, daily_limit_minor, monthly_limit_minor,
		       default_tolerance_bps, allowed_currencies_json, blocked_merchants_json, blocked_mccs_json,
		       timezone, updated_at
		FROM purchase_policy
		WHERE id = 1`)
	var p Policy
	var allowedJSON, blockedMerchantsJSON, blockedMCCsJSON, updatedAt string
	err := row.Scan(
		&p.OwnerID, &p.BaseCurrency, &p.PerPurchaseLimitMinor, &p.DailyLimitMinor, &p.MonthlyLimitMinor,
		&p.DefaultToleranceBps, &allowedJSON, &blockedMerchantsJSON, &blockedMCCsJSON,
		&p.Timezone, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultPolicy(ownerID, now), nil
	}
	if err != nil {
		return Policy{}, fmt.Errorf("read purchase policy: %w", err)
	}
	if err := json.Unmarshal([]byte(allowedJSON), &p.AllowedCurrencies); err != nil {
		return Policy{}, fmt.Errorf("decode allowed_currencies_json: %w", err)
	}
	if err := json.Unmarshal([]byte(blockedMerchantsJSON), &p.BlockedMerchants); err != nil {
		return Policy{}, fmt.Errorf("decode blocked_merchants_json: %w", err)
	}
	if err := json.Unmarshal([]byte(blockedMCCsJSON), &p.BlockedMCCs); err != nil {
		return Policy{}, fmt.Errorf("decode blocked_mccs_json: %w", err)
	}
	parsed, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return Policy{}, fmt.Errorf("parse policy updated_at: %w", err)
	}
	p.UpdatedAt = parsed.UTC()
	return p, nil
}

func (s *Store) UpsertPolicy(ctx context.Context, p *Policy) error {
	if p == nil {
		return errorf(ErrorCodeInvalidArgument, "policy must not be nil")
	}
	allowedJSON, err := json.Marshal(nonNilStrings(p.AllowedCurrencies))
	if err != nil {
		return fmt.Errorf("encode allowed_currencies: %w", err)
	}
	blockedMerchantsJSON, err := json.Marshal(nonNilStrings(p.BlockedMerchants))
	if err != nil {
		return fmt.Errorf("encode blocked_merchants: %w", err)
	}
	blockedMCCsJSON, err := json.Marshal(nonNilStrings(p.BlockedMCCs))
	if err != nil {
		return fmt.Errorf("encode blocked_mccs: %w", err)
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO purchase_policy (
			id, owner_id, base_currency, per_purchase_limit_minor, daily_limit_minor, monthly_limit_minor,
			default_tolerance_bps, allowed_currencies_json, blocked_merchants_json, blocked_mccs_json,
			timezone, updated_at
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			owner_id = excluded.owner_id,
			base_currency = excluded.base_currency,
			per_purchase_limit_minor = excluded.per_purchase_limit_minor,
			daily_limit_minor = excluded.daily_limit_minor,
			monthly_limit_minor = excluded.monthly_limit_minor,
			default_tolerance_bps = excluded.default_tolerance_bps,
			allowed_currencies_json = excluded.allowed_currencies_json,
			blocked_merchants_json = excluded.blocked_merchants_json,
			blocked_mccs_json = excluded.blocked_mccs_json,
			timezone = excluded.timezone,
			updated_at = excluded.updated_at`,
		p.OwnerID, p.BaseCurrency, p.PerPurchaseLimitMinor, p.DailyLimitMinor, p.MonthlyLimitMinor,
		p.DefaultToleranceBps, string(allowedJSON), string(blockedMerchantsJSON), string(blockedMCCsJSON),
		p.Timezone, p.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("upsert purchase policy: %w", err)
	}
	return nil
}

const orderColumns = `
	id, owner_id, session_id, goal_id, status,
	merchant_name, merchant_domain, merchant_mcc, checkout_mode, checkout_url, connector_id,
	currency, subtotal_minor, shipping_minor, tax_minor, fees_minor, total_minor, tolerance_bps, max_charge_minor,
	line_items_json, shipping_address_summary, shipping_address_hash, estimated_delivery, return_policy_summary,
	order_digest, tainted, taint_source, approval_token_id, effect_intent_id, merchant_order_ref,
	delivery_status, tracking_number, tracking_carrier, dispute_status,
	anomaly_severity, anomaly_checked_at, anomaly_ack_at, failure_code,
	expires_at, created_at, updated_at`

func scanOrder(scanner interface{ Scan(dest ...any) error }) (Order, error) {
	var o Order
	var lineItemsJSON string
	var tainted int
	var expiresAt, createdAt, updatedAt string
	err := scanner.Scan(
		&o.ID, &o.OwnerID, &o.SessionID, &o.GoalID, &o.Status,
		&o.MerchantName, &o.MerchantDomain, &o.MerchantMCC, &o.CheckoutMode, &o.CheckoutURL, &o.ConnectorID,
		&o.Currency, &o.SubtotalMinor, &o.ShippingMinor, &o.TaxMinor, &o.FeesMinor, &o.TotalMinor, &o.ToleranceBps, &o.MaxChargeMinor,
		&lineItemsJSON, &o.ShippingAddressSummary, &o.ShippingAddressHash, &o.EstimatedDelivery, &o.ReturnPolicySummary,
		&o.OrderDigest, &tainted, &o.TaintSource, &o.ApprovalTokenID, &o.EffectIntentID, &o.MerchantOrderRef,
		&o.DeliveryStatus, &o.TrackingNumber, &o.TrackingCarrier, &o.DisputeStatus,
		&o.AnomalySeverity, &o.AnomalyCheckedAt, &o.AnomalyAckAt, &o.FailureCode,
		&expiresAt, &createdAt, &updatedAt,
	)
	if err != nil {
		return Order{}, err
	}
	o.Tainted = tainted != 0
	if err := json.Unmarshal([]byte(lineItemsJSON), &o.LineItems); err != nil {
		return Order{}, fmt.Errorf("decode line_items_json: %w", err)
	}
	if o.ExpiresAt, err = parseTimeRFC3339(expiresAt); err != nil {
		return Order{}, fmt.Errorf("parse order expires_at: %w", err)
	}
	if o.CreatedAt, err = parseTimeRFC3339(createdAt); err != nil {
		return Order{}, fmt.Errorf("parse order created_at: %w", err)
	}
	if o.UpdatedAt, err = parseTimeRFC3339(updatedAt); err != nil {
		return Order{}, fmt.Errorf("parse order updated_at: %w", err)
	}
	return o, nil
}

func (s *Store) CreateOrder(ctx context.Context, o *Order) error {
	if o == nil {
		return errorf(ErrorCodeInvalidArgument, "order must not be nil")
	}
	items := o.LineItems
	if items == nil {
		items = []LineItem{}
	}
	lineItemsJSON, err := json.Marshal(items)
	if err != nil {
		return fmt.Errorf("encode line_items: %w", err)
	}
	tainted := 0
	if o.Tainted {
		tainted = 1
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO purchase_order (`+orderColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		o.ID, o.OwnerID, o.SessionID, o.GoalID, o.Status,
		o.MerchantName, o.MerchantDomain, o.MerchantMCC, o.CheckoutMode, o.CheckoutURL, o.ConnectorID,
		o.Currency, o.SubtotalMinor, o.ShippingMinor, o.TaxMinor, o.FeesMinor, o.TotalMinor, o.ToleranceBps, o.MaxChargeMinor,
		string(lineItemsJSON), o.ShippingAddressSummary, o.ShippingAddressHash, o.EstimatedDelivery, o.ReturnPolicySummary,
		o.OrderDigest, tainted, o.TaintSource, o.ApprovalTokenID, o.EffectIntentID, o.MerchantOrderRef,
		o.DeliveryStatus, o.TrackingNumber, o.TrackingCarrier, o.DisputeStatus,
		o.AnomalySeverity, o.AnomalyCheckedAt, o.AnomalyAckAt, o.FailureCode,
		o.ExpiresAt.UTC().Format(time.RFC3339Nano),
		o.CreatedAt.UTC().Format(time.RFC3339Nano),
		o.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return classifyWriteErr("create purchase order", err)
	}
	return nil
}

func (s *Store) GetOrder(ctx context.Context, ownerID, orderID string) (Order, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+orderColumns+` FROM purchase_order WHERE id = ? AND owner_id = ?`, orderID, ownerID)
	o, err := scanOrder(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Order{}, false, nil
	}
	if err != nil {
		return Order{}, false, fmt.Errorf("get purchase order: %w", err)
	}
	return o, true, nil
}

func (s *Store) ListOrders(ctx context.Context, ownerID string, filter ListOrdersFilter) ([]Order, error) {
	if filter.Limit < 0 || filter.Offset < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit and offset must be non-negative")
	}
	limit := filter.Limit
	if limit == 0 || limit > 200 {
		limit = 50
	}
	query := `SELECT ` + orderColumns + ` FROM purchase_order WHERE owner_id = ?`
	args := []any{ownerID}
	if s := strings.TrimSpace(filter.Status); s != "" {
		query += ` AND status = ?`
		args = append(args, s)
	}
	if d := strings.TrimSpace(filter.DeliveryStatus); d != "" {
		query += ` AND delivery_status = ?`
		args = append(args, d)
	}
	if g := strings.TrimSpace(filter.GoalID); g != "" {
		query += ` AND goal_id = ?`
		args = append(args, g)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, filter.Offset)

	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list purchase orders: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Order
	for rows.Next() {
		o, sErr := scanOrder(rows)
		if sErr != nil {
			return nil, fmt.Errorf("scan purchase order: %w", sErr)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate purchase orders: %w", err)
	}
	return out, nil
}

func (s *Store) ListReconcilingOrders(ctx context.Context, limit int) ([]Order, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+orderColumns+` FROM purchase_order WHERE status = ? ORDER BY updated_at ASC LIMIT ?`,
		OrderStatusReconciling, limit)
	if err != nil {
		return nil, fmt.Errorf("list reconciling orders: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Order
	for rows.Next() {
		o, sErr := scanOrder(rows)
		if sErr != nil {
			return nil, fmt.Errorf("scan reconciling order: %w", sErr)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate reconciling orders: %w", err)
	}
	return out, nil
}

func (s *Store) ListActiveDeliveries(ctx context.Context, limit int) ([]Order, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT `+orderColumns+`
		FROM purchase_order
		WHERE status = ? AND delivery_status NOT IN (?, ?)
		ORDER BY updated_at ASC
		LIMIT ?`,
		OrderStatusPaid, DeliveryStatusDelivered, DeliveryStatusReturned, limit)
	if err != nil {
		return nil, fmt.Errorf("list active deliveries: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Order
	for rows.Next() {
		o, sErr := scanOrder(rows)
		if sErr != nil {
			return nil, fmt.Errorf("scan active delivery order: %w", sErr)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active delivery orders: %w", err)
	}
	return out, nil
}

func (s *Store) UpdateOrderState(ctx context.Context, orderID, status, failureCode, approvalTokenID, effectIntentID, merchantOrderRef string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE purchase_order
		SET status = ?,
		    failure_code = ?,
		    approval_token_id = COALESCE(NULLIF(?, ''), approval_token_id),
		    effect_intent_id = COALESCE(NULLIF(?, ''), effect_intent_id),
		    merchant_order_ref = COALESCE(NULLIF(?, ''), merchant_order_ref),
		    updated_at = ?
		WHERE id = ?`,
		status, failureCode, approvalTokenID, effectIntentID, merchantOrderRef, now.UTC().Format(time.RFC3339Nano), orderID,
	)
	if err != nil {
		return fmt.Errorf("update purchase order state: %w", err)
	}
	return nil
}

func (s *Store) UpdateOrderDelivery(ctx context.Context, orderID, deliveryStatus, trackingNumber, trackingCarrier string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE purchase_order
		SET delivery_status = ?,
		    tracking_number = COALESCE(NULLIF(?, ''), tracking_number),
		    tracking_carrier = COALESCE(NULLIF(?, ''), tracking_carrier),
		    updated_at = ?
		WHERE id = ?`,
		deliveryStatus, trackingNumber, trackingCarrier, now.UTC().Format(time.RFC3339Nano), orderID,
	)
	if err != nil {
		return fmt.Errorf("update purchase order delivery: %w", err)
	}
	return nil
}

func (s *Store) UpdateOrderDisputeStatus(ctx context.Context, orderID, disputeStatus string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE purchase_order
		SET dispute_status = ?, updated_at = ?
		WHERE id = ?`,
		disputeStatus, now.UTC().Format(time.RFC3339Nano), orderID,
	)
	if err != nil {
		return fmt.Errorf("update purchase order dispute status: %w", err)
	}
	return nil
}

func (s *Store) UpdateOrderAnomaly(ctx context.Context, orderID, disputeStatus, severity, checkedAt string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE purchase_order
		SET dispute_status = ?, anomaly_severity = ?, anomaly_checked_at = ?, updated_at = ?
		WHERE id = ?`,
		disputeStatus, severity, checkedAt, now.UTC().Format(time.RFC3339Nano), orderID,
	)
	if err != nil {
		return fmt.Errorf("update purchase order anomaly: %w", err)
	}
	return nil
}

func (s *Store) MarkOrderAnomalyChecked(ctx context.Context, orderID, checkedAt string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE purchase_order
		SET anomaly_checked_at = ?
		WHERE id = ?`,
		checkedAt, orderID,
	)
	if err != nil {
		return fmt.Errorf("mark purchase order anomaly checked: %w", err)
	}
	return nil
}

func (s *Store) AckOrderAnomaly(ctx context.Context, orderID, ackAt string, now time.Time) error {
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		nowStr := now.UTC().Format(time.RFC3339Nano)
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE purchase_order
			SET dispute_status = ?, anomaly_ack_at = ?, updated_at = ?
			WHERE id = ?`,
			DisputeStatusResolved, ackAt, nowStr, orderID,
		); err != nil {
			return fmt.Errorf("ack purchase order anomaly: %w", err)
		}
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE purchase_dispute
			SET status = ?, updated_at = ?
			WHERE order_id = ? AND status = ?`,
			DisputeRecordResolved, nowStr, orderID, DisputeRecordDraft,
		); err != nil {
			return fmt.Errorf("resolve draft disputes on anomaly ack: %w", err)
		}
		return nil
	})
}

func (s *Store) ListPaidOrdersForAnomalySweep(ctx context.Context, minCreatedAt, checkedBefore time.Time, limit int) ([]Order, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT `+orderColumns+`
		FROM purchase_order
		WHERE status = ? AND created_at >= ? AND anomaly_ack_at = '' AND (anomaly_checked_at = '' OR anomaly_checked_at <= ?)
		ORDER BY anomaly_checked_at ASC, created_at DESC
		LIMIT ?`,
		OrderStatusPaid,
		minCreatedAt.UTC().Format(time.RFC3339Nano),
		checkedBefore.UTC().Format(time.RFC3339Nano),
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list paid orders for anomaly sweep: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Order
	for rows.Next() {
		o, sErr := scanOrder(rows)
		if sErr != nil {
			return nil, fmt.Errorf("scan paid order for anomaly sweep: %w", sErr)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate paid orders for anomaly sweep: %w", err)
	}
	return out, nil
}

func (s *Store) CreateVirtualCard(ctx context.Context, card *VirtualCard) error {
	if card == nil {
		return errorf(ErrorCodeInvalidArgument, "virtual card must not be nil")
	}
	closedAt := ""
	if !card.ClosedAt.IsZero() {
		closedAt = card.ClosedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO purchase_virtual_card (
			id, order_id, provider, external_card_id, brand, last4, exp_month, exp_year,
			currency, max_charge_minor, status, close_reason, expires_at, closed_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		card.ID, card.OrderID, card.Provider, card.ExternalCardID, card.Brand, card.Last4, card.ExpMonth, card.ExpYear,
		card.Currency, card.MaxChargeMinor, card.Status, card.CloseReason,
		card.ExpiresAt.UTC().Format(time.RFC3339Nano), closedAt, card.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return classifyWriteErr("create virtual card", err)
	}
	return nil
}

func scanVirtualCard(scanner interface{ Scan(dest ...any) error }) (VirtualCard, error) {
	var c VirtualCard
	var expiresAt, closedAt, createdAt string
	err := scanner.Scan(
		&c.ID, &c.OrderID, &c.Provider, &c.ExternalCardID, &c.Brand, &c.Last4, &c.ExpMonth, &c.ExpYear,
		&c.Currency, &c.MaxChargeMinor, &c.Status, &c.CloseReason, &expiresAt, &closedAt, &createdAt,
	)
	if err != nil {
		return VirtualCard{}, err
	}
	if c.ExpiresAt, err = parseTimeRFC3339(expiresAt); err != nil {
		return VirtualCard{}, fmt.Errorf("parse virtual card expires_at: %w", err)
	}
	if closedAt != "" {
		if c.ClosedAt, err = parseTimeRFC3339(closedAt); err != nil {
			return VirtualCard{}, fmt.Errorf("parse virtual card closed_at: %w", err)
		}
	}
	if c.CreatedAt, err = parseTimeRFC3339(createdAt); err != nil {
		return VirtualCard{}, fmt.Errorf("parse virtual card created_at: %w", err)
	}
	return c, nil
}

func (s *Store) GetVirtualCardByOrder(ctx context.Context, orderID string) (VirtualCard, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, order_id, provider, external_card_id, brand, last4, exp_month, exp_year,
		       currency, max_charge_minor, status, close_reason, expires_at, closed_at, created_at
		FROM purchase_virtual_card
		WHERE order_id = ?`, orderID)
	c, err := scanVirtualCard(row)
	if errors.Is(err, sql.ErrNoRows) {
		return VirtualCard{}, false, nil
	}
	if err != nil {
		return VirtualCard{}, false, fmt.Errorf("get virtual card by order: %w", err)
	}
	return c, true, nil
}

func (s *Store) MarkVirtualCardStatus(ctx context.Context, cardID, status, closeReason string, closedAt time.Time) error {
	closedStr := ""
	if !closedAt.IsZero() {
		closedStr = closedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE purchase_virtual_card
		SET status = ?,
		    close_reason = COALESCE(NULLIF(?, ''), close_reason),
		    closed_at = COALESCE(NULLIF(?, ''), closed_at)
		WHERE id = ?`,
		status, closeReason, closedStr, cardID,
	)
	if err != nil {
		return fmt.Errorf("update virtual card status: %w", err)
	}
	return nil
}

func (s *Store) ListExpiredActiveCards(ctx context.Context, now time.Time, limit int) ([]VirtualCard, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, order_id, provider, external_card_id, brand, last4, exp_month, exp_year,
		       currency, max_charge_minor, status, close_reason, expires_at, closed_at, created_at
		FROM purchase_virtual_card
		WHERE status = ? AND expires_at <= ?
		ORDER BY expires_at ASC
		LIMIT ?`,
		CardStatusActive, now.UTC().Format(time.RFC3339Nano), limit)
	if err != nil {
		return nil, fmt.Errorf("list expired active cards: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []VirtualCard
	for rows.Next() {
		c, sErr := scanVirtualCard(rows)
		if sErr != nil {
			return nil, fmt.Errorf("scan expired active card: %w", sErr)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate expired active cards: %w", err)
	}
	return out, nil
}

func (s *Store) ComputeSpendUsage(ctx context.Context, ownerID string, policy *Policy, now time.Time) (SpendUsage, error) {
	if policy == nil {
		return SpendUsage{}, errorf(ErrorCodeInvalidArgument, "policy must not be nil")
	}
	dayStart, monthStart := ownerWindowStarts(policy.Timezone, now)
	dailyUsed, err := s.sumLedgerSince(ctx, ownerID, dayStart)
	if err != nil {
		return SpendUsage{}, err
	}
	monthlyUsed, err := s.sumLedgerSince(ctx, ownerID, monthStart)
	if err != nil {
		return SpendUsage{}, err
	}
	return SpendUsage{
		Currency:              policy.BaseCurrency,
		Timezone:              policy.Timezone,
		PerPurchaseLimitMinor: policy.PerPurchaseLimitMinor,
		DailyLimitMinor:       policy.DailyLimitMinor,
		DailyUsedMinor:        dailyUsed,
		DailyRemainingMinor:   max(policy.DailyLimitMinor-dailyUsed, 0),
		MonthlyLimitMinor:     policy.MonthlyLimitMinor,
		MonthlyUsedMinor:      monthlyUsed,
		MonthlyRemainingMinor: max(policy.MonthlyLimitMinor-monthlyUsed, 0),
	}, nil
}

func (s *Store) ReserveSpendAtomic(ctx context.Context, ledgerID, ownerID, orderID, currency string, reserveMinor int64, now time.Time) (SpendUsage, error) {
	return s.ReserveSpendAtomicWithCeiling(ctx, ledgerID, ownerID, orderID, currency, reserveMinor, nil, now)
}

func (s *Store) ReserveSpendAtomicWithCeiling(ctx context.Context, ledgerID, ownerID, orderID, currency string, reserveMinor int64, ceiling *ConstitutionCeiling, now time.Time) (SpendUsage, error) {
	if reserveMinor <= 0 {
		return SpendUsage{}, errorf(ErrorCodeInvalidArgument, "reserve_minor must be positive")
	}
	var usage SpendUsage
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		policy, pErr := s.GetPolicy(txCtx, ownerID, now)
		if pErr != nil {
			return pErr
		}
		if policy.PerPurchaseLimitMinor <= 0 || policy.DailyLimitMinor <= 0 || policy.MonthlyLimitMinor <= 0 {
			return errorf(ErrorCodeLimitExceeded, "purchase spend limits are not configured (default 0 fails closed)")
		}
		if reserveMinor > policy.PerPurchaseLimitMinor {
			return errorf(ErrorCodeLimitExceeded, "order max charge %d exceeds per-purchase limit %d", reserveMinor, policy.PerPurchaseLimitMinor)
		}
		curUsage, uErr := s.ComputeSpendUsage(txCtx, ownerID, &policy, now)
		if uErr != nil {
			return uErr
		}
		if math.MaxInt64-curUsage.DailyUsedMinor < reserveMinor || curUsage.DailyUsedMinor+reserveMinor > policy.DailyLimitMinor {
			return errorf(ErrorCodeLimitExceeded, "order max charge %d exceeds remaining daily limit %d", reserveMinor, curUsage.DailyRemainingMinor)
		}
		if math.MaxInt64-curUsage.MonthlyUsedMinor < reserveMinor || curUsage.MonthlyUsedMinor+reserveMinor > policy.MonthlyLimitMinor {
			return errorf(ErrorCodeLimitExceeded, "order max charge %d exceeds remaining monthly limit %d", reserveMinor, curUsage.MonthlyRemainingMinor)
		}
		if ceiling != nil && ceiling.Active {
			if err := checkOrderAgainstConstitutionCeiling(ceiling, currency, reserveMinor, curUsage.DailyUsedMinor, curUsage.MonthlyUsedMinor); err != nil {
				return err
			}
		}
		_, execErr := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			INSERT INTO purchase_spend_ledger (
				id, owner_id, order_id, currency, reserved_minor, settled_minor, state, created_at, settled_at
			) VALUES (?, ?, ?, ?, ?, 0, ?, ?, '')`,
			ledgerID, ownerID, orderID, currency, reserveMinor, LedgerStateReserved, now.UTC().Format(time.RFC3339Nano),
		)
		if execErr != nil {
			return classifyWriteErr("reserve spend ledger", execErr)
		}
		curUsage.DailyUsedMinor += reserveMinor
		curUsage.DailyRemainingMinor = max(policy.DailyLimitMinor-curUsage.DailyUsedMinor, 0)
		curUsage.MonthlyUsedMinor += reserveMinor
		curUsage.MonthlyRemainingMinor = max(policy.MonthlyLimitMinor-curUsage.MonthlyUsedMinor, 0)
		usage = curUsage
		return nil
	})
	if err != nil {
		return SpendUsage{}, err
	}
	return usage, nil
}

func (s *Store) SumSpendForCurrency(ctx context.Context, ownerID, currency string, now time.Time) (dailyUsed, monthlyUsed int64, err error) {
	policy, err := s.GetPolicy(ctx, ownerID, now)
	if err != nil {
		return 0, 0, err
	}
	dayStart, monthStart := ownerWindowStarts(policy.Timezone, now)
	cur := strings.ToUpper(strings.TrimSpace(currency))
	dailyUsed, err = s.sumLedgerSinceCurrency(ctx, ownerID, cur, dayStart)
	if err != nil {
		return 0, 0, err
	}
	monthlyUsed, err = s.sumLedgerSinceCurrency(ctx, ownerID, cur, monthStart)
	if err != nil {
		return 0, 0, err
	}
	return dailyUsed, monthlyUsed, nil
}

func (s *Store) sumLedgerSinceCurrency(ctx context.Context, ownerID, currency string, since time.Time) (int64, error) {
	query := `
		SELECT state, reserved_minor, settled_minor
		FROM purchase_spend_ledger
		WHERE owner_id = ? AND state IN (?, ?) AND created_at >= ?`
	args := []any{ownerID, LedgerStateReserved, LedgerStateSettled, since.UTC().Format(time.RFC3339Nano)}
	if currency != "" {
		query += ` AND currency = ?`
		args = append(args, currency)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("sum spend ledger by currency: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var total int64
	for rows.Next() {
		var state string
		var reserved, settled int64
		if sErr := rows.Scan(&state, &reserved, &settled); sErr != nil {
			return 0, fmt.Errorf("scan spend ledger row: %w", sErr)
		}
		amount := reserved
		if state == LedgerStateSettled {
			amount = settled
		}
		if amount < 0 {
			return 0, errorf(ErrorCodeInvalidArgument, "corrupt negative ledger amount")
		}
		if math.MaxInt64-total < amount {
			return 0, errorf(ErrorCodeLimitExceeded, "spend ledger total overflow")
		}
		total += amount
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate spend ledger: %w", err)
	}
	return total, nil
}

func (s *Store) SettleSpend(ctx context.Context, orderID string, settledMinor int64, now time.Time) error {
	if settledMinor < 0 {
		return errorf(ErrorCodeInvalidArgument, "settled_minor must be non-negative")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE purchase_spend_ledger
		SET state = ?, settled_minor = ?, settled_at = ?
		WHERE order_id = ? AND state IN (?, ?)`,
		LedgerStateSettled, settledMinor, now.UTC().Format(time.RFC3339Nano), orderID, LedgerStateReserved, LedgerStateSettled,
	)
	if err != nil {
		return fmt.Errorf("settle spend ledger: %w", err)
	}
	return nil
}

func (s *Store) ReleaseSpend(ctx context.Context, orderID string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE purchase_spend_ledger
		SET state = ?, settled_at = ?
		WHERE order_id = ? AND state = ?`,
		LedgerStateReleased, now.UTC().Format(time.RFC3339Nano), orderID, LedgerStateReserved,
	)
	if err != nil {
		return fmt.Errorf("release spend ledger: %w", err)
	}
	return nil
}

func (s *Store) sumLedgerSince(ctx context.Context, ownerID string, since time.Time) (int64, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT state, reserved_minor, settled_minor
		FROM purchase_spend_ledger
		WHERE owner_id = ? AND state IN (?, ?) AND created_at >= ?`,
		ownerID, LedgerStateReserved, LedgerStateSettled, since.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return 0, fmt.Errorf("sum spend ledger: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var total int64
	for rows.Next() {
		var state string
		var reserved, settled int64
		if sErr := rows.Scan(&state, &reserved, &settled); sErr != nil {
			return 0, fmt.Errorf("scan spend ledger row: %w", sErr)
		}
		amount := reserved
		if state == LedgerStateSettled {
			amount = settled
		}
		if amount < 0 {
			return 0, errorf(ErrorCodeInvalidArgument, "corrupt negative ledger amount")
		}
		if math.MaxInt64-total < amount {
			return 0, errorf(ErrorCodeLimitExceeded, "spend ledger total overflow")
		}
		total += amount
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate spend ledger: %w", err)
	}
	return total, nil
}

func (s *Store) CreateReceipt(ctx context.Context, r *Receipt) error {
	if r == nil {
		return errorf(ErrorCodeInvalidArgument, "receipt must not be nil")
	}
	receiptJSON := string(r.ReceiptJSON)
	if receiptJSON == "" {
		receiptJSON = `{}`
	}
	if !json.Valid([]byte(receiptJSON)) {
		return errorf(ErrorCodeInvalidArgument, "receipt_json must be valid JSON")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO purchase_receipt (
			id, order_id, issuer_tx_id, charged_minor, currency, merchant_descriptor,
			action_receipt_id, artifact_id, receipt_json, recorded_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(order_id) DO UPDATE SET
			issuer_tx_id = COALESCE(NULLIF(excluded.issuer_tx_id, ''), purchase_receipt.issuer_tx_id),
			charged_minor = excluded.charged_minor,
			merchant_descriptor = COALESCE(NULLIF(excluded.merchant_descriptor, ''), purchase_receipt.merchant_descriptor),
			action_receipt_id = COALESCE(NULLIF(excluded.action_receipt_id, ''), purchase_receipt.action_receipt_id),
			artifact_id = COALESCE(NULLIF(excluded.artifact_id, ''), purchase_receipt.artifact_id),
			receipt_json = excluded.receipt_json`,
		r.ID, r.OrderID, r.IssuerTxID, r.ChargedMinor, r.Currency, r.MerchantDescriptor,
		r.ActionReceiptID, r.ArtifactID, receiptJSON, r.RecordedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("create purchase receipt: %w", err)
	}
	return nil
}

func (s *Store) GetReceiptByOrder(ctx context.Context, orderID string) (Receipt, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, order_id, issuer_tx_id, charged_minor, currency, merchant_descriptor,
		       action_receipt_id, artifact_id, receipt_json, recorded_at
		FROM purchase_receipt
		WHERE order_id = ?`, orderID)
	var r Receipt
	var receiptJSON, recordedAt string
	err := row.Scan(
		&r.ID, &r.OrderID, &r.IssuerTxID, &r.ChargedMinor, &r.Currency, &r.MerchantDescriptor,
		&r.ActionReceiptID, &r.ArtifactID, &receiptJSON, &recordedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, false, nil
	}
	if err != nil {
		return Receipt{}, false, fmt.Errorf("get purchase receipt: %w", err)
	}
	r.ReceiptJSON = json.RawMessage(receiptJSON)
	if r.RecordedAt, err = parseTimeRFC3339(recordedAt); err != nil {
		return Receipt{}, false, fmt.Errorf("parse receipt recorded_at: %w", err)
	}
	return r, true, nil
}

func (s *Store) CreateDispute(ctx context.Context, d *Dispute) error {
	if d == nil {
		return errorf(ErrorCodeInvalidArgument, "dispute must not be nil")
	}
	evidenceJSON := string(d.EvidenceJSON)
	if evidenceJSON == "" {
		evidenceJSON = `{}`
	}
	if !json.Valid([]byte(evidenceJSON)) {
		return errorf(ErrorCodeInvalidArgument, "evidence_json must be valid JSON")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO purchase_dispute (
			id, order_id, kind, status, reason, evidence_json, effect_intent_id, external_case_ref, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.OrderID, d.Kind, d.Status, d.Reason, evidenceJSON, d.EffectIntentID, d.ExternalCaseRef,
		d.CreatedAt.UTC().Format(time.RFC3339Nano), d.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return classifyWriteErr("create purchase dispute", err)
	}
	return nil
}

func scanDispute(scanner interface{ Scan(dest ...any) error }) (Dispute, error) {
	var d Dispute
	var evidenceJSON, createdAt, updatedAt string
	err := scanner.Scan(
		&d.ID, &d.OrderID, &d.Kind, &d.Status, &d.Reason, &evidenceJSON,
		&d.EffectIntentID, &d.ExternalCaseRef, &createdAt, &updatedAt,
	)
	if err != nil {
		return Dispute{}, err
	}
	d.EvidenceJSON = json.RawMessage(evidenceJSON)
	if d.CreatedAt, err = parseTimeRFC3339(createdAt); err != nil {
		return Dispute{}, fmt.Errorf("parse dispute created_at: %w", err)
	}
	if d.UpdatedAt, err = parseTimeRFC3339(updatedAt); err != nil {
		return Dispute{}, fmt.Errorf("parse dispute updated_at: %w", err)
	}
	return d, nil
}

func (s *Store) GetDispute(ctx context.Context, disputeID string) (Dispute, bool, error) {
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, order_id, kind, status, reason, evidence_json, effect_intent_id, external_case_ref, created_at, updated_at
		FROM purchase_dispute
		WHERE id = ?`, disputeID)
	d, err := scanDispute(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Dispute{}, false, nil
	}
	if err != nil {
		return Dispute{}, false, fmt.Errorf("get purchase dispute: %w", err)
	}
	return d, true, nil
}

func (s *Store) ListDisputesByOrder(ctx context.Context, orderID string) ([]Dispute, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, order_id, kind, status, reason, evidence_json, effect_intent_id, external_case_ref, created_at, updated_at
		FROM purchase_dispute
		WHERE order_id = ?
		ORDER BY created_at DESC, id DESC`, orderID)
	if err != nil {
		return nil, fmt.Errorf("list purchase disputes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Dispute
	for rows.Next() {
		d, sErr := scanDispute(rows)
		if sErr != nil {
			return nil, fmt.Errorf("scan purchase dispute: %w", sErr)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate purchase disputes: %w", err)
	}
	return out, nil
}

func (s *Store) UpdateDisputeStatus(ctx context.Context, disputeID, status, effectIntentID, externalCaseRef string, now time.Time) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE purchase_dispute
		SET status = ?,
		    effect_intent_id = COALESCE(NULLIF(?, ''), effect_intent_id),
		    external_case_ref = COALESCE(NULLIF(?, ''), external_case_ref),
		    updated_at = ?
		WHERE id = ?`,
		status, effectIntentID, externalCaseRef, now.UTC().Format(time.RFC3339Nano), disputeID,
	)
	if err != nil {
		return fmt.Errorf("update purchase dispute: %w", err)
	}
	return nil
}

func ownerWindowStarts(tzName string, now time.Time) (dayStart, monthStart time.Time) {
	loc, err := time.LoadLocation(strings.TrimSpace(tzName))
	if err != nil || loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	dayStart = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).UTC()
	monthStart = time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc).UTC()
	return dayStart, monthStart
}

func parseTimeRFC3339(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func classifyWriteErr(op string, err error) error {
	classified := sqlite.Classify(err)
	if fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) || fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey) {
		return wrapError(ErrorCodeInvalidArgument, op+": duplicate record", classified)
	}
	if fault.HasCode(classified, sqlite.ErrorCodeConstraintForeignKey) || fault.HasCode(classified, sqlite.ErrorCodeConstraintCheck) {
		return wrapError(ErrorCodeInvalidArgument, op+": constraint violation", classified)
	}
	return fmt.Errorf("%s: %w", op, classified)
}
