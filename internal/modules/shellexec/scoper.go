package shellexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const maxGitConfigHashBytes = 1 << 20

func NewApprovalScoper(store *AllowStore, tracker *workspace.Tracker, wsRoot string) toolbroker.ApprovalScoper {
	return func(ctx context.Context, request *toolbroker.ToolRequest) (toolbroker.ApprovalScope, error) {
		if request == nil || request.ToolName != ToolName {
			return toolbroker.ApprovalScope{}, nil
		}
		var args arguments
		if err := json.Unmarshal(request.Arguments, &args); err != nil {
			return toolbroker.ApprovalScope{}, err
		}
		var ownerRules []AllowRule
		if store != nil {
			rules, err := store.ListActive(ctx)
			if err != nil {
				return toolbroker.ApprovalScope{}, err
			}
			ownerRules = rules
		}
		gitTainted := isGitConfigTainted(ctx, tracker, wsRoot, args.Cwd)
		decision := EvaluateInvocation(args.Command, args.Shell, ownerRules, gitTainted)
		if args.Background && decision.AutoOnTainted {
			decision.AutoOnTainted = false
			decision.AutoOnClean = true
		}
		return toolbroker.ApprovalScope{
			AutoOnTainted: decision.AutoOnTainted,
			AutoOnClean:   decision.AutoOnClean,
			GrantKey:      decision.GrantKey,
			GrantLabel:    decision.GrantLabel,
		}, nil
	}
}

func isGitConfigTainted(ctx context.Context, tracker *workspace.Tracker, wsRoot, cwd string) bool {
	if tracker == nil || tracker.Store() == nil {
		return false
	}
	has, err := tracker.Store().HasRecords(ctx)
	if err != nil {
		return true
	}
	if !has {
		return false
	}
	wide, err := tracker.Store().HasWorkspaceWide(ctx)
	if err != nil || wide {
		return true
	}
	if wsRoot == "" {
		return true
	}
	gitDirs, configFiles := gitConfigCandidates(cwd)
	entries := make([]workspace.DirEntryStat, 0, len(gitDirs)+len(configFiles))
	for _, rel := range gitDirs {
		entries = append(entries, workspace.DirEntryStat{Path: rel})
	}
	for _, rel := range configFiles {
		entries = append(entries, workspace.DirEntryStat{Path: rel})
	}
	matched, err := tracker.CheckListDir(ctx, entries)
	if err != nil || matched {
		return true
	}
	for _, rel := range gitDirs {
		if checkGitDirIsNonDirectory(wsRoot, rel) {
			return true
		}
	}
	for _, rel := range configFiles {
		if checkGitConfigFileTainted(ctx, tracker, wsRoot, rel) {
			return true
		}
	}
	return false
}

func gitConfigCandidates(cwd string) (gitDirs, configFiles []string) {
	addPrefix := func(prefix string) {
		dir := ".git"
		if prefix != "" {
			dir = prefix + "/.git"
		}
		gitDirs = append(gitDirs, dir)
		configFiles = append(configFiles, dir+"/config", dir+"/config.worktree")
	}
	addPrefix("")
	if cwd == "" || workspace.ValidateRelative(cwd) != nil {
		return gitDirs, configFiles
	}
	clean := filepath.ToSlash(filepath.Clean(cwd))
	if clean == "." || clean == "" {
		return gitDirs, configFiles
	}
	parts := strings.Split(clean, "/")
	prefix := ""
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if prefix == "" {
			prefix = part
		} else {
			prefix += "/" + part
		}
		addPrefix(prefix)
	}
	return gitDirs, configFiles
}

func checkGitDirIsNonDirectory(wsRoot, rel string) bool {
	file, err := workspace.OpenRead(wsRoot, rel)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOENT)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return true
	}
	return !info.IsDir()
}

func checkGitConfigFileTainted(ctx context.Context, tracker *workspace.Tracker, wsRoot, rel string) bool {
	file, err := workspace.OpenRead(wsRoot, rel)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOENT)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return true
	}
	if !info.Mode().IsRegular() || info.Size() > maxGitConfigHashBytes {
		return true
	}
	hasher := sha256.New()
	n, err := io.Copy(hasher, io.LimitReader(file, maxGitConfigHashBytes+1))
	if err != nil || n > maxGitConfigHashBytes {
		return true
	}
	dev, ino := int64(-1), int64(-1)
	if raw, ok := info.Sys().(*syscall.Stat_t); ok && raw != nil {
		dev = statToInt64(raw.Dev)
		ino = statToInt64(raw.Ino)
	}
	matched, checkErr := tracker.CheckReadFile(ctx, rel, hex.EncodeToString(hasher.Sum(nil)), dev, ino)
	return checkErr != nil || matched
}

func statToInt64[T ~int32 | ~uint32 | ~int64 | ~uint64](v T) int64 {
	if v < 0 {
		return -1
	}
	u := uint64(v)
	if u > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(u)
}
