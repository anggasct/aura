package appchannel

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	workspaceDefaultTreeDepth = 3
	workspaceMaxTreeDepth     = 6
	workspaceMaxTreeEntries   = 500
	workspaceMaxFileBytes     = 256 << 10
	workspaceMaxDiffBytes     = 512 << 10
	workspaceCheckpointLimit  = 50
	workspaceGitTimeout       = 10 * time.Second
)

type WorkspaceCheckpointReader interface {
	Get(ctx context.Context, checkpointID string) (workspace.Checkpoint, bool, error)
	List(ctx context.Context, sessionID string, limit int) ([]workspace.Checkpoint, error)
	Diff(ctx context.Context, checkpointID string) (workspace.CheckpointDiff, error)
}

type RemoteWorkspaceReader interface {
	Tree(ctx context.Context, ownerID, deviceID, workspaceAlias, relPath string, depth int) (json.RawMessage, error)
	File(ctx context.Context, ownerID, deviceID, workspaceAlias, relPath string) (json.RawMessage, error)
	Diff(ctx context.Context, ownerID, deviceID, workspaceAlias string) (json.RawMessage, error)
}

type SecretRedactor interface {
	Redact(text string) string
}

type workspaceTreeEntry struct {
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	Kind       string    `json:"kind"`
	SizeBytes  int64     `json:"size_bytes"`
	ModifiedAt time.Time `json:"modified_at"`
}

type workspaceTreeResponse struct {
	RootLabel string               `json:"root_label"`
	Path      string               `json:"path"`
	Entries   []workspaceTreeEntry `json:"entries"`
	Truncated bool                 `json:"truncated"`
}

type workspaceFileResponse struct {
	Path      string `json:"path"`
	Binary    bool   `json:"binary"`
	SizeBytes int64  `json:"size_bytes"`
	MimeHint  string `json:"mime_hint,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Content   string `json:"content,omitempty"`
}

type workspaceDiffFileStat struct {
	Path      string `json:"path"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

type workspaceDiffResponse struct {
	Source    string                  `json:"source"`
	Diff      string                  `json:"diff"`
	Truncated bool                    `json:"truncated"`
	Files     []workspaceDiffFileStat `json:"files"`
}

type workspaceCheckpointItem struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	TurnSeq      uint64    `json:"turn_seq"`
	ProjectID    string    `json:"project_id,omitempty"`
	FolderID     string    `json:"folder_id,omitempty"`
	FolderAlias  string    `json:"folder_alias,omitempty"`
	Label        string    `json:"label,omitempty"`
	FilesChanged int       `json:"files_changed"`
	DiffStat     string    `json:"diff_stat,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type workspaceCheckpointsResponse struct {
	SessionID   string                    `json:"session_id"`
	Checkpoints []workspaceCheckpointItem `json:"checkpoints"`
}

func requireOwnerWorkspace(w http.ResponseWriter, dev *appdevice.Device) bool {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "owner device is required for workspace inspection")
		return false
	}
	return requireCap(w, dev, appdevice.CapabilityChat)
}

func (h *Handler) redactWorkspaceText(raw string) string {
	if h == nil || h.secretRedactor == nil || raw == "" {
		return raw
	}
	return h.secretRedactor.Redact(raw)
}

func (h *Handler) routeWorkspace(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, rest string) {
	if !requireOwnerWorkspace(w, dev) {
		return
	}
	if r.Method != http.MethodGet {
		writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "workspace endpoints are strictly read-only")
		return
	}
	switch rest {
	case "tree":
		h.handleWorkspaceTree(w, r, dev)
	case "file":
		h.handleWorkspaceFile(w, r, dev)
	case "diff":
		h.handleWorkspaceDiff(w, r, dev)
	case "checkpoints":
		h.handleWorkspaceCheckpoints(w, r, dev)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "workspace endpoint not found")
	}
}

func normalizeWorkspaceRelPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "." {
		return "", nil
	}
	if strings.ContainsRune(trimmed, 0) || strings.ContainsRune(trimmed, '\\') {
		return "", fault.New(ErrorCodeWorkspacePathDenied, "invalid workspace path")
	}
	if strings.HasPrefix(trimmed, "/") {
		return "", fault.New(ErrorCodeWorkspacePathDenied, "absolute workspace paths are forbidden")
	}
	parts := strings.Split(trimmed, "/")
	out := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", fault.New(ErrorCodeWorkspacePathDenied, "path traversal is forbidden")
		}
		out = append(out, seg)
	}
	return strings.Join(out, "/"), nil
}

func isDeniedWorkspacePath(rel string) bool {
	if rel == "" {
		return false
	}
	lowerFull := strings.ToLower(rel)
	if lowerFull == ".git" || strings.HasPrefix(lowerFull, ".git/") || lowerFull == ".git/config" {
		return true
	}
	for _, seg := range strings.Split(lowerFull, "/") {
		if isDeniedWorkspaceSegment(seg) {
			return true
		}
	}
	return false
}

func isDeniedWorkspaceSegment(seg string) bool {
	if seg == ".git" || strings.HasPrefix(seg, ".env") {
		return true
	}
	if seg == "app-identity.key" || seg == "aura.db" || strings.HasPrefix(seg, "aura.db") {
		return true
	}
	if strings.HasSuffix(seg, ".pem") || strings.HasSuffix(seg, ".key") {
		return true
	}
	if seg == "id_rsa" || strings.HasPrefix(seg, "id_rsa") || seg == "id_ed25519" || strings.HasPrefix(seg, "id_ed25519") {
		return true
	}
	return false
}

func ensureNoSymlinkInPath(root *os.Root, rel string) error {
	if rel == "" {
		return nil
	}
	parts := strings.Split(rel, "/")
	cur := ""
	for i, seg := range parts {
		if i == 0 {
			cur = seg
		} else {
			cur += "/" + seg
		}
		info, err := root.Lstat(cur)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return fault.New(ErrorCodeWorkspacePathDenied, "workspace path access denied")
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fault.New(ErrorCodeWorkspacePathDenied, "symlinks are not permitted in workspace inspection")
		}
	}
	return nil
}

type resolvedWorkbenchFolder struct {
	projectID      string
	folderID       string
	alias          string
	location       string
	rootPath       string
	deviceID       string
	workspaceAlias string
}

func (h *Handler) resolveWorkbenchTarget(ctx context.Context, r *http.Request, dev *appdevice.Device) (target resolvedWorkbenchFolder, status int, code ErrorCode, msg string) {
	q := r.URL.Query()
	projectID := strings.TrimSpace(q.Get("project_id"))
	sessionID := strings.TrimSpace(q.Get("session_id"))
	folderAlias := strings.TrimSpace(q.Get("folder"))

	if projectID == "" && sessionID != "" && h.sessions != nil {
		sess, err := h.sessions.Get(ctx, sessionID)
		if err != nil {
			if fault.HasCode(err, turnstore.ErrorCodeSessionNotFound) {
				return resolvedWorkbenchFolder{}, http.StatusNotFound, ErrorCodeNotFound, "session not found"
			}
			return resolvedWorkbenchFolder{}, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to load session"
		}
		if sess.OwnerID != dev.OwnerID {
			return resolvedWorkbenchFolder{}, http.StatusForbidden, ErrorCodeForbidden, "session access denied"
		}
		projectID = strings.TrimSpace(sess.ProjectID)
	}

	if projectID == "" {
		if h.projects == nil && strings.TrimSpace(h.workspaceRoot) != "" {
			clean := filepath.Clean(strings.TrimSpace(h.workspaceRoot))
			return resolvedWorkbenchFolder{
				alias:    filepath.Base(clean),
				location: workspace.FolderLocationStation,
				rootPath: clean,
			}, 0, "", ""
		}
		return resolvedWorkbenchFolder{}, http.StatusConflict, ErrorCode("project_no_workspace"), "no workspace folder is attached to this session or project"
	}

	if h.projects == nil {
		return resolvedWorkbenchFolder{}, http.StatusServiceUnavailable, ErrorCodeUnavailable, "projects store is unavailable"
	}
	proj, err := h.projects.GetProject(ctx, dev.OwnerID, projectID)
	if err != nil {
		if fault.HasCode(err, workspace.ErrorCodeProjectNotFound) {
			return resolvedWorkbenchFolder{}, http.StatusNotFound, ErrorCode(workspace.ErrorCodeProjectNotFound), "project not found"
		}
		return resolvedWorkbenchFolder{}, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to load project"
	}
	if len(proj.Folders) == 0 {
		return resolvedWorkbenchFolder{}, http.StatusConflict, ErrorCode("project_no_workspace"), "project has no attached workspace folders"
	}

	var selected workspace.ProjectFolder
	found := false
	if folderAlias != "" {
		for i := range proj.Folders {
			if proj.Folders[i].Alias == folderAlias || proj.Folders[i].ID == folderAlias {
				selected = proj.Folders[i]
				found = true
				break
			}
		}
		if !found {
			return resolvedWorkbenchFolder{}, http.StatusNotFound, ErrorCode(workspace.ErrorCodeProjectFolderNotFound), "project folder not found"
		}
	} else {
		selected, found = proj.PrimaryFolder()
		if !found {
			return resolvedWorkbenchFolder{}, http.StatusConflict, ErrorCode("project_no_workspace"), "project has no primary folder"
		}
	}

	if selected.Location == workspace.FolderLocationStation {
		if !selected.OwnerApproved {
			return resolvedWorkbenchFolder{}, http.StatusConflict, ErrorCode("project_unapproved"), "station folder requires owner approval"
		}
		validated, vErr := workspace.ValidateStationFolderPath(selected.RootPath, h.projects.StorageDataRoot(), nil)
		if vErr != nil || (selected.RootDigestSHA256 != "" && validated.RootDigestSHA256 != selected.RootDigestSHA256) {
			return resolvedWorkbenchFolder{}, http.StatusConflict, ErrorCode(workspace.ErrorCodeProjectRootUnavailable), "station folder directory is unavailable"
		}
		return resolvedWorkbenchFolder{
			projectID: proj.ID,
			folderID:  selected.ID,
			alias:     selected.Alias,
			location:  workspace.FolderLocationStation,
			rootPath:  validated.CanonicalPath,
		}, 0, "", ""
	}

	return resolvedWorkbenchFolder{
		projectID:      proj.ID,
		folderID:       selected.ID,
		alias:          selected.Alias,
		location:       workspace.FolderLocationNode,
		deviceID:       selected.DeviceID,
		workspaceAlias: selected.WorkspaceAlias,
	}, 0, "", ""
}

func openStationWorkspaceRoot(wsRoot, labelFallback string) (*os.Root, string, error) {
	trimmed := strings.TrimSpace(wsRoot)
	if trimmed == "" {
		return nil, "", fault.New(ErrorCodeUnavailable, "workspace root is not configured")
	}
	root, err := os.OpenRoot(trimmed)
	if err != nil {
		return nil, "", fault.New(ErrorCodeUnavailable, "workspace root is unavailable")
	}
	label := strings.TrimSpace(labelFallback)
	if label == "" {
		label = filepath.Base(filepath.Clean(trimmed))
	}
	return root, label, nil
}

func loadIgnoreForDir(root *os.Root, dirRel string, stack *workspace.IgnoreStack) *workspace.IgnoreStack {
	for _, ignoreFile := range []string{".gitignore", ".auraignore"} {
		target := ignoreFile
		if dirRel != "" {
			target = dirRel + "/" + ignoreFile
		}
		info, err := root.Lstat(target)
		if err != nil || info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			continue
		}
		f, err := root.Open(target)
		if err != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(f, workspace.IgnoreMaxBytes))
		_ = f.Close()
		if readErr == nil && len(data) > 0 {
			stack = stack.Push(dirRel, data)
		}
	}
	return stack
}

func (h *Handler) handleWorkspaceTree(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	depth := workspaceDefaultTreeDepth
	if rawDepth := strings.TrimSpace(r.URL.Query().Get("depth")); rawDepth != "" {
		parsed, err := strconv.Atoi(rawDepth)
		if err != nil || parsed < 1 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "depth must be a positive integer")
			return
		}
		if parsed > workspaceMaxTreeDepth {
			parsed = workspaceMaxTreeDepth
		}
		depth = parsed
	}

	relPath, err := normalizeWorkspaceRelPath(r.URL.Query().Get("path"))
	if err != nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "workspace path is denied")
		return
	}
	if isDeniedWorkspacePath(relPath) {
		writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "workspace path is denied")
		return
	}

	target, status, code, msg := h.resolveWorkbenchTarget(r.Context(), r, dev)
	if status != 0 {
		writeAppError(w, status, code, msg)
		return
	}
	if target.location == workspace.FolderLocationNode {
		if h.remoteWorkspace == nil {
			writeAppError(w, http.StatusConflict, ErrorCode("remote_node_offline"), "remote node workspace reader is unavailable")
			return
		}
		raw, rErr := h.remoteWorkspace.Tree(r.Context(), dev.OwnerID, target.deviceID, target.workspaceAlias, relPath, depth)
		if rErr != nil {
			writeNodeServiceError(w, rErr)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return
	}

	root, rootLabel, err := openStationWorkspaceRoot(target.rootPath, target.alias)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	defer func() { _ = root.Close() }()

	if relPath != "" {
		if err := ensureNoSymlinkInPath(root, relPath); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "workspace directory not found")
				return
			}
			writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "workspace path is denied")
			return
		}
		info, statErr := root.Stat(relPath)
		if statErr != nil {
			if errors.Is(statErr, fs.ErrNotExist) {
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "workspace directory not found")
				return
			}
			writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "workspace path is denied")
			return
		}
		if !info.IsDir() {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "path must refer to a directory")
			return
		}
	}

	entries := make([]workspaceTreeEntry, 0, 64)
	truncated := false
	baseIgnore := loadIgnoreForDir(root, "", workspace.NewIgnoreStack())

	var walk func(dirRel string, currentDepth int, ignore *workspace.IgnoreStack)
	walk = func(dirRel string, currentDepth int, ignore *workspace.IgnoreStack) {
		if truncated || currentDepth > depth {
			return
		}
		if dirRel != "" {
			ignore = loadIgnoreForDir(root, dirRel, ignore)
		}
		openTarget := dirRel
		if openTarget == "" {
			openTarget = "."
		}
		dirFile, openErr := root.Open(openTarget)
		if openErr != nil {
			return
		}
		dirEntries, readErr := dirFile.ReadDir(-1)
		_ = dirFile.Close()
		if readErr != nil {
			return
		}
		slices.SortFunc(dirEntries, func(a, b fs.DirEntry) int {
			aDir, bDir := a.IsDir(), b.IsDir()
			if aDir != bDir {
				if aDir {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Name(), b.Name())
		})
		for _, de := range dirEntries {
			name := de.Name()
			if de.Type()&fs.ModeSymlink != 0 {
				continue
			}
			childRel := name
			if dirRel != "" {
				childRel = dirRel + "/" + name
			}
			if isDeniedWorkspacePath(childRel) {
				continue
			}
			isDir := de.IsDir()
			if ignore.IsIgnored(childRel, isDir) {
				continue
			}
			if len(entries) >= workspaceMaxTreeEntries {
				truncated = true
				return
			}
			info, infoErr := de.Info()
			if infoErr != nil || info.Mode()&fs.ModeSymlink != 0 {
				continue
			}
			kind := "file"
			size := info.Size()
			if isDir {
				kind = "dir"
				size = 0
			}
			entries = append(entries, workspaceTreeEntry{
				Name:       name,
				Path:       childRel,
				Kind:       kind,
				SizeBytes:  size,
				ModifiedAt: info.ModTime().UTC(),
			})
			if isDir && currentDepth < depth {
				walk(childRel, currentDepth+1, ignore)
				if truncated {
					return
				}
			}
		}
	}

	walk(relPath, 1, baseIgnore)

	writeJSON(w, http.StatusOK, workspaceTreeResponse{
		RootLabel: rootLabel,
		Path:      relPath,
		Entries:   entries,
		Truncated: truncated,
	})
}

func isBinaryContent(data []byte, truncated bool) (binary bool, valid []byte) {
	if bytes.IndexByte(data, 0) >= 0 {
		return true, nil
	}
	trimmed := data
	if truncated {
		for range 3 {
			if len(trimmed) == 0 || utf8.Valid(trimmed) {
				break
			}
			trimmed = trimmed[:len(trimmed)-1]
		}
	}
	if !utf8.Valid(trimmed) {
		return true, nil
	}
	return false, trimmed
}

func (h *Handler) handleWorkspaceFile(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	rawPath := r.URL.Query().Get("path")
	if strings.TrimSpace(rawPath) == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "path query parameter is required")
		return
	}
	relPath, err := normalizeWorkspaceRelPath(rawPath)
	if err != nil || relPath == "" {
		writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "workspace path is denied")
		return
	}
	if isDeniedWorkspacePath(relPath) {
		writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "workspace path is denied")
		return
	}

	target, status, code, msg := h.resolveWorkbenchTarget(r.Context(), r, dev)
	if status != 0 {
		writeAppError(w, status, code, msg)
		return
	}
	if target.location == workspace.FolderLocationNode {
		if h.remoteWorkspace == nil {
			writeAppError(w, http.StatusConflict, ErrorCode("remote_node_offline"), "remote node workspace reader is unavailable")
			return
		}
		raw, rErr := h.remoteWorkspace.File(r.Context(), dev.OwnerID, target.deviceID, target.workspaceAlias, relPath)
		if rErr != nil {
			writeNodeServiceError(w, rErr)
			return
		}
		var resp workspaceFileResponse
		if uErr := json.Unmarshal(raw, &resp); uErr != nil {
			writeAppError(w, http.StatusBadGateway, ErrorCodeUnavailable, "invalid remote workspace file response")
			return
		}
		resp.Content = h.redactWorkspaceText(resp.Content)
		writeJSON(w, http.StatusOK, resp)
		return
	}

	root, _, err := openStationWorkspaceRoot(target.rootPath, target.alias)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	defer func() { _ = root.Close() }()

	if err := ensureNoSymlinkInPath(root, relPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "workspace file not found")
			return
		}
		writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "workspace path is denied")
		return
	}

	preInfo, err := root.Lstat(relPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "workspace file not found")
			return
		}
		writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "workspace path is denied")
		return
	}
	if preInfo.IsDir() {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "path refers to a directory")
		return
	}
	if !preInfo.Mode().IsRegular() {
		writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "special files are not permitted in workspace inspection")
		return
	}

	f, err := root.Open(relPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "workspace file not found")
			return
		}
		writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "workspace path is denied")
		return
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "workspace file stat failed")
		return
	}
	if info.IsDir() {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "path refers to a directory")
		return
	}
	if !info.Mode().IsRegular() {
		writeAppError(w, http.StatusForbidden, ErrorCodeWorkspacePathDenied, "special files are not permitted in workspace inspection")
		return
	}

	raw, err := io.ReadAll(io.LimitReader(f, workspaceMaxFileBytes+1))
	if err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to read workspace file")
		return
	}
	truncated := len(raw) > workspaceMaxFileBytes
	if truncated {
		raw = raw[:workspaceMaxFileBytes]
	}

	binaryFile, validUTF8 := isBinaryContent(raw, truncated)
	if binaryFile {
		mimeHint := mime.TypeByExtension(strings.ToLower(path.Ext(relPath)))
		if mimeHint == "" {
			mimeHint = http.DetectContentType(raw)
		}
		writeJSON(w, http.StatusOK, workspaceFileResponse{
			Path:      relPath,
			Binary:    true,
			SizeBytes: info.Size(),
			MimeHint:  mimeHint,
		})
		return
	}

	content := h.redactWorkspaceText(string(validUTF8))
	writeJSON(w, http.StatusOK, workspaceFileResponse{
		Path:      relPath,
		Binary:    false,
		SizeBytes: info.Size(),
		Truncated: truncated,
		Content:   content,
	})
}

func isValidGitRefName(ref string) bool {
	if ref == "" || len(ref) > 128 || strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") {
		return false
	}
	for i := range len(ref) {
		c := ref[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '/' || c == '_' || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func trimPartialUTF8(data []byte) []byte {
	trimmed := data
	for range 3 {
		if len(trimmed) == 0 || utf8.Valid(trimmed) {
			break
		}
		trimmed = trimmed[:len(trimmed)-1]
	}
	return trimmed
}

func runBoundedGitOutput(ctx context.Context, dir string, args ...string) (out []byte, truncated bool, err error) {
	runCtx, cancel := context.WithTimeout(ctx, workspaceGitTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "diff.external=")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1")
	cmd.Stderr = io.Discard
	cmd.Args = append(cmd.Args, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(stdout, workspaceMaxDiffBytes+1))
	if len(raw) > workspaceMaxDiffBytes {
		raw = trimPartialUTF8(raw[:workspaceMaxDiffBytes])
		cancel()
		_ = stdout.Close()
		_ = cmd.Wait()
		return raw, true, nil
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, false, readErr
	}
	if waitErr != nil {
		return nil, false, waitErr
	}
	return raw, false, nil
}

func parseDiffHeaderPaths(headerLine string) (pathA, pathB string) {
	rest := strings.TrimPrefix(headerLine, "diff --git ")
	fields := strings.Fields(rest)
	if len(fields) < 2 {
		return "", ""
	}
	unquote := func(raw, prefix string) string {
		trimmed := strings.Trim(raw, "\"")
		return strings.TrimPrefix(trimmed, prefix)
	}
	return unquote(fields[0], "a/"), unquote(fields[len(fields)-1], "b/")
}

func filterDeniedUnifiedDiff(diffText string) string {
	if diffText == "" {
		return ""
	}
	lines := strings.Split(diffText, "\n")
	var out []string
	skip := false
	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			pathA, pathB := parseDiffHeaderPaths(line)
			skip = isDeniedWorkspacePath(pathA) || isDeniedWorkspacePath(pathB)
		}
		if !skip {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func filterDeniedDiffStat(stat string) string {
	if stat == "" {
		return ""
	}
	lines := strings.Split(stat, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		candidate := strings.TrimSpace(line)
		if idx := strings.Index(candidate, "|"); idx > 0 {
			p := strings.TrimSpace(candidate[:idx])
			if isDeniedWorkspacePath(p) {
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func parseUnifiedDiffStats(diffText string) []workspaceDiffFileStat {
	stats := make([]workspaceDiffFileStat, 0)
	var current *workspaceDiffFileStat
	for _, line := range strings.Split(diffText, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			fields := strings.Fields(line)
			filePath := ""
			if len(fields) >= 4 {
				filePath = strings.TrimPrefix(fields[3], "b/")
			}
			stats = append(stats, workspaceDiffFileStat{Path: filePath})
			current = &stats[len(stats)-1]
			continue
		}
		if current == nil {
			continue
		}
		if strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "--- ") {
			continue
		}
		if strings.HasPrefix(line, "+") {
			current.Additions++
		} else if strings.HasPrefix(line, "-") {
			current.Deletions++
		}
	}
	return stats
}

func (h *Handler) handleWorkspaceDiff(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	checkpointID := strings.TrimSpace(r.URL.Query().Get("checkpoint_id"))
	worktree := strings.TrimSpace(r.URL.Query().Get("worktree"))

	if checkpointID != "" {
		if h.workspaceCheckpoints == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "workspace checkpoints are unavailable")
			return
		}
		chk, found, err := h.workspaceCheckpoints.Get(r.Context(), checkpointID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		if !found {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "checkpoint not found")
			return
		}
		reqSessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
		if reqSessionID != "" && reqSessionID != chk.SessionID {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "checkpoint not found")
			return
		}
		if h.sessions != nil {
			if strings.TrimSpace(chk.SessionID) == "" {
				writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "session access denied")
				return
			}
			sess, sErr := h.sessions.Get(r.Context(), chk.SessionID)
			if sErr != nil {
				if fault.HasCode(sErr, turnstore.ErrorCodeSessionNotFound) {
					writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "checkpoint not found")
					return
				}
				writeFaultError(w, sErr)
				return
			}
			if sess.OwnerID != dev.OwnerID {
				writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "session access denied")
				return
			}
		}
		reqProjectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
		reqFolder := strings.TrimSpace(r.URL.Query().Get("folder"))
		if h.projects != nil {
			if chk.ProjectID != "" {
				if reqProjectID != "" && reqProjectID != chk.ProjectID {
					writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "checkpoint not found")
					return
				}
				proj, pErr := h.projects.GetProject(r.Context(), dev.OwnerID, chk.ProjectID)
				if pErr != nil {
					if fault.HasCode(pErr, workspace.ErrorCodeProjectNotFound) {
						writeAppError(w, http.StatusNotFound, ErrorCode(workspace.ErrorCodeProjectNotFound), "project not found")
						return
					}
					writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to load project")
					return
				}
				if chk.FolderID != "" && chk.FolderID != "worktree" {
					var matched workspace.ProjectFolder
					folderFound := false
					for i := range proj.Folders {
						if proj.Folders[i].ID == chk.FolderID {
							matched = proj.Folders[i]
							folderFound = true
							break
						}
					}
					if !folderFound {
						writeAppError(w, http.StatusNotFound, ErrorCode(workspace.ErrorCodeProjectFolderNotFound), "project folder not found")
						return
					}
					if reqFolder != "" && matched.Alias != reqFolder && matched.ID != reqFolder {
						writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "checkpoint not found")
						return
					}
					if matched.Location == workspace.FolderLocationStation && !matched.OwnerApproved {
						writeAppError(w, http.StatusConflict, ErrorCode("project_unapproved"), "station folder requires owner approval")
						return
					}
				} else if reqFolder != "" {
					writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "checkpoint not found")
					return
				}
			} else if reqProjectID != "" || reqFolder != "" {
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "checkpoint not found")
				return
			}
		}
		diff, err := h.workspaceCheckpoints.Diff(r.Context(), checkpointID)
		if err != nil {
			if fault.HasCode(err, workspace.ErrorCodeCheckpointNotFound) {
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "checkpoint not found")
				return
			}
			writeFaultError(w, err)
			return
		}
		text := filterDeniedDiffStat(diff.DiffStat)
		truncated := false
		if len(text) > workspaceMaxDiffBytes {
			text = string(trimPartialUTF8([]byte(text[:workspaceMaxDiffBytes])))
			truncated = true
		}
		files := make([]workspaceDiffFileStat, 0, len(diff.Added)+len(diff.Modified)+len(diff.Deleted))
		for _, p := range diff.Added {
			if !isDeniedWorkspacePath(p) {
				files = append(files, workspaceDiffFileStat{Path: p, Additions: 1})
			}
		}
		for _, p := range diff.Modified {
			if !isDeniedWorkspacePath(p) {
				files = append(files, workspaceDiffFileStat{Path: p, Additions: 1, Deletions: 1})
			}
		}
		for _, p := range diff.Deleted {
			if !isDeniedWorkspacePath(p) {
				files = append(files, workspaceDiffFileStat{Path: p, Deletions: 1})
			}
		}
		writeJSON(w, http.StatusOK, workspaceDiffResponse{
			Source:    "checkpoint:" + checkpointID,
			Diff:      h.redactWorkspaceText(text),
			Truncated: truncated,
			Files:     files,
		})
		return
	}

	target, status, code, msg := h.resolveWorkbenchTarget(r.Context(), r, dev)
	if status != 0 {
		writeAppError(w, status, code, msg)
		return
	}
	if target.location == workspace.FolderLocationNode {
		if h.remoteWorkspace == nil {
			writeAppError(w, http.StatusConflict, ErrorCode("remote_node_offline"), "remote node workspace reader is unavailable")
			return
		}
		raw, rErr := h.remoteWorkspace.Diff(r.Context(), dev.OwnerID, target.deviceID, target.workspaceAlias)
		if rErr != nil {
			writeNodeServiceError(w, rErr)
			return
		}
		var resp workspaceDiffResponse
		if uErr := json.Unmarshal(raw, &resp); uErr != nil {
			writeAppError(w, http.StatusBadGateway, ErrorCodeUnavailable, "invalid remote workspace diff response")
			return
		}
		resp.Diff = h.redactWorkspaceText(filterDeniedUnifiedDiff(resp.Diff))
		if len(resp.Files) == 0 && resp.Diff != "" {
			resp.Files = parseUnifiedDiffStats(resp.Diff)
		} else if len(resp.Files) > 0 {
			filteredFiles := make([]workspaceDiffFileStat, 0, len(resp.Files))
			for _, f := range resp.Files {
				if !isDeniedWorkspacePath(f.Path) {
					filteredFiles = append(filteredFiles, f)
				}
			}
			resp.Files = filteredFiles
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	wsRoot := target.rootPath

	if worktree != "" {
		if !isValidGitRefName(worktree) {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid worktree branch name")
			return
		}
		if _, _, err := runBoundedGitOutput(r.Context(), wsRoot, "rev-parse", "--verify", "--quiet", worktree); err != nil {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "worktree branch not found")
			return
		}
		raw, truncated, err := runBoundedGitOutput(r.Context(), wsRoot, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "HEAD..."+worktree, "--")
		if err != nil {
			writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to compute worktree diff")
			return
		}
		filtered := filterDeniedUnifiedDiff(string(raw))
		redacted := h.redactWorkspaceText(filtered)
		writeJSON(w, http.StatusOK, workspaceDiffResponse{
			Source:    "worktree:" + worktree,
			Diff:      redacted,
			Truncated: truncated,
			Files:     parseUnifiedDiffStats(redacted),
		})
		return
	}

	raw, truncated, err := runBoundedGitOutput(r.Context(), wsRoot, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "HEAD", "--")
	if err != nil {
		raw, truncated, err = runBoundedGitOutput(r.Context(), wsRoot, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--")
		if err != nil {
			writeJSON(w, http.StatusOK, workspaceDiffResponse{
				Source: "working_tree",
				Diff:   "",
				Files:  []workspaceDiffFileStat{},
			})
			return
		}
	}
	filtered := filterDeniedUnifiedDiff(string(raw))
	redacted := h.redactWorkspaceText(filtered)
	writeJSON(w, http.StatusOK, workspaceDiffResponse{
		Source:    "working_tree",
		Diff:      redacted,
		Truncated: truncated,
		Files:     parseUnifiedDiffStats(redacted),
	})
}

func (h *Handler) handleWorkspaceCheckpoints(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if sessionID == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "session_id query parameter is required")
		return
	}
	if h.workspaceCheckpoints == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "workspace checkpoints are unavailable")
		return
	}
	var sessProjectID string
	if h.sessions != nil {
		sess, err := h.sessions.Get(r.Context(), sessionID)
		if err != nil {
			if fault.HasCode(err, turnstore.ErrorCodeSessionNotFound) {
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "session not found")
				return
			}
			writeFaultError(w, err)
			return
		}
		if sess.OwnerID != dev.OwnerID {
			writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "session access denied")
			return
		}
		sessProjectID = strings.TrimSpace(sess.ProjectID)
	}
	projectIDParam := strings.TrimSpace(r.URL.Query().Get("project_id"))
	folderParam := strings.TrimSpace(r.URL.Query().Get("folder"))
	effectiveProjectID := cmp.Or(projectIDParam, sessProjectID)

	filterProjectID := ""
	filterFolderID := ""
	folderAliasByID := make(map[string]string)

	switch {
	case folderParam != "":
		target, status, code, msg := h.resolveWorkbenchTarget(r.Context(), r, dev)
		if status != 0 {
			writeAppError(w, status, code, msg)
			return
		}
		filterProjectID = target.projectID
		filterFolderID = target.folderID
		if target.folderID != "" && target.alias != "" {
			folderAliasByID[target.folderID] = target.alias
		}
	case effectiveProjectID != "":
		if h.projects == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "projects store is unavailable")
			return
		}
		proj, pErr := h.projects.GetProject(r.Context(), dev.OwnerID, effectiveProjectID)
		if pErr != nil {
			if fault.HasCode(pErr, workspace.ErrorCodeProjectNotFound) {
				writeAppError(w, http.StatusNotFound, ErrorCode(workspace.ErrorCodeProjectNotFound), "project not found")
				return
			}
			writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to load project")
			return
		}
		if len(proj.Folders) == 0 {
			writeAppError(w, http.StatusConflict, ErrorCode("project_no_workspace"), "project has no attached workspace folders")
			return
		}
		filterProjectID = proj.ID
		for i := range proj.Folders {
			folderAliasByID[proj.Folders[i].ID] = proj.Folders[i].Alias
		}
	case h.projects != nil && h.sessions != nil:
		writeAppError(w, http.StatusConflict, ErrorCode("project_no_workspace"), "no workspace folder is attached to this session or project")
		return
	}
	list, err := h.workspaceCheckpoints.List(r.Context(), sessionID, workspaceCheckpointLimit)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	items := make([]workspaceCheckpointItem, 0, len(list))
	for i := range list {
		c := &list[i]
		if filterProjectID != "" && c.ProjectID != filterProjectID {
			continue
		}
		if filterFolderID != "" && c.FolderID != "" && c.FolderID != filterFolderID {
			continue
		}
		items = append(items, workspaceCheckpointItem{
			ID:           c.ID,
			Kind:         string(c.Kind),
			TurnSeq:      c.EventSequence,
			ProjectID:    c.ProjectID,
			FolderID:     c.FolderID,
			FolderAlias:  folderAliasByID[c.FolderID],
			Label:        c.Label,
			FilesChanged: c.FileCount,
			CreatedAt:    c.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, workspaceCheckpointsResponse{
		SessionID:   sessionID,
		Checkpoints: items,
	})
}
