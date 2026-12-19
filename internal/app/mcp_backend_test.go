package app

import (
	"context"
	"encoding/json"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/httpchat"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestAppMCPBackendWithOperationRegistry(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), operation.Schema())
	ctx := t.Context()

	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("new journal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("new executor: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("new broker: %v", err)
	}

	cfg := appconfig.Default()
	cfg.MCPServer.Enabled = true
	cfg.MCPServer.HTTPEnabled = true

	catalog := operation.Catalog{
		Group: operation.Group{Name: "goals", Summary: "Goals"},
		Descriptors: []operation.Descriptor{
			{
				ID:          "goals.list",
				Summary:     "List goals",
				Description: "Lists owner goals",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      operation.Output{Kind: operation.OutputTable, Fields: []operation.OutputField{{Name: "id"}}},
			},
		},
	}
	bindings := []operation.Binding{
		{
			ID: "goals.list",
			Handle: func(context.Context, *operation.Call) (operation.Result, error) {
				return operation.JSONResult(map[string]any{"rows": []map[string]any{{"id": "g1"}}})
			},
		},
	}
	reg, err := operation.NewRegistry([]operation.Catalog{catalog}, bindings, &operation.Deps{
		DB:      db,
		Effects: effects,
		Tools:   broker,
	})
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}

	backend := &appMCPBackend{cfg: &cfg, registry: reg}
	ops := backend.AllowedOperations()
	if len(ops) == 0 {
		t.Fatal("expected allowlisted operations")
	}
	for i := range ops {
		if ops[i].InputSchema == nil {
			t.Fatalf("operation %s missing InputSchema", ops[i].ID)
		}
	}

	res, err := backend.Execute(ctx, "goals.list", &httpchat.Principal{
		ID:        principal.OwnerID,
		Class:     principal.ClassOwner,
		PersonaID: "main",
	}, json.RawMessage(`{}`), "")
	if err != nil {
		t.Fatalf("execute goals.list: %v", err)
	}
	var decoded struct {
		Rows []struct {
			ID string `json:"id"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(res, &decoded); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(decoded.Rows) != 1 || decoded.Rows[0].ID != "g1" {
		t.Fatalf("unexpected result: %s", string(res))
	}
}
