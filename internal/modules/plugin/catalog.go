package plugin

import (
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "plugin"

	operationApprove = "plugin.approve"
	operationDisable = "plugin.disable"
	operationInstall = "plugin.install"
	operationList    = "plugin.list"
	operationLogin   = "plugin.login"
	operationLogout  = "plugin.logout"
	operationRemove  = "plugin.remove"
	operationReview  = "plugin.review"

	maxPluginIDBytes   = 64
	maxPluginCodeBytes = 64 << 10
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func pluginIDParam() operation.Param {
	return operation.Param{
		Name:      "id",
		Kind:      operation.KindString,
		Summary:   "plugin id",
		Required:  true,
		Position:  1,
		MinLength: 1,
		MaxLength: maxPluginIDBytes,
	}
}

func Catalog() operation.Catalog {
	needs := []string{"plugins"}
	return operation.Catalog{
		Group: operation.Group{Name: GroupName, Summary: "Install, review and approve plugins"},
		Descriptors: []operation.Descriptor{
			{
				ID:           operationApprove,
				Summary:      "Approve the reviewed version of a plugin",
				Description:  "Approves the installed version of a plugin at its exact digest prefix, activating its declared tools, network egress, capabilities, and secret references at the next server start.",
				Exposure:     operation.ExposureAgent,
				Risk:         operation.RiskTrustGrant,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewWithCode,
				Needs:        needs,
				Params: []operation.Param{
					pluginIDParam(),
					{Name: "digest", Kind: operation.KindString, Summary: "digest prefix shown by review (at least 12 hex characters)", Required: true, MinLength: MinDigestPrefix, MaxLength: DigestHexLength},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "version", "digest", "state", "tools", "notice"),
			},
			{
				ID:          operationDisable,
				Summary:     "Switch a plugin off",
				Description: "Marks an installed plugin as disabled so it will not start at the next server start.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       needs,
				Params:      []operation.Param{pluginIDParam()},
				Output:      fieldsOutput(operation.OutputRecord, "id", "state", "notice"),
			},
			{
				ID:          operationInstall,
				Summary:     "Copy a plugin bundle into quarantine without running it",
				Description: "Copies a plugin bundle directory into quarantine without running it. Reinstalling the same version and digest is a no-op.",
				Texts: []operation.SurfaceText{
					{Surface: operation.SurfaceCLI, Text: "Copies a plugin bundle directory from this host into quarantine without running it. Reinstalling the same version and digest is a no-op."},
					{Surface: operation.SurfaceAgent, Text: "Copies a plugin bundle directory from the workspace into quarantine without running it. Reinstalling the same version and digest is a no-op."},
				},
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskChange,
				Commit:        operation.CommitExternalIdempotent,
				Surfaces:      []operation.Surface{operation.SurfaceCLI, operation.SurfaceAgent},
				SurfaceReason: "plugin bundle directories are opened from the host CLI or agent workspace, not from chat",
				Needs:         needs,
				Params: []operation.Param{
					{
						Name:     "path",
						Kind:     operation.KindPath,
						Position: 1,
						Required: true,
						Summary:  "plugin bundle directory",
						Texts: []operation.SurfaceText{
							{Surface: operation.SurfaceCLI, Text: "plugin bundle directory path on this host"},
							{Surface: operation.SurfaceAgent, Text: "plugin bundle directory path inside the workspace"},
						},
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "version", "digest", "state", "unchanged", "accepted", "changes", "next"),
			},
			{
				ID:          operationList,
				Summary:     "List installed plugins with their state",
				Description: "Lists installed plugins with their lifecycle state, current and approved versions, and digest prefix.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Needs:       needs,
				Output:      fieldsOutput(operation.OutputTable, "id", "name", "state", "version", "approved_version", "digest_prefix"),
			},
			{
				ID:          operationLogin,
				Summary:     "Authorize an active oauth2 plugin and store its token",
				Description: "Runs the oauth2 authorization flow for an active plugin on this host and stores its token. Pass --paste to read the redirected URL from stdin or --code-file to read it from a file.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskTrustGrant,
				Commit:      operation.CommitNone,
				Interactive: true,
				Needs:       needs,
				Params: []operation.Param{
					pluginIDParam(),
					{Name: "paste", Kind: operation.KindBoolean, Summary: "read the redirected url from standard input instead of listening on the redirect address"},
					{Name: "code", Kind: operation.KindString, Secret: true, MaxLength: maxPluginCodeBytes, Summary: "redirected authorization callback url"},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "status", "notice"),
			},
			{
				ID:          operationLogout,
				Summary:     "Delete the stored token of a plugin",
				Description: "Erases the stored authentication credentials for an installed plugin. Takes effect at the next server start.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternalIdempotent,
				Needs:       needs,
				Params:      []operation.Param{pluginIDParam()},
				Output:      fieldsOutput(operation.OutputRecord, "id", "status", "notice"),
			},
			{
				ID:           operationRemove,
				Summary:      "Remove an installed plugin, its bundle, and its stored secrets",
				Description:  "Removes an installed plugin's registry rows, bundle directory, and stored authentication secrets. Takes effect at the next server start.",
				Exposure:     operation.ExposureAgent,
				Risk:         operation.RiskDestructive,
				Commit:       operation.CommitExternalIdempotent,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewUntilApply,
				Needs:        needs,
				Params:       []operation.Param{pluginIDParam()},
				Output:       fieldsOutput(operation.OutputRecord, "id", "version", "state", "removed", "notice"),
			},
			{
				ID:              operationReview,
				Summary:         "Show what a plugin declares and what changed since approval",
				Description:     "Shows the manifest metadata, backend, auth configuration, capabilities, egress hosts, secret references, tools, and surface changes since approval. Manifest text comes from the plugin bundle.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Needs:           needs,
				Params:          []operation.Param{pluginIDParam()},
				Output: fieldsOutput(
					operation.OutputRecord,
					"id", "name", "state", "version", "approved_version", "digest",
					"description", "backend", "auth", "capabilities", "egress",
					"secrets", "tools", "changes",
				),
			},
		},
	}
}
