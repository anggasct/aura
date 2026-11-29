package model

import (
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "models"

	operationRoutes       = "models.routes"
	operationCircuits     = "models.circuits"
	operationCircuitReset = "models.circuit-reset"

	maxDefinitionIDBytes = 256
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Inspect model routes and circuit breaker states",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationRoutes,
				Summary:     "List configured model routes",
				Description: "Lists configured model routes with their candidate failover chain, attempt limit, retry delay budget, and cost budget.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      fieldsOutput(operation.OutputTable, "route", "candidates", "max_attempts", "delay_budget", "cost_budget"),
			},
			{
				ID:          operationCircuits,
				Summary:     "Inspect model circuit states",
				Description: "Lists the current circuit breaker state, failure count, open-until timestamp, and last update for each registered model definition.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      fieldsOutput(operation.OutputTable, "circuit_key", "state", "failures", "open_until", "updated_at"),
			},
			{
				ID:          operationCircuitReset,
				Summary:     "Reset circuit breaker state for a model definition",
				Description: "Closes the circuit breaker for one model definition and removes its persisted checkpoint so the next invocation can proceed immediately.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "definition_id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxDefinitionIDBytes,
						Summary:   "model definition id or circuit key",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "definition_id", "circuit_key", "state"),
			},
		},
	}
}
