//go:build linux

package filesystem

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/vision"
	"golang.org/x/sys/unix"
)

func allowUnconfined(ctx context.Context, fn UnconfinedFunc, request *toolbroker.ToolRequest) bool {
	if fn == nil || request == nil {
		return false
	}
	if !security.OwnerEligible(request.PrincipalClass, request.Origin) {
		return false
	}
	return fn(ctx, request.PrincipalClass, request.Origin)
}

func resolveUnconfinedPath(wsRoot, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", toolbroker.Errorf(toolbroker.ResultInvalidArgument, "path must not be empty")
	}
	if strings.ContainsRune(raw, 0) {
		return "", toolbroker.Errorf(toolbroker.ResultInvalidArgument, "path must not contain NUL bytes")
	}
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw), nil
	}
	return filepath.Clean(filepath.Join(wsRoot, filepath.FromSlash(raw))), nil
}

func safeDisplayName(raw string) string {
	base := filepath.Base(raw)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "target"
	}
	return base
}

func relInsideWorkspace(wsRoot, absPath string) (string, bool) {
	rel, err := filepath.Rel(wsRoot, absPath)
	if err != nil {
		return "", false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func openUnconfinedReadOnly(target string) (*os.File, unix.Stat_t, error) {
	fd, err := unix.Open(target, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, unix.Stat_t{}, err
	}
	file := os.NewFile(uintptr(fd), safeDisplayName(target))
	if file == nil {
		_ = unix.Close(fd)
		return nil, unix.Stat_t{}, errors.New("filesystem: file handle unavailable")
	}
	var st unix.Stat_t
	if statErr := unix.Fstat(int(file.Fd()), &st); statErr != nil {
		_ = file.Close()
		return nil, unix.Stat_t{}, statErr
	}
	return file, st, nil
}

func readFileUnconfined(ctx context.Context, args *fileArguments, options *Options) (toolbroker.ToolResult, error) {
	target, err := resolveUnconfinedPath(options.Workspace, args.Path)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	name := safeDisplayName(args.Path)
	limit := options.MaxFileBytes
	if args.MaxBytes > 0 && args.MaxBytes < limit {
		limit = args.MaxBytes
	}
	file, st, err := openUnconfinedReadOnly(target)
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: read %s: %w", name, err)
	}
	defer func() { _ = file.Close() }()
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
				if _, ok := relInsideWorkspace(options.Workspace, target); ok {
					if _, err := io.Copy(hasher, file); err != nil {
						return toolbroker.ToolResult{}, fmt.Errorf("filesystem: hash file: %w", err)
					}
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
		if rel, ok := relInsideWorkspace(options.Workspace, target); ok {
			applyReadFileTaint(ctx, options.TaintTracker, rel, hex.EncodeToString(hasher.Sum(nil)), &st, &res)
		}
	}
	return res, nil
}

func validateUnconfinedMutatePath(raw, resolved, workspaceRoot string) error {
	if strings.HasSuffix(raw, "/") || strings.HasSuffix(raw, string(filepath.Separator)) {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "file path must not end with a directory separator")
	}
	rawBase := filepath.Base(raw)
	if rawBase == "" || rawBase == "." || rawBase == ".." || rawBase == "/" {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "file path must name a concrete entry")
	}
	resolvedBase := filepath.Base(resolved)
	if resolvedBase == "" || resolvedBase == "." || resolvedBase == ".." || resolvedBase == "/" {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "file path must name a concrete entry")
	}
	if cleanWS := filepath.Clean(workspaceRoot); cleanWS != "" && filepath.Clean(resolved) == cleanWS {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cannot delete or move workspace root")
	}
	return nil
}

func deleteFileUnconfined(ctx context.Context, args *deleteArguments, options *Options) (toolbroker.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, notPerformed("deadline_exceeded", err)
	}
	target, err := resolveUnconfinedPath(options.Workspace, args.Path)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	if err := validateUnconfinedMutatePath(args.Path, target, options.Workspace); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	name := safeDisplayName(args.Path)
	parentDir := filepath.Dir(target)
	base := filepath.Base(target)
	parentFD, err := unix.Open(parentDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		code, classified := classifyPathFailure("delete", name, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	defer func() { _ = unix.Close(parentFD) }()

	var st unix.Stat_t
	if err := unix.Fstatat(parentFD, base, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "file %q does not exist", name))
		}
		code, classified := classifyPathFailure("delete", name, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
	case unix.S_IFDIR:
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "path %q is a directory; delete_file only deletes regular files", name))
	case unix.S_IFLNK:
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeSymlinkRefused, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "path %q is a symlink; delete_file refuses symlinks", name))
	default:
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "path %q is not a regular file", name))
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, notPerformed("deadline_exceeded", err)
	}
	if err := unix.Unlinkat(parentFD, base, 0); err != nil {
		code, classified := classifyPathFailure("delete", name, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	if err := sysFsync(parentFD); err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: sync directory: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, err
	}
	return encodeResult(deleteResult{
		Path:    args.Path,
		Deleted: true,
	})
}

func moveFileUnconfined(ctx context.Context, request *toolbroker.ToolRequest, args *moveArguments, options *Options) (toolbroker.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, notPerformed("deadline_exceeded", err)
	}
	srcPath, err := resolveUnconfinedPath(options.Workspace, args.Source)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	dstPath, err := resolveUnconfinedPath(options.Workspace, args.Destination)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	if err := validateUnconfinedMutatePath(args.Source, srcPath, options.Workspace); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	if err := validateUnconfinedMutatePath(args.Destination, dstPath, options.Workspace); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	if srcPath == dstPath {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "source and destination paths must differ"))
	}
	if strings.HasPrefix(dstPath, srcPath+string(filepath.Separator)) {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "cannot move a directory inside itself"))
	}
	srcName := safeDisplayName(args.Source)
	dstName := safeDisplayName(args.Destination)

	srcParentFD, err := unix.Open(filepath.Dir(srcPath), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		code, classified := classifyPathFailure("move", srcName, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	defer func() { _ = unix.Close(srcParentFD) }()

	srcBase := filepath.Base(srcPath)
	var srcSt unix.Stat_t
	if err := unix.Fstatat(srcParentFD, srcBase, &srcSt, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "source %q does not exist", srcName))
		}
		code, classified := classifyPathFailure("move", srcName, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	var srcKind string
	switch srcSt.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		srcKind = "file"
	case unix.S_IFDIR:
		srcKind = "directory"
	case unix.S_IFLNK:
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeSymlinkRefused, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "source %q is a symlink; move_file refuses symlinks", srcName))
	default:
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "source %q is not a regular file or directory", srcName))
	}

	sourceTainted := false
	dirTaintedFiles := map[string]bool(nil)
	if options.TaintTracker != nil {
		if srcRel, ok := relInsideWorkspace(options.Workspace, srcPath); ok {
			needHash, failClosed := preModifyTaintState(ctx, options.TaintTracker, request.Tainted)
			switch srcKind {
			case "file":
				if failClosed {
					sourceTainted = true
				} else if needHash {
					sourceTainted = checkUnconfinedFileTaintAt(ctx, srcParentFD, srcBase, srcRel, &srcSt, options)
				}
			case "directory":
				if failClosed {
					sourceTainted = true
				} else if needHash {
					dirTaintedFiles = collectUnconfinedDirTaintedFiles(ctx, srcPath, srcRel, options)
				}
			}
		}
	}

	dstDir := filepath.Dir(dstPath)
	createdAny := false
	if _, statErr := os.Stat(dstDir); errors.Is(statErr, os.ErrNotExist) {
		if mkErr := os.MkdirAll(dstDir, 0o700); mkErr != nil {
			var errno syscall.Errno
			if errors.As(mkErr, &errno) {
				code, classified := classifyPathFailure("move", dstName, errno)
				return toolbroker.ToolResult{}, notPerformed(code, classified)
			}
			return toolbroker.ToolResult{}, notPerformed(ErrorCodePermissionDenied, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "cannot prepare destination directory for %q", dstName))
		}
		createdAny = true
	}

	maybeNotPerformed := func(code ErrorCode, err error) error {
		if !createdAny {
			return notPerformed(code, err)
		}
		return err
	}

	dstParentFD, err := unix.Open(dstDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		code, classified := classifyPathFailure("move", dstName, err)
		return toolbroker.ToolResult{}, maybeNotPerformed(code, classified)
	}
	defer func() { _ = unix.Close(dstParentFD) }()

	dstBase := filepath.Base(dstPath)
	existed := false
	var dstSt unix.Stat_t
	if statErr := unix.Fstatat(dstParentFD, dstBase, &dstSt, unix.AT_SYMLINK_NOFOLLOW); statErr == nil {
		existed = true
		if !args.Overwrite {
			return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeFileExists, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "destination %q already exists; pass overwrite: true to replace it", dstName))
		}
		switch dstSt.Mode & unix.S_IFMT {
		case unix.S_IFREG:
			if srcKind != "file" {
				return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cannot overwrite file %q with directory %q", dstName, srcName))
			}
		case unix.S_IFDIR:
			if srcKind != "directory" {
				return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cannot overwrite directory %q with file %q", dstName, srcName))
			}
		case unix.S_IFLNK:
			return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeSymlinkRefused, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is a symlink; move_file refuses symlinks", dstName))
		default:
			return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is not a regular file or directory", dstName))
		}
	} else if !errors.Is(statErr, unix.ENOENT) {
		code, classified := classifyPathFailure("move", dstName, statErr)
		return toolbroker.ToolResult{}, maybeNotPerformed(code, classified)
	}

	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, maybeNotPerformed("deadline_exceeded", err)
	}

	var renameFlags uint
	if !args.Overwrite {
		renameFlags = unix.RENAME_NOREPLACE
	}
	if err := unix.Renameat2(srcParentFD, srcBase, dstParentFD, dstBase, renameFlags); err != nil {
		if errors.Is(err, unix.EXDEV) {
			return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCode("cross_device"), toolbroker.Errorf(toolbroker.ResultExecutionFailed, "cannot move %q across filesystems", srcName))
		}
		if errors.Is(err, unix.ENOTEMPTY) || (errors.Is(err, unix.EEXIST) && args.Overwrite && srcKind == "directory") {
			return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "destination directory %q is not empty", dstName))
		}
		if errors.Is(err, unix.EEXIST) {
			return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeFileExists, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "destination %q already exists; pass overwrite: true to replace it", dstName))
		}
		code, classified := classifyPathFailure("move", dstName, err)
		return toolbroker.ToolResult{}, maybeNotPerformed(code, classified)
	}
	if err := sysFsync(dstParentFD); err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: sync destination directory: %w", err)
	}
	if err := sysFsync(srcParentFD); err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: sync source directory: %w", err)
	}

	if options.TaintTracker != nil {
		if dstRel, ok := relInsideWorkspace(options.Workspace, dstPath); ok {
			taintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postWriteTaintTimeout)
			defer cancel()
			if srcKind == "file" {
				if err := options.TaintTracker.OnModifyFile(taintCtx, dstRel, request.Tainted, sourceTainted, request.TaintSource, request.SessionID); err != nil {
					return toolbroker.ToolResult{}, fmt.Errorf("filesystem: record workspace taint: %w", err)
				}
			} else if srcKind == "directory" && (request.Tainted || sourceTainted || len(dirTaintedFiles) > 0) {
				if err := propagateUnconfinedDirTaint(taintCtx, dstPath, dstRel, request, sourceTainted, dirTaintedFiles, options); err != nil {
					return toolbroker.ToolResult{}, fmt.Errorf("filesystem: record workspace taint: %w", err)
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, err
	}
	return encodeResult(moveResult{
		Source:      args.Source,
		Destination: args.Destination,
		Kind:        srcKind,
		Overwritten: existed,
	})
}

func checkUnconfinedFileTaintAt(ctx context.Context, parentFD int, base, relPath string, st *unix.Stat_t, options *Options) bool {
	if st.Size > options.MaxFileBytes {
		return true
	}
	fd, err := unix.Openat(parentFD, base, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return true
	}
	file := os.NewFile(uintptr(fd), base)
	if file == nil {
		_ = unix.Close(fd)
		return true
	}
	defer func() { _ = file.Close() }()
	var openedSt unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &openedSt); err != nil || openedSt.Mode&unix.S_IFMT != unix.S_IFREG {
		return true
	}
	hasher := sha256.New()
	if _, err := readBoundedWithHash(ctx, file, hasher, options.MaxFileBytes); err != nil {
		return true
	}
	dev, ino := statDevIno(&openedSt)
	matched, checkErr := options.TaintTracker.CheckReadFile(ctx, relPath, hex.EncodeToString(hasher.Sum(nil)), dev, ino)
	return checkErr != nil || matched
}

func collectUnconfinedDirTaintedFiles(ctx context.Context, srcDir, srcRel string, options *Options) map[string]bool {
	tainted := make(map[string]bool)
	var walk func(fsDir, relDir string, seen *int)
	walk = func(fsDir, relDir string, seen *int) {
		if *seen >= searchMaxFiles || ctx.Err() != nil {
			return
		}
		entries, ok := readDirBestEffort(fsDir)
		if !ok {
			return
		}
		parentFD, err := unix.Open(fsDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			return
		}
		defer func() { _ = unix.Close(parentFD) }()
		for _, entry := range entries {
			if *seen >= searchMaxFiles {
				return
			}
			*seen++
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := entry.Name()
			childFS := filepath.Join(fsDir, name)
			childRel := relDir + "/" + name
			if entry.IsDir() {
				walk(childFS, childRel, seen)
				continue
			}
			if !entry.Type().IsRegular() {
				continue
			}
			var st unix.Stat_t
			if statErr := unix.Fstatat(parentFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); statErr != nil || checkUnconfinedFileTaintAt(ctx, parentFD, name, childRel, &st, options) {
				subRel := strings.TrimPrefix(childRel, srcRel+"/")
				tainted[subRel] = true
			}
		}
	}
	seen := 0
	walk(srcDir, srcRel, &seen)
	return tainted
}

func propagateUnconfinedDirTaint(ctx context.Context, dstDir, dstRel string, request *toolbroker.ToolRequest, forceAll bool, taintedSub map[string]bool, options *Options) error {
	var walk func(fsDir, relDir string, seen *int) error
	walk = func(fsDir, relDir string, seen *int) error {
		if *seen >= searchMaxFiles {
			return nil
		}
		entries, ok := readDirBestEffort(fsDir)
		if !ok {
			return nil
		}
		for _, entry := range entries {
			if *seen >= searchMaxFiles {
				return nil
			}
			*seen++
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := entry.Name()
			childFS := filepath.Join(fsDir, name)
			childRel := relDir + "/" + name
			if entry.IsDir() {
				if err := walk(childFS, childRel, seen); err != nil {
					return err
				}
				continue
			}
			if !entry.Type().IsRegular() {
				continue
			}
			subRel := strings.TrimPrefix(childRel, dstRel+"/")
			if request.Tainted || forceAll || taintedSub[subRel] {
				if err := options.TaintTracker.OnModifyFile(ctx, childRel, request.Tainted, forceAll || taintedSub[subRel], request.TaintSource, request.SessionID); err != nil {
					return err
				}
			}
		}
		return nil
	}
	seen := 0
	return walk(dstDir, dstRel, &seen)
}

func writeFileUnconfined(ctx context.Context, request *toolbroker.ToolRequest, args *fileArguments, options *Options) (toolbroker.ToolResult, error) {
	if err := rejectTrailingSlashOrEmptyBase(args.Path); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, err)
	}
	target, err := resolveUnconfinedPath(options.Workspace, args.Path)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	name := safeDisplayName(args.Path)
	if int64(len(args.Content)) > options.MaxFileBytes {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileTooLarge, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "file content (%d bytes) exceeds configured limit (%d bytes)", len(args.Content), options.MaxFileBytes))
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed("deadline_exceeded", err)
	}

	parentDir := filepath.Dir(target)
	base := filepath.Base(target)
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodePermissionDenied, fmt.Errorf("filesystem: create parent dir: %w", err))
	}

	parentFD, err := unix.Open(parentDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		code, classified := classifyPathFailure("write", name, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	defer func() { _ = unix.Close(parentFD) }()

	info, statErr := os.Stat(target)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodePermissionDenied, fmt.Errorf("filesystem: stat %s: %w", name, statErr))
	}
	if exists {
		if info.IsDir() {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is a directory, not a regular file", name))
		}
		if !info.Mode().IsRegular() {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is not a regular file", name))
		}
	}

	switch {
	case args.Append:
		payload := []byte(args.Content)
		if exists {
			existing, err := readUnconfinedBounded(ctx, target, options.MaxFileBytes)
			if err != nil {
				return toolbroker.ToolResult{}, err
			}
			if int64(len(existing))+int64(len(payload)) > options.MaxFileBytes {
				return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileTooLarge, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "appended file content (%d bytes) exceeds configured limit (%d bytes)", int64(len(existing))+int64(len(payload)), options.MaxFileBytes))
			}
			combined := make([]byte, 0, len(existing)+len(payload))
			combined = append(combined, existing...)
			combined = append(combined, payload...)
			if err := atomicReplaceUnconfined(parentFD, base, combined, uint32(info.Mode().Perm())); err != nil {
				return toolbroker.ToolResult{}, fmt.Errorf("filesystem: append %s: %w", name, err)
			}
		} else {
			if err := atomicReplaceUnconfined(parentFD, base, payload, 0o600); err != nil {
				return toolbroker.ToolResult{}, fmt.Errorf("filesystem: create %s: %w", name, err)
			}
		}
	default:
		if !args.Overwrite && exists {
			return toolbroker.ToolResult{}, notPerformed(
				ErrorCodeFileExists,
				toolbroker.Errorf(
					toolbroker.ResultExecutionFailed,
					"file %q already exists; pass overwrite: true to replace it, append: true to append, or use edit_file for targeted edits",
					name,
				),
			)
		}
		mode := uint32(0o600)
		if exists {
			mode = uint32(info.Mode().Perm())
		}
		if err := atomicReplaceUnconfined(parentFD, base, []byte(args.Content), mode); err != nil {
			return toolbroker.ToolResult{}, fmt.Errorf("filesystem: write %s: %w", name, err)
		}
	}

	if options.TaintTracker != nil {
		if rel, ok := relInsideWorkspace(options.Workspace, target); ok {
			taintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postWriteTaintTimeout)
			defer cancel()
			if err := options.TaintTracker.OnWriteFile(taintCtx, rel, request.Tainted, request.TaintSource, request.SessionID, args.Overwrite || args.Append); err != nil {
				return toolbroker.ToolResult{}, fmt.Errorf("filesystem: record workspace taint: %w", err)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, err
	}
	return encodeResult(fileResult{Content: "", Truncated: false})
}

func editFileUnconfined(ctx context.Context, request *toolbroker.ToolRequest, args *editArguments, options *Options) (toolbroker.ToolResult, error) {
	if err := rejectTrailingSlashOrEmptyBase(args.Path); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, err)
	}
	target, err := resolveUnconfinedPath(options.Workspace, args.Path)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	name := safeDisplayName(args.Path)
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed("deadline_exceeded", err)
	}

	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "target file %q does not exist; use write_file to create it", name))
		}
		return toolbroker.ToolResult{}, notPerformed(ErrorCodePermissionDenied, fmt.Errorf("filesystem: stat %s: %w", name, err))
	}
	if info.IsDir() {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is a directory, not a regular file", name))
	}
	if !info.Mode().IsRegular() {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is not a regular file", name))
	}

	existing, err := readUnconfinedBounded(ctx, target, options.MaxFileBytes)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	if bytes.IndexByte(existing, 0) >= 0 {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeBinaryFile, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "binary files cannot be edited"))
	}

	spanStart, spanEnd := byteSpanForLines(existing, args.StartLine, args.EndLine)
	segment := string(existing[spanStart:spanEnd])
	count := strings.Count(segment, args.Target)
	if count == 0 {
		if args.StartLine > 0 || args.EndLine > 0 {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeTargetNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "target text not found in %q within lines %d-%d", name, args.StartLine, args.EndLine))
		}
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeTargetNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "target text not found in %q", name))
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

	parentFD, err := unix.Open(filepath.Dir(target), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		code, classified := classifyPathFailure("edit", name, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	defer func() { _ = unix.Close(parentFD) }()

	if err := atomicReplaceUnconfined(parentFD, filepath.Base(target), updated, uint32(info.Mode().Perm())); err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: edit %s: %w", name, err)
	}
	if options.TaintTracker != nil {
		if rel, ok := relInsideWorkspace(options.Workspace, target); ok {
			taintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postWriteTaintTimeout)
			defer cancel()
			if err := options.TaintTracker.OnModifyFile(taintCtx, rel, request.Tainted, false, request.TaintSource, request.SessionID); err != nil {
				return toolbroker.ToolResult{}, fmt.Errorf("filesystem: record workspace taint: %w", err)
			}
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

func readUnconfinedBounded(ctx context.Context, path string, maxBytes int64) ([]byte, error) {
	name := safeDisplayName(path)
	f, st, err := openUnconfinedReadOnly(path)
	if err != nil {
		return nil, notPerformed(ErrorCodePermissionDenied, fmt.Errorf("filesystem: open %s: %w", name, err))
	}
	defer func() { _ = f.Close() }()
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		return nil, notPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is a directory, not a regular file", name))
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, notPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is not a regular file", name))
	}
	if st.Size > maxBytes {
		return nil, notPerformed(ErrorCodeFileTooLarge, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "file %q (%d bytes) exceeds configured limit (%d bytes)", name, st.Size, maxBytes))
	}
	data, err := readBoundedWithHash(ctx, f, io.Discard, maxBytes)
	if err != nil {
		if ctx.Err() != nil {
			return nil, toolbroker.NotPerformed("deadline_exceeded", err)
		}
		if fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			return nil, notPerformed(ErrorCodeFileTooLarge, err)
		}
		return nil, notPerformed("io_error", err)
	}
	return data, nil
}

func atomicReplaceUnconfined(parentFD int, name string, content []byte, mode uint32) error {
	if mode == 0 {
		mode = 0o600
	}
	tmp, err := temporaryName()
	if err != nil {
		return err
	}
	fd, err := unix.Openat(parentFD, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	removeTemp := true
	defer func() {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
		if removeTemp {
			_ = unix.Unlinkat(parentFD, tmp, 0)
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
	if err := unix.Renameat(parentFD, tmp, parentFD, name); err != nil {
		return err
	}
	removeTemp = false
	return sysFsync(parentFD)
}

func listDirUnconfined(ctx context.Context, args *dirArguments, options *Options) (toolbroker.ToolResult, error) {
	target, err := resolveUnconfinedPath(options.Workspace, args.Path)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	result := directoryResult{Entries: make([]directoryEntry, 0)}
	if err := walkListDirUnconfined(ctx, target, args.Path, args.Recursive, options.MaxDirEntries, &result); err != nil {
		return toolbroker.ToolResult{}, err
	}
	return encodeResult(result)
}

func walkListDirUnconfined(ctx context.Context, fsDir, displayPrefix string, recursive bool, limit int, result *directoryResult) error {
	entries, err := os.ReadDir(fsDir)
	if err != nil {
		return fmt.Errorf("filesystem: list %s: %w", safeDisplayName(displayPrefix), err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(result.Entries) >= limit {
			result.Truncated = true
			return nil
		}
		name := entry.Name()
		entryDisplay := name
		if displayPrefix != "." && displayPrefix != "" {
			entryDisplay = filepath.Join(displayPrefix, name)
		}
		kind := "file"
		if entry.Type()&os.ModeSymlink != 0 {
			kind = "symlink"
		} else if entry.IsDir() {
			kind = "directory"
		}
		var size int64
		if info, infoErr := entry.Info(); infoErr == nil {
			size = info.Size()
		}
		result.Entries = append(result.Entries, directoryEntry{Path: entryDisplay, Kind: kind, Size: size})
		if recursive && kind == "directory" {
			if err := walkListDirUnconfined(ctx, filepath.Join(fsDir, name), entryDisplay, true, limit, result); err != nil {
				return err
			}
			if result.Truncated {
				return nil
			}
		}
	}
	return nil
}

func grepSearchUnconfined(ctx context.Context, args *grepArguments, options *Options, state *grepState) (toolbroker.ToolResult, error) {
	targetPath := args.Path
	if targetPath == "" {
		targetPath = "."
	}
	fsTarget, err := resolveUnconfinedPath(options.Workspace, targetPath)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	searchCtx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()

	info, err := os.Stat(fsTarget)
	if err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: search %s: %w", safeDisplayName(targetPath), err)
	}
	var walkErr error
	switch {
	case info.IsDir():
		var ig *gitignoreStack
		igRoot := fsTarget
		if state.respectGitignore {
			ig, igRoot = loadUnconfinedAncestorGitignores(fsTarget)
		}
		walkErr = grepWalkUnconfinedDir(searchCtx, fsTarget, targetPath, igRoot, ig, state)
	case info.Mode().IsRegular():
		walkErr = grepScanUnconfinedFile(searchCtx, fsTarget, targetPath, state)
	default:
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "only directories or regular files may be searched")
	}
	if walkErr != nil {
		if errors.Is(walkErr, context.DeadlineExceeded) && searchCtx.Err() != nil && ctx.Err() == nil {
			state.result.Truncated = true
			state.result.TruncatedReason = "search_timeout"
		} else {
			return toolbroker.ToolResult{}, walkErr
		}
	}
	return encodeResult(state.result)
}

func readDirBestEffort(dir string) ([]os.DirEntry, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	return entries, true
}

func readFileBestEffort(path string, limit int64) ([]byte, bool) {
	file, st, err := openUnconfinedReadOnly(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = file.Close() }()
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, limit))
	if err != nil {
		return nil, false
	}
	return data, true
}

func grepWalkUnconfinedDir(ctx context.Context, fsDir, displayDir, igRoot string, ig *gitignoreStack, state *grepState) error {
	if state.stopWalk {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dirEntries, ok := readDirBestEffort(fsDir)
	if !ok {
		return nil
	}
	if state.respectGitignore {
		ig = pushUnconfinedGitignore(igRoot, fsDir, ig)
	}
	slices.SortFunc(dirEntries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	for _, entry := range dirEntries {
		if state.stopWalk {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if state.entriesSeen >= searchMaxDirEntries {
			state.result.Truncated = true
			state.result.TruncatedReason = "max_search_files"
			state.stopWalk = true
			return nil
		}
		state.entriesSeen++
		name := entry.Name()
		if state.skipGit && name == ".git" {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		childFS := filepath.Join(fsDir, name)
		childDisplay := name
		if displayDir != "." && displayDir != "" {
			childDisplay = filepath.ToSlash(filepath.Join(displayDir, name))
		}
		if state.respectGitignore && ig != nil {
			if igRel, relErr := filepath.Rel(igRoot, childFS); relErr == nil && ig.isIgnored(filepath.ToSlash(igRel), entry.IsDir()) {
				continue
			}
		}
		if entry.IsDir() {
			if err := grepWalkUnconfinedDir(ctx, childFS, childDisplay, igRoot, ig, state); err != nil {
				return err
			}
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		if state.include != "" {
			ok, err := matchInclude(state.include, childDisplay, name)
			if err != nil || !ok {
				continue
			}
		}
		if err := grepScanUnconfinedFile(ctx, childFS, childDisplay, state); err != nil {
			return err
		}
	}
	return nil
}

func grepScanUnconfinedFile(ctx context.Context, fsPath, displayPath string, state *grepState) error {
	if state.filesVisited >= searchMaxFiles {
		state.result.Truncated = true
		state.result.TruncatedReason = "max_search_files"
		state.stopWalk = true
		return nil
	}
	if state.bytesScanned >= searchMaxBytes {
		state.result.Truncated = true
		state.result.TruncatedReason = "max_search_bytes"
		state.stopWalk = true
		return nil
	}
	state.filesVisited++
	remaining := searchMaxBytes - state.bytesScanned
	readCap := min(state.perFileCap, remaining)
	if readCap <= 0 {
		state.result.Truncated = true
		state.result.TruncatedReason = "max_search_bytes"
		state.stopWalk = true
		return nil
	}
	data, ok := readFileBestEffort(fsPath, readCap+1)
	if !ok {
		return nil
	}
	if int64(len(data)) > readCap {
		data = data[:readCap]
		state.result.Truncated = true
		if remaining <= state.perFileCap {
			state.result.TruncatedReason = "max_search_bytes"
			state.stopWalk = true
		} else if state.result.TruncatedReason == "" {
			state.result.TruncatedReason = "per_file_cap"
		}
	}
	state.bytesScanned += int64(len(data))
	probeLen := min(len(data), searchBinaryProbeLen)
	if bytes.IndexByte(data[:probeLen], 0) >= 0 {
		return nil
	}
	for i, rawLine := range splitLinesPreserve(data) {
		if err := ctx.Err(); err != nil {
			return err
		}
		lineText := strings.TrimRight(string(rawLine), "\r\n")
		if !state.re.MatchString(lineText) {
			continue
		}
		if len(state.result.Matches) >= state.maxMatches {
			state.result.Truncated = true
			state.result.TruncatedReason = "max_matches"
			state.stopWalk = true
			break
		}
		snippet := string(trimUTF8Bytes([]byte(lineText), searchMaxLineBytes))
		state.result.Matches = append(state.result.Matches, grepMatch{
			Path: displayPath,
			Line: i + 1,
			Text: snippet,
		})
	}
	return nil
}

func findFilesUnconfined(ctx context.Context, args *findArguments, options *Options, state *findState) (toolbroker.ToolResult, error) {
	targetPath := args.Path
	if targetPath == "" {
		targetPath = "."
	}
	fsTarget, err := resolveUnconfinedPath(options.Workspace, targetPath)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	searchCtx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()

	var ig *gitignoreStack
	igRoot := fsTarget
	if state.respectGitignore {
		ig, igRoot = loadUnconfinedAncestorGitignores(fsTarget)
	}
	if err := findWalkUnconfinedDir(searchCtx, fsTarget, targetPath, igRoot, 0, ig, state); err != nil {
		if errors.Is(err, context.DeadlineExceeded) && searchCtx.Err() != nil && ctx.Err() == nil {
			state.result.Truncated = true
			state.result.TruncatedReason = "search_timeout"
		} else {
			return toolbroker.ToolResult{}, err
		}
	}
	return encodeResult(state.result)
}

func findWalkUnconfinedDir(ctx context.Context, fsDir, displayDir, igRoot string, depth int, ig *gitignoreStack, state *findState) error {
	if state.result.Truncated {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var entries []os.DirEntry
	if depth == 0 {
		var err error
		entries, err = os.ReadDir(fsDir)
		if err != nil {
			return fmt.Errorf("filesystem: find %s: %w", safeDisplayName(displayDir), err)
		}
	} else {
		var ok bool
		entries, ok = readDirBestEffort(fsDir)
		if !ok {
			return nil
		}
	}
	if state.respectGitignore {
		ig = pushUnconfinedGitignore(igRoot, fsDir, ig)
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	for _, entry := range entries {
		if state.result.Truncated {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if state.entriesSeen >= searchMaxFiles {
			state.result.Truncated = true
			state.result.TruncatedReason = "max_search_files"
			return nil
		}
		state.entriesSeen++
		name := entry.Name()
		if state.skipGit && name == ".git" {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		childFS := filepath.Join(fsDir, name)
		childDisplay := name
		if displayDir != "." && displayDir != "" {
			childDisplay = filepath.ToSlash(filepath.Join(displayDir, name))
		}
		if state.respectGitignore && ig != nil {
			if igRel, relErr := filepath.Rel(igRoot, childFS); relErr == nil && ig.isIgnored(filepath.ToSlash(igRel), entry.IsDir()) {
				continue
			}
		}
		matched, err := matchInclude(state.pattern, childDisplay, name)
		if err == nil && matched {
			if len(state.result.Files) >= state.maxResults {
				state.result.Truncated = true
				state.result.TruncatedReason = "max_results"
				return nil
			}
			kind := "file"
			if entry.IsDir() {
				kind = "directory"
			}
			var size int64
			if info, infoErr := entry.Info(); infoErr == nil {
				size = info.Size()
			}
			state.result.Files = append(state.result.Files, directoryEntry{
				Path: childDisplay,
				Kind: kind,
				Size: size,
			})
		}
		if entry.IsDir() && depth < state.maxDepth {
			if err := findWalkUnconfinedDir(ctx, childFS, childDisplay, igRoot, depth+1, ig, state); err != nil {
				return err
			}
		}
	}
	return nil
}

func loadUnconfinedAncestorGitignores(startDir string) (stack *gitignoreStack, igRoot string) {
	stack = newGitignoreStack()
	repoRoot := findGitRepoRoot(startDir)
	if repoRoot == "" || repoRoot == startDir {
		return stack, startDir
	}
	rel, err := filepath.Rel(repoRoot, startDir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return stack, startDir
	}
	stack = pushUnconfinedGitignore(repoRoot, repoRoot, stack)
	parts := strings.Split(filepath.ToSlash(rel), "/")
	cur := repoRoot
	for i := range len(parts) - 1 {
		if parts[i] == "" || parts[i] == "." {
			continue
		}
		cur = filepath.Join(cur, parts[i])
		stack = pushUnconfinedGitignore(repoRoot, cur, stack)
	}
	return stack, repoRoot
}

func findGitRepoRoot(startDir string) string {
	cur := filepath.Clean(startDir)
	for range 64 {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
	return ""
}

func pushUnconfinedGitignore(igRoot, fsDir string, stack *gitignoreStack) *gitignoreStack {
	if stack == nil {
		stack = newGitignoreStack()
	}
	fd, err := unix.Open(filepath.Join(fsDir, ".gitignore"), unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return stack
	}
	file := os.NewFile(uintptr(fd), ".gitignore")
	if file == nil {
		_ = unix.Close(fd)
		return stack
	}
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		return stack
	}
	data, err := io.ReadAll(io.LimitReader(file, gitignoreMaxBytes))
	if err != nil {
		return stack
	}
	scopeRel, err := filepath.Rel(igRoot, fsDir)
	if err != nil {
		scopeRel = "."
	}
	return stack.push(filepath.ToSlash(scopeRel), data)
}

func inspectImageUnconfined(ctx context.Context, options *Options, args *inspectImageArguments, sessionID, turnID, detail string) (toolbroker.ToolResult, error) {
	target, err := resolveUnconfinedPath(options.Workspace, args.Path)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	name := safeDisplayName(args.Path)
	file, st, err := openUnconfinedReadOnly(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "file %q does not exist", name))
		}
		return toolbroker.ToolResult{}, notPerformed(ErrorCodePermissionDenied, fmt.Errorf("filesystem: inspect %s: %w", name, err))
	}
	defer func() { _ = file.Close() }()

	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is a directory, not a regular file", name))
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "only regular files may be inspected"))
	}
	if maxBytes := options.Vision.MaxEncodedBytes(); maxBytes > 0 && st.Size > maxBytes {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(vision.ErrorCodeVisionLimitExceeded), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "image exceeds the configured encoded byte limit"))
	}

	hasher := sha256.New()
	part, err := options.Vision.Ingest(ctx, &vision.IngestRequest{
		Content:      io.TeeReader(file, hasher),
		DeclaredMIME: "",
		Filename:     filepath.Base(args.Path),
		SessionID:    sessionID,
		Provenance: vision.Provenance{
			Source:     "tool:inspect_image",
			ExternalID: args.Path,
			SessionID:  sessionID,
			TurnID:     turnID,
		},
	})
	if err != nil {
		return toolbroker.ToolResult{}, mapVisionError(err)
	}
	res, err := buildInspectImageResult("host", args.Path, "", detail, &part)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	if options.TaintTracker != nil {
		if rel, ok := relInsideWorkspace(options.Workspace, target); ok {
			applyReadFileTaint(ctx, options.TaintTracker, rel, hex.EncodeToString(hasher.Sum(nil)), &st, &res)
		}
	}
	return res, nil
}
