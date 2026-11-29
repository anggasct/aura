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

func newUsageOpsRig(t *testing.T) (*operationtest.Rig, *usage.Ledger) {
	t.Helper()
	db := operationtest.OpenDatabase(t, usage.Schema())
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:    "primary",
		Currency:             "USD",
		MicrosPerInputToken:  10,
		MicrosPerOutputToken: 20,
		EffectiveFrom:        time.Unix(0, 0),
		MaxReservationRate:   100,
		Source:               "config",
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}
	cfg := usage.Default()
	ledger, err := usage.NewTurnLedger(cfg, nil, db, prices, nil)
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
	if err := os.WriteFile(pricesFile, []byte("version: 1\nprices:\n  - model_definition_id: custom\n    currency: USD\n    micros_per_input_token: 5\n    micros_per_output_token: 15\n    effective_from: 2026-01-01T00:00:00Z\n    max_reservation_rate: 100\n    source: file\n"), 0o600); err != nil {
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

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(b)
}
