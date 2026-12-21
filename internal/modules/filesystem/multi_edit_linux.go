//go:build linux

package filesystem

import (
	"bytes"
	"context"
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

type multiEditArguments struct {
	Folder string          `json:"folder,omitempty"`
	Edits  []editArguments `json:"edits"`
}

type stagedConfinedFile struct {
	cleanPath     string
	displayPath   string
	parentFD      int
	base          string
	mode          uint32
	content       []byte
	replacements  int
	targetTainted bool
}

type stagedUnconfinedFile struct {
	absPath       string
	workspaceRoot string
	displayPath   string
	mode          uint32
	content       []byte
	replacements  int
}

func multiEdit(ctx context.Context, request *toolbroker.ToolRequest, options *Options, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var args multiEditArguments
	if err := decodeArguments(request, &args); err != nil {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, err)
	}
	if len(args.Edits) == 0 || len(args.Edits) > maxMultiEdits {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "edits must contain between 1 and %d items", maxMultiEdits))
	}
	anyUnconfined := false
	for i := range args.Edits {
		editFolder := args.Edits[i].Folder
		if editFolder == "" {
			editFolder = args.Folder
		}
		_, _, editUnconfined, checkErr := resolveRequestWorkspace(ctx, options, request, editFolder, args.Edits[i].Path, true)
		if checkErr != nil {
			return toolbroker.ToolResult{}, checkErr
		}
		if editUnconfined {
			anyUnconfined = true
		}
	}
	if anyUnconfined {
		return multiEditUnconfined(ctx, request, &args, options)
	}
	return multiEditConfined(ctx, request, &args, options)
}

func applyStagedEdit(existing []byte, edit *editArguments, displayName string, editIndex int, maxFileBytes int64) (updated []byte, replacements int, err error) {
	spanStart, spanEnd := byteSpanForLines(existing, edit.StartLine, edit.EndLine)
	segment := string(existing[spanStart:spanEnd])
	count := strings.Count(segment, edit.Target)
	if count == 0 {
		if edit.StartLine > 0 || edit.EndLine > 0 {
			return nil, 0, notPerformed(ErrorCodeTargetNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "edits[%d]: target text not found in %q within lines %d-%d", editIndex, displayName, edit.StartLine, edit.EndLine))
		}
		return nil, 0, notPerformed(ErrorCodeTargetNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "edits[%d]: target text not found in %q", editIndex, displayName))
	}
	if count > 1 && !edit.ReplaceAll {
		return nil, 0, notPerformed(ErrorCodeTargetAmbiguous, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "edits[%d]: target text matches %d locations in %q; narrow with start_line/end_line or set replace_all", editIndex, count, displayName))
	}
	replacements = 1
	if edit.ReplaceAll {
		replacements = count
	}
	delta := int64(len(edit.Replacement)) - int64(len(edit.Target))
	if delta > 0 {
		remaining := maxFileBytes - int64(len(existing))
		if remaining < 0 || int64(replacements) > remaining/delta {
			return nil, 0, notPerformed(ErrorCodeFileTooLarge, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "edits[%d]: edited file %q exceeds configured limit (%d bytes)", editIndex, displayName, maxFileBytes))
		}
	}
	var replaced string
	if edit.ReplaceAll {
		replaced = strings.ReplaceAll(segment, edit.Target, edit.Replacement)
	} else {
		replaced = strings.Replace(segment, edit.Target, edit.Replacement, 1)
	}
	newLen := int64(spanStart) + int64(len(replaced)) + int64(len(existing)-spanEnd)
	if newLen > maxFileBytes {
		return nil, 0, notPerformed(ErrorCodeFileTooLarge, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "edits[%d]: edited file %q (%d bytes) exceeds configured limit (%d bytes)", editIndex, displayName, newLen, maxFileBytes))
	}
	updated = make([]byte, 0, newLen)
	updated = append(updated, existing[:spanStart]...)
	updated = append(updated, replaced...)
	updated = append(updated, existing[spanEnd:]...)
	return updated, replacements, nil
}

func multiEditConfined(ctx context.Context, request *toolbroker.ToolRequest, args *multiEditArguments, options *Options) (toolbroker.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed("deadline_exceeded", err)
	}
	rootByDir := make(map[string]int, 2)
	defer func() {
		for _, fd := range rootByDir {
			if fd >= 0 {
				_ = unix.Close(fd)
			}
		}
	}()
	openRootFor := func(wsDir string) (int, error) {
		if fd, ok := rootByDir[wsDir]; ok {
			return fd, nil
		}
		fd, err := workspace.OpenRoot(wsDir)
		if err != nil {
			return -1, notPerformed(ErrorCodeWorkspaceUnavailable, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "workspace is unavailable: %v", err))
		}
		rootByDir[wsDir] = fd
		return fd, nil
	}

	needHash, defaultTainted := preModifyTaintState(ctx, options.TaintTracker, request.Tainted)

	stagedByPath := make(map[string]*stagedConfinedFile, len(args.Edits))
	order := make([]*stagedConfinedFile, 0, len(args.Edits))
	defer func() {
		for _, f := range order {
			if f.parentFD >= 0 {
				_ = unix.Close(f.parentFD)
			}
		}
	}()

	totalReplacements := 0
	for i := range args.Edits {
		edit := &args.Edits[i]
		if err := ctx.Err(); err != nil {
			return toolbroker.ToolResult{}, toolbroker.NotPerformed("deadline_exceeded", err)
		}
		editFolder := edit.Folder
		if editFolder == "" {
			editFolder = args.Folder
		}
		editOpts, resolvedPath, editUnconfined, resErr := resolveRequestWorkspace(ctx, options, request, editFolder, edit.Path, true)
		if resErr != nil {
			return toolbroker.ToolResult{}, resErr
		}
		if editUnconfined {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodePathOutsideWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "edits[%d]: cannot mix confined and unconfined edits", i))
		}
		if err := validateRelativePath(resolvedPath); err != nil {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodePathOutsideWorkspace, fmt.Errorf("edits[%d]: %w", i, err))
		}
		if err := rejectTrailingSlashOrEmptyBase(resolvedPath); err != nil {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, fmt.Errorf("edits[%d]: %w", i, err))
		}
		root, rootErr := openRootFor(editOpts.Workspace)
		if rootErr != nil {
			return toolbroker.ToolResult{}, rootErr
		}
		cleanPath := filepath.ToSlash(filepath.Clean(resolvedPath))
		stageKey := editOpts.Workspace + "\x00" + cleanPath
		staged, exists := stagedByPath[stageKey]
		if !exists {
			parentPath, base := splitParent(cleanPath)
			parentFD, openErr := workspace.OpenBeneath(root, parentPath, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
			if openErr != nil {
				code, classified := classifyPathFailure("edit", edit.Path, openErr)
				return toolbroker.ToolResult{}, notPerformed(code, fmt.Errorf("edits[%d]: %w", i, classified))
			}
			target, fileExists, readErr := readEditableTarget(ctx, parentFD, base, options.MaxFileBytes, needHash, true)
			if readErr != nil {
				_ = unix.Close(parentFD)
				return toolbroker.ToolResult{}, readErr
			}
			if !fileExists {
				_ = unix.Close(parentFD)
				return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "edits[%d]: target file %q does not exist; use write_file to create it", i, edit.Path))
			}
			if bytes.IndexByte(target.content, 0) >= 0 {
				_ = unix.Close(parentFD)
				return toolbroker.ToolResult{}, notPerformed(ErrorCodeBinaryFile, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "edits[%d]: binary file %q cannot be edited", i, edit.Path))
			}
			fileTainted := defaultTainted
			if needHash && !fileTainted {
				matched, checkErr := options.TaintTracker.CheckReadFile(ctx, cleanPath, target.sha256Hex, target.dev, target.ino)
				if checkErr != nil || matched {
					fileTainted = true
				}
			}
			staged = &stagedConfinedFile{
				cleanPath:     cleanPath,
				displayPath:   edit.Path,
				parentFD:      parentFD,
				base:          base,
				mode:          target.mode,
				content:       target.content,
				targetTainted: fileTainted,
			}
			stagedByPath[stageKey] = staged
			order = append(order, staged)
		}

		updated, replacements, applyErr := applyStagedEdit(staged.content, edit, edit.Path, i, options.MaxFileBytes)
		if applyErr != nil {
			return toolbroker.ToolResult{}, applyErr
		}
		staged.content = updated
		staged.replacements += replacements
		totalReplacements += replacements
	}

	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed("deadline_exceeded", err)
	}

	results := make([]editResult, 0, len(order))
	for _, staged := range order {
		if err := atomicReplaceWithMode(staged.parentFD, staged.base, staged.content, preserveOwnerMode(staged.mode)); err != nil {
			return toolbroker.ToolResult{}, pathError("edit", staged.displayPath, err)
		}
		if options.TaintTracker != nil {
			taintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postWriteTaintTimeout)
			err := options.TaintTracker.OnModifyFile(taintCtx, staged.cleanPath, request.Tainted, staged.targetTainted, request.TaintSource, request.SessionID)
			cancel()
			if err != nil {
				return toolbroker.ToolResult{}, fmt.Errorf("filesystem: record workspace taint: %w", err)
			}
		}
		results = append(results, editResult{
			Path:         staged.displayPath,
			Replacements: staged.replacements,
			BytesWritten: len(staged.content),
		})
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, err
	}
	return encodeResult(multiEditResult{
		Files:             results,
		TotalEdits:        len(args.Edits),
		TotalReplacements: totalReplacements,
	})
}

func multiEditUnconfined(ctx context.Context, request *toolbroker.ToolRequest, args *multiEditArguments, options *Options) (toolbroker.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed("deadline_exceeded", err)
	}
	stagedByPath := make(map[string]*stagedUnconfinedFile, len(args.Edits))
	order := make([]*stagedUnconfinedFile, 0, len(args.Edits))

	totalReplacements := 0
	for i := range args.Edits {
		edit := &args.Edits[i]
		if err := ctx.Err(); err != nil {
			return toolbroker.ToolResult{}, toolbroker.NotPerformed("deadline_exceeded", err)
		}
		editFolder := edit.Folder
		if editFolder == "" {
			editFolder = args.Folder
		}
		editOpts, resolvedPath, editUnconfined, resErr := resolveRequestWorkspace(ctx, options, request, editFolder, edit.Path, true)
		if resErr != nil {
			return toolbroker.ToolResult{}, resErr
		}
		if !editUnconfined {
			if err := validateRelativePath(resolvedPath); err != nil {
				return toolbroker.ToolResult{}, notPerformed(ErrorCodePathOutsideWorkspace, fmt.Errorf("edits[%d]: %w", i, err))
			}
		}
		if err := rejectTrailingSlashOrEmptyBase(resolvedPath); err != nil {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, fmt.Errorf("edits[%d]: %w", i, err))
		}
		target, err := resolveUnconfinedPath(editOpts.Workspace, resolvedPath)
		if err != nil {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeInvalidArgument, fmt.Errorf("edits[%d]: %w", i, err))
		}
		name := safeDisplayName(edit.Path)
		staged, exists := stagedByPath[target]
		if !exists {
			info, statErr := os.Stat(target)
			if statErr != nil {
				if errors.Is(statErr, os.ErrNotExist) {
					return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "edits[%d]: target file %q does not exist; use write_file to create it", i, name))
				}
				return toolbroker.ToolResult{}, notPerformed(ErrorCodePermissionDenied, fmt.Errorf("filesystem: edits[%d] stat %s: %w", i, name, statErr))
			}
			if info.IsDir() {
				return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "edits[%d]: destination %q is a directory, not a regular file", i, name))
			}
			if !info.Mode().IsRegular() {
				return toolbroker.ToolResult{}, notPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "edits[%d]: destination %q is not a regular file", i, name))
			}
			existing, readErr := readUnconfinedBounded(ctx, target, options.MaxFileBytes)
			if readErr != nil {
				return toolbroker.ToolResult{}, readErr
			}
			if bytes.IndexByte(existing, 0) >= 0 {
				return toolbroker.ToolResult{}, notPerformed(ErrorCodeBinaryFile, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "edits[%d]: binary file %q cannot be edited", i, name))
			}
			staged = &stagedUnconfinedFile{
				absPath:       target,
				workspaceRoot: editOpts.Workspace,
				displayPath:   edit.Path,
				mode:          uint32(info.Mode().Perm()),
				content:       existing,
			}
			stagedByPath[target] = staged
			order = append(order, staged)
		}

		updated, replacements, applyErr := applyStagedEdit(staged.content, edit, name, i, options.MaxFileBytes)
		if applyErr != nil {
			return toolbroker.ToolResult{}, applyErr
		}
		staged.content = updated
		staged.replacements += replacements
		totalReplacements += replacements
	}

	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed("deadline_exceeded", err)
	}

	results := make([]editResult, 0, len(order))
	for _, staged := range order {
		name := safeDisplayName(staged.displayPath)
		parentFD, err := unix.Open(filepath.Dir(staged.absPath), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			code, classified := classifyPathFailure("edit", name, err)
			return toolbroker.ToolResult{}, notPerformed(code, classified)
		}
		writeErr := atomicReplaceUnconfined(parentFD, filepath.Base(staged.absPath), staged.content, staged.mode)
		_ = unix.Close(parentFD)
		if writeErr != nil {
			return toolbroker.ToolResult{}, fmt.Errorf("filesystem: edit %s: %w", name, writeErr)
		}
		if options.TaintTracker != nil && staged.workspaceRoot != "" {
			if rel, ok := relInsideWorkspace(staged.workspaceRoot, staged.absPath); ok {
				taintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postWriteTaintTimeout)
				err := options.TaintTracker.OnModifyFile(taintCtx, rel, request.Tainted, false, request.TaintSource, request.SessionID)
				cancel()
				if err != nil {
					return toolbroker.ToolResult{}, fmt.Errorf("filesystem: record workspace taint: %w", err)
				}
			}
		}
		results = append(results, editResult{
			Path:         staged.displayPath,
			Replacements: staged.replacements,
			BytesWritten: len(staged.content),
		})
	}
	if err := ctx.Err(); err != nil {
		return toolbroker.ToolResult{}, err
	}
	return encodeResult(multiEditResult{
		Files:             results,
		TotalEdits:        len(args.Edits),
		TotalReplacements: totalReplacements,
	})
}
