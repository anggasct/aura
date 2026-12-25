package usage_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/usage"
)

func newUsageOpsRigWithConfig(t *testing.T, cfg usage.Config) (*operationtest.Rig, *usage.Ledger) {
	t.Helper()
	db := operationtest.OpenDatabase(t, usage.Schema())
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  10000000,
		MicrosPerMillionOutputTokens: 20000000,
		EffectiveFrom:                time.Unix(0, 0),
		MaxReservationRate:           100,
		Source:                       "config",
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}
	ledger, err := usage.NewTurnLedger(&cfg, nil, db, prices, nil)
	if err != nil {
		t.Fatalf("usage.NewTurnLedger: %v", err)
	}
	ops, err := usage.NewOperations(&usage.OperationDeps{
		Ledger: ledger,
		Prices: prices,
	})
	if err != nil {
		t.Fatalf("usage.NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{usage.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	return rig, ledger
}

func newUsageOpsRig(t *testing.T) (*operationtest.Rig, *usage.Ledger) {
	t.Helper()
	return newUsageOpsRigWithConfig(t, usage.Default())
}

func TestUsageOperations(t *testing.T) {
	rig, _ := newUsageOpsRig(t)
	cliCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	if _, err := rig.Registry.Invoke(t.Context(), "usage.status", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{}`)}); err != nil {
		t.Fatalf("usage.status: %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "usage.status", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"by":"persona"}`)}); err != nil {
		t.Fatalf("usage.status(by=persona): %v", err)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "usage.entries", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"limit":10}`)}); err != nil {
		t.Fatalf("usage.entries: %v", err)
	}

	pricesFile := filepath.Join(t.TempDir(), "prices.yaml")
	if err := os.WriteFile(pricesFile, []byte("version: 2\nprices:\n  - model_definition_id: custom\n    currency: USD\n    micros_per_million_input_tokens: 5000000\n    micros_per_million_output_tokens: 15000000\n    effective_from: 2026-01-01T00:00:00Z\n    max_reservation_rate: 100\n    source: file\n"), 0o600); err != nil {
		t.Fatalf("write prices.yaml: %v", err)
	}
	pricesRes, err := rig.Registry.Invoke(t.Context(), "usage.prices", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"prices":` + mustJSON(t, pricesFile) + `}`),
	})
	if err != nil {
		t.Fatalf("usage.prices(--prices): %v", err)
	}
	var pricesOut struct {
		Rows []struct {
			Model string `json:"model"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(pricesRes.Data, &pricesOut); err != nil {
		t.Fatalf("decode prices: %v", err)
	}
	if len(pricesOut.Rows) != 2 {
		t.Fatalf("prices rows = %d, want 2 (config + file)", len(pricesOut.Rows))
	}
}

func TestUsageReconcileWritesOnlyInsideCommit(t *testing.T) {
	rig, _ := newUsageOpsRig(t)
	operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
		Registry: rig.Registry,
		DB:       rig.DB,
		ID:       "usage.reconcile",
		Input:    json.RawMessage(`{}`),
	})
}

func TestUsageStatusUncappedRemainingIsNull(t *testing.T) {
	cfg := usage.Default()
	cfg.DailyBudgetMicros = 0
	cfg.MonthlyBudgetMicros = 0
	rig, ledger := newUsageOpsRigWithConfig(t, cfg)
	resv, err := ledger.Reserve(t.Context(), &usage.ReserveRequest{
		InvocationID:             "inv-uncapped-1",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		AgentID:                  "main",
		KnownInputTokens:         10,
		RequestedMaxOutputTokens: 20,
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if _, err := ledger.Settle(t.Context(), &usage.SettleRequest{
		ReservationID: resv.ID,
		Usage:         usage.Usage{InputTokens: 10, OutputTokens: 5},
	}); err != nil {
		t.Fatalf("Settle: %v", err)
	}

	st, err := ledger.Status(t.Context())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.DayUsedMicros() <= 0 {
		t.Fatalf("DayUsedMicros = %d, want > 0", st.DayUsedMicros())
	}
	if st.DayRemainingMicros() != nil || st.MonthRemainingMicros() != nil {
		t.Fatalf("uncapped remaining = (%v, %v), want (nil, nil)", st.DayRemainingMicros(), st.MonthRemainingMicros())
	}

	cliCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}
	res, err := rig.Registry.Invoke(t.Context(), "usage.status", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("usage.status: %v", err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(res.Data, &decoded); err != nil {
		t.Fatalf("unmarshal usage.status: %v", err)
	}
	if string(decoded["day_remaining_micros"]) != "null" {
		t.Fatalf("day_remaining_micros = %s, want null", decoded["day_remaining_micros"])
	}
	if string(decoded["month_remaining_micros"]) != "null" {
		t.Fatalf("month_remaining_micros = %s, want null", decoded["month_remaining_micros"])
	}
}

func TestUsageStatusCappedRemainingExact(t *testing.T) {
	capped := &usage.Status{
		DailyCapMicros:     1000,
		MonthlyCapMicros:   5000,
		DaySettledMicros:   250,
		MonthSettledMicros: 5200,
	}
	dayRem := capped.DayRemainingMicros()
	monthRem := capped.MonthRemainingMicros()
	if dayRem == nil || *dayRem != 750 {
		t.Fatalf("DayRemainingMicros = %v, want 750", dayRem)
	}
	if monthRem == nil || *monthRem != -200 {
		t.Fatalf("MonthRemainingMicros = %v, want -200", monthRem)
	}
	exhausted := &usage.Status{
		DailyCapMicros:   100,
		DaySettledMicros: 100,
	}
	exRem := exhausted.DayRemainingMicros()
	if exRem == nil || *exRem != 0 {
		t.Fatalf("exhausted DayRemainingMicros = %v, want 0", exRem)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(b)
}
