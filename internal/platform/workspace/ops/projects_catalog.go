package workspaceops

import (
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	ProjectsGroupName = "projects"

	OpProjectsList         = "projects.list"
	OpProjectsAdd          = "projects.add"
	OpProjectsUpdate       = "projects.update"
	OpProjectsArchive      = "projects.archive"
	OpProjectsRemove       = "projects.remove"
	OpProjectsFolderAdd    = "projects.folder.add"
	OpProjectsFolderUpdate = "projects.folder.update"
	OpProjectsFolderRemove = "projects.folder.remove"
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func ProjectsCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    ProjectsGroupName,
			Summary: "Manage projects and attached workspace folders",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:       OpProjectsList,
				Summary:  "List owner projects and their attached folders",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskRead,
				Commit:   operation.CommitNone,
				Params: []operation.Param{
					{Name: "include_archived", Kind: operation.KindBoolean, Summary: "include archived projects"},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "slug", "name", "host_kind", "folder_count", "pinned", "archived"),
			},
			{
				ID:            OpProjectsAdd,
				Summary:       "Create a project with optional initial folder",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				FreshApproval: true,
				Params: []operation.Param{
					{Name: "name", Kind: operation.KindString, Summary: "project display name", Required: true, MinLength: 1, MaxLength: workspace.MaxProjectNameLen},
					{Name: "slug", Kind: operation.KindString, Summary: "project slug", MinLength: 1, MaxLength: workspace.MaxProjectSlugLen},
					{Name: "instructions", Kind: operation.KindString, Summary: "standing project instructions", MaxLength: workspace.MaxProjectInstructions},
					{Name: "persona", Kind: operation.KindString, Summary: "default persona id", MaxLength: workspace.MaxProjectPersonaIDLen},
					{Name: "model", Kind: operation.KindString, Summary: "default model route", MaxLength: workspace.MaxProjectModelRouteLen},
					{Name: "path", Kind: operation.KindString, Summary: "absolute station directory path", MinLength: 1, MaxLength: workspace.MaxProjectRootPathLen},
					{Name: "node", Kind: operation.KindString, Summary: "paired remote node device id", MinLength: 1, MaxLength: workspace.MaxProjectDeviceIDLen},
					{Name: "workspace", Kind: operation.KindString, Summary: "approved remote node workspace alias", MinLength: 1, MaxLength: workspace.MaxProjectFolderAliasLen},
					{Name: "read_only", Kind: operation.KindBoolean, Summary: "mount initial folder read-only"},
					{Name: "color", Kind: operation.KindString, Summary: "project color token", MaxLength: 32},
					{Name: "icon", Kind: operation.KindString, Summary: "project icon token", MaxLength: 32},
					{Name: "pinned", Kind: operation.KindBoolean, Summary: "pin project in navigation"},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "slug", "name", "host_kind", "folder_count"),
			},
			{
				ID:       OpProjectsUpdate,
				Summary:  "Update project metadata, instructions, or defaults",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "project", Kind: operation.KindString, Summary: "project id or slug", Required: true, Position: 1, MinLength: 1, MaxLength: workspace.MaxProjectIDLen},
					{Name: "name", Kind: operation.KindString, Summary: "new project display name", MinLength: 1, MaxLength: workspace.MaxProjectNameLen},
					{Name: "slug", Kind: operation.KindString, Summary: "new project slug", MinLength: 1, MaxLength: workspace.MaxProjectSlugLen},
					{Name: "instructions", Kind: operation.KindString, Summary: "updated standing project instructions", MaxLength: workspace.MaxProjectInstructions},
					{Name: "persona", Kind: operation.KindString, Summary: "default persona id", MaxLength: workspace.MaxProjectPersonaIDLen},
					{Name: "model", Kind: operation.KindString, Summary: "default model route", MaxLength: workspace.MaxProjectModelRouteLen},
					{Name: "color", Kind: operation.KindString, Summary: "project color token", MaxLength: 32},
					{Name: "icon", Kind: operation.KindString, Summary: "project icon token", MaxLength: 32},
					{Name: "pin", Kind: operation.KindBoolean, Summary: "pin project"},
					{Name: "unpin", Kind: operation.KindBoolean, Summary: "unpin project"},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "slug", "name", "pinned", "archived"),
			},
			{
				ID:       OpProjectsArchive,
				Summary:  "Archive or unarchive a project",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "project", Kind: operation.KindString, Summary: "project id or slug", Required: true, Position: 1, MinLength: 1, MaxLength: workspace.MaxProjectIDLen},
					{Name: "unarchive", Kind: operation.KindBoolean, Summary: "restore an archived project"},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "slug", "name", "archived"),
			},
			{
				ID:           OpProjectsRemove,
				Summary:      "Delete a project and detach its sessions to General",
				Exposure:     operation.ExposureOwner,
				Risk:         operation.RiskChange,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewWithCode,
				Params: []operation.Param{
					{Name: "project", Kind: operation.KindString, Summary: "project id or slug", Required: true, Position: 1, MinLength: 1, MaxLength: workspace.MaxProjectIDLen},
				},
				Output: fieldsOutput(operation.OutputRecord, "deleted", "project_id", "detached_sessions"),
			},
			{
				ID:            OpProjectsFolderAdd,
				Summary:       "Attach a Station or Remote Node folder to a project",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				FreshApproval: true,
				Params: []operation.Param{
					{Name: "project", Kind: operation.KindString, Summary: "project id or slug", Required: true, Position: 1, MinLength: 1, MaxLength: workspace.MaxProjectIDLen},
					{Name: "path", Kind: operation.KindString, Summary: "absolute station directory path", MinLength: 1, MaxLength: workspace.MaxProjectRootPathLen},
					{Name: "node", Kind: operation.KindString, Summary: "paired remote node device id", MinLength: 1, MaxLength: workspace.MaxProjectDeviceIDLen},
					{Name: "workspace", Kind: operation.KindString, Summary: "approved remote node workspace alias", MinLength: 1, MaxLength: workspace.MaxProjectFolderAliasLen},
					{Name: "alias", Kind: operation.KindString, Summary: "folder alias inside project", MinLength: 1, MaxLength: workspace.MaxProjectFolderAliasLen},
					{Name: "read_only", Kind: operation.KindBoolean, Summary: "mount folder read-only"},
					{Name: "primary", Kind: operation.KindBoolean, Summary: "promote folder to primary"},
				},
				Output: fieldsOutput(operation.OutputRecord, "project_id", "folder_id", "alias", "location", "read_only", "is_primary"),
			},
			{
				ID:            OpProjectsFolderUpdate,
				Summary:       "Update an attached project folder",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewWithCode,
				FreshApproval: true,
				Params: []operation.Param{
					{Name: "project", Kind: operation.KindString, Summary: "project id or slug", Required: true, Position: 1, MinLength: 1, MaxLength: workspace.MaxProjectIDLen},
					{Name: "alias", Kind: operation.KindString, Summary: "existing folder alias or id", Required: true, Position: 2, MinLength: 1, MaxLength: workspace.MaxProjectFolderAliasLen},
					{Name: "new_alias", Kind: operation.KindString, Summary: "new folder alias", MinLength: 1, MaxLength: workspace.MaxProjectFolderAliasLen},
					{Name: "path", Kind: operation.KindString, Summary: "new absolute station directory path", MinLength: 1, MaxLength: workspace.MaxProjectRootPathLen},
					{Name: "read_only", Kind: operation.KindBoolean, Summary: "set read-only mode"},
					{Name: "primary", Kind: operation.KindBoolean, Summary: "promote folder to primary"},
				},
				Output: fieldsOutput(operation.OutputRecord, "project_id", "folder_id", "alias", "read_only", "is_primary"),
			},
			{
				ID:       OpProjectsFolderRemove,
				Summary:  "Detach a folder from a project",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "project", Kind: operation.KindString, Summary: "project id or slug", Required: true, Position: 1, MinLength: 1, MaxLength: workspace.MaxProjectIDLen},
					{Name: "alias", Kind: operation.KindString, Summary: "folder alias or id", Required: true, Position: 2, MinLength: 1, MaxLength: workspace.MaxProjectFolderAliasLen},
				},
				Output: fieldsOutput(operation.OutputRecord, "project_id", "removed_alias", "folder_count"),
			},
		},
	}
}
