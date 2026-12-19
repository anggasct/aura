package mesh

import "github.com/anggasct/aura/internal/platform/operation"

const (
	GroupName = "mesh"

	operationStatus       = "mesh.status"
	operationPeersList    = "mesh.peers-list"
	operationPeersApprove = "mesh.peers-approve"
	operationPeersRevoke  = "mesh.peers-revoke"
	operationSyncNow      = "mesh.sync-now"
	operationFailover     = "mesh.failover"
)

func recordOutput(names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: operation.OutputRecord, Fields: fields}
}

func tableOutput(names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: operation.OutputTable, Fields: fields}
}

func Catalog() operation.Catalog {
	epochMin := int64(1)
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage multi-node E2EE mesh sync and leader fencing",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationStatus,
				Summary:     "Show local mesh node, key epoch, peer count, and leader lease status",
				Description: "Returns local node identity, role, derived relay group identifier, active peer count, current key epoch, causal log counts, and single-active-leader lease state.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: recordOutput(
					"enabled",
					"node_id",
					"node_name",
					"role",
					"relay_group_id",
					"active_peers",
					"current_key_epoch",
					"leader_node_id",
					"fencing_epoch",
					"is_active_leader",
					"causal_entries",
					"pending_entries",
				),
			},
			{
				ID:          operationPeersList,
				Summary:     "List enrolled mesh peers and their crypto-agile identities",
				Description: "Lists all mesh peers for the owner with their node identifier, role, signing and KEM algorithms, status, and last sync timestamp.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: tableOutput(
					"node_id",
					"name",
					"role",
					"sig_alg",
					"kem_alg",
					"status",
					"endpoint",
					"last_sync_at",
				),
			},
			{
				ID:            operationPeersApprove,
				Summary:       "Approve and enroll a mesh peer with its signing and KEM public keys",
				Description:   "Enrolls or activates a peer node in mesh_peer with explicit signing and KEM algorithm identifiers.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "node_id", Kind: operation.KindString, Required: true, Summary: "unique mesh peer node identifier"},
					{Name: "name", Kind: operation.KindString, Required: true, Summary: "human-readable peer name"},
					{
						Name:    "role",
						Kind:    operation.KindEnum,
						Summary: "mesh peer role",
						Enum: []operation.EnumValue{
							{Value: RolePrimary},
							{Value: RoleStandby},
							{Value: RoleMobileEdge},
							{Value: RoleWitness},
						},
					},
					{
						Name:    "sig_alg",
						Kind:    operation.KindEnum,
						Summary: "peer signing algorithm",
						Enum: []operation.EnumValue{
							{Value: SigAlgEd25519},
							{Value: SigAlgECDSAP256},
							{Value: SigAlgMLDSA65},
						},
					},
					{Name: "pubkey_sig_b64", Kind: operation.KindString, Required: true, Summary: "base64-encoded peer signing public key"},
					{
						Name:    "kem_alg",
						Kind:    operation.KindEnum,
						Summary: "peer KEM algorithm",
						Enum: []operation.EnumValue{
							{Value: KEMAlgX25519},
							{Value: KEMAlgX25519MLKEM768},
						},
					},
					{Name: "pubkey_kem_b64", Kind: operation.KindString, Required: true, Summary: "base64-encoded peer KEM public key"},
					{Name: "endpoint", Kind: operation.KindString, Summary: "optional direct peer sync endpoint"},
				},
				Output: recordOutput(
					"node_id",
					"name",
					"role",
					"sig_alg",
					"kem_alg",
					"status",
				),
			},
			{
				ID:             operationPeersRevoke,
				Summary:        "Revoke a mesh peer with an owner signature and rotate the group key epoch",
				Description:    "Verifies a fresh owner signature, marks the target peer revoked, and rotates mesh_key_epoch to epoch + 1 with KEM-wrapped keys excluding the revoked peer.",
				Exposure:       operation.ExposureOwner,
				Risk:           operation.RiskTrustGrant,
				Commit:         operation.CommitExternal,
				FreshApproval:  true,
				Preview:        true,
				Confirmation:   operation.ConfirmPreviewUntilApply,
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "node_id", Kind: operation.KindString, Required: true, Summary: "peer node identifier to revoke"},
					{Name: "owner_sig_alg", Kind: operation.KindString, Summary: "owner root signing algorithm"},
					{Name: "owner_sig_b64", Kind: operation.KindString, Required: true, Summary: "fresh owner signature over revocation payload"},
					{Name: "created_at", Kind: operation.KindString, Required: true, Summary: "RFC3339 timestamp bound to the owner signature"},
				},
				Output: recordOutput(
					"revoked_node_id",
					"new_key_epoch",
					"active_peers",
					"rotated_at",
				),
			},
			{
				ID:             operationSyncNow,
				Summary:        "Trigger an immediate authenticated E2EE mesh sync pass",
				Description:    "Pulls encrypted causal envelopes from the blind relay, verifies signatures and HLC drift bounds, applies conflict-free merges, and checks for relay withholding.",
				Exposure:       operation.ExposureOwner,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternalIdempotent,
				ReachesNetwork: true,
				Output: recordOutput(
					"pulled_frames",
					"applied_count",
					"pending_count",
					"withholding_suspected",
					"last_relay_seq",
				),
			},
			{
				ID:             operationFailover,
				Summary:        "Execute an owner-signed manual leader failover advancing the fencing epoch",
				Description:    "Verifies a fresh owner signature over the new leader lease and advances mesh_leader_lease monotonically (required for 2-node partitions without a witness).",
				Exposure:       operation.ExposureOwner,
				Risk:           operation.RiskTrustGrant,
				Commit:         operation.CommitExternal,
				FreshApproval:  true,
				Preview:        true,
				Confirmation:   operation.ConfirmPreviewUntilApply,
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "target_node_id", Kind: operation.KindString, Required: true, Summary: "active peer node identifier to promote as leader"},
					{Name: "fencing_epoch", Kind: operation.KindInteger, Minimum: &epochMin, Summary: "strictly greater monotonic fencing epoch"},
					{Name: "lease_expires_at", Kind: operation.KindString, Summary: "RFC3339 lease expiration timestamp"},
					{Name: "owner_sig_alg", Kind: operation.KindString, Summary: "owner root signing algorithm"},
					{Name: "owner_sig_b64", Kind: operation.KindString, Required: true, Summary: "fresh owner signature over the leader lease payload"},
				},
				Output: recordOutput(
					"owner_id",
					"leader_node_id",
					"fencing_epoch",
					"lease_expires_at",
					"updated_at",
				),
			},
		},
	}
}
