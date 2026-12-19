package federation

import "github.com/anggasct/aura/internal/platform/operation"

const (
	operationPeersAdd     = "federation.peers-add"
	operationPeersApprove = "federation.peers-approve"
	operationPeersRevoke  = "federation.peers-revoke"
	operationPeersList    = "federation.peers-list"
	operationTasksList    = "federation.tasks-list"
	operationTasksCancel  = "federation.tasks-cancel"

	maxPeerNameBytes = 128
	maxURLBytes      = 1024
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
			Summary: "Manage A2A federation peers and delegated tasks",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:             operationPeersAdd,
				Summary:        "Fetch an external A2A Agent Card and register the peer in quarantined state",
				Description:    "Fetches an external A2A Agent Card over HTTPS without redirects, computes its SHA-256 digest, and stores the peer in quarantined state pending owner approval.",
				Exposure:       operation.ExposureOwner,
				Surfaces:       []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat},
				SurfaceReason:  "peer onboarding is restricted to owner CLI and chat surfaces",
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternalIdempotent,
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "name", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: maxPeerNameBytes, Summary: "unique peer name"},
					{Name: "card_url", Kind: operation.KindString, Required: true, Position: 2, MinLength: 1, MaxLength: maxURLBytes, Summary: "HTTPS URL of the peer Agent Card"},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "name", "card_url", "card_digest", "status"),
			},
			{
				ID:            operationPeersApprove,
				Summary:       "Approve a quarantined A2A peer digest and allowed scopes",
				Description:   "Previews the pinned Agent Card digest and approves the peer for outbound A2A delegation after confirmation.",
				Exposure:      operation.ExposureOwner,
				Surfaces:      []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat},
				SurfaceReason: "trust grants are restricted to owner CLI and chat surfaces",
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "name", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: maxPeerNameBytes, Summary: "peer name"},
					{Name: "scopes", Kind: operation.KindStrings, Summary: "allowed scopes for this peer"},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "name", "card_digest", "status", "allowed_scopes"),
			},
			{
				ID:            operationPeersRevoke,
				Summary:       "Revoke an A2A peer and block outbound delegation",
				Description:   "Marks a registered A2A peer as revoked so no further outbound tasks can be delegated to it.",
				Exposure:      operation.ExposureOwner,
				Surfaces:      []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat},
				SurfaceReason: "peer revocation is restricted to owner CLI and chat surfaces",
				Risk:          operation.RiskChange,
				Commit:        operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "name", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: maxPeerNameBytes, Summary: "peer name"},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "name", "status"),
			},
			{
				ID:              operationPeersList,
				Summary:         "List registered A2A peers",
				Description:     "Lists registered A2A peers with their card URL, pinned digest, and approval status.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Output:          fieldsOutput(operation.OutputTable, "id", "name", "card_url", "card_digest", "status"),
			},
			{
				ID:              operationTasksList,
				Summary:         "List inbound and outbound A2A tasks",
				Description:     "Lists recent inbound and outbound A2A federation tasks with their state and taint metadata.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Output:          fieldsOutput(operation.OutputTable, "id", "direction", "persona_id", "state", "taint_source"),
			},
			{
				ID:             operationTasksCancel,
				Summary:        "Cancel an A2A federation task",
				Description:    "Cancels an outbound task via peer tasks/cancel or marks an inbound task canceled.",
				Exposure:       operation.ExposureOwner,
				Surfaces:       []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat},
				SurfaceReason:  "task cancellation is restricted to owner CLI and chat surfaces",
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternalIdempotent,
				ReachesNetwork: true,
				Params: []operation.Param{
					{Name: "task_id", Kind: operation.KindString, Required: true, Position: 1, MinLength: 1, MaxLength: maxPeerNameBytes, Summary: "A2A task id"},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "state"),
			},
		},
	}
}
