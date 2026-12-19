package mcp

import (
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "mcp"

	operationList         = "mcp.list"
	operationTrustApprove = "mcp.trust.approve"
	operationTrustRevoke  = "mcp.trust.revoke"
	OperationServe        = "mcp.serve"

	maxServerNameBytes = 128
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func serverParam() operation.Param {
	return operation.Param{
		Name:      "server",
		Kind:      operation.KindString,
		Summary:   "MCP server name",
		Required:  true,
		Position:  1,
		MinLength: 1,
		MaxLength: maxServerNameBytes,
	}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{Name: GroupName, Summary: "Review configured MCP servers and their trust state"},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationList,
				Summary:     "List configured MCP servers with their trust state",
				Description: "Lists configured MCP servers with their transport, trust state, digest prefix, and approved tools.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      fieldsOutput(operation.OutputTable, "name", "transport", "state", "digest_prefix", "tools"),
			},
			{
				ID:           operationTrustApprove,
				Summary:      "Approve the current configuration of an MCP server",
				Description:  "Approves the current configuration or updated tool surface of a configured MCP server. Takes effect at the next server start.",
				Exposure:     operation.ExposureAgent,
				Risk:         operation.RiskTrustGrant,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewWithCode,
				Params:       []operation.Param{serverParam()},
				Output:       fieldsOutput(operation.OutputRecord, "server", "transport", "change", "digest_prefix", "tools", "notice"),
			},
			{
				ID:          operationTrustRevoke,
				Summary:     "Remove the trust record of an MCP server",
				Description: "Removes the stored trust record of an MCP server so it cannot connect until approved again. Takes effect at the next server start.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params:      []operation.Param{serverParam()},
				Output:      fieldsOutput(operation.OutputRecord, "server", "removed", "notice"),
			},
			{
				ID:            OperationServe,
				Summary:       "Serve allowlisted Aura operations over MCP stdio",
				Description:   "Runs the default-deny Aura MCP server over standard input and output for local IDE and agent integrations.",
				Exposure:      operation.ExposureHost,
				Surfaces:      []operation.Surface{operation.SurfaceCLI},
				SurfaceReason: "stdio transport is only available on the local CLI",
				Risk:          operation.RiskRead,
				Commit:        operation.CommitNone,
				Interactive:   true,
				Output:        fieldsOutput(operation.OutputText, "status"),
			},
		},
	}
}
