package archive

import "github.com/anggasct/aura/internal/platform/operation"

const (
	GroupName = "archive"

	operationExport         = "archive.export"
	operationVerify         = "archive.verify"
	operationImport         = "archive.import"
	operationRewrap         = "archive.rewrap"
	operationForget         = "archive.forget"
	operationRebuildIndices = "archive.rebuild-indices"
)

func recordOutput(names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: operation.OutputRecord, Fields: fields}
}

func Catalog() operation.Catalog {
	batchMin := int64(1)
	batchMax := int64(MaxRebuildBatchSize)
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage portable canonical archives",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationExport,
				Summary:     "Export canonical personal truth to an aura-archive.v1 bundle",
				Description: "Exports canonical sessions, events, memory documents, profile facts, evidence, goals, envelopes, plans, artifact refs, tombstones, and raw blobs into a deterministic, signed aura-archive.v1 bundle (encrypted by default; fail-closed secret screening on plaintext export).",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternalIdempotent,
				Params: []operation.Param{
					{Name: "output", Kind: operation.KindString, Summary: "destination file or directory path"},
					{Name: "encrypted", Kind: operation.KindBoolean, Summary: "encrypt archive with an aura-envelope.v1 chunked AEAD envelope"},
					{Name: "key_id", Kind: operation.KindString, Summary: "owner archive key id (defaults to active key)"},
				},
				Output: recordOutput(
					"archive_id",
					"format_version",
					"encrypted",
					"sig_alg",
					"enc_alg",
					"signer_key_id",
					"manifest_sha256",
					"record_count",
					"artifact_count",
					"tombstone_chain_head_sha256",
					"output",
				),
			},
			{
				ID:          operationVerify,
				Summary:     "Verify archive signatures, stream digests, blobs, and tombstone hash chain",
				Description: "Offline-capable verification of outer envelope and inner manifest signatures (supporting active and retired historical keys), every canonical JSONL stream SHA-256, every artifact blob digest, and the unbroken tombstone hash chain.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "input", Kind: operation.KindString, Required: true, Summary: "archive file or directory path to verify"},
				},
				Output: recordOutput(
					"valid",
					"archive_id",
					"format_version",
					"encrypted",
					"sig_alg",
					"enc_alg",
					"outer_signer_key_id",
					"inner_signer_key_id",
					"inner_key_status",
					"manifest_sha256",
					"record_count",
					"artifact_count",
					"tombstone_count",
					"tombstone_chain_head_sha256",
				),
			},
			{
				ID:          operationImport,
				Summary:     "Verify and idempotently import an aura-archive.v1 bundle",
				Description: "Verifies an aura-archive.v1 bundle and imports canonical records and artifacts idempotently while enforcing tombstone anti-resurrection and retroactive purging.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskDestructive,
				Commit:      operation.CommitTransactional,
				Preview:     true,
				Params: []operation.Param{
					{Name: "input", Kind: operation.KindString, Required: true, Summary: "archive file or directory path to import"},
				},
				Output: recordOutput(
					"archive_id",
					"manifest_sha256",
					"sessions_imported",
					"events_imported",
					"memory_imported",
					"profile_imported",
					"evidence_imported",
					"goals_imported",
					"playbooks_imported",
					"artifacts_imported",
					"tombstones_imported",
					"skipped_tombstoned",
					"retroactively_purged",
				),
			},
			{
				ID:           operationRewrap,
				Summary:      "Rotate keys or upgrade crypto suite on an encrypted archive envelope",
				Description:  "Re-wraps an encrypted aura-envelope.v1 archive under a rotated key or upgraded crypto suite without modifying inner_manifest_sha256 or historical hash chains.",
				Exposure:     operation.ExposureHost,
				Risk:         operation.RiskTrustGrant,
				Commit:       operation.CommitExternalIdempotent,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "input", Kind: operation.KindString, Required: true, Summary: "encrypted archive path to re-wrap"},
					{Name: "output", Kind: operation.KindString, Summary: "destination path (defaults to in-place atomic replace)"},
					{Name: "new_key_id", Kind: operation.KindString, Summary: "existing destination key id (generates rotated key if empty)"},
					{Name: "new_sig_alg", Kind: operation.KindString, Summary: "target signing algorithm"},
					{Name: "new_enc_alg", Kind: operation.KindString, Summary: "target encryption algorithm"},
				},
				Output: recordOutput(
					"archive_id",
					"inner_manifest_sha256",
					"old_key_id",
					"new_key_id",
					"new_sig_alg",
					"new_enc_alg",
					"output",
				),
			},
			{
				ID:          operationForget,
				Summary:     "Append a signed forgetting tombstone and purge target canonical records",
				Description: "Appends a signed, hash-chained forgetting tombstone containing zero user plaintext and atomically purges the target record, artifacts, and derived projections.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskDestructive,
				Commit:      operation.CommitTransactional,
				Preview:     true,
				Params: []operation.Param{
					{
						Name:     "target_kind",
						Kind:     operation.KindEnum,
						Required: true,
						Summary:  "kind of canonical record to forget",
						Enum: []operation.EnumValue{
							{Value: TargetKindSession},
							{Value: TargetKindMemoryDocument},
							{Value: TargetKindProfileFact},
							{Value: TargetKindArtifact},
							{Value: TargetKindEntity},
							{Value: TargetKindPlaybook},
						},
					},
					{Name: "target_id", Kind: operation.KindString, Required: true, Summary: "identifier of the record to forget"},
					{Name: "reason", Kind: operation.KindString, Summary: "optional audit reason"},
					{Name: "key_id", Kind: operation.KindString, Summary: "signing key id (defaults to active key)"},
				},
				Output: recordOutput(
					"tombstone_id",
					"seq",
					"target_kind",
					"target_id",
					"prev_tombstone_sha256",
					"entry_sha256",
					"sig_alg",
					"signer_key_id",
					"purged",
					"affected_child_fork_ids",
				),
			},
			{
				ID:          operationRebuildIndices,
				Summary:     "Rebuild disposable FTS5, embedding, and knowledge indices from canonical tables",
				Description: "Deterministically regenerates FTS5 tables, embedding vectors, and knowledge indices in bounded batches from canonical truth onto currently configured models.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       []string{"memory", "profile", "knowledge"},
				Params: []operation.Param{
					{Name: "batch_size", Kind: operation.KindInteger, Minimum: &batchMin, Maximum: &batchMax, Summary: "maximum rows per backfill batch"},
				},
				Output: recordOutput(
					"memory_fts_rebuilt",
					"memory_embeddings_rebuilt",
					"profile_fts_rebuilt",
					"profile_embeddings_rebuilt",
					"knowledge_chunks_rebuilt",
					"total_derived_items_rebuilt",
				),
			},
		},
	}
}
