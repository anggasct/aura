package shellexec

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "exec"

	operationExecAllowList   = "exec.allow-list"
	operationExecAllowAdd    = "exec.allow-add"
	operationExecAllowRevoke = "exec.allow-revoke"
	operationExecJobsList    = "exec.jobs-list"
	operationExecJobsStatus  = "exec.jobs-status"
	operationExecJobsStop    = "exec.jobs-stop"
)

func ptrInt64(v int64) *int64 { return &v }

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage exec allowlist and background jobs",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationExecAllowList,
				Summary:     "List auto-approved exec command prefixes",
				Description: "Lists built-in read-only exec commands and active owner-saved wildcard command prefix rules.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "pattern"},
						{Name: "source"},
						{Name: "created_at"},
					},
				},
			},
			{
				ID:            operationExecAllowAdd,
				Summary:       "Allow a wildcard exec command prefix",
				Description:   "Adds a persistent 1- or 2-token command prefix rule (such as 'go test') that auto-approves matching exec calls on clean owner turns.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{
						Name:      "pattern",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						Rest:      true,
						MinLength: 1,
						MaxLength: maxPatternBytes + 2,
						Summary:   "command prefix to auto-approve (for example 'go test')",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "pattern"},
						{Name: "label"},
						{Name: "created"},
					},
				},
			},
			{
				ID:          operationExecAllowRevoke,
				Summary:     "Revoke an auto-approved exec command prefix",
				Description: "Revokes an active owner-saved exec command prefix rule by rule id or pattern.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "target",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						Rest:      true,
						MinLength: 1,
						MaxLength: maxPatternBytes + 2,
						Summary:   "allow rule id or command prefix pattern",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "pattern"},
						{Name: "revoked"},
					},
				},
			},
			{
				ID:          operationExecJobsList,
				Summary:     "List background exec jobs",
				Description: "Lists background exec jobs and their metadata without raw output streams.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:    "state",
						Kind:    operation.KindEnum,
						Default: json.RawMessage(`"all"`),
						Enum: []operation.EnumValue{
							{Value: "all"},
							{Value: JobStateRunning},
							{Value: JobStateSucceeded},
							{Value: JobStateFailed},
							{Value: JobStateTimedOut},
							{Value: JobStateStopped},
							{Value: JobStateInterruptedByRestart},
						},
						Summary: "filter jobs by state",
					},
					{
						Name:    "limit",
						Kind:    operation.KindInteger,
						Minimum: ptrInt64(1),
						Maximum: ptrInt64(100),
						Default: json.RawMessage(`20`),
						Summary: "maximum number of jobs to return",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "state"},
						{Name: "command"},
						{Name: "cwd"},
						{Name: "exit_code"},
						{Name: "started_at"},
						{Name: "finished_at"},
						{Name: "session_id"},
					},
				},
			},
			{
				ID:              operationExecJobsStatus,
				Summary:         "Inspect a background exec job and its output tail",
				Description:     "Shows status, diagnostics, and redacted live or persisted stdout/stderr tails for a background exec job.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: 64,
						Summary:   "background exec job identifier",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "state"},
						{Name: "command"},
						{Name: "cwd"},
						{Name: "exit_code"},
						{Name: "signal"},
						{Name: "signal_name"},
						{Name: "reason"},
						{Name: "oom_killed"},
						{Name: "pids_limited"},
						{Name: "disk_limited"},
						{Name: "file_limited"},
						{Name: "stdout"},
						{Name: "stderr"},
						{Name: "stdout_bytes"},
						{Name: "stderr_bytes"},
						{Name: "stdout_truncated"},
						{Name: "stderr_truncated"},
						{Name: "duration_ms"},
						{Name: "timeout_ms"},
						{Name: "started_at"},
						{Name: "finished_at"},
						{Name: "tainted"},
					},
				},
			},
			{
				ID:            operationExecJobsStop,
				Summary:       "Stop a running background exec job",
				Description:   "Terminates a running background exec job cleanly and is idempotent on already-terminal jobs.",
				Exposure:      operation.ExposureAgent,
				Surfaces:      []operation.Surface{operation.SurfaceAgent, operation.SurfaceChat},
				SurfaceReason: "stopping a live background exec job requires the running server supervisor",
				Risk:          operation.RiskChange,
				Commit:        operation.CommitExternalIdempotent,
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: 64,
						Summary:   "background exec job identifier",
					},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "state"},
						{Name: "stopped"},
						{Name: "exit_code"},
						{Name: "signal"},
						{Name: "signal_name"},
						{Name: "reason"},
					},
				},
			},
		},
	}
}
