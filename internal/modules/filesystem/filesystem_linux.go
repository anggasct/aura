//go:build linux

package filesystem

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/workspace"
	"golang.org/x/sys/unix"
)

type fileArguments struct {
	Folder    string `json:"folder,omitempty"`
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	MaxBytes  int64  `json:"max_bytes"`
	Content   string `json:"content"`
	Overwrite bool   `json:"overwrite"`
	Append    bool   `json:"append"`
}

type editArguments struct {
	Folder      string `json:"folder,omitempty"`
	Path        string `json:"path"`
	Target      string `json:"target"`
	Replacement string `json:"replacement"`
	StartLine   int    `json:"start_line"`
	EndLine     int    `json:"end_line"`
	ReplaceAll  bool   `json:"replace_all"`
}

type dirArguments struct {
	Folder    string `json:"folder,omitempty"`
	Path      string `json:"path"`
	Recursive bool   `json:"recursive"`
}

var (
	sysClose = unix.Close
	sysFsync = unix.Fsync
)

func resolveRequestWorkspace(ctx context.Context, base *Options, request *toolbroker.ToolRequest, folderAlias, rawPath string, mutating bool) (resolvedOpts *Options, resolvedPath string, useUnconfined bool, err error) {
	if base == nil {
		return nil, "", false, errors.New("filesystem: options must not be nil")
	}
	unconfined := allowUnconfined(ctx, base.Unconfined, request)
	if request != nil && request.Delegation != nil {
		if delegated := strings.TrimSpace(request.Delegation.WorkspaceRoot); delegated != "" && filepath.IsAbs(delegated) {
			copied := *base
			copied.Workspace = filepath.Clean(delegated)
			rel, rErr := toolbroker.RelativePathInFolder(copied.Workspace, rawPath)
			if rErr != nil {
				return nil, "", false, rErr
			}
			return &copied, rel, false, nil
		}
		if confined := strings.TrimSpace(request.Delegation.ConfinedWorkDir); confined != "" && filepath.IsAbs(confined) {
			folder, _, fErr := toolbroker.ResolveStationFolder(request, folderAlias, rawPath)
			if fErr != nil {
				return nil, "", false, fErr
			}
			rel, rErr := toolbroker.RelativePathInFolder(folder.RootPath, rawPath)
			if rErr != nil {
				return nil, "", false, rErr
			}
			copied := *base
			copied.Workspace = folder.RootPath
			return &copied, rel, false, nil
		}
	}
	if request != nil && request.ExecutionTarget != nil {
		if request.ExecutionTarget.HasProject() && !request.ExecutionTarget.HasFolders() {
			return nil, "", false, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "project has no attached workspace folders"))
		}
		if request.ExecutionTarget.HasFolders() {
			folder, _, fErr := toolbroker.ResolveStationFolder(request, folderAlias, rawPath)
			if fErr != nil {
				var np *toolbroker.NotPerformedError
				if errors.As(fErr, &np) && np.Code == toolbroker.ErrorCodeProjectPathOutsideFolders && unconfined && strings.TrimSpace(folderAlias) == "" && filepath.IsAbs(strings.TrimSpace(rawPath)) {
					return base, rawPath, true, nil
				}
				return nil, "", false, fErr
			}
			if mutating && folder.ReadOnly {
				return nil, "", false, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectReadOnly, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "project folder %q is read-only", folder.Alias))
			}
			rel, rErr := toolbroker.RelativePathInFolder(folder.RootPath, rawPath)
			if rErr != nil {
				return nil, "", false, rErr
			}
			copied := *base
			copied.Workspace = folder.RootPath
			return &copied, rel, false, nil
		}
	}
	if strings.TrimSpace(base.Workspace) != "" {
		if unconfined {
			return base, rawPath, true, nil
		}
		return base, rawPath, false, nil
	}
	if unconfined {
		if !filepath.IsAbs(strings.TrimSpace(rawPath)) {
			return nil, "", false, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "relative paths require a project with an attached folder"))
		}
		return base, rawPath, true, nil
	}
	return nil, "", false, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "workspace tools require a project with an attached folder"))
}

func effectiveOptions(base *Options, request *toolbroker.ToolRequest) *Options {
	if base == nil || request == nil || request.Delegation == nil {
		return base
	}
	delegated := strings.TrimSpace(request.Delegation.WorkspaceRoot)
	if delegated == "" {
		delegated = strings.TrimSpace(request.Delegation.ConfinedWorkDir)
	}
	if delegated == "" || !filepath.IsAbs(delegated) {
		return base
	}
	copied := *base
	copied.Workspace = filepath.Clean(delegated)
	return &copied
}

// Supported reports whether this platform has the race-safe path resolution the file tools need.
const Supported = true

func NewAdapters(options *Options) (map[string]toolbroker.Adapter, error) {
	if options == nil {
		return nil, errors.New("filesystem: options must not be nil")
	}
	opts := *options
	if err := validateOptions(&opts); err != nil {
		return nil, err
	}
	return map[string]toolbroker.Adapter{
		"read_file@v1": func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
			return readFile(ctx, request, effectiveOptions(&opts, request), constraints)
		},
		"write_file@v1": func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
			return writeFile(ctx, request, effectiveOptions(&opts, request), constraints)
		},
		"edit_file@v1": func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
			return editFile(ctx, request, effectiveOptions(&opts, request), constraints)
		},
		"multi_edit@v1": func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
			return multiEdit(ctx, request, effectiveOptions(&opts, request), constraints)
		},
		"delete_file@v1": func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
			return deleteFile(ctx, request, effectiveOptions(&opts, request), constraints)
		},
		"move_file@v1": func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
			return moveFile(ctx, request, effectiveOptions(&opts, request), constraints)
		},
		"list_dir@v1": func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
			return listDir(ctx, request, effectiveOptions(&opts, request), constraints)
		},
		"grep_search@v1": func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
			return grepSearch(ctx, request, effectiveOptions(&opts, request), constraints)
		},
		"find_files@v1": func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
			return findFiles(ctx, request, effectiveOptions(&opts, request), constraints)
		},
		"inspect_image@v1": func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
			return inspectImage(ctx, request, effectiveOptions(&opts, request), constraints)
		},
	}, nil
}

func readFile(ctx context.Context, request *toolbroker.ToolRequest, options *Options, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var args fileArguments
	if err := decodeArguments(request, &args); err != nil {
		return toolbroker.ToolResult{}, err
	}
	resolvedOpts, resolvedPath, useUnconfined, err := resolveRequestWorkspace(ctx, options, request, args.Folder, args.Path, false)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	options = resolvedOpts
	args.Path = resolvedPath
	if useUnconfined {
		return readFileUnconfined(ctx, &args, options)
	}
	if err := validateRelativePath(args.Path); err != nil {
		return toolbroker.ToolResult{}, err
	}
	limit := options.MaxFileBytes
	if args.MaxBytes > 0 && args.MaxBytes < limit {
		limit = args.MaxBytes
	}
	file, err := workspace.OpenRead(options.Workspace, args.Path)
	if err != nil {
		return toolbroker.ToolResult{}, pathError("read", args.Path, err)
	}
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if statErr := unix.Fstat(int(file.Fd()), &st); statErr != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: stat file: %w", statErr)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "only regular files may be read")
	}

	hasher := sha256.New()
	var out fileResult
	if args.StartLine > 0 || args.EndLine > 0 {
		if st.Size > options.MaxFileBytes {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "file exceeds configured limit for line-range read")
		}
		data, err := readBoundedWithHash(ctx, file, hasher, options.MaxFileBytes)
		if err != nil {
			return toolbroker.ToolResult{}, err
		}
		if bytes.IndexByte(data, 0) >= 0 {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "binary files do not support line-range reads")
		}
		out = sliceLineRange(data, args.StartLine, args.EndLine, limit)
	} else {
		data, err := io.ReadAll(io.LimitReader(io.TeeReader(file, hasher), limit+1))
		if err != nil {
			return toolbroker.ToolResult{}, fmt.Errorf("filesystem: read file: %w", err)
		}
		truncated := int64(len(data)) > limit
		if truncated {
			data = data[:limit]
			if options.TaintTracker != nil {
				if _, err := io.Copy(hasher, file); err != nil {
					return toolbroker.ToolResult{}, fmt.Errorf("filesystem: hash file: %w", err)
				}
			}
		}
		out = fileResult{Content: string(data), Truncated: truncated}
	}

	res, err := encodeResult(out)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	if options.TaintTracker != nil {
		applyReadFileTaint(ctx, options.TaintTracker, args.Path, hex.EncodeToString(hasher.Sum(nil)), &st, &res)
	}
	return res, nil
}

func readBoundedWithHash(ctx context.Context, file *os.File, hasher io.Writer, maxBytes int64) ([]byte, error) {
	var buf bytes.Buffer
	chunk := make([]byte, 32*1024)
	var total int64
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		n, err := file.Read(chunk)
		if n > 0 {
			total += int64(n)
			if total > maxBytes {
				return nil, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "file exceeds configured limit")
			}
			_, _ = hasher.Write(chunk[:n])
			_, _ = buf.Write(chunk[:n])
		}
		if errors.Is(err, io.EOF) {
			return buf.Bytes(), nil
		}
		if err != nil {
			return nil, fmt.Errorf("filesystem: read file: %w", err)
		}
	}
}

const postWriteTaintTimeout = 5 * time.Second

func intPtr(v int) *int {
	return &v
}

func sliceLineRange(data []byte, startLine, endLine int, limit int64) fileResult {
	if startLine <= 0 {
		startLine = 1
	}
	lines := splitLinesPreserve(data)
	totalLines := len(lines)
	if totalLines == 0 || startLine > totalLines {
		return fileResult{
			Content:    "",
			Truncated:  false,
			StartLine:  intPtr(startLine),
			EndLine:    intPtr(0),
			TotalLines: intPtr(totalLines),
		}
	}
	if endLine <= 0 || endLine > totalLines {
		endLine = totalLines
	}
	var b strings.Builder
	actualEnd := startLine - 1
	truncated := false
	for i := startLine - 1; i < endLine; i++ {
		line := lines[i]
		remaining := limit - int64(b.Len())
		if remaining <= 0 {
			truncated = true
			break
		}
		if int64(len(line)) > remaining {
			trimmed := trimUTF8Bytes(line, int(remaining))
			if len(trimmed) > 0 {
				b.Write(trimmed)
				actualEnd = i + 1
			}
			truncated = true
			break
		}
		b.Write(line)
		actualEnd = i + 1
	}
	if actualEnd < startLine {
		actualEnd = 0
	}
	return fileResult{
		Content:    b.String(),
		Truncated:  truncated,
		StartLine:  intPtr(startLine),
		EndLine:    intPtr(actualEnd),
		TotalLines: intPtr(totalLines),
	}
}

func splitLinesPreserve(data []byte) [][]byte {
	if len(data) == 0 {
		return nil
	}
	var lines [][]byte
	start := 0
	for i, ch := range data {
		if ch == '\n' {
			lines = append(lines, data[start:i+1])
			start = i + 1
		}
	}
	if start < len(data) {
		lines = append(lines, data[start:])
	}
	return lines
}

func trimUTF8Bytes(data []byte, maxBytes int) []byte {
	if maxBytes <= 0 {
		return nil
	}
	if len(data) <= maxBytes {
		return data
	}
	cut := maxBytes
	start := cut
	for start > 0 && cut-start < utf8.UTFMax && !utf8.RuneStart(data[start]) {
		start--
	}
	if start < cut && !utf8.FullRune(data[start:cut]) {
		return data[:start]
	}
	return data[:cut]
}

func applyReadFileTaint(ctx context.Context, tracker *workspace.Tracker, relPath, sha256Hex string, st *unix.Stat_t, res *toolbroker.ToolResult) {
	dev, ino := statDevIno(st)
	matched, checkErr := tracker.CheckReadFile(ctx, relPath, sha256Hex, dev, ino)
	if checkErr != nil || matched {
		res.WorkspaceTainted = true
		res.Untrusted = true
	}
}

func statDevIno(st *unix.Stat_t) (dev, ino int64) {
	dev = int64(math.MaxInt64)
	if st.Dev <= math.MaxInt64 {
		dev = int64(st.Dev)
	}
	ino = int64(math.MaxInt64)
	if st.Ino <= math.MaxInt64 {
		ino = int64(st.Ino)
	}
	return dev, ino
}

func preModifyTaintState(ctx context.Context, tracker *workspace.Tracker, turnTainted bool) (needHash, failClosedTainted bool) {
	if tracker == nil || turnTainted {
		return false, false
	}
	has, err := tracker.HasRecords(ctx)
	if err != nil {
		return false, true
	}
	return has, false
}

func writeFile(ctx context.Context, request *toolbroker.ToolRequest, options *Options, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var args fileArguments
	if err := decodeArguments(request, &args); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	resolvedOpts, resolvedPath, useUnconfined, err := resolveRequestWorkspace(ctx, options, request, args.Folder, args.Path, true)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	options = resolvedOpts
	args.Path = resolvedPath
	if useUnconfined {
		return writeFileUnconfined(ctx, request, &args, options)
	}
	if err := validateRelativePath(args.Path); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodePathOutsideWorkspace, err)
	}
	if err := rejectTrailingSlashOrEmptyBase(args.Path); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, err)
	}
	if int64(len(args.Content)) > options.MaxFileBytes {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileTooLarge, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "file content (%d bytes) exceeds configured limit (%d bytes)", len(args.Content), options.MaxFileBytes))
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed("deadline_exceeded", err)
	}
	root, err := workspace.OpenRoot(options.Workspace)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeWorkspaceUnavailable, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "workspace is unavailable: %v", err))
	}
	defer func() { _ = unix.Close(root) }()
	parentPath, base := splitParent(args.Path)
	parent, createdAny, err := ensureParentDir(root, parentPath)
	if err != nil {
		code, classified := classifyPathFailure("write", args.Path, err)
		if !createdAny {
			return toolbroker.ToolResult{}, notPerformed(code, classified)
		}
		return toolbroker.ToolResult{}, classified
	}
	defer func() { _ = unix.Close(parent) }()

	maybeNotPerformed := func(code ErrorCode, err error) error {
		if !createdAny {
			return notPerformed(code, err)
		}
		return err
	}

	targetTainted := false
	switch {
	case args.Append:
		payload := []byte(args.Content)
		needHash, failClosed := preModifyTaintState(ctx, options.TaintTracker, request.Tainted)
		targetTainted = failClosed
		target, exists, readErr := readEditableTarget(ctx, parent, base, options.MaxFileBytes, needHash, !createdAny)
		if readErr != nil {
			return toolbroker.ToolResult{}, readErr
		}
		if exists {
			if int64(len(target.content))+int64(len(payload)) > options.MaxFileBytes {
				return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeFileTooLarge, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "appended file content (%d bytes) exceeds configured limit (%d bytes)", int64(len(target.content))+int64(len(payload)), options.MaxFileBytes))
			}
			if needHash && !targetTainted {
				matched, checkErr := options.TaintTracker.CheckReadFile(ctx, args.Path, target.sha256Hex, target.dev, target.ino)
				if checkErr != nil || matched {
					targetTainted = true
				}
			}
			if err := ctx.Err(); err != nil {
				return toolbroker.ToolResult{}, maybeNotPerformed("deadline_exceeded", err)
			}
			combined := make([]byte, 0, len(target.content)+len(payload))
			combined = append(combined, target.content...)
			combined = append(combined, payload...)
			if err := atomicReplaceWithMode(parent, base, combined, preserveOwnerMode(target.mode)); err != nil {
				return toolbroker.ToolResult{}, pathError("append", args.Path, err)
			}
		} else {
			if err := ctx.Err(); err != nil {
				return toolbroker.ToolResult{}, maybeNotPerformed("deadline_exceeded", err)
			}
			fd, openErr := openNewWithMode(parent, base, 0o600)
			if openErr != nil {
				code, classified := classifyPathFailure("create", args.Path, openErr)
				return toolbroker.ToolResult{}, maybeNotPerformed(code, classified)
			}
			if err := finishNewFile(parent, base, fd, payload); err != nil {
				return toolbroker.ToolResult{}, pathError("create", args.Path, err)
			}
		}
	default:
		mode, exists, inspectErr := inspectTargetFile(parent, base, !createdAny)
		if inspectErr != nil {
			return toolbroker.ToolResult{}, inspectErr
		}
		if err := ctx.Err(); err != nil {
			return toolbroker.ToolResult{}, maybeNotPerformed("deadline_exceeded", err)
		}
		if !args.Overwrite {
			if exists {
				return toolbroker.ToolResult{}, maybeNotPerformed(
					ErrorCodeFileExists,
					toolbroker.Errorf(
						toolbroker.ResultExecutionFailed,
						"file %q already exists; pass overwrite: true to replace it, append: true to append, or use edit_file for targeted edits",
						args.Path,
					),
				)
			}
			fd, openErr := openNewWithMode(parent, base, 0o600)
			if openErr != nil {
				code, classified := classifyPathFailure("create", args.Path, openErr)
				return toolbroker.ToolResult{}, maybeNotPerformed(code, classified)
			}
			if err := finishNewFile(parent, base, fd, []byte(args.Content)); err != nil {
				return toolbroker.ToolResult{}, pathError("create", args.Path, err)
			}
		} else {
			writeMode := uint32(0o600)
			if exists {
				writeMode = preserveOwnerMode(mode)
			}
			if err := atomicReplaceWithMode(parent, base, []byte(args.Content), writeMode); err != nil {
				return toolbroker.ToolResult{}, pathError("replace", args.Path, err)
			}
		}
	}

	if options.TaintTracker != nil {
		taintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postWriteTaintTimeout)
		defer cancel()
		var taintErr error
		if args.Append {
			taintErr = options.TaintTracker.OnModifyFile(taintCtx, args.Path, request.Tainted, targetTainted, request.TaintSource, request.SessionID)
		} else {
			taintErr = options.TaintTracker.OnWriteFile(taintCtx, args.Path, request.Tainted, request.TaintSource, request.SessionID, args.Overwrite)
		}
		if taintErr != nil {
			return toolbroker.ToolResult{}, fmt.Errorf("filesystem: record workspace taint: %w", taintErr)
		}
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, err
	}
	return encodeResult(fileResult{Content: "", Truncated: false})
}

func editFile(ctx context.Context, request *toolbroker.ToolRequest, options *Options, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var args editArguments
	if err := decodeArguments(request, &args); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	resolvedOpts, resolvedPath, useUnconfined, err := resolveRequestWorkspace(ctx, options, request, args.Folder, args.Path, true)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	options = resolvedOpts
	args.Path = resolvedPath
	if useUnconfined {
		return editFileUnconfined(ctx, request, &args, options)
	}
	if err := validateRelativePath(args.Path); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodePathOutsideWorkspace, err)
	}
	if err := rejectTrailingSlashOrEmptyBase(args.Path); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, err)
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed("deadline_exceeded", err)
	}
	root, err := workspace.OpenRoot(options.Workspace)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeWorkspaceUnavailable, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "workspace is unavailable: %v", err))
	}
	defer func() { _ = unix.Close(root) }()
	parentPath, base := splitParent(args.Path)
	parent, err := workspace.OpenBeneath(root, parentPath, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
	if err != nil {
		code, classified := classifyPathFailure("edit", args.Path, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	defer func() { _ = unix.Close(parent) }()

	needHash, targetTainted := preModifyTaintState(ctx, options.TaintTracker, request.Tainted)
	target, exists, err := readEditableTarget(ctx, parent, base, options.MaxFileBytes, needHash, true)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	if !exists {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "target file %q does not exist; use write_file to create it", args.Path))
	}
	existing := target.content
	if bytes.IndexByte(existing, 0) >= 0 {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeBinaryFile, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "binary files cannot be edited"))
	}

	spanStart, spanEnd := byteSpanForLines(existing, args.StartLine, args.EndLine)
	segment := string(existing[spanStart:spanEnd])
	count := strings.Count(segment, args.Target)
	if count == 0 {
		if args.StartLine > 0 || args.EndLine > 0 {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeTargetNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "target text not found in %q within lines %d-%d", args.Path, args.StartLine, args.EndLine))
		}
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeTargetNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "target text not found in %q", args.Path))
	}
	if count > 1 && !args.ReplaceAll {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeTargetAmbiguous, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "target text matches %d locations; narrow with start_line/end_line or set replace_all", count))
	}
	replacements := 1
	if args.ReplaceAll {
		replacements = count
	}
	delta := int64(len(args.Replacement)) - int64(len(args.Target))
	if delta > 0 {
		remaining := options.MaxFileBytes - int64(len(existing))
		if remaining < 0 || int64(replacements) > remaining/delta {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileTooLarge, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "edited file content exceeds configured limit (%d bytes)", options.MaxFileBytes))
		}
	}
	if needHash && !targetTainted {
		matched, checkErr := options.TaintTracker.CheckReadFile(ctx, args.Path, target.sha256Hex, target.dev, target.ino)
		if checkErr != nil || matched {
			targetTainted = true
		}
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed("deadline_exceeded", err)
	}
	var replaced string
	if args.ReplaceAll {
		replaced = strings.ReplaceAll(segment, args.Target, args.Replacement)
	} else {
		replaced = strings.Replace(segment, args.Target, args.Replacement, 1)
	}
	newLen := int64(spanStart) + int64(len(replaced)) + int64(len(existing)-spanEnd)
	if newLen > options.MaxFileBytes {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileTooLarge, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "edited file content (%d bytes) exceeds configured limit (%d bytes)", newLen, options.MaxFileBytes))
	}
	updated := make([]byte, 0, newLen)
	updated = append(updated, existing[:spanStart]...)
	updated = append(updated, replaced...)
	updated = append(updated, existing[spanEnd:]...)

	if err := atomicReplaceWithMode(parent, base, updated, preserveOwnerMode(target.mode)); err != nil {
		return toolbroker.ToolResult{}, pathError("edit", args.Path, err)
	}
	if options.TaintTracker != nil {
		taintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postWriteTaintTimeout)
		defer cancel()
		if err := options.TaintTracker.OnModifyFile(taintCtx, args.Path, request.Tainted, targetTainted, request.TaintSource, request.SessionID); err != nil {
			return toolbroker.ToolResult{}, fmt.Errorf("filesystem: record workspace taint: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, err
	}
	return encodeResult(editResult{
		Path:         args.Path,
		Replacements: replacements,
		BytesWritten: len(updated),
	})
}

func byteSpanForLines(data []byte, startLine, endLine int) (spanStart, spanEnd int) {
	if startLine <= 0 && endLine <= 0 {
		return 0, len(data)
	}
	if startLine <= 0 {
		startLine = 1
	}
	lines := splitLinesPreserve(data)
	if len(lines) == 0 || startLine > len(lines) {
		return len(data), len(data)
	}
	if endLine <= 0 || endLine > len(lines) {
		endLine = len(lines)
	}
	offset := 0
	spanStart = len(data)
	spanEnd = len(data)
	for i, line := range lines {
		lineNum := i + 1
		if lineNum == startLine {
			spanStart = offset
		}
		offset += len(line)
		if lineNum == endLine {
			spanEnd = offset
			break
		}
	}
	return spanStart, spanEnd
}

func rejectTrailingSlashOrEmptyBase(path string) error {
	if strings.HasSuffix(path, "/") || strings.HasSuffix(path, string(filepath.Separator)) {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "file path must not end with a directory separator")
	}
	_, base := splitParent(path)
	if base == "" || base == "." {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "file path must name a file")
	}
	return nil
}

func ensureParentDir(root int, parentPath string) (fd int, createdAny bool, err error) {
	if parentPath == "." {
		fd, err = workspace.OpenBeneath(root, ".", uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
		return fd, false, err
	}
	segments := strings.Split(filepath.ToSlash(filepath.Clean(parentPath)), "/")
	curFD, err := workspace.OpenBeneath(root, ".", uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
	if err != nil {
		return -1, false, err
	}
	for _, seg := range segments {
		if seg == "" || seg == "." {
			continue
		}
		nextFD, openErr := workspace.OpenBeneath(curFD, seg, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
		if errors.Is(openErr, unix.ENOENT) {
			created := false
			mkErr := unix.Mkdirat(curFD, seg, 0o700)
			if mkErr == nil {
				created = true
				createdAny = true
			} else if !errors.Is(mkErr, unix.EEXIST) {
				_ = unix.Close(curFD)
				return -1, createdAny, mkErr
			}
			nextFD, openErr = workspace.OpenBeneath(curFD, seg, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
			if openErr != nil {
				_ = unix.Close(curFD)
				return -1, createdAny, openErr
			}
			if created {
				if err := sysFsync(curFD); err != nil {
					_ = unix.Close(nextFD)
					_ = unix.Close(curFD)
					return -1, createdAny, err
				}
			}
		} else if openErr != nil {
			_ = unix.Close(curFD)
			return -1, createdAny, openErr
		}
		_ = unix.Close(curFD)
		curFD = nextFD
	}
	return curFD, createdAny, nil
}

func inspectTargetFile(parent int, name string, preMutation bool) (mode uint32, exists bool, err error) {
	wrap := func(code ErrorCode, e error) error {
		if preMutation {
			return notPerformed(code, e)
		}
		return e
	}
	fd, openErr := workspace.OpenBeneath(parent, name, uint64(unix.O_PATH|unix.O_CLOEXEC), 0)
	if errors.Is(openErr, unix.ENOENT) {
		return 0, false, nil
	}
	if openErr != nil {
		code, classified := classifyPathFailure("inspect", name, openErr)
		return 0, false, wrap(code, classified)
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, false, wrap("io_error", fmt.Errorf("filesystem: inspect file: %w", err))
	}
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		return 0, true, wrap(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is a directory, not a regular file", name))
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return 0, true, wrap(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is not a regular file", name))
	}
	if st.Nlink > 1 {
		return 0, true, wrap(ErrorCodeHardLinkRefused, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "hard-linked destinations are not writable"))
	}
	return st.Mode, true, nil
}

type editableTarget struct {
	content   []byte
	mode      uint32
	sha256Hex string
	dev       int64
	ino       int64
}

func readEditableTarget(ctx context.Context, parent int, name string, maxBytes int64, computeHash, preMutation bool) (*editableTarget, bool, error) {
	wrap := func(code ErrorCode, e error) error {
		if preMutation {
			return notPerformed(code, e)
		}
		return e
	}
	fd, err := workspace.OpenBeneath(parent, name, uint64(unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOFOLLOW), 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, false, nil
	}
	if err != nil {
		code, classified := classifyPathFailure("read", name, err)
		return nil, false, wrap(code, classified)
	}
	file := os.NewFile(uintptr(fd), "edit-target")
	if file == nil {
		_ = unix.Close(fd)
		return nil, false, wrap("io_error", errors.New("filesystem: file handle unavailable"))
	}
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return nil, true, wrap("io_error", fmt.Errorf("filesystem: inspect file: %w", err))
	}
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		return nil, true, wrap(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is a directory, not a regular file", name))
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, true, wrap(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is not a regular file", name))
	}
	if st.Nlink > 1 {
		return nil, true, wrap(ErrorCodeHardLinkRefused, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "hard-linked destinations are not writable"))
	}
	if st.Size > maxBytes {
		return nil, true, wrap(ErrorCodeFileTooLarge, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "file %q (%d bytes) exceeds configured limit (%d bytes)", name, st.Size, maxBytes))
	}
	sink := io.Discard
	var hasher interface {
		io.Writer
		Sum([]byte) []byte
	}
	if computeHash {
		h := sha256.New()
		hasher = h
		sink = h
	}
	data, err := readBoundedWithHash(ctx, file, sink, maxBytes)
	if err != nil {
		if ctx.Err() != nil {
			return nil, true, wrap("deadline_exceeded", err)
		}
		if fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			return nil, true, wrap(ErrorCodeFileTooLarge, err)
		}
		return nil, true, wrap("io_error", err)
	}
	dev, ino := statDevIno(&st)
	out := &editableTarget{
		content: data,
		mode:    st.Mode,
		dev:     dev,
		ino:     ino,
	}
	if hasher != nil {
		out.sha256Hex = hex.EncodeToString(hasher.Sum(nil))
	}
	return out, true, nil
}

func preserveOwnerMode(existingMode uint32) uint32 {
	return (existingMode & 0o700) | 0o600
}

func finishNewFile(parent int, name string, fd int, content []byte) error {
	if err := writeAndSync(fd, content); err != nil {
		_ = unix.Close(fd)
		_ = unix.Unlinkat(parent, name, 0)
		return fmt.Errorf("filesystem: write file: %w", err)
	}
	if err := sysClose(fd); err != nil {
		_ = unix.Unlinkat(parent, name, 0)
		return fmt.Errorf("filesystem: write file: %w", err)
	}
	if err := sysFsync(parent); err != nil {
		return fmt.Errorf("filesystem: sync directory: %w", err)
	}
	return nil
}

func listDir(ctx context.Context, request *toolbroker.ToolRequest, options *Options, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var args dirArguments
	if err := decodeArguments(request, &args); err != nil {
		return toolbroker.ToolResult{}, err
	}
	resolvedOpts, resolvedPath, useUnconfined, err := resolveRequestWorkspace(ctx, options, request, args.Folder, args.Path, false)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	options = resolvedOpts
	args.Path = resolvedPath
	if useUnconfined {
		return listDirUnconfined(ctx, &args, options)
	}
	if err := validateRelativePath(args.Path); err != nil {
		return toolbroker.ToolResult{}, err
	}
	root, err := workspace.OpenRoot(options.Workspace)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	defer func() { _ = unix.Close(root) }()
	result := directoryResult{Entries: make([]directoryEntry, 0)}
	var stats []workspace.DirEntryStat
	if err := listDirectory(ctx, root, args.Path, args.Recursive, options.MaxDirEntries, &result, &stats); err != nil {
		return toolbroker.ToolResult{}, err
	}
	res, err := encodeResult(result)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	if options.TaintTracker != nil {
		matched, checkErr := options.TaintTracker.CheckListDir(ctx, stats)
		if checkErr != nil || matched {
			res.WorkspaceTainted = true
			res.Untrusted = true
		}
	}
	return res, nil
}

func listDirectory(ctx context.Context, root int, relative string, recursive bool, limit int, result *directoryResult, stats *[]workspace.DirEntryStat) error {
	fd, err := workspace.OpenBeneath(root, relative, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
	if err != nil {
		return pathError("list", relative, err)
	}
	file := os.NewFile(uintptr(fd), "list-dir")
	if file == nil {
		_ = unix.Close(fd)
		return errors.New("filesystem: directory handle unavailable")
	}
	defer func() { _ = file.Close() }()
	for {
		remaining := limit - len(result.Entries)
		readSize := 1
		if remaining > 0 {
			readSize = remaining + 1
		}
		batch, err := file.Readdir(readSize)
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("filesystem: read directory: %w", err)
		}
		if len(batch) == 0 {
			return nil
		}
		if remaining <= 0 {
			result.Truncated = true
			return nil
		}
		if len(batch) > remaining {
			result.Truncated = true
			batch = batch[:remaining]
		}
		for _, entry := range batch {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
			if len(result.Entries) >= limit {
				result.Truncated = true
				return nil
			}
			entryPath := entry.Name()
			if relative != "." {
				entryPath = filepath.Join(relative, entry.Name())
			}
			kind := "file"
			if entry.IsDir() {
				kind = "directory"
			} else if entry.Mode()&os.ModeSymlink != 0 {
				kind = "symlink"
			}
			result.Entries = append(result.Entries, directoryEntry{Path: entryPath, Kind: kind, Size: entry.Size()})
			if stats != nil {
				st := workspace.DirEntryStat{Path: filepath.ToSlash(entryPath)}
				if raw, ok := entry.Sys().(*syscall.Stat_t); ok && raw != nil && raw.Dev <= math.MaxInt64 && raw.Ino <= math.MaxInt64 {
					st.Device = int64(raw.Dev)
					st.Inode = int64(raw.Ino)
					st.HasStat = true
				}
				*stats = append(*stats, st)
			}
			if recursive && entry.IsDir() {
				if err := listDirectory(ctx, root, entryPath, true, limit, result, stats); err != nil {
					return err
				}
			}
		}
		if result.Truncated || errors.Is(err, io.EOF) {
			return nil
		}
	}
}

func decodeArguments(request *toolbroker.ToolRequest, target any) error {
	if request == nil {
		return toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil")
	}
	if err := json.Unmarshal(request.Arguments, target); err != nil {
		return toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid filesystem arguments")
	}
	return nil
}

func encodeResult(value any) (toolbroker.ToolResult, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: encode result: %w", err)
	}
	return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: data}, nil
}

func validateRelativePath(path string) error {
	if err := workspace.ValidateRelative(path); err != nil {
		var coded *fault.Error[workspace.ErrorCode]
		if errors.As(err, &coded) {
			return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", coded.Detail)
		}
		return err
	}
	return nil
}

func notPerformed(code ErrorCode, err error) error {
	return toolbroker.NotPerformed(string(code), err)
}

func classifyPathFailure(operation, path string, err error) (ErrorCode, error) {
	switch {
	case errors.Is(err, unix.EEXIST):
		return ErrorCodeFileExists, toolbroker.Errorf(
			toolbroker.ResultExecutionFailed,
			"file %q already exists; pass overwrite: true to replace it, append: true to append, or use edit_file for targeted edits",
			path,
		)
	case errors.Is(err, unix.ELOOP):
		return ErrorCodeSymlinkRefused, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s path %q traverses or targets a symlink", operation, path)
	case workspace.Escapes(err) || fault.HasCode(err, workspace.ErrorCodeOutside):
		return ErrorCodePathOutsideWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s path is outside the workspace", operation)
	case errors.Is(err, unix.EISDIR):
		return ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is a directory, not a regular file", path)
	case errors.Is(err, unix.ENOTDIR):
		return ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "parent path component for %q is not a directory", path)
	case errors.Is(err, unix.ENOENT):
		return ErrorCodeFileNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "parent directory for %q does not exist; use write_file to create it", path)
	case errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM):
		return ErrorCodePermissionDenied, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "permission denied for %s %q", operation, path)
	default:
		return ErrorCode("io_error"), fmt.Errorf("filesystem: %s %s: %w", operation, path, err)
	}
}

func pathError(operation, path string, err error) error {
	if workspace.Escapes(err) || fault.HasCode(err, workspace.ErrorCodeOutside) {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s path is outside the workspace", operation)
	}
	return fmt.Errorf("filesystem: %s %s: %w", operation, path, err)
}

func splitParent(path string) (dir, base string) {
	dir, base = filepath.Split(path)
	dir = strings.TrimSuffix(dir, string(filepath.Separator))
	if dir == "" {
		dir = "."
	}
	return dir, base
}

func openNewWithMode(parent int, name string, mode uint32) (int, error) {
	return workspace.OpenBeneath(parent, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, uint64(mode))
}

func writeAndSync(fd int, content []byte) error {
	for len(content) > 0 {
		n, err := unix.Write(fd, content)
		if err != nil {
			return err
		}
		content = content[n:]
	}
	return sysFsync(fd)
}

func atomicReplaceWithMode(parent int, name string, content []byte, mode uint32) error {
	tmp, err := temporaryName()
	if err != nil {
		return err
	}
	fd, err := openNewWithMode(parent, tmp, mode)
	if err != nil {
		return err
	}
	removeTemp := true
	defer func() {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
		if removeTemp {
			_ = unix.Unlinkat(parent, tmp, 0)
		}
	}()
	if err := writeAndSync(fd, content); err != nil {
		return err
	}
	closedFD := fd
	fd = -1
	if err := sysClose(closedFD); err != nil {
		return err
	}
	if err := unix.Renameat(parent, tmp, parent, name); err != nil {
		return err
	}
	removeTemp = false
	return sysFsync(parent)
}

func temporaryName() (string, error) {
	var data [12]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", err
	}
	return ".aura-write-" + hex.EncodeToString(data[:]), nil
}
