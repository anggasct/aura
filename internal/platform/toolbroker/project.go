package toolbroker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	ErrorCodeProjectNoWorkspace        = "project_no_workspace"
	ErrorCodeProjectNotFound           = "project_not_found"
	ErrorCodeProjectArchived           = "project_archived"
	ErrorCodeProjectUnapproved         = "project_unapproved"
	ErrorCodeProjectRootUnavailable    = "project_root_unavailable"
	ErrorCodeProjectReadOnly           = "project_read_only"
	ErrorCodeProjectFolderNotFound     = "project_folder_not_found"
	ErrorCodeProjectPathOutsideFolders = "project_path_outside_folders"
	ErrorCodeProjectMixedWorkspaces    = "project_mixed_workspaces"
	ErrorCodeToolTierDenied            = "tool_tier_denied"
	ErrorCodeApprovalDigestMismatch    = "approval_digest_mismatch"
)

type ProjectResolver interface {
	ResolveProject(ctx context.Context, req *ToolRequest) (*turn.ExecutionTarget, bool, error)
}

type projectTargetDecision struct {
	selectedFolder *turn.ResolvedProjectFolder
	targetDigest   string
	previewLines   []string
	hasFolder      bool
}

type toolEditFolderArg struct {
	Folder string `json:"folder"`
	Path   string `json:"path"`
}

type toolFolderArgs struct {
	Folder      string              `json:"folder"`
	Path        string              `json:"path"`
	Source      string              `json:"source"`
	Destination string              `json:"destination"`
	Cwd         string              `json:"cwd"`
	ArtifactID  string              `json:"artifact_id"`
	Edits       []toolEditFolderArg `json:"edits"`
}

func extractToolFolderArgs(raw json.RawMessage) toolFolderArgs {
	if len(raw) == 0 {
		return toolFolderArgs{}
	}
	var args toolFolderArgs
	_ = json.Unmarshal(raw, &args)
	args.Folder = strings.TrimSpace(args.Folder)
	args.Path = strings.TrimSpace(args.Path)
	args.Source = strings.TrimSpace(args.Source)
	args.Destination = strings.TrimSpace(args.Destination)
	args.Cwd = strings.TrimSpace(args.Cwd)
	args.ArtifactID = strings.TrimSpace(args.ArtifactID)
	for i := range args.Edits {
		args.Edits[i].Folder = strings.TrimSpace(args.Edits[i].Folder)
		args.Edits[i].Path = strings.TrimSpace(args.Edits[i].Path)
	}
	return args
}

func validatePathWithinConfinedRoot(canonRoot, rawPath string) error {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || trimmed == "." {
		return nil
	}
	var candidate string
	if filepath.IsAbs(trimmed) {
		candidate = filepath.Clean(trimmed)
	} else {
		if err := workspace.ValidateRelative(trimmed); err != nil {
			return NotPerformed(ErrorCodeProjectPathOutsideFolders, errorf(ResultPolicyDenied, "path escapes the delegated task work folder"))
		}
		candidate = filepath.Join(canonRoot, filepath.FromSlash(trimmed))
	}
	canonTarget, err := workspace.CanonicalizePath(candidate)
	if err != nil {
		return NotPerformed(ErrorCodeProjectPathOutsideFolders, errorf(ResultPolicyDenied, "path escapes the delegated task work folder"))
	}
	if !workspace.IsPathWithin(canonRoot, canonTarget) {
		return NotPerformed(ErrorCodeProjectPathOutsideFolders, errorf(ResultPolicyDenied, "path escapes the delegated task work folder"))
	}
	return nil
}

func validateArgsWithinConfinedRoot(canonRoot string, rawArgs json.RawMessage) error {
	args := extractToolFolderArgs(rawArgs)
	if args.Folder != "" && args.Folder != "task-folder" {
		return NotPerformed(ErrorCodeProjectFolderNotFound, errorf(ResultInvalidArgument, "project folder %q is outside the delegated task work folder", args.Folder))
	}
	var extra struct {
		RepoPath  string `json:"repo_path"`
		Workspace string `json:"workspace"`
		File      string `json:"file"`
	}
	if len(rawArgs) > 0 {
		_ = json.Unmarshal(rawArgs, &extra)
	}
	for _, p := range []string{args.Path, args.Source, args.Destination, args.Cwd, extra.RepoPath, extra.Workspace, extra.File} {
		if err := validatePathWithinConfinedRoot(canonRoot, p); err != nil {
			return err
		}
	}
	for i := range args.Edits {
		if args.Edits[i].Folder != "" && args.Edits[i].Folder != "task-folder" {
			return NotPerformed(ErrorCodeProjectFolderNotFound, errorf(ResultInvalidArgument, "project folder %q is outside the delegated task work folder", args.Edits[i].Folder))
		}
		if err := validatePathWithinConfinedRoot(canonRoot, args.Edits[i].Path); err != nil {
			return err
		}
	}
	return nil
}

func IsWorkspaceTool(name string, rawArgs json.RawMessage) bool {
	switch strings.TrimSpace(name) {
	case "read_file", "list_dir", "grep_search", "find_files",
		"write_file", "edit_file", "multi_edit", "delete_file", "move_file",
		"git_status", "git_diff", "git_log", "git_branch", "git_commit", "git_push",
		"lsp_query", "exec":
		return true
	case "inspect_image":
		args := extractToolFolderArgs(rawArgs)
		return args.ArtifactID == ""
	default:
		return false
	}
}

func IsWorkspaceReadOnlyBlockedTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "write_file", "edit_file", "multi_edit", "delete_file", "move_file",
		"git_branch", "git_commit", "git_push":
		return true
	default:
		return false
	}
}

func IsProjectOnlyWorkspaceTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "git_status", "git_diff", "git_log", "git_branch", "git_commit", "git_push", "lsp_query":
		return true
	default:
		return false
	}
}

func ResolveStationFolder(req *ToolRequest, folderAlias, rawPath string) (turn.ResolvedProjectFolder, bool, error) {
	if req == nil {
		return turn.ResolvedProjectFolder{}, false, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "no workspace folder is attached"))
	}
	if req.Delegation != nil {
		if delegated := strings.TrimSpace(req.Delegation.WorkspaceRoot); delegated != "" {
			return turn.ResolvedProjectFolder{
				ID:        "worktree",
				Alias:     "worktree",
				Location:  turn.ExecutionTargetModeStation,
				RootPath:  filepath.Clean(delegated),
				IsPrimary: true,
			}, true, nil
		}
		if confined := strings.TrimSpace(req.Delegation.ConfinedWorkDir); confined != "" {
			canonRoot, err := workspace.CanonicalizePath(confined)
			if err != nil {
				return turn.ResolvedProjectFolder{}, false, NotPerformed(ErrorCodeProjectRootUnavailable, errorf(ResultPolicyDenied, "delegated task work folder could not be resolved"))
			}
			alias := strings.TrimSpace(folderAlias)
			if alias != "" && alias != "task-folder" {
				return turn.ResolvedProjectFolder{}, false, NotPerformed(ErrorCodeProjectFolderNotFound, errorf(ResultInvalidArgument, "project folder %q is outside the delegated task work folder", alias))
			}
			trimmedPath := strings.TrimSpace(rawPath)
			if trimmedPath != "" {
				if err := validatePathWithinConfinedRoot(canonRoot, trimmedPath); err != nil {
					return turn.ResolvedProjectFolder{}, false, err
				}
			}
			return turn.ResolvedProjectFolder{
				ID:        "task-folder",
				Alias:     "task-folder",
				Location:  turn.ExecutionTargetModeStation,
				RootPath:  canonRoot,
				IsPrimary: true,
			}, true, nil
		}
	}
	target := req.ExecutionTarget
	if target == nil || !target.HasFolders() {
		return turn.ResolvedProjectFolder{}, false, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "no workspace folder is attached to this session or project"))
	}
	alias := strings.TrimSpace(folderAlias)
	if alias != "" {
		folder, ok := target.FolderByAlias(alias)
		if !ok || folder.Location != turn.ExecutionTargetModeStation {
			return turn.ResolvedProjectFolder{}, false, NotPerformed(ErrorCodeProjectFolderNotFound, errorf(ResultInvalidArgument, "project folder %q not found", alias))
		}
		return folder, true, nil
	}
	trimmedPath := strings.TrimSpace(rawPath)
	if trimmedPath != "" && filepath.IsAbs(trimmedPath) {
		for i := range target.Folders {
			f := target.Folders[i]
			if f.Location != turn.ExecutionTargetModeStation || strings.TrimSpace(f.RootPath) == "" {
				continue
			}
			if workspace.ContainsPath(f.RootPath, trimmedPath) {
				return f, true, nil
			}
		}
		return turn.ResolvedProjectFolder{}, false, NotPerformed(ErrorCodeProjectPathOutsideFolders, errorf(ResultPolicyDenied, "path is outside all attached project folders"))
	}
	primary, ok := target.PrimaryFolder()
	if !ok || primary.Location != turn.ExecutionTargetModeStation {
		return turn.ResolvedProjectFolder{}, false, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "project has no primary station folder"))
	}
	return primary, true, nil
}

func RelativePathInFolder(folderRoot, rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return trimmed, nil
	}
	cleanRoot := filepath.Clean(folderRoot)
	if !workspace.ContainsPath(cleanRoot, trimmed) {
		return "", NotPerformed(ErrorCodeProjectPathOutsideFolders, errorf(ResultPolicyDenied, "path is outside the selected project folder"))
	}
	resolvedRoot := cleanRoot
	if evalRoot, err := filepath.EvalSymlinks(cleanRoot); err == nil {
		resolvedRoot = filepath.Clean(evalRoot)
	}
	resolvedTarget := filepath.Clean(trimmed)
	if evalTarget, err := filepath.EvalSymlinks(resolvedTarget); err == nil {
		resolvedTarget = filepath.Clean(evalTarget)
	} else {
		parent := filepath.Dir(resolvedTarget)
		if evalParent, pErr := filepath.EvalSymlinks(parent); pErr == nil {
			resolvedTarget = filepath.Join(filepath.Clean(evalParent), filepath.Base(resolvedTarget))
		}
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedTarget)
	if err != nil {
		return "", NotPerformed(ErrorCodeProjectPathOutsideFolders, errorf(ResultPolicyDenied, "path is outside the selected project folder"))
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", NotPerformed(ErrorCodeProjectPathOutsideFolders, errorf(ResultPolicyDenied, "path is outside the selected project folder"))
	}
	return filepath.ToSlash(rel), nil
}

func TargetBindingDigest(target *turn.ExecutionTarget, selectedFolderAlias string) string {
	if target == nil || !target.HasProject() {
		return ""
	}
	h := sha256.New()
	writePart := func(s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	writePart("aura-project-target-v2")
	writePart(strings.TrimSpace(target.ProjectID))
	writePart(strings.TrimSpace(selectedFolderAlias))

	sorted := slices.Clone(target.Folders)
	slices.SortFunc(sorted, func(a, b turn.ResolvedProjectFolder) int {
		if c := strings.Compare(a.Alias, b.Alias); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	for i := range sorted {
		f := sorted[i]
		canonicalTarget := strings.TrimSpace(f.RootPath)
		if f.Location == turn.ExecutionTargetModeNode {
			canonicalTarget = strings.TrimSpace(f.WorkspaceAlias)
		}
		ro := "0"
		if f.ReadOnly {
			ro = "1"
		}
		prim := "0"
		if f.IsPrimary {
			prim = "1"
		}
		writePart(strings.TrimSpace(f.ID))
		writePart(strings.TrimSpace(f.Alias))
		writePart(strings.TrimSpace(f.Location))
		writePart(strings.TrimSpace(f.DeviceID))
		writePart(canonicalTarget)
		writePart(ro)
		writePart(prim)
		writePart(strings.TrimSpace(f.RootDigest))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func ProjectApprovalPreviewLines(target *turn.ExecutionTarget, selected *turn.ResolvedProjectFolder, remoteDeviceName string) []string {
	return ProjectApprovalPreviewLinesWithContainment(target, selected, remoteDeviceName, "")
}

func ProjectApprovalPreviewLinesWithContainment(target *turn.ExecutionTarget, selected *turn.ResolvedProjectFolder, remoteDeviceName, remoteContainment string) []string {
	if target == nil || !target.HasProject() {
		return nil
	}
	name := strings.TrimSpace(target.ProjectName)
	if name == "" {
		name = strings.TrimSpace(target.ProjectID)
	}
	projectLine := "Project: " + name
	if slug := strings.TrimSpace(target.ProjectSlug); slug != "" {
		projectLine = fmt.Sprintf("Project: %s (%s)", name, slug)
	}
	lines := []string{projectLine}
	if selected != nil {
		locDesc := selected.RootPath
		containment := workspace.SandboxPostureForHost()
		if selected.Location == turn.ExecutionTargetModeNode {
			devLabel := strings.TrimSpace(remoteDeviceName)
			if devLabel == "" {
				devLabel = strings.TrimSpace(selected.DeviceID)
			}
			locDesc = fmt.Sprintf("%s·%s", devLabel, selected.WorkspaceAlias)
			if strings.TrimSpace(remoteContainment) != "" {
				containment = strings.TrimSpace(remoteContainment)
			} else {
				containment = workspace.SandboxPostureHostOSCore
			}
		}
		folderLine := fmt.Sprintf("Folder: %s (%s)", selected.Alias, locDesc)
		if extraCount := len(target.Folders) - 1; extraCount > 0 {
			folderLine += fmt.Sprintf(" (+%d other mounted folders)", extraCount)
		}
		accessLabel := "Read-Write"
		if selected.ReadOnly {
			accessLabel = "Read-Only"
		}
		lines = append(lines,
			folderLine,
			fmt.Sprintf("Access: %s · Containment: %s", accessLabel, containment),
		)
	}
	return lines
}

func (b *Broker) isUnconfined(ctx context.Context, class principal.Class, origin turn.Origin) bool {
	if b == nil || b.unconfined == nil {
		return false
	}
	return b.unconfined(ctx, class, origin)
}

func (b *Broker) resolveAndValidateProjectTarget(ctx context.Context, canonical *ToolRequest, definition *tools.Definition) (projectTargetDecision, error) {
	if canonical == nil {
		return projectTargetDecision{}, nil
	}
	if b.projectResolver == nil && canonical.ExecutionTarget == nil && (canonical.Delegation == nil || strings.TrimSpace(canonical.Delegation.ConfinedWorkDir) == "") {
		return projectTargetDecision{}, nil
	}
	if b.projectResolver != nil {
		resolved, ok, err := b.projectResolver.ResolveProject(ctx, canonical)
		if err != nil {
			return projectTargetDecision{}, err
		}
		if ok && resolved != nil {
			canonical.ExecutionTarget = resolved
			if resolvedProjID := strings.TrimSpace(resolved.ProjectID); resolvedProjID != "" {
				ctx = security.WithScope(ctx, security.Scope{
					SessionID: canonical.SessionID,
					OwnerID:   canonical.PrincipalID,
					ProjectID: resolvedProjID,
				})
			}
		}
	}
	target := canonical.ExecutionTarget
	if target.HasProject() && canonical.PrincipalClass != principal.ClassOwner {
		return projectTargetDecision{}, NotPerformed(ErrorCodeToolTierDenied, errorf(ResultToolTierDenied, "owner project access is restricted to authenticated owner principals"))
	}

	wsTool := IsWorkspaceTool(canonical.ToolName, canonical.Arguments)
	if !wsTool {
		if target.HasProject() && target.IsNode() && IsRemoteRoutableTool(definition) {
			primary, hasPrimary := target.PrimaryFolder()
			selectedAlias := ""
			var selectedPtr *turn.ResolvedProjectFolder
			if hasPrimary {
				selectedAlias = primary.Alias
				selectedPtr = &primary
				canonical.ExecutionTarget.DeviceID = primary.DeviceID
				canonical.ExecutionTarget.WorkspaceAlias = primary.WorkspaceAlias
			}
			digest := TargetBindingDigest(target, selectedAlias)
			return projectTargetDecision{
				selectedFolder: selectedPtr,
				targetDigest:   digest,
				previewLines:   ProjectApprovalPreviewLines(target, selectedPtr, ""),
				hasFolder:      hasPrimary,
			}, nil
		}
		return projectTargetDecision{}, nil
	}

	if canonical.Delegation != nil && strings.TrimSpace(canonical.Delegation.WorkspaceRoot) != "" {
		delegated := turn.ResolvedProjectFolder{
			ID:        "worktree",
			Alias:     "worktree",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  filepath.Clean(strings.TrimSpace(canonical.Delegation.WorkspaceRoot)),
			IsPrimary: true,
		}
		var digest string
		var lines []string
		if target.HasProject() {
			digest = TargetBindingDigest(target, delegated.Alias)
			lines = ProjectApprovalPreviewLines(target, &delegated, "")
		}
		return projectTargetDecision{
			selectedFolder: &delegated,
			targetDigest:   digest,
			previewLines:   lines,
			hasFolder:      true,
		}, nil
	}

	if canonical.Delegation != nil && strings.TrimSpace(canonical.Delegation.ConfinedWorkDir) != "" {
		canonRoot, cErr := workspace.CanonicalizePath(strings.TrimSpace(canonical.Delegation.ConfinedWorkDir))
		if cErr != nil {
			return projectTargetDecision{}, NotPerformed(ErrorCodeProjectRootUnavailable, errorf(ResultPolicyDenied, "delegated task work folder could not be resolved"))
		}
		if err := validateArgsWithinConfinedRoot(canonRoot, canonical.Arguments); err != nil {
			return projectTargetDecision{}, err
		}
		confined := turn.ResolvedProjectFolder{
			ID:        "task-folder",
			Alias:     "task-folder",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  canonRoot,
			IsPrimary: true,
		}
		var digest string
		var lines []string
		if target.HasProject() {
			digest = TargetBindingDigest(target, confined.Alias)
			lines = ProjectApprovalPreviewLines(target, &confined, "")
		}
		return projectTargetDecision{
			selectedFolder: &confined,
			targetDigest:   digest,
			previewLines:   lines,
			hasFolder:      true,
		}, nil
	}

	unconfined := b.isUnconfined(ctx, canonical.PrincipalClass, canonical.Origin)

	if target.HasProject() && !target.HasFolders() {
		return projectTargetDecision{}, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "project has no attached workspace folders"))
	}

	if !target.HasProject() && !target.HasFolders() {
		if target.IsNode() {
			return projectTargetDecision{}, nil
		}
		if !unconfined {
			return projectTargetDecision{}, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "workspace tools require a project with an attached folder"))
		}
		if IsProjectOnlyWorkspaceTool(canonical.ToolName) {
			return projectTargetDecision{}, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "tool %q requires a project with an attached folder", canonical.ToolName))
		}
		if canonical.ToolName == "exec" {
			return projectTargetDecision{}, nil
		}
		args := extractToolFolderArgs(canonical.Arguments)
		if canonical.ToolName == "move_file" {
			if !filepath.IsAbs(args.Source) || !filepath.IsAbs(args.Destination) {
				return projectTargetDecision{}, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "relative paths require a project with an attached folder"))
			}
			return projectTargetDecision{}, nil
		}
		if canonical.ToolName == "multi_edit" {
			if len(args.Edits) == 0 {
				return projectTargetDecision{}, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "relative paths require a project with an attached folder"))
			}
			for i := range args.Edits {
				if !filepath.IsAbs(args.Edits[i].Path) {
					return projectTargetDecision{}, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "relative paths require a project with an attached folder"))
				}
			}
			return projectTargetDecision{}, nil
		}
		if !filepath.IsAbs(args.Path) {
			return projectTargetDecision{}, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "relative paths require a project with an attached folder"))
		}
		return projectTargetDecision{}, nil
	}

	args := extractToolFolderArgs(canonical.Arguments)

	if target.IsNode() {
		if canonical.ToolName == "multi_edit" && len(args.Edits) > 0 {
			return resolveNodeMultiEditTarget(target, &args)
		}
		var selected turn.ResolvedProjectFolder
		var ok bool
		if args.Folder != "" {
			selected, ok = target.FolderByAlias(args.Folder)
			if !ok || selected.Location != turn.ExecutionTargetModeNode {
				return projectTargetDecision{}, NotPerformed(ErrorCodeProjectFolderNotFound, errorf(ResultInvalidArgument, "project folder %q not found", args.Folder))
			}
		} else {
			selected, ok = target.PrimaryFolder()
			if !ok || selected.Location != turn.ExecutionTargetModeNode {
				return projectTargetDecision{}, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "project has no remote node folder"))
			}
		}
		if IsWorkspaceReadOnlyBlockedTool(canonical.ToolName) && selected.ReadOnly {
			return projectTargetDecision{}, NotPerformed(ErrorCodeProjectReadOnly, errorf(ResultPolicyDenied, "project folder %q is read-only", selected.Alias))
		}
		canonical.ExecutionTarget.DeviceID = selected.DeviceID
		canonical.ExecutionTarget.WorkspaceAlias = selected.WorkspaceAlias
		digest := TargetBindingDigest(target, selected.Alias)
		return projectTargetDecision{
			selectedFolder: &selected,
			targetDigest:   digest,
			previewLines:   ProjectApprovalPreviewLines(target, &selected, ""),
			hasFolder:      true,
		}, nil
	}

	if canonical.ToolName == "multi_edit" && len(args.Edits) > 0 {
		return resolveStationMultiEditTarget(canonical, target, &args, unconfined)
	}

	rawPath := args.Path
	switch canonical.ToolName {
	case "move_file":
		rawPath = args.Source
	case "exec":
		rawPath = args.Cwd
	}

	selected, _, err := ResolveStationFolder(canonical, args.Folder, rawPath)
	if err != nil {
		var np *NotPerformedError
		if errors.As(err, &np) && np.Code == ErrorCodeProjectPathOutsideFolders && unconfined && args.Folder == "" && !IsProjectOnlyWorkspaceTool(canonical.ToolName) {
			digest := TargetBindingDigest(target, "")
			return projectTargetDecision{
				targetDigest: digest,
				previewLines: ProjectApprovalPreviewLines(target, nil, ""),
			}, nil
		}
		return projectTargetDecision{}, err
	}

	if IsWorkspaceReadOnlyBlockedTool(canonical.ToolName) && selected.ReadOnly {
		return projectTargetDecision{}, NotPerformed(ErrorCodeProjectReadOnly, errorf(ResultPolicyDenied, "project folder %q is read-only", selected.Alias))
	}

	if canonical.ToolName == "move_file" && args.Destination != "" {
		destFolder, _, dErr := ResolveStationFolder(canonical, args.Folder, args.Destination)
		if dErr != nil {
			var np *NotPerformedError
			if !errors.As(dErr, &np) || np.Code != ErrorCodeProjectPathOutsideFolders || !unconfined || args.Folder != "" {
				return projectTargetDecision{}, dErr
			}
		} else if destFolder.ReadOnly {
			return projectTargetDecision{}, NotPerformed(ErrorCodeProjectReadOnly, errorf(ResultPolicyDenied, "destination project folder %q is read-only", destFolder.Alias))
		}
	}

	digest := TargetBindingDigest(target, selected.Alias)
	return projectTargetDecision{
		selectedFolder: &selected,
		targetDigest:   digest,
		previewLines:   ProjectApprovalPreviewLines(target, &selected, ""),
		hasFolder:      true,
	}, nil
}

func resolveNodeMultiEditTarget(target *turn.ExecutionTarget, args *toolFolderArgs) (projectTargetDecision, error) {
	var firstSelected turn.ResolvedProjectFolder
	hasFirst := false
	seenAliases := make(map[string]bool, len(args.Edits))
	aliases := make([]string, 0, len(args.Edits))
	for i := range args.Edits {
		folderAlias := args.Edits[i].Folder
		if folderAlias == "" {
			folderAlias = args.Folder
		}
		var folder turn.ResolvedProjectFolder
		var ok bool
		if folderAlias != "" {
			folder, ok = target.FolderByAlias(folderAlias)
			if !ok || folder.Location != turn.ExecutionTargetModeNode {
				return projectTargetDecision{}, NotPerformed(ErrorCodeProjectFolderNotFound, errorf(ResultInvalidArgument, "project folder %q not found", folderAlias))
			}
		} else {
			folder, ok = target.PrimaryFolder()
			if !ok || folder.Location != turn.ExecutionTargetModeNode {
				return projectTargetDecision{}, NotPerformed(ErrorCodeProjectNoWorkspace, errorf(ResultPolicyDenied, "project has no remote node folder"))
			}
		}
		if folder.ReadOnly {
			return projectTargetDecision{}, NotPerformed(ErrorCodeProjectReadOnly, errorf(ResultPolicyDenied, "project folder %q is read-only", folder.Alias))
		}
		if !hasFirst {
			firstSelected = folder
			hasFirst = true
		} else if folder.DeviceID != firstSelected.DeviceID || folder.WorkspaceAlias != firstSelected.WorkspaceAlias {
			return projectTargetDecision{}, NotPerformed(
				ErrorCodeProjectMixedWorkspaces,
				errorf(ResultInvalidArgument, "multi_edit cannot span multiple remote workspaces (%q and %q)", firstSelected.Alias, folder.Alias),
			)
		}
		if !seenAliases[folder.Alias] {
			seenAliases[folder.Alias] = true
			aliases = append(aliases, folder.Alias)
		}
	}
	slices.Sort(aliases)
	target.DeviceID = firstSelected.DeviceID
	target.WorkspaceAlias = firstSelected.WorkspaceAlias
	digest := TargetBindingDigest(target, strings.Join(aliases, ","))
	return projectTargetDecision{
		selectedFolder: &firstSelected,
		targetDigest:   digest,
		previewLines:   ProjectApprovalPreviewLines(target, &firstSelected, ""),
		hasFolder:      true,
	}, nil
}

func resolveStationMultiEditTarget(canonical *ToolRequest, target *turn.ExecutionTarget, args *toolFolderArgs, unconfined bool) (projectTargetDecision, error) {
	var firstSelected turn.ResolvedProjectFolder
	hasFirst := false
	seenAliases := make(map[string]bool, len(args.Edits))
	aliases := make([]string, 0, len(args.Edits))
	for i := range args.Edits {
		folderAlias := args.Edits[i].Folder
		if folderAlias == "" {
			folderAlias = args.Folder
		}
		folder, _, err := ResolveStationFolder(canonical, folderAlias, args.Edits[i].Path)
		if err != nil {
			var np *NotPerformedError
			if errors.As(err, &np) && np.Code == ErrorCodeProjectPathOutsideFolders && unconfined && folderAlias == "" {
				continue
			}
			return projectTargetDecision{}, err
		}
		if folder.ReadOnly {
			return projectTargetDecision{}, NotPerformed(ErrorCodeProjectReadOnly, errorf(ResultPolicyDenied, "project folder %q is read-only", folder.Alias))
		}
		if !hasFirst {
			firstSelected = folder
			hasFirst = true
		} else if folder.DeviceID != firstSelected.DeviceID || folder.WorkspaceAlias != firstSelected.WorkspaceAlias {
			return projectTargetDecision{}, NotPerformed(
				ErrorCodeProjectMixedWorkspaces,
				errorf(ResultInvalidArgument, "multi_edit cannot span multiple remote workspaces (%q and %q)", firstSelected.Alias, folder.Alias),
			)
		}
		if !seenAliases[folder.Alias] {
			seenAliases[folder.Alias] = true
			aliases = append(aliases, folder.Alias)
		}
	}
	if !hasFirst {
		digest := TargetBindingDigest(target, "")
		return projectTargetDecision{
			targetDigest: digest,
			previewLines: ProjectApprovalPreviewLines(target, nil, ""),
		}, nil
	}
	slices.Sort(aliases)
	digest := TargetBindingDigest(target, strings.Join(aliases, ","))
	return projectTargetDecision{
		selectedFolder: &firstSelected,
		targetDigest:   digest,
		previewLines:   ProjectApprovalPreviewLines(target, &firstSelected, ""),
		hasFolder:      true,
	}, nil
}

type CheckpointTarget struct {
	ProjectID string
	FolderID  string
	RootPath  string
}

func ResolveCheckpointTargets(req *ToolRequest) []CheckpointTarget {
	if req == nil {
		return nil
	}
	if req.Delegation != nil && strings.TrimSpace(req.Delegation.WorkspaceRoot) != "" {
		pid := ""
		if req.ExecutionTarget != nil {
			pid = strings.TrimSpace(req.ExecutionTarget.ProjectID)
		}
		return []CheckpointTarget{{
			ProjectID: pid,
			FolderID:  "worktree",
			RootPath:  filepath.Clean(strings.TrimSpace(req.Delegation.WorkspaceRoot)),
		}}
	}
	if req.Delegation != nil && strings.TrimSpace(req.Delegation.ConfinedWorkDir) != "" {
		pid := ""
		if req.ExecutionTarget != nil {
			pid = strings.TrimSpace(req.ExecutionTarget.ProjectID)
		}
		return []CheckpointTarget{{
			ProjectID: pid,
			FolderID:  "task-folder",
			RootPath:  filepath.Clean(strings.TrimSpace(req.Delegation.ConfinedWorkDir)),
		}}
	}
	if !req.ExecutionTarget.HasFolders() || req.ExecutionTarget.IsNode() {
		return nil
	}
	args := extractToolFolderArgs(req.Arguments)
	type candidate struct {
		folderAlias string
		rawPath     string
	}
	var candidates []candidate
	switch req.ToolName {
	case "move_file":
		candidates = append(candidates, candidate{folderAlias: args.Folder, rawPath: args.Source})
		if args.Destination != "" {
			candidates = append(candidates, candidate{folderAlias: args.Folder, rawPath: args.Destination})
		}
	case "exec":
		candidates = append(candidates, candidate{folderAlias: args.Folder, rawPath: args.Cwd})
	case "multi_edit":
		if len(args.Edits) > 0 {
			candidates = make([]candidate, 0, len(args.Edits))
			for i := range args.Edits {
				alias := args.Edits[i].Folder
				if alias == "" {
					alias = args.Folder
				}
				candidates = append(candidates, candidate{folderAlias: alias, rawPath: args.Edits[i].Path})
			}
		} else {
			candidates = append(candidates, candidate{folderAlias: args.Folder})
		}
	default:
		rawPath := args.Path
		if rawPath == "" {
			rawPath = args.Source
		}
		if rawPath == "" {
			rawPath = args.Destination
		}
		if rawPath == "" {
			rawPath = args.Cwd
		}
		candidates = append(candidates, candidate{folderAlias: args.Folder, rawPath: rawPath})
	}
	seen := make(map[string]bool, len(candidates))
	out := make([]CheckpointTarget, 0, len(candidates))
	for _, cand := range candidates {
		folder, ok, err := ResolveStationFolder(req, cand.folderAlias, cand.rawPath)
		if err != nil || !ok || folder.Location != turn.ExecutionTargetModeStation || strings.TrimSpace(folder.RootPath) == "" {
			continue
		}
		if seen[folder.ID] {
			continue
		}
		seen[folder.ID] = true
		out = append(out, CheckpointTarget{
			ProjectID: req.ExecutionTarget.ProjectID,
			FolderID:  folder.ID,
			RootPath:  folder.RootPath,
		})
	}
	return out
}
