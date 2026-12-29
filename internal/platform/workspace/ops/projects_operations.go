package workspaceops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type NodeWorkspaceChecker interface {
	VerifyApprovedWorkspace(ctx context.Context, ownerID, deviceID, workspaceAlias string) error
}

type ProjectsOperationsDeps struct {
	Store       *workspace.ProjectStore
	NodeChecker NodeWorkspaceChecker
}

type ProjectsOperations struct {
	store       *workspace.ProjectStore
	nodeChecker NodeWorkspaceChecker
}

func NewProjectsOperations(deps *ProjectsOperationsDeps) (*ProjectsOperations, error) {
	if deps == nil || deps.Store == nil {
		return nil, operation.NewError(operation.ErrorCodeInvalidArgument, "projects operations require a project store")
	}
	return &ProjectsOperations{
		store:       deps.Store,
		nodeChecker: deps.NodeChecker,
	}, nil
}

func (o *ProjectsOperations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: OpProjectsList, Handle: o.list},
		{ID: OpProjectsAdd, Handle: o.add, Preview: o.previewAdd},
		{ID: OpProjectsUpdate, Handle: o.update},
		{ID: OpProjectsArchive, Handle: o.archive},
		{ID: OpProjectsRemove, Handle: o.remove, Preview: o.previewRemove},
		{ID: OpProjectsFolderAdd, Handle: o.folderAdd, Preview: o.previewFolderAdd},
		{ID: OpProjectsFolderUpdate, Handle: o.folderUpdate, Preview: o.previewFolderUpdate},
		{ID: OpProjectsFolderRemove, Handle: o.folderRemove},
	}
}

func callerOwnerID(call *operation.Call) (string, error) {
	if call == nil {
		return "", operation.NewError(operation.ErrorCodeInvalidArgument, "call must not be nil")
	}
	if call.Caller.Class != principal.ClassOwner {
		return "", operation.NewError(operation.ErrorCodeDenied, "owner principal required for project operations")
	}
	ownerID := strings.TrimSpace(call.Caller.PrincipalID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	return ownerID, nil
}

func mapProjectStoreError(err error) error {
	if err == nil {
		return nil
	}
	if code, ok := fault.CodeOf[workspace.ErrorCode](err); ok {
		switch code {
		case workspace.ErrorCodeProjectNotFound, workspace.ErrorCodeProjectFolderNotFound:
			return operation.NotPerformed(string(code), operation.NewError(operation.ErrorCodeFailed, err.Error()))
		case workspace.ErrorCodeInvalidArgument,
			workspace.ErrorCodeProjectInstructionsSecretRejected,
			workspace.ErrorCodeProjectPathInvalid,
			workspace.ErrorCodeProjectPathSymlinkDenied,
			workspace.ErrorCodeProjectPathNested,
			workspace.ErrorCodeProjectPathDenied,
			workspace.ErrorCodeProjectFolderOverlapping:
			return operation.NotPerformed(string(code), operation.NewError(operation.ErrorCodeInputInvalid, err.Error()))
		default:
			return operation.NotPerformed(string(code), operation.NewError(operation.ErrorCodeFailed, err.Error()))
		}
	}
	return operation.NewError(operation.ErrorCodeFailed, err.Error())
}

func digestStrings(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (o *ProjectsOperations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		IncludeArchived bool `json:"include_archived"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	projects, err := o.store.ListProjects(ctx, ownerID, in.IncludeArchived)
	if err != nil {
		return operation.Result{}, mapProjectStoreError(err)
	}
	rows := make([]map[string]any, 0, len(projects))
	for i := range projects {
		p := &projects[i]
		folders := make([]map[string]any, 0, len(p.Folders))
		for j := range p.Folders {
			f := p.Folders[j]
			folders = append(folders, map[string]any{
				"alias":      f.Alias,
				"location":   f.Location,
				"read_only":  f.ReadOnly,
				"is_primary": f.IsPrimary,
			})
		}
		rows = append(rows, map[string]any{
			"id":           p.ID,
			"slug":         p.Slug,
			"name":         p.Name,
			"host_kind":    p.HostKind(),
			"folder_count": len(p.Folders),
			"folders":      folders,
			"pinned":       p.Pinned,
			"archived":     p.Archived,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

type addProjectInput struct {
	Name         string `json:"name"`
	Slug         string `json:"slug"`
	Instructions string `json:"instructions"`
	Persona      string `json:"persona"`
	Model        string `json:"model"`
	Path         string `json:"path"`
	Node         string `json:"node"`
	Workspace    string `json:"workspace"`
	ReadOnly     bool   `json:"read_only"`
	Color        string `json:"color"`
	Icon         string `json:"icon"`
	Pinned       bool   `json:"pinned"`
}

func (o *ProjectsOperations) buildInitialFolder(ctx context.Context, ownerID string, in *addProjectInput) ([]workspace.AddProjectFolderInput, string, error) {
	hasPath := strings.TrimSpace(in.Path) != ""
	hasNode := strings.TrimSpace(in.Node) != "" || strings.TrimSpace(in.Workspace) != ""
	if hasPath && hasNode {
		return nil, "", operation.NewError(operation.ErrorCodeInputInvalid, "specify either --path or --node/--workspace, not both")
	}
	if hasPath {
		validated, err := o.store.ValidateStationPath(ctx, ownerID, "", in.Path)
		if err != nil {
			return nil, "", mapProjectStoreError(err)
		}
		nowRaw := time.Now().UTC().Format(time.RFC3339Nano)
		return []workspace.AddProjectFolderInput{{
			Location:         workspace.FolderLocationStation,
			RootPath:         validated.CanonicalPath,
			ReadOnly:         in.ReadOnly,
			IsPrimary:        true,
			OwnerApproved:    true,
			RootDigestSHA256: validated.RootDigestSHA256,
			ApprovedAt:       nowRaw,
			ApprovedBy:       ownerID,
		}}, validated.RootDigestSHA256, nil
	}
	if hasNode {
		if strings.TrimSpace(in.Node) == "" || strings.TrimSpace(in.Workspace) == "" {
			return nil, "", operation.NewError(operation.ErrorCodeInputInvalid, "both --node and --workspace are required for remote node folders")
		}
		if o.nodeChecker != nil {
			if err := o.nodeChecker.VerifyApprovedWorkspace(ctx, ownerID, in.Node, in.Workspace); err != nil {
				return nil, "", operation.NewError(operation.ErrorCodeFailed, err.Error())
			}
		}
		return []workspace.AddProjectFolderInput{{
			Location:       workspace.FolderLocationNode,
			DeviceID:       strings.TrimSpace(in.Node),
			WorkspaceAlias: strings.TrimSpace(in.Workspace),
			ReadOnly:       in.ReadOnly,
			IsPrimary:      true,
			OwnerApproved:  true,
		}}, "", nil
	}
	return nil, "", nil
}

func (o *ProjectsOperations) previewAdd(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if o == nil || o.store == nil {
		return operation.Preview{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Preview{}, err
	}
	var in addProjectInput
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	folders, rootDigest, err := o.buildInitialFolder(ctx, ownerID, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	lines := []string{fmt.Sprintf("Create project %q", strings.TrimSpace(in.Name))}
	if len(folders) == 1 {
		f := folders[0]
		mode := "read-write"
		if f.ReadOnly {
			mode = "read-only"
		}
		if f.Location == workspace.FolderLocationStation {
			lines = append(lines, fmt.Sprintf("Attach Station folder (%s): %s", mode, f.RootPath))
		} else {
			lines = append(lines, fmt.Sprintf("Attach Remote Node folder (%s): %s/%s", mode, f.DeviceID, f.WorkspaceAlias))
		}
	}
	digest := digestStrings("projects.add", ownerID, strings.TrimSpace(in.Name), strings.TrimSpace(in.Slug), strings.TrimSpace(in.Path), strings.TrimSpace(in.Node), strings.TrimSpace(in.Workspace), strconv.FormatBool(in.ReadOnly), rootDigest)
	return operation.Preview{Lines: lines, Digest: digest}, nil
}

func (o *ProjectsOperations) add(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in addProjectInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	folders, _, err := o.buildInitialFolder(ctx, ownerID, &in)
	if err != nil {
		return operation.Result{}, err
	}
	if in.Persona == auraagent.GeneralID {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "General is the built-in worker and cannot be a project's persona")
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		created, cErr := o.store.CreateProject(txCtx, &workspace.CreateProjectRequest{
			OwnerID:           ownerID,
			Slug:              in.Slug,
			Name:              in.Name,
			Instructions:      in.Instructions,
			DefaultPersonaID:  in.Persona,
			DefaultModelRoute: in.Model,
			Color:             in.Color,
			Icon:              in.Icon,
			Pinned:            in.Pinned,
			Folders:           folders,
		})
		if cErr != nil {
			return operation.Result{}, mapProjectStoreError(cErr)
		}
		return operation.JSONResult(map[string]any{
			"id":           created.ID,
			"slug":         created.Slug,
			"name":         created.Name,
			"host_kind":    created.HostKind(),
			"folder_count": len(created.Folders),
		})
	})
}

func (o *ProjectsOperations) update(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		Project      string  `json:"project"`
		Name         *string `json:"name"`
		Slug         *string `json:"slug"`
		Instructions *string `json:"instructions"`
		Persona      *string `json:"persona"`
		Model        *string `json:"model"`
		Color        *string `json:"color"`
		Icon         *string `json:"icon"`
		Pin          bool    `json:"pin"`
		Unpin        bool    `json:"unpin"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if in.Pin && in.Unpin {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "cannot specify both --pin and --unpin")
	}
	proj, err := o.store.ResolveProjectRef(ctx, ownerID, in.Project)
	if err != nil {
		return operation.Result{}, mapProjectStoreError(err)
	}
	var pinned *bool
	if in.Pin {
		v := true
		pinned = &v
	} else if in.Unpin {
		v := false
		pinned = &v
	}
	if in.Persona != nil && *in.Persona == auraagent.GeneralID {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "General is the built-in worker and cannot be a project's persona")
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		updated, uErr := o.store.UpdateProject(txCtx, &workspace.UpdateProjectRequest{
			OwnerID:           ownerID,
			ProjectID:         proj.ID,
			Slug:              in.Slug,
			Name:              in.Name,
			Instructions:      in.Instructions,
			DefaultPersonaID:  in.Persona,
			DefaultModelRoute: in.Model,
			Color:             in.Color,
			Icon:              in.Icon,
			Pinned:            pinned,
		})
		if uErr != nil {
			return operation.Result{}, mapProjectStoreError(uErr)
		}
		return operation.JSONResult(map[string]any{
			"id":       updated.ID,
			"slug":     updated.Slug,
			"name":     updated.Name,
			"pinned":   updated.Pinned,
			"archived": updated.Archived,
		})
	})
}

func (o *ProjectsOperations) archive(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		Project   string `json:"project"`
		Unarchive bool   `json:"unarchive"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	proj, err := o.store.ResolveProjectRef(ctx, ownerID, in.Project)
	if err != nil {
		return operation.Result{}, mapProjectStoreError(err)
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		updated, aErr := o.store.SetProjectArchived(txCtx, ownerID, proj.ID, !in.Unarchive)
		if aErr != nil {
			return operation.Result{}, mapProjectStoreError(aErr)
		}
		return operation.JSONResult(map[string]any{
			"id":       updated.ID,
			"slug":     updated.Slug,
			"name":     updated.Name,
			"archived": updated.Archived,
		})
	})
}

func (o *ProjectsOperations) previewRemove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if o == nil || o.store == nil {
		return operation.Preview{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Preview{}, err
	}
	var in struct {
		Project string `json:"project"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	proj, err := o.store.ResolveProjectRef(ctx, ownerID, in.Project)
	if err != nil {
		return operation.Preview{}, mapProjectStoreError(err)
	}
	counts, _ := o.store.SessionCounts(ctx, ownerID)
	sessCount := counts.ByProject[proj.ID].SessionCount
	lines := []string{
		fmt.Sprintf("Delete project %s (%s)", proj.Name, proj.Slug),
		fmt.Sprintf("Detach %d linked session(s) to General (zero messages deleted)", sessCount),
	}
	return operation.Preview{
		Lines:  lines,
		Digest: digestStrings("projects.remove", ownerID, proj.ID),
	}, nil
}

func (o *ProjectsOperations) remove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		Project string `json:"project"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	proj, err := o.store.ResolveProjectRef(ctx, ownerID, in.Project)
	if err != nil {
		return operation.Result{}, mapProjectStoreError(err)
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		detached, dErr := o.store.DeleteProject(txCtx, ownerID, proj.ID)
		if dErr != nil {
			return operation.Result{}, mapProjectStoreError(dErr)
		}
		return operation.JSONResult(map[string]any{
			"deleted":           true,
			"project_id":        proj.ID,
			"detached_sessions": detached,
		})
	})
}

type folderAddInput struct {
	Project   string `json:"project"`
	Path      string `json:"path"`
	Node      string `json:"node"`
	Workspace string `json:"workspace"`
	Alias     string `json:"alias"`
	ReadOnly  bool   `json:"read_only"`
	Primary   bool   `json:"primary"`
}

func (o *ProjectsOperations) buildFolderAddInput(ctx context.Context, ownerID, projectID string, in *folderAddInput) (workspace.AddProjectFolderInput, string, error) {
	hasPath := strings.TrimSpace(in.Path) != ""
	hasNode := strings.TrimSpace(in.Node) != "" || strings.TrimSpace(in.Workspace) != ""
	if hasPath == hasNode {
		return workspace.AddProjectFolderInput{}, "", operation.NewError(operation.ErrorCodeInputInvalid, "specify either --path or --node/--workspace")
	}
	if hasPath {
		validated, err := o.store.ValidateStationPath(ctx, ownerID, projectID, in.Path)
		if err != nil {
			return workspace.AddProjectFolderInput{}, "", mapProjectStoreError(err)
		}
		nowRaw := time.Now().UTC().Format(time.RFC3339Nano)
		return workspace.AddProjectFolderInput{
			Alias:            strings.TrimSpace(in.Alias),
			Location:         workspace.FolderLocationStation,
			RootPath:         validated.CanonicalPath,
			ReadOnly:         in.ReadOnly,
			IsPrimary:        in.Primary,
			OwnerApproved:    true,
			RootDigestSHA256: validated.RootDigestSHA256,
			ApprovedAt:       nowRaw,
			ApprovedBy:       ownerID,
		}, validated.RootDigestSHA256, nil
	}
	if strings.TrimSpace(in.Node) == "" || strings.TrimSpace(in.Workspace) == "" {
		return workspace.AddProjectFolderInput{}, "", operation.NewError(operation.ErrorCodeInputInvalid, "both --node and --workspace are required for remote node folders")
	}
	if o.nodeChecker != nil {
		if err := o.nodeChecker.VerifyApprovedWorkspace(ctx, ownerID, in.Node, in.Workspace); err != nil {
			return workspace.AddProjectFolderInput{}, "", operation.NewError(operation.ErrorCodeFailed, err.Error())
		}
	}
	return workspace.AddProjectFolderInput{
		Alias:          strings.TrimSpace(in.Alias),
		Location:       workspace.FolderLocationNode,
		DeviceID:       strings.TrimSpace(in.Node),
		WorkspaceAlias: strings.TrimSpace(in.Workspace),
		ReadOnly:       in.ReadOnly,
		IsPrimary:      in.Primary,
		OwnerApproved:  true,
	}, "", nil
}

func (o *ProjectsOperations) previewFolderAdd(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if o == nil || o.store == nil {
		return operation.Preview{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Preview{}, err
	}
	var in folderAddInput
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	proj, err := o.store.ResolveProjectRef(ctx, ownerID, in.Project)
	if err != nil {
		return operation.Preview{}, mapProjectStoreError(err)
	}
	folderInput, rootDigest, err := o.buildFolderAddInput(ctx, ownerID, proj.ID, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	mode := "read-write"
	if folderInput.ReadOnly {
		mode = "read-only"
	}
	target := folderInput.RootPath
	if folderInput.Location == workspace.FolderLocationNode {
		target = folderInput.DeviceID + "/" + folderInput.WorkspaceAlias
	}
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("Attach %s folder (%s) to project %s: %s", folderInput.Location, mode, proj.Name, target)},
		Digest: digestStrings("projects.folder.add", ownerID, proj.ID, target, strconv.FormatBool(folderInput.ReadOnly), rootDigest),
	}, nil
}

func (o *ProjectsOperations) folderAdd(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in folderAddInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	proj, err := o.store.ResolveProjectRef(ctx, ownerID, in.Project)
	if err != nil {
		return operation.Result{}, mapProjectStoreError(err)
	}
	folderInput, _, err := o.buildFolderAddInput(ctx, ownerID, proj.ID, &in)
	if err != nil {
		return operation.Result{}, err
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		_, added, aErr := o.store.AddFolder(txCtx, &workspace.AddProjectFolderRequest{
			OwnerID:   ownerID,
			ProjectID: proj.ID,
			Folder:    folderInput,
		})
		if aErr != nil {
			return operation.Result{}, mapProjectStoreError(aErr)
		}
		return operation.JSONResult(map[string]any{
			"project_id": proj.ID,
			"folder_id":  added.ID,
			"alias":      added.Alias,
			"location":   added.Location,
			"read_only":  added.ReadOnly,
			"is_primary": added.IsPrimary,
		})
	})
}

func findProjectFolderByRef(proj *workspace.Project, ref string) (workspace.ProjectFolder, bool) {
	trimmed := strings.TrimSpace(ref)
	for i := range proj.Folders {
		if proj.Folders[i].ID == trimmed || proj.Folders[i].Alias == trimmed {
			return proj.Folders[i], true
		}
	}
	return workspace.ProjectFolder{}, false
}

type folderUpdateInput struct {
	Project  string  `json:"project"`
	Alias    string  `json:"alias"`
	NewAlias *string `json:"new_alias"`
	Path     *string `json:"path"`
	ReadOnly *bool   `json:"read_only"`
	Primary  *bool   `json:"primary"`
}

func (o *ProjectsOperations) previewFolderUpdate(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if o == nil || o.store == nil {
		return operation.Preview{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Preview{}, err
	}
	var in folderUpdateInput
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	proj, err := o.store.ResolveProjectRef(ctx, ownerID, in.Project)
	if err != nil {
		return operation.Preview{}, mapProjectStoreError(err)
	}
	folder, found := findProjectFolderByRef(&proj, in.Alias)
	if !found {
		return operation.Preview{}, operation.NotPerformed(string(workspace.ErrorCodeProjectFolderNotFound), operation.NewError(operation.ErrorCodeFailed, "project folder not found"))
	}
	lines := []string{fmt.Sprintf("Update folder %q in project %s", folder.Alias, proj.Name)}
	rootDigest := folder.RootDigestSHA256
	if in.Path != nil {
		otherRoots := make([]string, 0, len(proj.Folders))
		for i := range proj.Folders {
			if proj.Folders[i].ID != folder.ID && proj.Folders[i].Location == workspace.FolderLocationStation {
				otherRoots = append(otherRoots, proj.Folders[i].RootPath)
			}
		}
		validated, vErr := workspace.ValidateStationFolderPath(*in.Path, o.store.StorageDataRoot(), otherRoots)
		if vErr != nil {
			return operation.Preview{}, mapProjectStoreError(vErr)
		}
		rootDigest = validated.RootDigestSHA256
		lines = append(lines, "Set root path: "+validated.CanonicalPath)
	}
	if in.ReadOnly != nil {
		lines = append(lines, fmt.Sprintf("Set read_only=%t", *in.ReadOnly))
	}
	return operation.Preview{
		Lines:  lines,
		Digest: digestStrings("projects.folder.update", ownerID, proj.ID, folder.ID, rootDigest),
	}, nil
}

func (o *ProjectsOperations) folderUpdate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in folderUpdateInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	proj, err := o.store.ResolveProjectRef(ctx, ownerID, in.Project)
	if err != nil {
		return operation.Result{}, mapProjectStoreError(err)
	}
	folder, found := findProjectFolderByRef(&proj, in.Alias)
	if !found {
		return operation.Result{}, operation.NotPerformed(string(workspace.ErrorCodeProjectFolderNotFound), operation.NewError(operation.ErrorCodeFailed, "project folder not found"))
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		var approved *bool
		var approvedAt, approvedBy *string
		if folder.Location == workspace.FolderLocationStation && (in.Path != nil || (in.ReadOnly != nil && !*in.ReadOnly && folder.ReadOnly)) {
			v := true
			approved = &v
			nowRaw := time.Now().UTC().Format(time.RFC3339Nano)
			approvedAt = &nowRaw
			approvedBy = &ownerID
		}
		_, updated, uErr := o.store.UpdateFolder(txCtx, &workspace.UpdateProjectFolderRequest{
			OwnerID:       ownerID,
			ProjectID:     proj.ID,
			FolderID:      folder.ID,
			Alias:         in.NewAlias,
			RootPath:      in.Path,
			ReadOnly:      in.ReadOnly,
			IsPrimary:     in.Primary,
			OwnerApproved: approved,
			ApprovedAt:    approvedAt,
			ApprovedBy:    approvedBy,
		})
		if uErr != nil {
			return operation.Result{}, mapProjectStoreError(uErr)
		}
		return operation.JSONResult(map[string]any{
			"project_id": proj.ID,
			"folder_id":  updated.ID,
			"alias":      updated.Alias,
			"read_only":  updated.ReadOnly,
			"is_primary": updated.IsPrimary,
		})
	})
}

func (o *ProjectsOperations) folderRemove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "project store is unavailable")
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		Project string `json:"project"`
		Alias   string `json:"alias"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	proj, err := o.store.ResolveProjectRef(ctx, ownerID, in.Project)
	if err != nil {
		return operation.Result{}, mapProjectStoreError(err)
	}
	folder, found := findProjectFolderByRef(&proj, in.Alias)
	if !found {
		return operation.Result{}, operation.NotPerformed(string(workspace.ErrorCodeProjectFolderNotFound), operation.NewError(operation.ErrorCodeFailed, "project folder not found"))
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		updated, rErr := o.store.RemoveFolder(txCtx, ownerID, proj.ID, folder.ID)
		if rErr != nil {
			return operation.Result{}, mapProjectStoreError(rErr)
		}
		return operation.JSONResult(map[string]any{
			"project_id":    proj.ID,
			"removed_alias": folder.Alias,
			"folder_count":  len(updated.Folders),
		})
	})
}
