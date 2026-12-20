//go:build linux

package filesystem

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/workspace"
	"golang.org/x/sys/unix"
)

type deleteArguments struct {
	Folder string `json:"folder,omitempty"`
	Path   string `json:"path"`
}

type moveArguments struct {
	Folder      string `json:"folder,omitempty"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Overwrite   bool   `json:"overwrite"`
}

func deleteFile(ctx context.Context, request *toolbroker.ToolRequest, options *Options, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var args deleteArguments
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
		return deleteFileUnconfined(ctx, &args, options)
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, notPerformed("deadline_exceeded", err)
	}
	if err := validateRelativePath(args.Path); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodePathOutsideWorkspace, err)
	}
	if err := rejectTrailingSlashOrEmptyBase(args.Path); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, err)
	}
	root, err := workspace.OpenRoot(options.Workspace)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeWorkspaceUnavailable, err)
	}
	defer func() { _ = unix.Close(root) }()

	parentPath, base := splitParent(args.Path)
	parentFD, err := workspace.OpenBeneath(root, parentPath, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
	if err != nil {
		code, classified := classifyPathFailure("delete", args.Path, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	defer func() { _ = unix.Close(parentFD) }()

	var st unix.Stat_t
	if err := unix.Fstatat(parentFD, base, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "file %q does not exist", args.Path))
		}
		code, classified := classifyPathFailure("delete", args.Path, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
	case unix.S_IFDIR:
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "path %q is a directory; delete_file only deletes regular files", args.Path))
	case unix.S_IFLNK:
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeSymlinkRefused, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "path %q is a symlink; delete_file refuses symlinks", args.Path))
	default:
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "path %q is not a regular file", args.Path))
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, notPerformed("deadline_exceeded", err)
	}
	if err := unix.Unlinkat(parentFD, base, 0); err != nil {
		code, classified := classifyPathFailure("delete", args.Path, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	if err := sysFsync(parentFD); err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: sync directory: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, err
	}
	return encodeResult(deleteResult{
		Path:    filepath.ToSlash(filepath.Clean(args.Path)),
		Deleted: true,
	})
}

func moveFile(ctx context.Context, request *toolbroker.ToolRequest, options *Options, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var args moveArguments
	if err := decodeArguments(request, &args); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	srcOpts, srcPath, srcUnconfined, err := resolveRequestWorkspace(ctx, options, request, args.Folder, args.Source, true)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	dstOpts, dstPath, dstUnconfined, err := resolveRequestWorkspace(ctx, options, request, args.Folder, args.Destination, true)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	if srcUnconfined != dstUnconfined {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodePathOutsideWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "move_file cannot mix confined and unconfined paths"))
	}
	if srcUnconfined {
		args.Source = srcPath
		args.Destination = dstPath
		return moveFileUnconfined(ctx, request, &args, srcOpts)
	}
	if srcOpts.Workspace != dstOpts.Workspace {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodePathOutsideWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "move_file source and destination must reside in the same project folder"))
	}
	options = srcOpts
	args.Source = srcPath
	args.Destination = dstPath
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, notPerformed("deadline_exceeded", err)
	}
	if err := validateRelativePath(args.Source); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodePathOutsideWorkspace, err)
	}
	if err := validateRelativePath(args.Destination); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodePathOutsideWorkspace, err)
	}
	if err := rejectTrailingSlashOrEmptyBase(args.Source); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	if err := rejectTrailingSlashOrEmptyBase(args.Destination); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	cleanSrc := filepath.ToSlash(filepath.Clean(args.Source))
	cleanDst := filepath.ToSlash(filepath.Clean(args.Destination))
	if cleanSrc == cleanDst {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "source and destination paths must differ"))
	}
	if strings.HasPrefix(cleanDst, cleanSrc+"/") {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "cannot move a directory inside itself"))
	}

	root, err := workspace.OpenRoot(options.Workspace)
	if err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeWorkspaceUnavailable, err)
	}
	defer func() { _ = unix.Close(root) }()

	srcParentPath, srcBase := splitParent(cleanSrc)
	srcParentFD, err := workspace.OpenBeneath(root, srcParentPath, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
	if err != nil {
		code, classified := classifyPathFailure("move", cleanSrc, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}
	defer func() { _ = unix.Close(srcParentFD) }()

	var srcSt unix.Stat_t
	if err := unix.Fstatat(srcParentFD, srcBase, &srcSt, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "source %q does not exist", cleanSrc))
		}
		code, classified := classifyPathFailure("move", cleanSrc, err)
		return toolbroker.ToolResult{}, notPerformed(code, classified)
	}

	var srcKind string
	switch srcSt.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		srcKind = "file"
	case unix.S_IFDIR:
		srcKind = "directory"
	case unix.S_IFLNK:
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeSymlinkRefused, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "source %q is a symlink; move_file refuses symlinks", cleanSrc))
	default:
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "source %q is not a regular file or directory", cleanSrc))
	}

	sourceTainted := false
	dirTaintedFiles := map[string]bool(nil)
	if options.TaintTracker != nil {
		needHash, failClosed := preModifyTaintState(ctx, options.TaintTracker, request.Tainted)
		switch srcKind {
		case "file":
			if failClosed {
				sourceTainted = true
			} else if needHash {
				sourceTainted = checkConfinedFileTaint(ctx, srcParentFD, srcBase, cleanSrc, &srcSt, options)
			}
		case "directory":
			if failClosed {
				sourceTainted = true
			} else if needHash {
				dirTaintedFiles = collectConfinedDirTaintedFiles(ctx, root, cleanSrc, options)
			}
		}
	}

	dstParentPath, dstBase := splitParent(cleanDst)
	dstParentFD, createdAny, err := ensureParentDir(root, dstParentPath)
	if err != nil {
		code, classified := classifyPathFailure("move", cleanDst, err)
		if !createdAny {
			return toolbroker.ToolResult{}, notPerformed(code, classified)
		}
		return toolbroker.ToolResult{}, classified
	}
	defer func() { _ = unix.Close(dstParentFD) }()

	maybeNotPerformed := func(code ErrorCode, err error) error {
		if !createdAny {
			return notPerformed(code, err)
		}
		return err
	}

	existed := false
	var dstSt unix.Stat_t
	if statErr := unix.Fstatat(dstParentFD, dstBase, &dstSt, unix.AT_SYMLINK_NOFOLLOW); statErr == nil {
		existed = true
		if !args.Overwrite {
			return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeFileExists, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "destination %q already exists; pass overwrite: true to replace it", cleanDst))
		}
		switch dstSt.Mode & unix.S_IFMT {
		case unix.S_IFREG:
			if srcKind != "file" {
				return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cannot overwrite file %q with directory %q", cleanDst, cleanSrc))
			}
			if dstSt.Nlink > 1 {
				return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeHardLinkRefused, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "hard-linked destinations are not writable"))
			}
		case unix.S_IFDIR:
			if srcKind != "directory" {
				return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "cannot overwrite directory %q with file %q", cleanDst, cleanSrc))
			}
		case unix.S_IFLNK:
			return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeSymlinkRefused, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is a symlink; move_file refuses symlinks", cleanDst))
		default:
			return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is not a regular file or directory", cleanDst))
		}
	} else if !errors.Is(statErr, unix.ENOENT) {
		code, classified := classifyPathFailure("move", cleanDst, statErr)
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
		if errors.Is(err, unix.ENOTEMPTY) || (errors.Is(err, unix.EEXIST) && args.Overwrite && srcKind == "directory") {
			return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "destination directory %q is not empty", cleanDst))
		}
		if errors.Is(err, unix.EEXIST) {
			return toolbroker.ToolResult{}, maybeNotPerformed(ErrorCodeFileExists, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "destination %q already exists; pass overwrite: true to replace it", cleanDst))
		}
		code, classified := classifyPathFailure("move", cleanDst, err)
		return toolbroker.ToolResult{}, maybeNotPerformed(code, classified)
	}
	if err := sysFsync(dstParentFD); err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: sync destination directory: %w", err)
	}
	if err := sysFsync(srcParentFD); err != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: sync source directory: %w", err)
	}

	if options.TaintTracker != nil {
		taintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postWriteTaintTimeout)
		defer cancel()
		if srcKind == "file" {
			if err := options.TaintTracker.OnModifyFile(taintCtx, cleanDst, request.Tainted, sourceTainted, request.TaintSource, request.SessionID); err != nil {
				return toolbroker.ToolResult{}, fmt.Errorf("filesystem: record workspace taint: %w", err)
			}
		} else if srcKind == "directory" && (request.Tainted || sourceTainted || len(dirTaintedFiles) > 0) {
			if err := propagateConfinedDirTaint(taintCtx, root, cleanDst, request, sourceTainted, dirTaintedFiles, options); err != nil {
				return toolbroker.ToolResult{}, fmt.Errorf("filesystem: record workspace taint: %w", err)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, err
	}
	return encodeResult(moveResult{
		Source:      cleanSrc,
		Destination: cleanDst,
		Kind:        srcKind,
		Overwritten: existed,
	})
}

func checkConfinedFileTaint(ctx context.Context, parentFD int, base, cleanPath string, st *unix.Stat_t, options *Options) bool {
	if st.Size > options.MaxFileBytes {
		return true
	}
	fd, err := workspace.OpenBeneath(parentFD, base, uint64(unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK), 0)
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
	matched, checkErr := options.TaintTracker.CheckReadFile(ctx, cleanPath, hex.EncodeToString(hasher.Sum(nil)), dev, ino)
	return checkErr != nil || matched
}

func collectConfinedDirTaintedFiles(ctx context.Context, root int, cleanSrc string, options *Options) map[string]bool {
	tainted := make(map[string]bool)
	var walk func(relDir string, seen *int)
	walk = func(relDir string, seen *int) {
		if *seen >= searchMaxFiles || ctx.Err() != nil {
			return
		}
		entries, _, err := readSortedDirEntries(ctx, root, relDir, searchMaxFiles-*seen)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if *seen >= searchMaxFiles {
				return
			}
			*seen++
			if entry.Mode()&os.ModeSymlink != 0 {
				continue
			}
			childRel := relDir + "/" + entry.Name()
			if entry.IsDir() {
				walk(childRel, seen)
				continue
			}
			if !entry.Mode().IsRegular() {
				continue
			}
			parentRel, base := splitParent(childRel)
			pFD, openErr := workspace.OpenBeneath(root, parentRel, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
			if openErr != nil {
				continue
			}
			var st unix.Stat_t
			statErr := unix.Fstatat(pFD, base, &st, unix.AT_SYMLINK_NOFOLLOW)
			isTainted := statErr != nil || checkConfinedFileTaint(ctx, pFD, base, childRel, &st, options)
			_ = unix.Close(pFD)
			if isTainted {
				subRel := strings.TrimPrefix(childRel, cleanSrc+"/")
				tainted[subRel] = true
			}
		}
	}
	seen := 0
	walk(cleanSrc, &seen)
	return tainted
}

func propagateConfinedDirTaint(ctx context.Context, root int, cleanDst string, request *toolbroker.ToolRequest, forceAll bool, taintedSub map[string]bool, options *Options) error {
	var walk func(relDir string, seen *int) error
	walk = func(relDir string, seen *int) error {
		if *seen >= searchMaxFiles {
			return nil
		}
		entries, _, err := readSortedDirEntries(ctx, root, relDir, searchMaxFiles-*seen)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if *seen >= searchMaxFiles {
				return nil
			}
			*seen++
			if entry.Mode()&os.ModeSymlink != 0 {
				continue
			}
			childRel := relDir + "/" + entry.Name()
			if entry.IsDir() {
				if err := walk(childRel, seen); err != nil {
					return err
				}
				continue
			}
			if !entry.Mode().IsRegular() {
				continue
			}
			subRel := strings.TrimPrefix(childRel, cleanDst+"/")
			if request.Tainted || forceAll || taintedSub[subRel] {
				if err := options.TaintTracker.OnModifyFile(ctx, childRel, request.Tainted, forceAll || taintedSub[subRel], request.TaintSource, request.SessionID); err != nil {
					return err
				}
			}
		}
		return nil
	}
	seen := 0
	return walk(cleanDst, &seen)
}
