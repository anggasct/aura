package gitsync

import (
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "sync"

	operationStatus = "sync.status"
	operationRun    = "sync.run"
	operationDoctor = "sync.doctor"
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
			Summary: "Synchronize reviewed text assets with a Git remote",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationDoctor,
				Summary:     "Report sync gate, profile, transport, and manifest health",
				Description: "Checks sync gate availability, profile validity, transport shape, manifest normalization, and ref state.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      fieldsOutput(operation.OutputRecord, "gate", "profile", "transport", "manifest", "refs"),
			},
			{
				ID:             operationRun,
				Summary:        "Trigger one bounded sync pass",
				Description:    "Runs one bounded synchronization pass against the configured Git remote using content-derived idempotent push keys.",
				Exposure:       operation.ExposureAgent,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternalIdempotent,
				ReachesNetwork: true,
				Output:         fieldsOutput(operation.OutputRecord, "result", "local_ref", "remote_ref"),
			},
			{
				ID:          operationStatus,
				Summary:     "Show sync worker state and last verified refs",
				Description: "Reports the sync worker state, local and remote refs, and the last verified timestamp.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      fieldsOutput(operation.OutputRecord, "state", "local_ref", "remote_ref", "last_verified_at"),
			},
		},
	}
}
