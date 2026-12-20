package purchases_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/modules/purchases"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

func runPurchasesCLI(t *testing.T, reg *operation.Registry, args ...string) string {
	t.Helper()
	open := func(_ *cobra.Command, _ *operation.Descriptor, run func(context.Context, operation.Invoker) error) error {
		return run(t.Context(), reg)
	}
	cmds, err := operation.Commands([]operation.Catalog{purchases.Catalog()}, open)
	if err != nil {
		t.Fatalf("operation.Commands: %v", err)
	}
	root := &cobra.Command{Use: "aura", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(cmds...)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(args)
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("CLI %v failed: %v", args, err)
	}
	return out.String()
}

func TestPurchasesListThroughOperationRegistry(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, purchases.Schema())
	store, err := purchases.NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	clk := &fakeClock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	cfg := purchases.Default()
	cfg.Enabled = true
	svc, err := purchases.NewService(&purchases.ServiceDeps{
		Config: cfg,
		Store:  store,
		Clock:  clk,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tol := 200
	if _, err := svc.SetPolicy(t.Context(), principal.OwnerID, false, &purchases.SetPolicyRequest{
		BaseCurrency:          "USD",
		PerPurchaseLimitMinor: new(int64(10_000)),
		DailyLimitMinor:       new(int64(50_000)),
		MonthlyLimitMinor:     new(int64(200_000)),
		DefaultToleranceBps:   &tol,
		AllowedCurrencies:     []string{"USD"},
		Timezone:              "UTC",
	}); err != nil {
		t.Fatalf("SetPolicy owner: %v", err)
	}
	ops, err := purchases.NewOperations(svc)
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{purchases.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	t.Run("empty purchase list returns rows array and renders table", func(t *testing.T) {
		res, invokeErr := rig.Registry.Invoke(t.Context(), purchases.OperationList, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{}`),
		})
		if invokeErr != nil {
			t.Fatalf("Invoke(purchases.list) empty failed: %v", invokeErr)
		}
		var env map[string]json.RawMessage
		if err := json.Unmarshal(res.Data, &env); err != nil {
			t.Fatalf("result is not a JSON object (%s): %v", string(res.Data), err)
		}
		rawRows, ok := env["rows"]
		if !ok || string(bytes.TrimSpace(rawRows)) != "[]" {
			t.Fatalf("expected empty rows array, got %s", string(res.Data))
		}
		rendered := runPurchasesCLI(t, rig.Registry, "purchases", "list")
		if !strings.Contains(rendered, "ID\tSTATUS\tMERCHANT_NAME") {
			t.Fatalf("CLI purchases list rendered %q, want header", rendered)
		}
	})

	order, err := svc.PrepareOrder(t.Context(), principal.OwnerID, "sess-1", false, "", basePrepareReq("acme.example", 2500))
	if err != nil {
		t.Fatalf("PrepareOrder: %v", err)
	}

	t.Run("non-empty purchase list returns populated rows and renders table", func(t *testing.T) {
		res, invokeErr := rig.Registry.Invoke(t.Context(), purchases.OperationList, &operation.Call{
			Caller: caller,
			Input:  json.RawMessage(`{}`),
		})
		if invokeErr != nil {
			t.Fatalf("Invoke(purchases.list) populated failed: %v", invokeErr)
		}
		var payload struct {
			Rows []purchases.Order `json:"rows"`
		}
		if err := json.Unmarshal(res.Data, &payload); err != nil {
			t.Fatalf("unmarshal purchases rows: %v (%s)", err, string(res.Data))
		}
		if len(payload.Rows) != 1 || payload.Rows[0].ID != order.ID {
			t.Fatalf("unexpected purchases rows: %+v", payload.Rows)
		}
		rendered := runPurchasesCLI(t, rig.Registry, "purchases", "list")
		if !strings.Contains(rendered, order.ID) || !strings.Contains(rendered, "Acme Shop") {
			t.Fatalf("CLI purchases list missing order %s: %q", order.ID, rendered)
		}
	})
}
