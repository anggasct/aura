package purchases_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/purchases"
	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type testIssuer struct {
	mu          sync.Mutex
	pan         string
	cvv         string
	issueReqs   []purchases.IssueCardRequest
	closedCards map[string]string
	txsByCard   map[string][]purchases.CardTransaction
	seq         int
	issuedCreds []*purchases.EphemeralCardCredentials
}

func newTestIssuer(pan, cvv string) *testIssuer {
	return &testIssuer{
		pan:         pan,
		cvv:         cvv,
		closedCards: map[string]string{},
		txsByCard:   map[string][]purchases.CardTransaction{},
	}
}

func (i *testIssuer) ProviderName() string { return "test_issuer" }

func (i *testIssuer) IssueCard(_ context.Context, req *purchases.IssueCardRequest) (*purchases.IssuedCard, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.seq++
	i.issueReqs = append(i.issueReqs, *req)
	cardID := fmt.Sprintf("ext_card_%d", i.seq)
	creds := &purchases.EphemeralCardCredentials{
		PAN:            []byte(i.pan),
		CVV:            []byte(i.cvv),
		ExpMonth:       12,
		ExpYear:        2028,
		CardholderName: "Aura Owner",
	}
	i.issuedCreds = append(i.issuedCreds, creds)
	return &purchases.IssuedCard{
		Provider:         "test_issuer",
		ExternalCardID:   cardID,
		Brand:            "Visa",
		Last4:            i.pan[len(i.pan)-4:],
		ExpMonth:         12,
		ExpYear:          2028,
		Currency:         req.Currency,
		SpendingLimitMin: req.SpendingLimitMinor,
		ExpiresAt:        req.ExpiresAt,
		Credentials:      creds,
	}, nil
}

func (i *testIssuer) CloseCard(_ context.Context, externalCardID, reason string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.closedCards[externalCardID] = reason
	return nil
}

func (i *testIssuer) ListCardTransactions(_ context.Context, externalCardID string) ([]purchases.CardTransaction, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Clone(i.txsByCard[externalCardID]), nil
}

type testConnector struct {
	id           string
	domain       string
	quoteFn      func(*purchases.Order) (*purchases.QuoteVerification, error)
	submitFn     func(*purchases.Order, *purchases.IssuedCard) (*purchases.CheckoutConfirmation, error)
	deliveryFn   func(string) (*purchases.DeliveryUpdate, error)
	submitCalled atomic.Int32
	verifyCalled atomic.Int32
}

func (c *testConnector) ConnectorID() string { return c.id }
func (c *testConnector) SupportsDomain(domain string) bool {
	return strings.EqualFold(domain, c.domain)
}
func (c *testConnector) VerifyQuote(_ context.Context, order *purchases.Order) (*purchases.QuoteVerification, error) {
	c.verifyCalled.Add(1)
	if c.quoteFn != nil {
		return c.quoteFn(order)
	}
	return &purchases.QuoteVerification{
		MerchantDomain: order.MerchantDomain,
		Currency:       order.Currency,
		TotalMinor:     order.TotalMinor,
		LineItemsMatch: true,
	}, nil
}
func (c *testConnector) SubmitPayment(_ context.Context, order *purchases.Order, card *purchases.IssuedCard) (*purchases.CheckoutConfirmation, error) {
	c.submitCalled.Add(1)
	if c.submitFn != nil {
		return c.submitFn(order, card)
	}
	return &purchases.CheckoutConfirmation{
		MerchantOrderRef:   "mref-100",
		ChargedMinor:       order.TotalMinor,
		Currency:           order.Currency,
		IssuerTxID:         "tx-100",
		MerchantDescriptor: "ACME STORE",
		RawSummary:         "Order confirmed for card " + string(card.Credentials.PAN) + " cvv " + string(card.Credentials.CVV),
	}, nil
}
func (c *testConnector) FetchDeliveryStatus(_ context.Context, ref string) (*purchases.DeliveryUpdate, error) {
	if c.deliveryFn != nil {
		return c.deliveryFn(ref)
	}
	return &purchases.DeliveryUpdate{}, nil
}

type testBrowser struct {
	mu           sync.Mutex
	allowedHosts [][]string
	snap         *purchases.BrowserCheckoutSnapshot
	submitSnap   *purchases.BrowserCheckoutSnapshot
	verifySnap   *purchases.BrowserCheckoutSnapshot
	verifyErr    error
	injectedPAN  string
	injectedCVV  string
	closed       bool
}

func (b *testBrowser) OpenIsolatedCheckout(_ context.Context, allowedHosts []string) (purchases.IsolatedBrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.allowedHosts = append(b.allowedHosts, slices.Clone(allowedHosts))
	return b, nil
}
func (b *testBrowser) Navigate(context.Context, string) error { return nil }
func (b *testBrowser) ReadCheckoutSnapshot(context.Context) (*purchases.BrowserCheckoutSnapshot, error) {
	return b.snap, nil
}
func (b *testBrowser) InjectPaymentFields(_ context.Context, creds *purchases.EphemeralCardCredentials) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.injectedPAN = string(creds.PAN)
	b.injectedCVV = string(creds.CVV)
	return nil
}
func (b *testBrowser) SubmitCheckout(context.Context) (*purchases.BrowserCheckoutSnapshot, error) {
	if b.submitSnap != nil {
		return b.submitSnap, nil
	}
	return b.snap, nil
}
func (b *testBrowser) WaitForVerification(context.Context, time.Duration) (*purchases.BrowserCheckoutSnapshot, error) {
	return b.verifySnap, b.verifyErr
}
func (b *testBrowser) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return nil
}

type testNotifier struct {
	mu    sync.Mutex
	notes []purchases.OwnerNotification
}

func (n *testNotifier) NotifyOwner(_ context.Context, note *purchases.OwnerNotification) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.notes = append(n.notes, *note)
	return nil
}

type testDisputeSubmitter struct {
	caseRef string
}

func (d *testDisputeSubmitter) SubmitDispute(context.Context, *purchases.Order, *purchases.Dispute) (string, error) {
	return d.caseRef, nil
}

type testReceiptEmitter struct {
	store *delegation.Store
}

func (e *testReceiptEmitter) EmitPurchaseReceipt(ctx context.Context, ownerID, intentID, requestDigest, outcome string, settledAt time.Time) (string, error) {
	rec, err := e.store.EmitReceiptForSettlement(ctx, ownerID, intentID, requestDigest, outcome, settledAt)
	if err != nil {
		return "", err
	}
	return rec.ID, nil
}

func openTestDB(t *testing.T) (db *sql.DB, dbPath string) {
	t.Helper()
	dir := t.TempDir()
	dbPath = filepath.Join(dir, "purchases.db")
	sqlitetest.Seed(t, dbPath, purchases.Schema(), delegation.Schema())
	var err error
	db, err = sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, dbPath
}

func configureLimits(t *testing.T, svc *purchases.Service, perPurchase, daily, monthly int64, tz string) {
	t.Helper()
	tol := 200
	_, err := svc.SetPolicy(t.Context(), "owner", false, &purchases.SetPolicyRequest{
		BaseCurrency:          "USD",
		PerPurchaseLimitMinor: &perPurchase,
		DailyLimitMinor:       &daily,
		MonthlyLimitMinor:     &monthly,
		DefaultToleranceBps:   &tol,
		AllowedCurrencies:     []string{"USD"},
		Timezone:              tz,
	})
	if err != nil {
		t.Fatalf("set policy: %v", err)
	}
}

func basePrepareReq(domain string, total int64) *purchases.PrepareOrderRequest {
	return &purchases.PrepareOrderRequest{
		MerchantName:        "Acme Shop",
		MerchantDomain:      domain,
		MerchantMCC:         "5411",
		CheckoutURL:         "https://" + domain + "/checkout",
		Currency:            "USD",
		SubtotalMinor:       total,
		TotalMinor:          total,
		LineItems:           []purchases.LineItem{{Name: "Coffee Beans", Quantity: 1, UnitPriceMinor: total, TotalMinor: total}},
		ReturnPolicySummary: "30-day returns",
	}
}

func TestPurchasesVirtualCardSingleUseCapAndClose(t *testing.T) {
	db, _ := openTestDB(t)
	store, err := purchases.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	clk := &fakeClock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	issuer := newTestIssuer("4111111111111111", "739")
	conn := &testConnector{id: "acme", domain: "acme.example"}
	cfg := purchases.Default()
	cfg.Enabled = true

	svc, err := purchases.NewService(&purchases.ServiceDeps{
		Config:     cfg,
		Store:      store,
		Issuer:     issuer,
		Connectors: []purchases.MerchantCheckoutPort{conn},
		Clock:      clk,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	configureLimits(t, svc, 10_000, 50_000, 200_000, "UTC")

	order, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 2500))
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if len(issuer.issueReqs) != 0 {
		t.Fatalf("issuer must not be called during prepare")
	}
	res, err := svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{
		OrderID:     order.ID,
		OrderDigest: order.OrderDigest,
	})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if res.Order.Status != purchases.OrderStatusPaid {
		t.Fatalf("expected paid, got %s", res.Order.Status)
	}
	if len(issuer.issueReqs) != 1 {
		t.Fatalf("expected 1 issued card, got %d", len(issuer.issueReqs))
	}
	req := issuer.issueReqs[0]
	if req.SpendingLimitMinor != order.MaxChargeMinor || req.MaxAuthorizations != 1 {
		t.Fatalf("unexpected card cap/auths: %+v", req)
	}
	if req.ExpiresAt.Sub(clk.Now()) > 30*time.Minute {
		t.Fatalf("card ttl exceeded 30m: %v", req.ExpiresAt.Sub(clk.Now()))
	}
	if _, closed := issuer.closedCards[res.VirtualCard.ExternalCardID]; !closed {
		t.Fatalf("expected virtual card to be closed in defer")
	}

	expiredCard := &purchases.VirtualCard{
		ID:             "vc_orphan",
		OrderID:        order.ID,
		Provider:       "test_issuer",
		ExternalCardID: "ext_orphan_1",
		Brand:          "Visa",
		Last4:          "1111",
		ExpMonth:       12,
		ExpYear:        2028,
		Currency:       "USD",
		MaxChargeMinor: 1000,
		Status:         purchases.CardStatusActive,
		ExpiresAt:      clk.Now().Add(-time.Minute),
		CreatedAt:      clk.Now().Add(-20 * time.Minute),
	}
	order2, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 1000))
	if err != nil {
		t.Fatalf("prepare 2: %v", err)
	}
	expiredCard.OrderID = order2.ID
	if err := store.CreateVirtualCard(t.Context(), expiredCard); err != nil {
		t.Fatalf("create orphan card: %v", err)
	}
	if err := svc.ReconcileAndSweep(t.Context()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if reason := issuer.closedCards["ext_orphan_1"]; reason != "expired_sweep" {
		t.Fatalf("expected orphan card closed with expired_sweep, got %q", reason)
	}
}

func dumpUserTableValues(t *testing.T, db *sql.DB) []byte {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `
		SELECT name FROM sqlite_master
		WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name != 'schema_migration'
		ORDER BY name`)
	if err != nil {
		t.Fatalf("list sqlite tables: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate table names: %v", err)
	}

	var buf bytes.Buffer
	for _, table := range tables {
		appendTableValues(t, db, table, &buf)
	}
	return buf.Bytes()
}

func appendTableValues(t *testing.T, db *sql.DB, table string, buf *bytes.Buffer) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT * FROM "`+table+`"`)
	if err != nil {
		t.Fatalf("query table %s: %v", table, err)
	}
	defer func() { _ = rows.Close() }()

	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns for %s: %v", table, err)
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range cols {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan row from %s: %v", table, err)
		}
		for _, v := range vals {
			switch typed := v.(type) {
			case nil:
			case []byte:
				buf.Write(typed)
			default:
				_, _ = fmt.Fprint(buf, typed)
			}
			buf.WriteByte('\n')
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate rows from %s: %v", table, err)
	}
}

func TestPurchasesZeroCardCredentialLeakage(t *testing.T) {
	const sentinelPAN = "4532015112830366"
	const sentinelCVV = "847"

	db, dbPath := openTestDB(t)
	store, err := purchases.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	clk := &fakeClock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{
		Level: slog.LevelDebug,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Time(slog.TimeKey, clk.Now().UTC())
			}
			return a
		},
	}))
	issuer := newTestIssuer(sentinelPAN, sentinelCVV)
	conn := &testConnector{id: "acme", domain: "acme.example"}
	browser := &testBrowser{
		snap: &purchases.BrowserCheckoutSnapshot{
			Origin:      "https://shop.example",
			Currency:    "USD",
			TotalMinor:  1500,
			SummaryText: "Paid with " + sentinelPAN + " CVV " + sentinelCVV,
		},
	}
	cfg := purchases.Default()
	cfg.Enabled = true
	svc, err := purchases.NewService(&purchases.ServiceDeps{
		Config:     cfg,
		Store:      store,
		Issuer:     issuer,
		Connectors: []purchases.MerchantCheckoutPort{conn},
		Browser:    browser,
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	configureLimits(t, svc, 10_000, 50_000, 200_000, "UTC")

	o1, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 2000))
	if err != nil {
		t.Fatalf("prepare connector order: %v", err)
	}
	r1, err := svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{OrderID: o1.ID, OrderDigest: o1.OrderDigest})
	if err != nil {
		t.Fatalf("checkout connector order: %v", err)
	}
	o2, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("shop.example", 1500))
	if err != nil {
		t.Fatalf("prepare browser order: %v", err)
	}
	r2, err := svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{OrderID: o2.ID, OrderDigest: o2.OrderDigest})
	if err != nil {
		t.Fatalf("checkout browser order: %v", err)
	}

	for idx, creds := range issuer.issuedCreds {
		if len(creds.PAN) != 0 || len(creds.CVV) != 0 || creds.ExpMonth != 0 || creds.ExpYear != 0 {
			t.Fatalf("credentials %d were not zeroed after checkout", idx)
		}
	}

	if r1.Receipt == nil || !bytes.Contains(r1.Receipt.ReceiptJSON, []byte("[REDACTED-PAN]")) || !bytes.Contains(r1.Receipt.ReceiptJSON, []byte("[REDACTED-CVV]")) {
		t.Fatalf("expected connector receipt summary to contain redacted PAN and CVV markers")
	}
	if r2.Receipt == nil || !bytes.Contains(r2.Receipt.ReceiptJSON, []byte("[REDACTED-PAN]")) || !bytes.Contains(r2.Receipt.ReceiptJSON, []byte("[REDACTED-CVV]")) {
		t.Fatalf("expected browser receipt summary to contain redacted PAN and CVV markers")
	}

	out1, err := json.Marshal(r1)
	if err != nil {
		t.Fatalf("marshal r1: %v", err)
	}
	out2, err := json.Marshal(r2)
	if err != nil {
		t.Fatalf("marshal r2: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("checkpoint sqlite wal: %v", err)
	}
	dbBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite file: %v", err)
	}
	if bytes.Contains(dbBytes, []byte(sentinelPAN)) {
		t.Fatalf("sentinel PAN leaked into sqlite_db")
	}
	tableRows := dumpUserTableValues(t, db)
	surfaces := map[string][]byte{
		"connector_result": out1,
		"browser_result":   out2,
		"logs":             logBuf.Bytes(),
		"sqlite_rows":      tableRows,
	}
	for name, blob := range surfaces {
		if bytes.Contains(blob, []byte(sentinelPAN)) {
			t.Fatalf("sentinel PAN leaked into %s", name)
		}
		if bytes.Contains(blob, []byte(sentinelCVV)) {
			t.Fatalf("sentinel CVV leaked into %s", name)
		}
	}
}

func TestPurchasesOrderDigestAndMismatchAbortsClosed(t *testing.T) {
	db, _ := openTestDB(t)
	store, err := purchases.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	clk := &fakeClock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	issuer := newTestIssuer("4111111111111111", "444")
	conn := &testConnector{
		id:     "acme",
		domain: "acme.example",
		quoteFn: func(o *purchases.Order) (*purchases.QuoteVerification, error) {
			return &purchases.QuoteVerification{
				MerchantDomain: o.MerchantDomain,
				Currency:       o.Currency,
				TotalMinor:     o.MaxChargeMinor + 500,
				LineItemsMatch: true,
			}, nil
		},
	}
	cfg := purchases.Default()
	cfg.Enabled = true
	svc, err := purchases.NewService(&purchases.ServiceDeps{
		Config:     cfg,
		Store:      store,
		Issuer:     issuer,
		Connectors: []purchases.MerchantCheckoutPort{conn},
		Clock:      clk,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	configureLimits(t, svc, 10_000, 50_000, 200_000, "UTC")

	order, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", true, "web:untrusted", basePrepareReq("acme.example", 2500))
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if !order.Tainted {
		t.Fatalf("expected tainted flag preserved on prepared order")
	}

	_, err = svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{
		OrderID:     order.ID,
		OrderDigest: strings.Repeat("a", 64),
	})
	if !fault.HasCode(err, purchases.ErrorCodeOrderMismatch) {
		t.Fatalf("expected order_mismatch for wrong digest, got %v", err)
	}

	res, err := svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{
		OrderID:     order.ID,
		OrderDigest: order.OrderDigest,
	})
	if !fault.HasCode(err, purchases.ErrorCodeOrderMismatch) {
		t.Fatalf("expected order_mismatch on live price increase, got %v", err)
	}
	if conn.submitCalled.Load() != 0 {
		t.Fatalf("SubmitPayment must not be called on price mismatch")
	}
	if res.Order.Status != purchases.OrderStatusAbortedMismatch || res.Mismatch == nil {
		t.Fatalf("expected aborted_mismatch with delta, got %+v", res)
	}
	if reason := issuer.closedCards[res.VirtualCard.ExternalCardID]; reason != "aborted_mismatch" {
		t.Fatalf("expected virtual card closed with aborted_mismatch, got %q", reason)
	}
	usage, err := svc.GetPolicyWithUsage(t.Context(), "owner")
	if err != nil {
		t.Fatalf("get usage: %v", err)
	}
	if usage.Usage.DailyUsedMinor != 0 {
		t.Fatalf("expected spend reservation released after mismatch abort, got daily used %d", usage.Usage.DailyUsedMinor)
	}
}

func TestPurchasesAtomicSpendLimitsAndBlocklists(t *testing.T) {
	db, _ := openTestDB(t)
	store, err := purchases.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	clk := &fakeClock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	issuer := newTestIssuer("4111111111111111", "555")
	conn := &testConnector{id: "acme", domain: "acme.example"}
	cfg := purchases.Default()
	cfg.Enabled = true
	svc, err := purchases.NewService(&purchases.ServiceDeps{
		Config:     cfg,
		Store:      store,
		Issuer:     issuer,
		Connectors: []purchases.MerchantCheckoutPort{conn},
		Clock:      clk,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}

	_, err = svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 1000))
	if !fault.HasCode(err, purchases.ErrorCodeLimitExceeded) {
		t.Fatalf("expected default 0 limits to fail closed, got %v", err)
	}

	limit := int64(5000)
	_, err = svc.SetPolicy(t.Context(), "owner", true, &purchases.SetPolicyRequest{
		PerPurchaseLimitMinor: &limit,
	})
	if !fault.HasCode(err, purchases.ErrorCodePolicyDenied) {
		t.Fatalf("expected tainted policy.set to fail closed, got %v", err)
	}

	tol := 0
	perPurchase := int64(5000)
	daily := int64(6000)
	monthly := int64(20000)
	_, err = svc.SetPolicy(t.Context(), "owner", false, &purchases.SetPolicyRequest{
		BaseCurrency:          "USD",
		PerPurchaseLimitMinor: &perPurchase,
		DailyLimitMinor:       &daily,
		MonthlyLimitMinor:     &monthly,
		DefaultToleranceBps:   &tol,
		AllowedCurrencies:     []string{"USD"},
		BlockedMerchants:      []string{"blocked.example"},
		BlockedMCCs:           []string{"7995"},
		Timezone:              "America/New_York",
	})
	if err != nil {
		t.Fatalf("set policy: %v", err)
	}

	_, err = svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("blocked.example", 1000))
	if !fault.HasCode(err, purchases.ErrorCodePolicyDenied) {
		t.Fatalf("expected blocked merchant to fail closed, got %v", err)
	}
	badMCC := basePrepareReq("acme.example", 1000)
	badMCC.MerchantMCC = "7995"
	_, err = svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", badMCC)
	if !fault.HasCode(err, purchases.ErrorCodePolicyDenied) {
		t.Fatalf("expected blocked MCC to fail closed, got %v", err)
	}

	orders := make([]purchases.Order, 4)
	for i := range orders {
		o, pErr := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 4000))
		if pErr != nil {
			t.Fatalf("prepare order %d: %v", i, pErr)
		}
		orders[i] = o
	}

	var wg sync.WaitGroup
	var succeeded atomic.Int32
	var limitDenied atomic.Int32
	for i := range orders {
		order := orders[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, cErr := svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{
				OrderID:     order.ID,
				OrderDigest: order.OrderDigest,
			})
			if cErr == nil {
				succeeded.Add(1)
			} else if fault.HasCode(cErr, purchases.ErrorCodeLimitExceeded) {
				limitDenied.Add(1)
			}
		}()
	}
	wg.Wait()
	if succeeded.Load() != 1 || limitDenied.Load() != 3 {
		t.Fatalf("expected exactly 1 checkout to succeed and 3 limit_exceeded under 6000 daily cap, got ok=%d denied=%d", succeeded.Load(), limitDenied.Load())
	}
}

func TestPurchasesUnknownReconciliationAndDoubleChargeAlert(t *testing.T) {
	db, _ := openTestDB(t)
	store, err := purchases.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	clk := &fakeClock{now: time.Now().UTC().Add(time.Minute)}
	delStore, err := delegation.NewStore(&delegation.StoreOptions{DB: db})
	if err != nil {
		t.Fatalf("new delegation store: %v", err)
	}
	issuer := newTestIssuer("4111111111111111", "321")
	notifier := &testNotifier{}
	conn := &testConnector{
		id:     "acme",
		domain: "acme.example",
		submitFn: func(*purchases.Order, *purchases.IssuedCard) (*purchases.CheckoutConfirmation, error) {
			return nil, errors.New("connection reset after submit")
		},
	}
	cfg := purchases.Default()
	cfg.Enabled = true
	svc, err := purchases.NewService(&purchases.ServiceDeps{
		Config:         cfg,
		Store:          store,
		Issuer:         issuer,
		Connectors:     []purchases.MerchantCheckoutPort{conn},
		ReceiptEmitter: &testReceiptEmitter{store: delStore},
		Notifier:       notifier,
		Clock:          clk,
		Logger:         slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	configureLimits(t, svc, 10_000, 50_000, 200_000, "UTC")

	o1, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 2500))
	if err != nil {
		t.Fatalf("prepare o1: %v", err)
	}
	res, err := svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{OrderID: o1.ID, OrderDigest: o1.OrderDigest})
	if !fault.HasCode(err, purchases.ErrorCodeReconciliationPending) {
		t.Fatalf("expected reconciliation_pending, got %v", err)
	}
	if res.Order.Status != purchases.OrderStatusReconciling {
		t.Fatalf("expected status reconciling, got %s", res.Order.Status)
	}

	_, err = svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{OrderID: o1.ID, OrderDigest: o1.OrderDigest})
	if !fault.HasCode(err, purchases.ErrorCodeReconciliationPending) {
		t.Fatalf("expected blind retry to fail with reconciliation_pending, got %v", err)
	}

	issuer.txsByCard[res.VirtualCard.ExternalCardID] = []purchases.CardTransaction{
		{ExternalTxID: "tx_ok_1", ExternalCardID: res.VirtualCard.ExternalCardID, AmountMinor: 2500, Currency: "USD", Status: purchases.TxStatusCaptured, OccurredAt: clk.Now()},
	}
	rec, err := svc.ReconcileOrder(t.Context(), "owner", o1.ID)
	if err != nil || rec.SettledState != purchases.OrderStatusPaid {
		t.Fatalf("expected reconcile to settle paid, got rec=%+v err=%v", rec, err)
	}

	o2, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 2500))
	if err != nil {
		t.Fatalf("prepare o2: %v", err)
	}
	res2, _ := svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{OrderID: o2.ID, OrderDigest: o2.OrderDigest})
	issuer.txsByCard[res2.VirtualCard.ExternalCardID] = []purchases.CardTransaction{
		{ExternalTxID: "tx_dup_1", ExternalCardID: res2.VirtualCard.ExternalCardID, AmountMinor: 2500, Currency: "USD", Status: purchases.TxStatusCaptured, OccurredAt: clk.Now()},
		{ExternalTxID: "tx_dup_2", ExternalCardID: res2.VirtualCard.ExternalCardID, AmountMinor: 2500, Currency: "USD", Status: purchases.TxStatusCaptured, OccurredAt: clk.Now()},
	}
	rec2, err := svc.ReconcileOrder(t.Context(), "owner", o2.ID)
	if err != nil || rec2.SettledState != purchases.DisputeStatusAnomalyDetected || rec2.Dispute == nil {
		t.Fatalf("expected anomaly_detected and draft dispute, got rec2=%+v err=%v", rec2, err)
	}
	if len(notifier.notes) == 0 {
		t.Fatalf("expected urgent owner alert notification on double charge")
	}
	notesAfterFirst := len(notifier.notes)
	rec2Again, err := svc.ReconcileOrder(t.Context(), "owner", o2.ID)
	if err != nil || rec2Again.SettledState != purchases.DisputeStatusAnomalyDetected {
		t.Fatalf("expected idempotent anomaly reconcile, got %+v err=%v", rec2Again, err)
	}
	if len(notifier.notes) != notesAfterFirst {
		t.Fatalf("expected no duplicate anomaly notifications on repeat reconcile, got %d vs %d", len(notifier.notes), notesAfterFirst)
	}
	disputes, err := store.ListDisputesByOrder(t.Context(), o2.ID)
	if err != nil || len(disputes) != 1 {
		t.Fatalf("expected exactly 1 anomaly dispute after repeat reconcile, got %d err=%v", len(disputes), err)
	}

	o3, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 1500))
	if err != nil {
		t.Fatalf("prepare o3: %v", err)
	}
	_, _ = svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{OrderID: o3.ID, OrderDigest: o3.OrderDigest})
	clk.Advance(10 * time.Minute)
	rec3, err := svc.ReconcileOrder(t.Context(), "owner", o3.ID)
	if err != nil || rec3.SettledState != purchases.OrderStatusFailed {
		t.Fatalf("expected zero-tx reconcile after grace to settle failed, got rec3=%+v err=%v", rec3, err)
	}
}

func TestPurchasesSignedReceiptAndDisputeFlow(t *testing.T) {
	db, _ := openTestDB(t)
	store, err := purchases.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	clk := &fakeClock{now: time.Now().UTC().Add(time.Minute)}
	delStore, err := delegation.NewStore(&delegation.StoreOptions{DB: db})
	if err != nil {
		t.Fatalf("new delegation store: %v", err)
	}
	issuer := newTestIssuer("4111111111111111", "987")
	conn := &testConnector{id: "acme", domain: "acme.example"}
	cfg := purchases.Default()
	cfg.Enabled = true
	svc, err := purchases.NewService(&purchases.ServiceDeps{
		Config:           cfg,
		Store:            store,
		Issuer:           issuer,
		Connectors:       []purchases.MerchantCheckoutPort{conn},
		ReceiptEmitter:   &testReceiptEmitter{store: delStore},
		DisputeSubmitter: &testDisputeSubmitter{caseRef: "case_ext_777"},
		Clock:            clk,
		Logger:           slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	configureLimits(t, svc, 10_000, 50_000, 200_000, "UTC")

	order, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 3200))
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	res, err := svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{
		OrderID:        order.ID,
		OrderDigest:    order.OrderDigest,
		EffectIntentID: "eff_purchase_1",
	})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if res.ActionReceiptID == "" {
		t.Fatalf("expected signed action_receipt_id on paid order")
	}
	gotReceipt, err := delStore.GetReceipt(t.Context(), res.ActionReceiptID)
	if err != nil {
		t.Fatalf("get action receipt: %v", err)
	}
	ring := delStore.Signer().ExportKeyRing()
	if err := delegation.VerifyReceiptOffline(&gotReceipt, ring); err != nil {
		t.Fatalf("expected valid RFC 8785 action receipt, got err=%v", err)
	}

	draft, err := svc.DraftDispute(t.Context(), "owner", &purchases.DraftDisputeRequest{
		OrderID: order.ID,
		Kind:    purchases.DisputeKindDamaged,
		Reason:  "Item arrived damaged",
	})
	if err != nil || draft.Status != purchases.DisputeRecordDraft {
		t.Fatalf("expected draft dispute, got %+v err=%v", draft, err)
	}
	submitted, err := svc.SubmitDispute(t.Context(), "owner", &purchases.SubmitDisputeRequest{
		DisputeID:      draft.ID,
		EffectIntentID: "eff_dispute_1",
	})
	if err != nil || submitted.Status != purchases.DisputeRecordSubmitted || submitted.ExternalCaseRef == "" {
		t.Fatalf("expected submitted dispute, got %+v err=%v", submitted, err)
	}
}

func TestPurchasesConnectorFirstIsolatedBrowserAnd3DSHandoff(t *testing.T) {
	db, _ := openTestDB(t)
	store, err := purchases.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	clk := &fakeClock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	issuer := newTestIssuer("4111111111111111", "654")
	conn := &testConnector{id: "acme", domain: "acme.example"}
	notifier := &testNotifier{}
	browser := &testBrowser{
		snap: &purchases.BrowserCheckoutSnapshot{
			Origin:             "https://shop.example",
			Currency:           "USD",
			TotalMinor:         1800,
			VerificationNeeded: true,
			VerificationKind:   "3DS2",
		},
		verifySnap: &purchases.BrowserCheckoutSnapshot{
			Origin:             "https://shop.example",
			Currency:           "USD",
			TotalMinor:         1800,
			VerificationNeeded: false,
			MerchantOrderRef:   "shop-ref-99",
			SummaryText:        "Payment confirmed",
		},
	}
	cfg := purchases.Default()
	cfg.Enabled = true
	svc, err := purchases.NewService(&purchases.ServiceDeps{
		Config:     cfg,
		Store:      store,
		Issuer:     issuer,
		Connectors: []purchases.MerchantCheckoutPort{conn},
		Browser:    browser,
		Notifier:   notifier,
		Clock:      clk,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	configureLimits(t, svc, 10_000, 50_000, 200_000, "UTC")

	oConn, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 1800))
	if err != nil || oConn.CheckoutMode != purchases.CheckoutModeConnector {
		t.Fatalf("expected connector-first mode, got mode=%s err=%v", oConn.CheckoutMode, err)
	}

	oBrowser, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("shop.example", 1800))
	if err != nil || oBrowser.CheckoutMode != purchases.CheckoutModeBrowser {
		t.Fatalf("expected browser fallback mode, got mode=%s err=%v", oBrowser.CheckoutMode, err)
	}
	res, err := svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{OrderID: oBrowser.ID, OrderDigest: oBrowser.OrderDigest})
	if err != nil || res.Order.Status != purchases.OrderStatusPaid {
		t.Fatalf("expected isolated browser checkout to succeed after 3DS2 handoff, got res=%+v err=%v", res, err)
	}
	if len(browser.allowedHosts) != 1 || !slices.Contains(browser.allowedHosts[0], "shop.example") || !slices.Contains(browser.allowedHosts[0], "js.stripe.com") {
		t.Fatalf("unexpected isolated browser allowed hosts: %+v", browser.allowedHosts)
	}
	if len(notifier.notes) == 0 || notifier.notes[0].Kind != "verification_required" {
		t.Fatalf("expected 3DS2 verification owner notification, got %+v", notifier.notes)
	}
}

func TestPurchasesProactiveDeliverySourceAndCatalogGolden(t *testing.T) {
	db, _ := openTestDB(t)
	store, err := purchases.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	clk := &fakeClock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	issuer := newTestIssuer("4111111111111111", "222")
	conn := &testConnector{
		id:     "acme",
		domain: "acme.example",
		deliveryFn: func(string) (*purchases.DeliveryUpdate, error) {
			return &purchases.DeliveryUpdate{
				DeliveryStatus:  purchases.DeliveryStatusShipped,
				TrackingNumber:  "1Z999AA101",
				TrackingCarrier: "UPS",
				Summary:         "Package shipped via UPS",
				UpdatedAt:       clk.Now(),
			}, nil
		},
	}
	cfg := purchases.Default()
	cfg.Enabled = true
	svc, err := purchases.NewService(&purchases.ServiceDeps{
		Config:     cfg,
		Store:      store,
		Issuer:     issuer,
		Connectors: []purchases.MerchantCheckoutPort{conn},
		Clock:      clk,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	configureLimits(t, svc, 10_000, 50_000, 200_000, "UTC")

	order, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 2100))
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if _, err := svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{OrderID: order.ID, OrderDigest: order.OrderDigest}); err != nil {
		t.Fatalf("checkout: %v", err)
	}
	obs, err := svc.ObserveDeliveries(t.Context(), clk.Now().Add(-time.Hour))
	if err != nil || len(obs) != 1 || obs[0].DeliveryStatus != purchases.DeliveryStatusShipped {
		t.Fatalf("expected shipped delivery observation, got obs=%+v err=%v", obs, err)
	}

	cat := purchases.Catalog()
	if cat.Group.Name != purchases.GroupName || len(cat.Descriptors) != 9 {
		t.Fatalf("expected 9 purchases operations in catalog, got %d", len(cat.Descriptors))
	}
}

func TestPurchasesReviewRegressions(t *testing.T) {
	const sentinelPAN = "4532015112830366"
	const sentinelCVV = "847"

	db, _ := openTestDB(t)
	store, err := purchases.NewStore(db)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	clk := &fakeClock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	issuer := newTestIssuer(sentinelPAN, sentinelCVV)
	conn := &testConnector{
		id:     "acme",
		domain: "acme.example",
		quoteFn: func(*purchases.Order) (*purchases.QuoteVerification, error) {
			return nil, errors.New("gateway rejected card " + sentinelPAN + " cvv " + sentinelCVV)
		},
	}
	cfg := purchases.Default()
	cfg.Enabled = true
	svc, err := purchases.NewService(&purchases.ServiceDeps{
		Config:     cfg,
		Store:      store,
		Issuer:     issuer,
		Connectors: []purchases.MerchantCheckoutPort{conn},
		Clock:      clk,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	configureLimits(t, svc, 10_000, 50_000, 200_000, "UTC")

	badTotals := basePrepareReq("acme.example", 2500)
	badTotals.SubtotalMinor = 2000
	badTotals.TaxMinor = 100
	if _, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", badTotals); !fault.HasCode(err, purchases.ErrorCodeInvalidArgument) {
		t.Fatalf("expected invalid_argument when components != total_minor, got %v", err)
	}

	order, err := svc.PrepareOrder(t.Context(), "owner", "sess-1", false, "", basePrepareReq("acme.example", 2500))
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}

	ops, err := purchases.NewOperations(svc)
	if err != nil {
		t.Fatalf("new operations: %v", err)
	}
	var foundDynamicPolicy bool
	for _, b := range ops.Bindings() {
		if b.ID != purchases.OperationCheckout {
			continue
		}
		if b.DynamicPolicy == nil {
			t.Fatalf("expected DynamicPolicy wired on purchases.checkout")
		}
		foundDynamicPolicy = true
		input, mErr := json.Marshal(purchases.CheckoutRequest{OrderID: order.ID, OrderDigest: order.OrderDigest})
		if mErr != nil {
			t.Fatalf("marshal checkout input: %v", mErr)
		}
		dec, dErr := b.DynamicPolicy(t.Context(), &operation.Call{Input: input})
		if dErr != nil {
			t.Fatalf("policyCheckout failed: %v", dErr)
		}
		if dec.PurchasePayloadJSON == "" || !strings.Contains(dec.PurchasePayloadJSON, order.ID) {
			t.Fatalf("expected populated PurchasePayloadJSON, got %q", dec.PurchasePayloadJSON)
		}
	}
	if !foundDynamicPolicy {
		t.Fatalf("purchases.checkout binding not found")
	}

	_, err = svc.Checkout(t.Context(), "owner", &purchases.CheckoutRequest{OrderID: order.ID, OrderDigest: order.OrderDigest})
	if err == nil {
		t.Fatalf("expected checkout error from failing quote")
	}
	if strings.Contains(err.Error(), sentinelPAN) || strings.Contains(err.Error(), sentinelCVV) {
		t.Fatalf("raw card credential leaked into error string: %v", err)
	}
	if errors.Unwrap(err) != nil {
		t.Fatalf("scrubbed checkout error must not wrap raw unscrubbed cause: %v", errors.Unwrap(err))
	}

	draft, err := svc.DraftDispute(t.Context(), "owner", &purchases.DraftDisputeRequest{
		OrderID: order.ID,
		Kind:    purchases.DisputeKindOther,
		Reason:  "Need refund",
	})
	if err != nil {
		t.Fatalf("draft dispute: %v", err)
	}
	if _, err := svc.SubmitDispute(t.Context(), "owner", &purchases.SubmitDisputeRequest{DisputeID: draft.ID}); !fault.HasCode(err, purchases.ErrorCodeCheckoutFailed) {
		t.Fatalf("expected SubmitDispute to fail closed without adapter, got %v", err)
	}
}
