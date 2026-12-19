package turnops

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "sessions"

	OperationFork       = "sessions.fork"
	OperationReplay     = "sessions.replay"
	OperationTranscript = "sessions.transcript"
	OperationExport     = "sessions.export"
	OperationCompact    = "sessions.compact"
	OperationMode       = "sessions.mode"
	OperationRewind     = "sessions.rewind"
)

func int64Ptr(v int64) *int64 {
	return &v
}

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, len(names))
	for i, name := range names {
		fields[i] = operation.OutputField{Name: name}
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Fork, replay, compact, and export durable sessions",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          OperationFork,
				Summary:     "Fork a conversational session at a durable event sequence boundary",
				Description: "Create a new child session anchored to an immutable prefix of an owned conversational session without copying source event bytes.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "source", Kind: operation.KindString, Required: true, Position: 1, Summary: "source session id to fork"},
					{Name: "at", Kind: operation.KindInteger, Required: true, Minimum: int64Ptr(1), Summary: "durable event sequence boundary to fork at"},
					{Name: "digest", Kind: operation.KindString, Summary: "expected source event range digest"},
					{Name: "idempotency_key", Kind: operation.KindString, Summary: "idempotency key for deduplicating fork requests"},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"fork_id", "source_session_id", "child_session_id", "source_sequence", "source_event_digest", "tainted",
				),
			},
			{
				ID:              OperationReplay,
				Summary:         "Run a deterministic provider-free replay projection over a session",
				Description:     "Inspect a deterministic, read-only projection of durable session events and effect states without invoking models, tools, or effects.",
				Exposure:        operation.ExposureHost,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "session", Kind: operation.KindString, Required: true, Position: 1, Summary: "session id to replay"},
					{Name: "from", Kind: operation.KindInteger, Minimum: int64Ptr(1), Summary: "start sequence number (inclusive)"},
					{Name: "to", Kind: operation.KindInteger, Minimum: int64Ptr(1), Summary: "end sequence number (inclusive)"},
					{Name: "digest", Kind: operation.KindString, Summary: "expected source event range digest"},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"replay_id", "session_id", "from_sequence", "to_sequence", "event_count",
					"unrecognized_event_count", "model_turns", "tool_calls", "approval_outcomes", "effect_states",
					"tainted", "source_digest", "policy_version", "result_digest",
				),
			},
			{
				ID:              OperationTranscript,
				Summary:         "List a bounded redacted transcript table for a session",
				Description:     "Read lineage-resolved session events and print a bounded, redacted transcript table.",
				Exposure:        operation.ExposureHost,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "session", Kind: operation.KindString, Required: true, Position: 1, Summary: "session id to inspect"},
					{Name: "from", Kind: operation.KindInteger, Minimum: int64Ptr(1), Summary: "start sequence number (inclusive)"},
					{Name: "to", Kind: operation.KindInteger, Minimum: int64Ptr(1), Summary: "end sequence number (inclusive)"},
				},
				Output: fieldsOutput(operation.OutputTable,
					"sequence", "turn_id", "author", "kind", "summary",
				),
			},
			{
				ID:          OperationExport,
				Summary:     "Export a bounded redacted session transcript to a host file",
				Description: "Write a deterministic, redacted JSONL or text transcript to a regular file on the host.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "session", Kind: operation.KindString, Required: true, Position: 1, Summary: "session id to export"},
					{Name: "out", Kind: operation.KindString, Required: true, Summary: "destination file path on host"},
					{
						Name:    "format",
						Kind:    operation.KindEnum,
						Enum:    []operation.EnumValue{{Value: ExportFormatJSONL}, {Value: ExportFormatText}},
						Default: json.RawMessage(`"jsonl"`),
						Summary: "export format (jsonl or text)",
					},
					{Name: "from", Kind: operation.KindInteger, Minimum: int64Ptr(1), Summary: "start sequence number (inclusive)"},
					{Name: "to", Kind: operation.KindInteger, Minimum: int64Ptr(1), Summary: "end sequence number (inclusive)"},
					{Name: "overwrite", Kind: operation.KindBoolean, Summary: "overwrite an existing regular destination file"},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"session_id", "format", "path", "event_count", "bytes_written", "source_digest",
				),
			},
			{
				ID:              OperationCompact,
				Summary:         "Proactively compact older turns of a session into durable summaries",
				Description:     "Summarizes older completed turns of an owned session into durable compaction summaries without modifying original events or the active turn.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternalIdempotent,
				UntrustedOutput: false,
				LongRunning:     true,
				Params: []operation.Param{
					{Name: "session", Kind: operation.KindString, Position: 1, MaxLength: 256, Summary: "session id to compact (defaults to active session)"},
					{Name: "keep_recent_turns", Kind: operation.KindInteger, Minimum: int64Ptr(1), Maximum: int64Ptr(20), Summary: "number of recent complete turns to keep verbatim"},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"session_id", "compacted", "before_tokens", "after_tokens",
					"summaries_written", "covered_through_sequence", "degraded", "reason",
				),
			},
			{
				ID:          OperationMode,
				Summary:     "Inspect or switch the turn delivery mode of a session",
				Description: "Inspect or update a session's durable turn delivery mode (queue, steer, interrupt, or default to inherit runtime.delivery_mode).",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:     "mode",
						Kind:     operation.KindEnum,
						Position: 1,
						Enum: []operation.EnumValue{
							{Value: "queue"},
							{Value: "steer"},
							{Value: "interrupt"},
							{Value: "default"},
						},
						Summary: "delivery mode override (queue, steer, interrupt, or default; omit to inspect)",
					},
					{Name: "session", Kind: operation.KindString, MaxLength: 256, Summary: "session id (defaults to active session in chat)"},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"session_id", "effective_mode", "session_override", "default_mode", "updated",
				),
			},
			{
				ID:          OperationRewind,
				Summary:     "List checkpoints or atomically rewind chat and workspace state",
				Description: "Lists available workspace checkpoints when target is omitted, previews file deltas with dry_run, or rewinds chat history via immutable session fork and restores workspace files atomically with a pre-rewind safety checkpoint.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskDestructive,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "target", Kind: operation.KindString, Position: 1, MaxLength: 64, Summary: "checkpoint id, turn id, or 1-based recent index (omit to list checkpoints)"},
					{Name: "session", Kind: operation.KindString, MaxLength: 256, Summary: "session id (defaults to active session in chat)"},
					{
						Name: "mode",
						Kind: operation.KindEnum,
						Enum: []operation.EnumValue{
							{Value: RewindModeBoth},
							{Value: RewindModeChat},
							{Value: RewindModeWorkspace},
						},
						Default: json.RawMessage(`"both"`),
						Summary: "rewind scope (both, chat, or workspace)",
					},
					{Name: "dry_run", Kind: operation.KindBoolean, Default: json.RawMessage(`false`), Summary: "preview rewind delta without modifying disk or sessions"},
				},
				Output: fieldsOutput(operation.OutputRecord,
					"session_id", "mode", "dry_run", "checkpoint_id", "event_sequence",
					"new_session_id", "fork_id", "safety_checkpoint_id",
					"restored_files", "deleted_files", "tainted", "workspace_diff", "checkpoints",
				),
			},
		},
	}
}
