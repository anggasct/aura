package model

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type OperationDeps struct {
	Models   Config
	Routes   map[string]ModelRoute
	DB       *sql.DB
	Circuits *CircuitManager
}

type Operations struct {
	models   Config
	routes   map[string]ModelRoute
	db       *sql.DB
	circuits *CircuitManager
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil {
		return nil, newError(ErrorCodeInvalidArgument, "", "", "model operations require dependencies")
	}
	return &Operations{
		models:   deps.Models,
		routes:   deps.Routes,
		db:       deps.DB,
		circuits: deps.Circuits,
	}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationRoutes, Handle: o.listRoutes},
		{ID: operationCircuits, Handle: o.listCircuits},
		{ID: operationCircuitReset, Handle: o.resetCircuit},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func (o *Operations) listRoutes(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	rows := make([]map[string]any, 0, len(o.routes))
	for _, routeName := range slices.Sorted(maps.Keys(o.routes)) {
		route := o.routes[routeName]
		attempts := route.MaxProviderAttempts
		if attempts <= 0 {
			attempts = DefaultModelRouteMaxProviderAttempts
		}
		delay := time.Duration(route.RetryDelayBudget)
		if delay <= 0 {
			delay = DefaultModelRouteRetryDelayBudget
		}
		cost := "-"
		if route.CostBudgetUSD > 0 {
			cost = fmt.Sprintf("$%.2f", route.CostBudgetUSD)
		}
		rows = append(rows, map[string]any{
			"route":        routeName,
			"candidates":   strings.Join(route.Candidates, ", "),
			"max_attempts": attempts,
			"delay_budget": delay.String(),
			"cost_budget":  cost,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) loadCircuits(ctx context.Context) (*CircuitManager, CircuitCheckpointStore, error) {
	if o.db == nil {
		return nil, nil, newError(ErrorCodeInvalidArgument, "", "", "model circuit operations require an open database")
	}
	checkpointStore := NewSQLiteCircuitCheckpointStore(o.db)
	if o.circuits != nil {
		return o.circuits, checkpointStore, nil
	}
	cm := NewCircuitManager(time.Now, checkpointStore)
	for name := range o.models.Definitions {
		def := o.models.Definitions[name]
		resolved, err := o.models.ResolveDefinition(&def)
		if err != nil {
			return nil, nil, err
		}
		digest := ComputeConfigDigest(&def, &resolved)
		cm.Register(name, resolved.BaseURL, digest, DefaultCircuitPolicy())
	}
	if err := cm.LoadCheckpoints(ctx); err != nil {
		return nil, nil, err
	}
	return cm, checkpointStore, nil
}

func (o *Operations) listCircuits(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	cm, _, err := o.loadCircuits(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	statuses := cm.Inspect()
	rows := make([]map[string]any, 0, len(statuses))
	for i := range statuses {
		status := &statuses[i]
		openUntil := "-"
		if status.OpenUntil != nil && !status.OpenUntil.IsZero() {
			openUntil = status.OpenUntil.UTC().Format(time.RFC3339)
		}
		updatedAt := "-"
		if !status.UpdatedAt.IsZero() {
			updatedAt = status.UpdatedAt.UTC().Format(time.RFC3339)
		}
		rows = append(rows, map[string]any{
			"circuit_key": status.Key,
			"state":       string(status.State),
			"failures":    status.ConsecutiveFailures,
			"open_until":  openUntil,
			"updated_at":  updatedAt,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) resetCircuit(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		DefinitionID string `json:"definition_id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	cm, checkpointStore, err := o.loadCircuits(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	key, ok := cm.LookupKey(in.DefinitionID)
	if !ok {
		return operation.Result{}, moduleFailure(newError(ErrorCodeNotFound, in.DefinitionID, "", fmt.Sprintf("circuit for model definition %q not found", in.DefinitionID)))
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if err := checkpointStore.Delete(ctx, key); err != nil {
			return operation.Result{}, err
		}
		sqlite.AfterCommit(ctx, o.db, func() {
			cm.ResetMemory(ctx, key)
		})
		return operation.JSONResult(map[string]any{
			"definition_id": in.DefinitionID,
			"circuit_key":   key,
			"state":         string(CircuitStateClosed),
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}
