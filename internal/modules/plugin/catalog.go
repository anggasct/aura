package plugin

import (
	"encoding/json"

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
	operationReload  = "plugin.reload"
	operationRemove  = "plugin.remove"
	operationReview  = "plugin.review"
	operationSearch  = "plugin.search"

	maxPluginIDBytes    = 64
	maxPluginRefBytes   = 113
	maxSearchQueryBytes = 128
	maxPluginCodeBytes  = 256 << 10
)

func int64Ptr(v int64) *int64 {
	return &v
}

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
				Description:  "Approves the installed version of a plugin at its exact digest prefix, activating its declared tools, network egress, capabilities, and secret references automatically on a running server.",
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
				Description: "Marks an installed plugin as disabled and deactivates it automatically on a running server.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Needs:       needs,
				Params:      []operation.Param{pluginIDParam()},
				Output:      fieldsOutput(operation.OutputRecord, "id", "state", "notice"),
			},
			{
				ID:          operationInstall,
				Summary:     "Install a plugin from a directory or curated registry into quarantine",
				Description: "Installs a plugin from a local bundle directory or curated registry reference into quarantine without running it. Reinstalling the same version and digest is a no-op. Manifest fields come from the plugin bundle.",
				Texts: []operation.SurfaceText{
					{Surface: operation.SurfaceCLI, Text: "Installs a plugin from a local bundle directory on this host or a curated registry id[@version] into quarantine without running it."},
					{Surface: operation.SurfaceChat, Text: "Installs a plugin from the curated registry by id or id@version into quarantine without running it."},
					{Surface: operation.SurfaceAgent, Text: "Installs a plugin from a workspace bundle directory or curated registry id[@version] into quarantine without running it."},
				},
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitExternalIdempotent,
				UntrustedOutput: true,
				ReachesNetwork:  true,
				Needs:           needs,
				Params: []operation.Param{
					{
						Name:     "path",
						Kind:     operation.KindPath,
						Position: 1,
						Required: true,
						RefParam: "ref",
						Surfaces: []operation.Surface{operation.SurfaceCLI, operation.SurfaceAgent},
						Summary:  "local plugin bundle directory or curated registry id[@version]",
						Texts: []operation.SurfaceText{
							{Surface: operation.SurfaceCLI, Text: "local plugin bundle directory on this host or curated registry id[@version]"},
							{Surface: operation.SurfaceAgent, Text: "local plugin bundle directory inside the workspace or curated registry id[@version]"},
						},
					},
					{
						Name:      "ref",
						Kind:      operation.KindString,
						Position:  2,
						Required:  true,
						MinLength: 2,
						MaxLength: maxPluginRefBytes,
						Surfaces:  []operation.Surface{operation.SurfaceChat},
						Summary:   "curated plugin id or id@version",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "version", "digest", "state", "source", "unchanged", "accepted", "egress", "auth_kind", "capabilities", "tools", "changes", "next"),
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
				Summary:     "Authorize an active oauth2 or browser_session plugin and store its credentials",
				Description: "Runs the interactive authorization flow for an active oauth2 or browser_session plugin on this host. Pass --paste to read callback URL or cookie JSON from stdin, or --code-file to read it from a file.",
				Exposure:    operation.ExposureHost,
				Risk:        operation.RiskTrustGrant,
				Commit:      operation.CommitNone,
				Interactive: true,
				Needs:       needs,
				Params: []operation.Param{
					pluginIDParam(),
					{Name: "paste", Kind: operation.KindBoolean, Summary: "read the callback url or cookie json snapshot from standard input"},
					{Name: "code", Kind: operation.KindString, Secret: true, MaxLength: maxPluginCodeBytes, Summary: "redirected authorization callback url or browser session cookie json"},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "status", "notice"),
			},
			{
				ID:          operationLogout,
				Summary:     "Delete the stored token of a plugin",
				Description: "Erases the stored authentication credentials for an installed plugin. Applies automatically on a running server.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternalIdempotent,
				Needs:       needs,
				Params:      []operation.Param{pluginIDParam()},
				Output:      fieldsOutput(operation.OutputRecord, "id", "status", "notice"),
			},
			{
				ID:          operationReload,
				Summary:     "Reconcile installed plugins on the running server",
				Description: "Triggers an immediate plugin reconciliation pass on a running server without restarting.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitExternalIdempotent,
				Needs:       needs,
				Output:      fieldsOutput(operation.OutputRecord, "reloaded", "active", "held", "notice"),
			},
			{
				ID:           operationRemove,
				Summary:      "Remove an installed plugin, its bundle, and its stored secrets",
				Description:  "Removes an installed plugin's registry rows, bundle directory, and stored authentication secrets. Applies automatically on a running server.",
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
			{
				ID:              operationSearch,
				Summary:         "Search the curated plugin registry",
				Description:     "Searches the signed curated plugin registry for official and verified plugins matching an optional query and backend kind. Catalog metadata comes from the remote registry.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				ReachesNetwork:  true,
				Needs:           needs,
				Params: []operation.Param{
					{
						Name:      "query",
						Kind:      operation.KindString,
						Position:  1,
						MaxLength: maxSearchQueryBytes,
						Summary:   "search terms matching id, name, description, or tool names",
					},
					{
						Name:    "kind",
						Kind:    operation.KindEnum,
						Summary: "filter by backend kind",
						Default: json.RawMessage(`"all"`),
						Enum: []operation.EnumValue{
							{Value: "all"},
							{Value: "connector"},
							{Value: "mcp"},
							{Value: "browser"},
						},
					},
					{
						Name:    "limit",
						Kind:    operation.KindInteger,
						Summary: "maximum results to return",
						Default: json.RawMessage(`20`),
						Minimum: int64Ptr(1),
						Maximum: int64Ptr(50),
					},
				},
				Output: fieldsOutput(
					operation.OutputTable,
					"id", "name", "latest_version", "trust_tier", "backend", "auth", "egress", "tools", "description",
				),
			},
		},
	}
}
