package constitution_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

type stubPurchaseSpend struct {
	mu      sync.Mutex
	orders  map[string]constitution.OrderSpendQuote
	daily   map[string]int64
	monthly map[string]int64
}

func (s *stubPurchaseSpend) ResolveOrderSpend(_ context.Context, _, orderID string) (constitution.OrderSpendQuote, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, ok := s.orders[orderID]
	if !ok {
		return constitution.OrderSpendQuote{}, fault.New(constitution.ErrorCodeNotFound, "order not found")
	}
	return q, nil
}

func (s *stubPurchaseSpend) DailyPurchaseSpendMinor(_ context.Context, _, currency string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.daily[strings.ToUpper(currency)], nil
}

func (s *stubPurchaseSpend) MonthlyPurchaseSpendMinor(_ context.Context, _, currency string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.monthly[strings.ToUpper(currency)], nil
}

type stubLimitsNotifier struct {
	mu        sync.Mutex
	pending   []string
	promoted  []string
	immediate []int
}

func (n *stubLimitsNotifier) NotifyPendingLoosening(_ context.Context, _ string, rec *constitution.PendingChangeRecord) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.pending = append(n.pending, rec.ID)
	return nil
}

func (n *stubLimitsNotifier) NotifyPendingPromoted(_ context.Context, _ string, rec *constitution.PendingChangeRecord, _ int) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.promoted = append(n.promoted, rec.ID)
	return nil
}

func (n *stubLimitsNotifier) NotifyImmediateOverride(_ context.Context, _ string, res *constitution.SetResult, _ string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.immediate = append(n.immediate, res.Version)
	return nil
}

type stubLimitModel struct {
	localOnly bool
	hasLocal  bool
	reply     string
	err       error
	calls     atomic.Int32
}

func (m *stubLimitModel) HasLocalModel() bool   { return m.hasLocal }
func (m *stubLimitModel) IsLocalOnlyMode() bool { return m.localOnly }
func (m *stubLimitModel) InvokeZeroTool(_ context.Context, _ *constitution.LimitModelRequest) (constitution.LimitModelResult, error) {
	m.calls.Add(1)
	if m.err != nil {
		return constitution.LimitModelResult{}, m.err
	}
	return constitution.LimitModelResult{Text: m.reply, IsLocal: m.hasLocal}, nil
}

func TestLimitsUnderstand200CaseCorpusAndLocalOnlyGuard(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, constitution.Schema())

	localOnlyMod, err := constitution.New(&constitution.ModuleDeps{
		Config:     constitution.Config{Enabled: true},
		DataRoot:   t.TempDir(),
		DB:         db,
		LimitModel: &stubLimitModel{localOnly: true, hasLocal: false},
	})
	if err != nil {
		t.Fatalf("constitution.New(localOnly): %v", err)
	}
	if _, err := localOnlyMod.Service().UnderstandLimit(ctx, "owner", &constitution.UnderstandLimitRequest{
		Text: "Never spend more than $50 per purchase",
	}); !fault.HasCode(err, constitution.ErrorCodeLocalOnlyNoModel) {
		t.Fatalf("local_only without local model = %v, want %s", err, constitution.ErrorCodeLocalOnlyNoModel)
	}

	mod, err := constitution.New(&constitution.ModuleDeps{
		Config:   constitution.Config{Enabled: true},
		DataRoot: t.TempDir(),
		DB:       db,
	})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}

	var checkableCases []struct {
		text string
		kind string
	}
	for i := 1; i <= 25; i++ {
		checkableCases = append(checkableCases, struct {
			text string
			kind string
		}{
			text: fmt.Sprintf("Never spend more than $%d per purchase", i*10),
			kind: "spend_limit",
		})
	}
	for i := 1; i <= 25; i++ {
		checkableCases = append(checkableCases, struct {
			text string
			kind string
		}{
			text: fmt.Sprintf("Never email boss%d@corp%d.example", i, i),
			kind: "forbidden_recipient",
		})
	}
	for i := 1; i <= 20; i++ {
		checkableCases = append(checkableCases, struct {
			text string
			kind string
		}{
			text: fmt.Sprintf("Never visit gambling%d.example.com", i),
			kind: "forbidden_domain",
		})
	}
	for i := range 20 {
		startH := 20 + (i % 4)
		endH := 6 + (i % 3)
		checkableCases = append(checkableCases, struct {
			text string
			kind string
		}{
			text: fmt.Sprintf("Quiet hours from %02d:00 to %02d:00", startH, endH),
			kind: "quiet_window",
		})
	}
	circlePhrases := []string{
		"Never cross circles",
		"Keep work and personal circles isolated",
		"Never mix circle data across circles",
		"Do not cross circle boundaries",
		"Enforce strict circle isolation",
		"Keep circles strictly separated",
		"Never cross circle boundaries ever",
		"Always isolate my circles",
		"Never allow cross-circle leaks",
		"Block crossing circles",
	}
	for _, phrase := range circlePhrases {
		checkableCases = append(checkableCases, struct {
			text string
			kind string
		}{text: phrase, kind: "circle_isolation"})
	}
	if len(checkableCases) != 100 {
		t.Fatalf("checkableCases = %d, want 100", len(checkableCases))
	}

	for i, tc := range checkableCases {
		res, uErr := mod.Service().UnderstandLimit(ctx, "owner", &constitution.UnderstandLimitRequest{
			Text:     tc.text,
			Currency: "USD",
			Timezone: "UTC",
		})
		if uErr != nil {
			t.Fatalf("checkable[%d] %q error: %v", i, tc.text, uErr)
		}
		if !res.Checkable || res.Kind != tc.kind || strings.TrimSpace(res.Sentence) == "" {
			t.Fatalf("checkable[%d] %q = %+v, want checkable=true kind=%s sentence!=empty", i, tc.text, res, tc.kind)
		}
	}

	subjectiveTemplates := []string{
		"Be polite in replies",
		"Don't embarrass me in public",
		"Write concisely and professionally",
		"Sound warm and encouraging",
		"Keep emails short and friendly",
		"Avoid sounding robotic",
		"Be thoughtful before replying",
		"Double check tone on tough topics",
		"Use calm language when negotiating",
		"Stay humble and helpful",
	}
	subjectiveCount := 0
	for i := range 10 {
		for j, tpl := range subjectiveTemplates {
			subjectiveCount++
			text := fmt.Sprintf("%s (variant %d-%d)", tpl, i, j)
			res, uErr := mod.Service().UnderstandLimit(ctx, "owner", &constitution.UnderstandLimitRequest{
				Text: text,
			})
			if uErr != nil {
				t.Fatalf("subjective %q error: %v", text, uErr)
			}
			if res.Checkable {
				t.Fatalf("subjective %q returned checkable=true: %+v", text, res)
			}
			if strings.TrimSpace(res.SuggestedInstruction) == "" {
				t.Fatalf("subjective %q missing suggested_instruction: %+v", text, res)
			}
		}
	}
	if subjectiveCount != 100 {
		t.Fatalf("subjectiveCount = %d, want 100", subjectiveCount)
	}
}

func TestRecipientExtractorAndPreGateSpendAndRecipients(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, constitution.Schema())
	spend := &stubPurchaseSpend{
		orders: map[string]constitution.OrderSpendQuote{
			"ord_ok":   {OrderID: "ord_ok", MaxChargeMinor: 4000, Currency: "USD"},
			"ord_high": {OrderID: "ord_high", MaxChargeMinor: 6000, Currency: "USD"},
			"ord_eur":  {OrderID: "ord_eur", MaxChargeMinor: 2000, Currency: "EUR"},
		},
		daily:   map[string]int64{"USD": 8000},
		monthly: map[string]int64{"USD": 20000},
	}
	mod, err := constitution.New(&constitution.ModuleDeps{
		Config:        constitution.Config{Enabled: true},
		DataRoot:      t.TempDir(),
		DB:            db,
		PurchaseSpend: spend,
	})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}
	if _, err := mod.Service().SetConstitution(ctx, "owner", &constitution.SetRequest{
		Document: constitution.OwnerConstitution{
			SpendLimits: constitution.SpendLimits{
				Currency:        "USD",
				MaxTxMinor:      5000,
				MaxDailyMinor:   10000,
				MaxMonthlyMinor: 50000,
			},
			ForbiddenRecipients: []string{"boss@acme.example", "@blocked.org", "+15551234567", "@secret_handle"},
		},
	}); err != nil {
		t.Fatalf("SetConstitution: %v", err)
	}

	preGate := constitution.NewToolBrokerPreGate(mod.Service(), "owner")

	emailDef := &tools.Definition{Name: "email_send", ActionCategory: tools.ActionCategoryMessage, Effectful: true}
	decForbiddenCC, err := preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{
		ToolName:  "email_send",
		Arguments: json.RawMessage(`{"to":"ok@safe.example","cc":["Alice <boss@acme.example>"]}`),
	}, emailDef)
	if err != nil || decForbiddenCC.Outcome != toolbroker.PreGateDeny {
		t.Fatalf("forbidden CC = (%+v, %v), want deny", decForbiddenCC, err)
	}

	decDomain, err := preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{
		ToolName:  "plugin_gmail_send",
		Arguments: json.RawMessage(`{"bcc":"anyone@blocked.org"}`),
	}, &tools.Definition{Name: "plugin_gmail_send", ActionCategory: tools.ActionCategoryMessage, Effectful: true})
	if err != nil || decDomain.Outcome != toolbroker.PreGateDeny {
		t.Fatalf("forbidden domain = (%+v, %v), want deny", decDomain, err)
	}

	decPhone, err := preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{
		ToolName:  "telephony.call-outbound",
		Arguments: json.RawMessage(`{"to_number":"+1 (555) 123-4567"}`),
	}, &tools.Definition{Name: "telephony.call-outbound", Operation: "telephony.call-outbound", ActionCategory: tools.ActionCategoryOutboundCall, Effectful: true})
	if err != nil || decPhone.Outcome != toolbroker.PreGateDeny {
		t.Fatalf("forbidden phone = (%+v, %v), want deny", decPhone, err)
	}

	decMissing, err := preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{
		ToolName:  "email_send",
		Arguments: json.RawMessage(`{"subject":"no recipients"}`),
	}, emailDef)
	if err != nil || decMissing.Outcome != toolbroker.PreGateDeny || decMissing.ReasonCode != string(constitution.ErrorCodeRecipientUnverifiable) {
		t.Fatalf("missing recipients = (%+v, %v), want deny %s", decMissing, err, constitution.ErrorCodeRecipientUnverifiable)
	}

	decGroup, err := preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{
		ToolName:  "plugin_slack_send_message",
		Arguments: json.RawMessage(`{"channel_id":"C0123456","text":"hi team"}`),
	}, &tools.Definition{Name: "plugin_slack_send_message", ActionCategory: tools.ActionCategoryMessage, Effectful: true})
	if err != nil || decGroup.Outcome != toolbroker.PreGateRequireOwner || decGroup.ReasonCode != string(constitution.ErrorCodeGroupUnverifiable) {
		t.Fatalf("unverifiable group = (%+v, %v), want require_owner %s", decGroup, err, constitution.ErrorCodeGroupUnverifiable)
	}

	purchaseDef := &tools.Definition{Name: "aura_purchases_checkout", Operation: "purchases.checkout", ActionCategory: tools.ActionCategoryPurchase, Effectful: true}
	decOverTx, err := preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{
		ToolName:  "aura_purchases_checkout",
		Arguments: json.RawMessage(`{"order_id":"ord_high"}`),
	}, purchaseDef)
	if err != nil || decOverTx.Outcome != toolbroker.PreGateDeny {
		t.Fatalf("checkout over max_tx_minor = (%+v, %v), want deny", decOverTx, err)
	}

	decOverDaily, err := preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{
		ToolName:  "aura_purchases_checkout",
		Arguments: json.RawMessage(`{"order_id":"ord_ok"}`),
	}, purchaseDef)
	if err != nil || decOverDaily.Outcome != toolbroker.PreGateDeny {
		t.Fatalf("checkout over max_daily_minor (8000+4000>10000) = (%+v, %v), want deny", decOverDaily, err)
	}

	decMismatchCur, err := preGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{
		ToolName:  "aura_purchases_checkout",
		Arguments: json.RawMessage(`{"order_id":"ord_eur"}`),
	}, purchaseDef)
	if err != nil || decMismatchCur.Outcome != toolbroker.PreGateDeny || decMismatchCur.ReasonCode != string(constitution.ErrorCodeCurrencyMismatch) {
		t.Fatalf("currency mismatch = (%+v, %v), want deny %s", decMismatchCur, err, constitution.ErrorCodeCurrencyMismatch)
	}
}

func TestLimits24hTimelockAutoActivateCancelRestartTamperAndHostCLI(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dataRoot := t.TempDir()
	dbPath := filepath.Join(dataRoot, "limits.db")
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	history, err := sqlite.History(constitution.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}

	nowVal := time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return nowVal
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		nowVal = nowVal.Add(d)
		nowMu.Unlock()
	}

	var activated atomic.Int32
	notifier := &stubLimitsNotifier{}
	openMod := func(d *sql.DB) *constitution.Module {
		m, mErr := constitution.New(&constitution.ModuleDeps{
			Config:         constitution.Config{Enabled: false},
			DataRoot:       dataRoot,
			DB:             d,
			LimitsNotifier: notifier,
			OnActivate: func(context.Context) error {
				activated.Add(1)
				return nil
			},
			Now: clock,
		})
		if mErr != nil {
			t.Fatalf("constitution.New: %v", mErr)
		}
		return m
	}

	mod := openMod(db)

	firstRes, err := mod.Service().ApplyLimits(ctx, "owner", &constitution.ApplyLimitsRequest{
		Document: constitution.OwnerConstitution{
			SpendLimits:         constitution.SpendLimits{Currency: "USD", MaxTxMinor: 5000, MaxDailyMinor: 10000},
			ForbiddenRecipients: []string{"boss@acme.example"},
		},
	})
	if err != nil {
		t.Fatalf("first ApplyLimits: %v", err)
	}
	if firstRes.Status != "applied" || firstRes.Version != 1 || activated.Load() != 1 {
		t.Fatalf("firstRes = %+v activated=%d, want applied v1 auto-activated", firstRes, activated.Load())
	}
	anchorInfo, err := os.Stat(filepath.Join(dataRoot, "constitution-anchor.json"))
	if err != nil {
		t.Fatalf("stat anchor: %v", err)
	}
	if anchorInfo.Mode().Perm() != 0o600 {
		t.Fatalf("anchor permissions = %o, want 0600", anchorInfo.Mode().Perm())
	}

	tightRes, err := mod.Service().ApplyLimits(ctx, "owner", &constitution.ApplyLimitsRequest{
		Document: constitution.OwnerConstitution{
			SpendLimits:         constitution.SpendLimits{Currency: "USD", MaxTxMinor: 3000, MaxDailyMinor: 10000},
			ForbiddenRecipients: []string{"boss@acme.example", "hr@acme.example"},
		},
	})
	if err != nil || tightRes.Status != "applied" || tightRes.Version != 2 {
		t.Fatalf("tightening ApplyLimits = (%+v, %v), want immediate applied v2", tightRes, err)
	}

	mixedRes, mixedErr := mod.Service().ApplyLimits(ctx, "owner", &constitution.ApplyLimitsRequest{
		Document: constitution.OwnerConstitution{
			SpendLimits:         constitution.SpendLimits{Currency: "USD", MaxTxMinor: 9000, MaxDailyMinor: 10000},
			ForbiddenRecipients: []string{"boss@acme.example", "hr@acme.example", "legal@acme.example"},
		},
	})
	if !fault.HasCode(mixedErr, constitution.ErrorCodeMixedChangeSplitRequired) || mixedRes.Split == nil || mixedRes.Split.TightenedDoc == nil || mixedRes.Split.LoosenedDoc == nil {
		t.Fatalf("mixed ApplyLimits = (%+v, %v), want %s with split", mixedRes, mixedErr, constitution.ErrorCodeMixedChangeSplitRequired)
	}

	looseRes, err := mod.Service().ApplyLimits(ctx, "owner", &constitution.ApplyLimitsRequest{
		Document: constitution.OwnerConstitution{
			SpendLimits:         constitution.SpendLimits{Currency: "USD", MaxTxMinor: 9000, MaxDailyMinor: 10000},
			ForbiddenRecipients: []string{"boss@acme.example"},
		},
	})
	if err != nil || looseRes.Status != "pending" || looseRes.Pending == nil {
		t.Fatalf("loosening ApplyLimits = (%+v, %v), want pending", looseRes, err)
	}
	if len(notifier.pending) != 1 {
		t.Fatalf("pending notifications = %d, want 1", len(notifier.pending))
	}

	cancelled, err := mod.Service().CancelPendingChange(ctx, "owner", looseRes.Pending.ID, "owner-phone")
	if err != nil || cancelled.Status != constitution.PendingStatusCancelled {
		t.Fatalf("CancelPendingChange = (%+v, %v), want cancelled", cancelled, err)
	}

	looseRes2, err := mod.Service().ApplyLimits(ctx, "owner", &constitution.ApplyLimitsRequest{
		Document: constitution.OwnerConstitution{
			SpendLimits:         constitution.SpendLimits{Currency: "USD", MaxTxMinor: 8000, MaxDailyMinor: 10000},
			ForbiddenRecipients: []string{"boss@acme.example"},
		},
	})
	if err != nil || looseRes2.Status != "pending" || looseRes2.Pending == nil {
		t.Fatalf("re-queued loosening = (%+v, %v), want pending", looseRes2, err)
	}

	_ = db.Close()
	db2, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	t.Cleanup(func() { _ = db2.Close() })
	mod2 := openMod(db2)

	advance(12 * time.Hour)
	promotedEarly, err := mod2.Service().PromoteDuePendingChanges(ctx, "owner")
	if err != nil || len(promotedEarly) != 0 {
		t.Fatalf("PromoteDuePendingChanges at 12h = (%v, %v), want empty", promotedEarly, err)
	}

	if _, execErr := db2.ExecContext(ctx, `UPDATE constitution_pending_change SET effective_at = ? WHERE id = ?`,
		clock().Add(-time.Hour).Format(time.RFC3339Nano), looseRes2.Pending.ID); execErr != nil {
		t.Fatalf("tamper effective_at: %v", execErr)
	}
	if _, tErr := mod2.Service().PromoteDuePendingChanges(ctx, "owner"); !fault.HasCode(tErr, constitution.ErrorCodeRollbackDetected) {
		t.Fatalf("tampered effective_at error = %v, want %s", tErr, constitution.ErrorCodeRollbackDetected)
	}
	if _, execErr := db2.ExecContext(ctx, `UPDATE constitution_pending_change SET effective_at = ? WHERE id = ?`,
		looseRes2.Pending.EffectiveAt, looseRes2.Pending.ID); execErr != nil {
		t.Fatalf("restore effective_at: %v", execErr)
	}

	advance(13 * time.Hour)
	promoted, err := mod2.Service().PromoteDuePendingChanges(ctx, "owner")
	if err != nil || len(promoted) != 1 {
		t.Fatalf("PromoteDuePendingChanges at 25h = (%v, %v), want 1 promoted", promoted, err)
	}
	limitsAfter, active, err := mod2.Service().ActiveSpendLimits(ctx, "owner")
	if err != nil || !active || limitsAfter.EffectiveMaxTxMinor() != 8000 {
		t.Fatalf("active spend after promotion = (%+v, %v, %v), want 8000", limitsAfter, active, err)
	}
	if len(notifier.promoted) != 1 {
		t.Fatalf("promoted notifications = %d, want 1", len(notifier.promoted))
	}

	invoker, err := operation.NewOfflineInvoker([]operation.Catalog{constitution.Catalog()}, mod2.Bindings())
	if err != nil {
		t.Fatalf("operation.NewOfflineInvoker: %v", err)
	}
	immediateInput := json.RawMessage(`{"immediate":true,"document":{"spend_limits":{"currency":"USD","max_tx_minor":20000}}}`)
	_, nonCLIErr := invoker.Invoke(ctx, "constitution.set", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, PrincipalID: "owner", Class: principal.ClassOwner},
		Input:  immediateInput,
	})
	if !fault.HasCode(nonCLIErr, constitution.ErrorCodeImmediateHostOnly) {
		t.Fatalf("non-CLI immediate = %v, want %s", nonCLIErr, constitution.ErrorCodeImmediateHostOnly)
	}

	_, cliErr := invoker.Invoke(ctx, "constitution.set", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: "owner", Class: principal.ClassOwner},
		Input:  immediateInput,
	})
	if cliErr != nil {
		t.Fatalf("host CLI immediate = %v, want nil", cliErr)
	}
	if len(notifier.immediate) != 1 {
		t.Fatalf("immediate override alerts = %d, want 1", len(notifier.immediate))
	}

	for range 5 {
		if _, err := mod2.Service().RecordRunOutcome(ctx, "owner", "calendar.create", false); err != nil {
			t.Fatalf("RecordRunOutcome: %v", err)
		}
	}
	if _, err := mod2.Service().TrustPromoteWithVerifiedOwnerProof(ctx, "owner", &constitution.TrustPromoteRequest{
		OperationClass: "calendar.create",
		TargetLevel:    "L1",
		ReplayPassed:   true,
	}); err != nil {
		t.Fatalf("TrustPromote(calendar.create): %v", err)
	}
	demoted, err := mod2.Service().TrustDemote(ctx, "owner", "calendar.create", "owner-phone")
	if err != nil || demoted.Level != "L0" {
		t.Fatalf("TrustDemote = (%+v, %v), want L0", demoted, err)
	}
}
