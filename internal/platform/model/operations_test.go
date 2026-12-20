package model_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

func newModelOpsRig(t *testing.T) (*operationtest.Rig, *model.CircuitManager) {
	t.Helper()
	db := operationtest.OpenDatabase(t, model.Schema())
	cfg := model.Config{
		Definitions: map[string]model.Definition{
			"primary": {Protocol: model.ProtocolOpenAIChatCompat, Model: "gpt-test", BaseURL: "https://api.example.com"},
		},
	}
	routes := map[string]model.ModelRoute{
		"fast": {Candidates: []string{"primary"}},
	}
	store := model.NewSQLiteCircuitCheckpointStore(db)
	cm := model.NewCircuitManager(func() time.Time { return operationtest.Epoch }, store)
	def := cfg.Definitions["primary"]
	resolved, err := cfg.ResolveDefinition(&def)
	if err != nil {
		t.Fatalf("ResolveDefinition: %v", err)
	}
	cm.Register("primary", resolved.BaseURL, model.ComputeConfigDigest(&def, &resolved), model.DefaultCircuitPolicy())
	ops, err := model.NewOperations(&model.OperationDeps{
		Models:   cfg,
		Routes:   routes,
		DB:       db,
		Circuits: cm,
	})
	if err != nil {
		t.Fatalf("model.NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{model.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	return rig, cm
}

func TestModelOperationsRoutesCircuitsAndReset(t *testing.T) {
	rig, cm := newModelOpsRig(t)
	cliCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	routesRes, err := rig.Registry.Invoke(t.Context(), "models.routes", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("models.routes: %v", err)
	}
	var routesOut struct {
		Rows []struct {
			Route      string `json:"route"`
			Candidates string `json:"candidates"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(routesRes.Data, &routesOut); err != nil {
		t.Fatalf("decode routes: %v", err)
	}
	if len(routesOut.Rows) != 1 || routesOut.Rows[0].Route != "fast" || routesOut.Rows[0].Candidates != "primary" {
		t.Fatalf("routes = %+v", routesOut.Rows)
	}

	key, ok := cm.LookupKey("primary")
	if !ok {
		t.Fatal("primary circuit not registered")
	}
	for range 3 {
		cm.RecordFailure(t.Context(), key, model.ErrorClassTransient)
	}

	circuitsRes, err := rig.Registry.Invoke(t.Context(), "models.circuits", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("models.circuits: %v", err)
	}
	var circuitsOut struct {
		Rows []struct {
			CircuitKey string `json:"circuit_key"`
			State      string `json:"state"`
			Failures   int    `json:"failures"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(circuitsRes.Data, &circuitsOut); err != nil {
		t.Fatalf("decode circuits: %v", err)
	}
	if len(circuitsOut.Rows) != 1 || circuitsOut.Rows[0].State != string(model.CircuitStateOpen) {
		t.Fatalf("circuits = %+v, want open", circuitsOut.Rows)
	}

	resetRes, err := rig.Registry.Invoke(t.Context(), "models.circuit-reset", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"definition_id":"primary"}`)})
	if err != nil {
		t.Fatalf("models.circuit-reset: %v", err)
	}
	var resetOut struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(resetRes.Data, &resetOut); err != nil {
		t.Fatalf("decode reset: %v", err)
	}
	if resetOut.State != string(model.CircuitStateClosed) {
		t.Fatalf("reset state = %q, want closed", resetOut.State)
	}

	_, err = rig.Registry.Invoke(t.Context(), "models.circuit-reset", &operation.Call{Caller: cliCaller, Input: json.RawMessage(`{"definition_id":"missing"}`)})
	if !fault.HasCode(err, operation.ErrorCodeFailed) || !fault.HasCode(err, model.ErrorCodeNotFound) {
		t.Fatalf("circuit-reset(missing) = %v, want operation_failed wrapping model_not_found", err)
	}
}

func TestModelCircuitResetWritesOnlyInsideCommit(t *testing.T) {
	rig, _ := newModelOpsRig(t)
	operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
		Registry: rig.Registry,
		DB:       rig.DB,
		ID:       "models.circuit-reset",
		Input:    json.RawMessage(`{"definition_id":"primary"}`),
	})
}
