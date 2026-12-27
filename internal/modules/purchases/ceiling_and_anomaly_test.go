package purchases_test

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/purchases"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type stubCeilingPort struct {
	mu      sync.Mutex
	ceiling purchases.ConstitutionCeiling
}

func (p *stubCeilingPort) SpendCeiling(_ context.Context, _ string) (purchases.ConstitutionCeiling, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ceiling, nil
}

type recordingPurchaseNotifier struct {
	mu    sync.Mutex
	notes []purchases.OwnerNotification
}

func (n *recordingPurchaseNotifier) NotifyOwner(_ context.Context, note *purchases.OwnerNotification) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.notes = append(n.notes, *note)
	return nil
}

func TestPurchasesConstitutionCeilingAndPostSettlementAnomalySweep(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, purchases.Schema())
	clock := &fakeClock{now: time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)}
	issuer := newTestIssuer("4111111111114242", "999")
	notifier := &recordingPurchaseNotifier{}
	ceiling := &stubCeilingPort{
		ceiling: purchases.ConstitutionCeiling{
			Active:          true,
			Currency:        "USD",
			MaxTxMinor:      10000,
			MaxDailyMinor:   20000,
			MaxMonthlyMinor: 50000,
		},
	}

	connector := &testConnector{
		id:     "conn_shop",
		domain: "shop.example.com",
		quoteFn: func(o *purchases.Order) (*purchases.QuoteVerification, error) {
			return &purchases.QuoteVerification{
				MerchantDomain: o.MerchantDomain,
				Currency:       o.Currency,
				TotalMinor:     o.TotalMinor,
				LineItemsMatch: true,
			}, nil
		},
		submitFn: func(o *purchases.Order, _ *purchases.IssuedCard) (*purchases.CheckoutConfirmation, error) {
			return &purchases.CheckoutConfirmation{
				MerchantOrderRef:   "MERCH-" + o.ID,
				ChargedMinor:       o.TotalMinor,
				Currency:           o.Currency,
				IssuerTxID:         "tx-" + o.ID,
				MerchantDescriptor: "SHOP EXAMPLE",
			}, nil
		},
	}

	mod, err := purchases.New(&purchases.ModuleDeps{
		Config:     purchases.Config{Enabled: true},
		DB:         db,
		Issuer:     issuer,
		Connectors: []purchases.MerchantCheckoutPort{connector},
		Notifier:   notifier,
		Ceiling:    ceiling,
		Clock:      clock,
	})
	if err != nil {
		t.Fatalf("purchases.New: %v", err)
	}
	svc := mod.Service()

	overTx := int64(15000)
	if _, err := svc.SetPolicy(ctx, "owner", false, &purchases.SetPolicyRequest{
		PerPurchaseLimitMinor: &overTx,
	}); !fault.HasCode(err, purchases.ErrorCodeConstitutionCeilingExceeded) {
		t.Fatalf("SetPolicy above ceiling = %v, want %s", err, purchases.ErrorCodeConstitutionCeilingExceeded)
	}

	okTx := int64(9000)
	okDay := int64(18000)
	okMonth := int64(45000)
	if _, err := svc.SetPolicy(ctx, "owner", false, &purchases.SetPolicyRequest{
		BaseCurrency:          "USD",
		PerPurchaseLimitMinor: &okTx,
		DailyLimitMinor:       &okDay,
		MonthlyLimitMinor:     &okMonth,
	}); err != nil {
		t.Fatalf("SetPolicy within ceiling: %v", err)
	}

	polWithUsage, err := svc.GetPolicyWithUsage(ctx, "owner")
	if err != nil || polWithUsage.Ceiling == nil || !polWithUsage.Ceiling.Active || polWithUsage.Ceiling.MaxTxMinor != 10000 {
		t.Fatalf("GetPolicyWithUsage = (%+v, %v), want active ceiling 10000", polWithUsage, err)
	}

	ceiling.mu.Lock()
	ceiling.ceiling.MaxTxMinor = 5000
	ceiling.mu.Unlock()
	if _, err := svc.PrepareOrder(ctx, "owner", "sess-1", false, "", &purchases.PrepareOrderRequest{
		MerchantName:   "Shop",
		MerchantDomain: "shop.example.com",
		Currency:       "USD",
		SubtotalMinor:  7000,
		TotalMinor:     7000,
		LineItems:      []purchases.LineItem{{Name: "Desk Lamp", Quantity: 1, UnitPriceMinor: 7000, TotalMinor: 7000}},
	}); !fault.HasCode(err, purchases.ErrorCodeConstitutionCeilingExceeded) {
		t.Fatalf("PrepareOrder above tightened ceiling = %v, want %s", err, purchases.ErrorCodeConstitutionCeilingExceeded)
	}

	ceiling.mu.Lock()
	ceiling.ceiling.MaxTxMinor = 10000
	ceiling.mu.Unlock()

	placeOrder := func(name string, amount int64) (purchases.Order, string) {
		t.Helper()
		ord, pErr := svc.PrepareOrder(ctx, "owner", "sess-1", false, "", &purchases.PrepareOrderRequest{
			MerchantName:   "Shop",
			MerchantDomain: "shop.example.com",
			Currency:       "USD",
			SubtotalMinor:  amount,
			TotalMinor:     amount,
			LineItems:      []purchases.LineItem{{Name: name, Quantity: 1, UnitPriceMinor: amount, TotalMinor: amount}},
		})
		if pErr != nil {
			t.Fatalf("PrepareOrder(%s): %v", name, pErr)
		}
		co, cErr := svc.Checkout(ctx, "owner", &purchases.CheckoutRequest{
			OrderID:     ord.ID,
			OrderDigest: ord.OrderDigest,
		})
		if cErr != nil {
			t.Fatalf("Checkout(%s): %v", name, cErr)
		}
		return co.Order, co.VirtualCard.ExternalCardID
	}

	ordWarn, cardWarn := placeOrder("WarnItem", 4000)
	ordUrgent, cardUrgent := placeOrder("UrgentItem", 4000)
	ordDouble, cardDouble := placeOrder("DoubleItem", 3000)

	issuer.mu.Lock()
	issuer.txsByCard[cardWarn] = []purchases.CardTransaction{
		{ExternalTxID: "tx_w1", ExternalCardID: cardWarn, AmountMinor: 4050, Currency: "USD", Status: "settled", OccurredAt: clock.Now()},
	}
	issuer.txsByCard[cardUrgent] = []purchases.CardTransaction{
		{ExternalTxID: "tx_u1", ExternalCardID: cardUrgent, AmountMinor: 5500, Currency: "USD", Status: "settled", OccurredAt: clock.Now()},
	}
	issuer.txsByCard[cardDouble] = []purchases.CardTransaction{
		{ExternalTxID: "tx_d1", ExternalCardID: cardDouble, AmountMinor: 3000, Currency: "USD", Status: "settled", OccurredAt: clock.Now()},
		{ExternalTxID: "tx_d2", ExternalCardID: cardDouble, AmountMinor: 3000, Currency: "USD", Status: "settled", OccurredAt: clock.Now()},
	}
	issuer.mu.Unlock()

	clock.Advance(5 * time.Hour)
	flagged, err := svc.RunPostSettlementAnomalySweep(ctx)
	if err != nil {
		t.Fatalf("RunPostSettlementAnomalySweep: %v", err)
	}
	if flagged != 3 {
		t.Fatalf("flagged anomalies = %d, want 3", flagged)
	}

	detWarn, err := svc.GetOrderDetail(ctx, "owner", ordWarn.ID)
	if err != nil || detWarn.Order.AnomalySeverity != purchases.AnomalySeverityWarning || len(detWarn.Disputes) != 1 {
		t.Fatalf("warn detail = (%+v, %v), want warning + 1 draft dispute", detWarn, err)
	}
	detUrgent, err := svc.GetOrderDetail(ctx, "owner", ordUrgent.ID)
	if err != nil || detUrgent.Order.AnomalySeverity != purchases.AnomalySeverityUrgent || len(detUrgent.Disputes) != 1 {
		t.Fatalf("urgent detail = (%+v, %v), want urgent + 1 draft dispute", detUrgent, err)
	}
	detDouble, err := svc.GetOrderDetail(ctx, "owner", ordDouble.ID)
	if err != nil || detDouble.Order.AnomalySeverity != purchases.AnomalySeverityUrgent || len(detDouble.Disputes) != 1 {
		t.Fatalf("double detail = (%+v, %v), want urgent + 1 draft dispute", detDouble, err)
	}

	acked, err := svc.AcknowledgeAnomaly(ctx, "owner", ordWarn.ID)
	if err != nil || acked.AnomalyAckAt == "" {
		t.Fatalf("AcknowledgeAnomaly = (%+v, %v), want anomaly_ack_at set", acked, err)
	}

	clock.Advance(5 * time.Hour)
	flagged2, err := svc.RunPostSettlementAnomalySweep(ctx)
	if err != nil {
		t.Fatalf("second sweep: %v", err)
	}
	if flagged2 != 0 {
		t.Fatalf("second sweep re-flagged %d already-handled orders, want 0", flagged2)
	}

	issuer.mu.Lock()
	issuer.txsByCard[cardWarn] = []purchases.CardTransaction{
		{ExternalTxID: "tx_neg", ExternalCardID: cardWarn, AmountMinor: -100, Currency: "USD", Status: purchases.TxStatusSettled, OccurredAt: clock.Now()},
	}
	issuer.mu.Unlock()
	if _, err := svc.ReconcileOrder(ctx, "owner", ordWarn.ID); !fault.HasCode(err, purchases.ErrorCodeCheckoutFailed) {
		t.Fatalf("ReconcileOrder negative amount = %v, want %s", err, purchases.ErrorCodeCheckoutFailed)
	}

	issuer.mu.Lock()
	issuer.txsByCard[cardWarn] = []purchases.CardTransaction{
		{ExternalTxID: "tx_ov1", ExternalCardID: cardWarn, AmountMinor: math.MaxInt64 - 10, Currency: "USD", Status: purchases.TxStatusSettled, OccurredAt: clock.Now()},
		{ExternalTxID: "tx_ov2", ExternalCardID: cardWarn, AmountMinor: 100, Currency: "USD", Status: purchases.TxStatusSettled, OccurredAt: clock.Now()},
	}
	issuer.mu.Unlock()
	if _, err := svc.ReconcileOrder(ctx, "owner", ordWarn.ID); !fault.HasCode(err, purchases.ErrorCodeCheckoutFailed) {
		t.Fatalf("ReconcileOrder overflow amount = %v, want %s", err, purchases.ErrorCodeCheckoutFailed)
	}
}
