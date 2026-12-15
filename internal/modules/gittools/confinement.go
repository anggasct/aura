package gittools

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const maxAlternatesBytes = int64(64 << 10)

type resolvedRepo struct {
	canonicalWorkspace string
	subdir             string
	repoDir            string
	extraGitDir        string
	topLevel           string
	gitDir             string
	gitCommonDir       string
	ceilingDir         string
	unconfined         bool
}

func resolveRepo(ctx context.Context, runner gitRunner, wsRoot, repoPath string, timeout time.Duration, maxOut int64, unconfined, delegatedWorktree bool) (resolvedRepo, error) {
	if !unconfined {
		return resolveWorkspaceRepo(ctx, runner, wsRoot, repoPath, timeout, maxOut, delegatedWorktree)
	}
	if err := validateRepoPathSyntax(repoPath); err != nil {
		return resolvedRepo{}, Errorf(ErrorCodeInvalidArgument, "%v", err)
	}
	var candidate string
	switch {
	case repoPath == "":
		candidate = wsRoot
	case filepath.IsAbs(repoPath):
		candidate = filepath.Clean(repoPath)
	default:
		candidate = filepath.Clean(filepath.Join(wsRoot, filepath.FromSlash(repoPath)))
	}
	info, err := os.Stat(candidate)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			return resolvedRepo{}, Errorf(ErrorCodeRepoNotFound, "repo_path does not name an existing directory")
		}
		return resolvedRepo{}, Errorf(ErrorCodeOutsideWorkspace, "repo_path is not accessible")
	}
	if !info.IsDir() {
		return resolvedRepo{}, Errorf(ErrorCodeRepoNotFound, "repo_path does not name a directory")
	}
	resolvedRepoDir, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		resolvedRepoDir = candidate
	}
	out, err := runner.RunLocal(ctx, &localRunRequest{
		Workspace:      resolvedRepoDir,
		RepoDir:        resolvedRepoDir,
		Unconfined:     true,
		Writable:       false,
		DisableHooks:   true,
		Timeout:        timeout,
		MaxOutputBytes: maxOut,
		Args:           []string{"rev-parse", "--show-toplevel", "--git-dir", "--git-common-dir"},
	})
	if err != nil {
		return resolvedRepo{}, err
	}
	if out.TimedOut {
		return resolvedRepo{}, Errorf(ErrorCodeGitTimedOut, "git repository inspection timed out")
	}
	if out.ExitCode != 0 {
		return resolvedRepo{}, Errorf(ErrorCodeRepoNotFound, "repo_path is not inside a git repository")
	}
	lines := strings.Split(strings.TrimSpace(out.Stdout), "\n")
	if len(lines) < 3 {
		return resolvedRepo{}, Errorf(ErrorCodeRepoNotFound, "git rev-parse returned incomplete repository paths")
	}
	resolveAbs := func(raw string) string {
		trimmed := strings.TrimSpace(raw)
		if !filepath.IsAbs(trimmed) {
			trimmed = filepath.Join(resolvedRepoDir, trimmed)
		}
		if evaluated, evalErr := filepath.EvalSymlinks(trimmed); evalErr == nil {
			return evaluated
		}
		return filepath.Clean(trimmed)
	}
	return resolvedRepo{
		canonicalWorkspace: resolvedRepoDir,
		repoDir:            resolvedRepoDir,
		topLevel:           resolveAbs(lines[0]),
		gitDir:             resolveAbs(lines[1]),
		gitCommonDir:       resolveAbs(lines[2]),
		unconfined:         true,
	}, nil
}

func resolveWorkspaceRepo(ctx context.Context, runner gitRunner, wsRoot, repoPath string, timeout time.Duration, maxOut int64, delegatedWorktree bool) (resolvedRepo, error) {
	cleanRepo, err := validateRepoPath(repoPath)
	if err != nil {
		return resolvedRepo{}, Errorf(ErrorCodeInvalidArgument, "%v", err)
	}
	canonicalWS, err := filepath.EvalSymlinks(wsRoot)
	if err != nil {
		return resolvedRepo{}, Errorf(ErrorCodeOutsideWorkspace, "workspace path could not be resolved")
	}
	wsInfo, err := os.Stat(canonicalWS)
	if err != nil || !wsInfo.IsDir() {
		return resolvedRepo{}, Errorf(ErrorCodeOutsideWorkspace, "workspace is not an accessible directory")
	}
	var extraGitDir string
	if delegatedWorktree {
		if commonDir, ok := workspace.ResolveWorktreeCommonGitDir(canonicalWS); ok {
			extraGitDir = commonDir
		}
	}

	opened, err := workspace.OpenDir(canonicalWS, cleanRepo)
	if err != nil {
		if fault.HasCode(err, workspace.ErrorCodeUnsupported) {
			return resolvedRepo{}, Errorf(ErrorCodeCapabilityUnavailable, "workspace git confinement requires Linux")
		}
		if fault.HasCode(err, workspace.ErrorCodeOutside) {
			return resolvedRepo{}, Errorf(ErrorCodeOutsideWorkspace, "repo_path is outside the workspace or uses a symlink")
		}
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			return resolvedRepo{}, Errorf(ErrorCodeRepoNotFound, "repo_path does not name an existing workspace directory")
		}
		return resolvedRepo{}, Errorf(ErrorCodeOutsideWorkspace, "repo_path is not accessible")
	}
	_ = opened.Close()

	subdir := cleanRepo
	repoDir := filepath.Join(canonicalWS, filepath.FromSlash(cleanRepo))
	if cleanRepo == "." {
		subdir = ""
		repoDir = canonicalWS
	}
	resolvedRepoDir, err := filepath.EvalSymlinks(repoDir)
	if err != nil || !isWithinRoot(canonicalWS, resolvedRepoDir) {
		return resolvedRepo{}, Errorf(ErrorCodeOutsideWorkspace, "repo_path resolves outside the workspace")
	}

	ceilingDir := filepath.Dir(canonicalWS)
	out, err := runner.RunLocal(ctx, &localRunRequest{
		Workspace:      canonicalWS,
		Subdir:         subdir,
		ExtraGitDir:    extraGitDir,
		Writable:       false,
		DisableHooks:   true,
		CeilingDir:     ceilingDir,
		Timeout:        timeout,
		MaxOutputBytes: maxOut,
		Args:           []string{"rev-parse", "--show-toplevel", "--git-dir", "--git-common-dir"},
	})
	if err != nil {
		return resolvedRepo{}, err
	}
	if out.TimedOut {
		return resolvedRepo{}, Errorf(ErrorCodeGitTimedOut, "git repository inspection timed out")
	}
	if out.ExitCode != 0 {
		return resolvedRepo{}, Errorf(ErrorCodeRepoNotFound, "repo_path is not inside a git repository within the workspace")
	}
	lines := strings.Split(strings.TrimSpace(out.Stdout), "\n")
	if len(lines) < 3 {
		return resolvedRepo{}, Errorf(ErrorCodeRepoNotFound, "git rev-parse returned incomplete repository paths")
	}

	resolveRepoRelPath := func(rawPath string, allowExtraGitDir bool) (string, error) {
		trimmed := strings.TrimSpace(rawPath)
		if trimmed == "" {
			return "", Errorf(ErrorCodeOutsideWorkspace, "empty git repository path")
		}
		if !filepath.IsAbs(trimmed) {
			trimmed = filepath.Join(resolvedRepoDir, trimmed)
		}
		evaluated, evalErr := filepath.EvalSymlinks(trimmed)
		if evalErr != nil {
			return "", Errorf(ErrorCodeOutsideWorkspace, "git repository path could not be resolved")
		}
		if !isWithinRoot(canonicalWS, evaluated) && (!allowExtraGitDir || extraGitDir == "" || !isWithinRoot(extraGitDir, evaluated)) {
			return "", Errorf(ErrorCodeOutsideWorkspace, "git repository path escapes the workspace")
		}
		return evaluated, nil
	}

	topLevel, err := resolveRepoRelPath(lines[0], false)
	if err != nil {
		return resolvedRepo{}, err
	}
	gitDir, err := resolveRepoRelPath(lines[1], true)
	if err != nil {
		return resolvedRepo{}, err
	}
	gitCommonDir, err := resolveRepoRelPath(lines[2], true)
	if err != nil {
		return resolvedRepo{}, err
	}

	if err := checkGitConfigIncludes(ctx, runner, canonicalWS, subdir, extraGitDir, ceilingDir, timeout, maxOut); err != nil {
		return resolvedRepo{}, err
	}
	if err := checkGitAlternates(canonicalWS, gitCommonDir, extraGitDir); err != nil {
		return resolvedRepo{}, err
	}

	return resolvedRepo{
		canonicalWorkspace: canonicalWS,
		subdir:             subdir,
		repoDir:            resolvedRepoDir,
		extraGitDir:        extraGitDir,
		topLevel:           topLevel,
		gitDir:             gitDir,
		gitCommonDir:       gitCommonDir,
		ceilingDir:         ceilingDir,
	}, nil
}

func checkGitConfigIncludes(ctx context.Context, runner gitRunner, canonicalWS, subdir, extraGitDir, ceilingDir string, timeout time.Duration, maxOut int64) error {
	out, err := runner.RunLocal(ctx, &localRunRequest{
		Workspace:      canonicalWS,
		Subdir:         subdir,
		ExtraGitDir:    extraGitDir,
		Writable:       false,
		DisableHooks:   true,
		CeilingDir:     ceilingDir,
		Timeout:        timeout,
		MaxOutputBytes: maxOut,
		Args:           []string{"config", "--local", "--get-regexp", `^include(if)?\.`},
	})
	if err != nil {
		return err
	}
	if out.TimedOut {
		return Errorf(ErrorCodeGitTimedOut, "git config inspection timed out")
	}
	if out.ExitCode == 0 && strings.TrimSpace(out.Stdout) != "" {
		return Errorf(ErrorCodeOutsideWorkspace, "repository git config includes are not permitted")
	}
	return nil
}

func checkGitAlternates(canonicalWS, gitCommonDir, extraGitDir string) error {
	altPath := filepath.Join(gitCommonDir, "objects", "info", "alternates")
	openRoot := canonicalWS
	if extraGitDir != "" && !isWithinRoot(canonicalWS, altPath) && isWithinRoot(extraGitDir, altPath) {
		openRoot = extraGitDir
	}
	relAlt, err := filepath.Rel(openRoot, altPath)
	if err != nil || relAlt == ".." || strings.HasPrefix(relAlt, ".."+string(filepath.Separator)) {
		return Errorf(ErrorCodeOutsideWorkspace, "git alternates path escapes the workspace")
	}
	f, err := workspace.OpenRead(openRoot, filepath.ToSlash(relAlt))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			return nil
		}
		if fault.HasCode(err, workspace.ErrorCodeUnsupported) {
			return Errorf(ErrorCodeCapabilityUnavailable, "workspace git confinement requires Linux")
		}
		return Errorf(ErrorCodeOutsideWorkspace, "git alternates file is not accessible within the workspace")
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxAlternatesBytes+1))
	if err != nil || int64(len(raw)) > maxAlternatesBytes {
		return Errorf(ErrorCodeOutsideWorkspace, "git alternates file could not be verified")
	}
	objectsDir := filepath.Join(gitCommonDir, "objects")
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		target := trimmed
		if !filepath.IsAbs(target) {
			target = filepath.Join(objectsDir, target)
		}
		evaluated, evalErr := filepath.EvalSymlinks(target)
		if evalErr != nil || (!isWithinRoot(canonicalWS, evaluated) && (extraGitDir == "" || !isWithinRoot(extraGitDir, evaluated))) {
			return Errorf(ErrorCodeOutsideWorkspace, "git alternates entry escapes the workspace")
		}
	}
	return nil
}

func verifyCommitPaths(repo *resolvedRepo, paths []string) error {
	for _, p := range paths {
		clean, err := validateCommitPathspec(p, "paths")
		if err != nil {
			return Errorf(ErrorCodeInvalidArgument, "%v", err)
		}
		candidate := filepath.Join(repo.repoDir, filepath.FromSlash(clean))
		if repo.unconfined {
			if !isWithinRoot(repo.topLevel, candidate) {
				return Errorf(ErrorCodeOutsideWorkspace, "path escapes the repository")
			}
			info, lstatErr := os.Lstat(candidate)
			if lstatErr != nil {
				if errors.Is(lstatErr, os.ErrNotExist) || errors.Is(lstatErr, syscall.ENOENT) {
					continue
				}
				return Errorf(ErrorCodeOutsideWorkspace, "path could not be inspected")
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return Errorf(ErrorCodeOutsideWorkspace, "symlink paths are not permitted for git_commit")
			}
			if info.IsDir() || !info.Mode().IsRegular() {
				return Errorf(ErrorCodeInvalidArgument, "git_commit paths must name regular files")
			}
			continue
		}
		relFromWS, err := filepath.Rel(repo.canonicalWorkspace, candidate)
		if err != nil || relFromWS == ".." || strings.HasPrefix(relFromWS, ".."+string(filepath.Separator)) {
			return Errorf(ErrorCodeOutsideWorkspace, "path escapes the workspace")
		}
		parentRel := filepath.ToSlash(filepath.Dir(relFromWS))
		dirRoot, err := workspace.OpenDir(repo.canonicalWorkspace, parentRel)
		if err != nil {
			if fault.HasCode(err, workspace.ErrorCodeUnsupported) {
				return Errorf(ErrorCodeCapabilityUnavailable, "workspace path confinement requires Linux")
			}
			if fault.HasCode(err, workspace.ErrorCodeOutside) {
				return Errorf(ErrorCodeOutsideWorkspace, "path escapes the workspace or traverses a symlink")
			}
			return Errorf(ErrorCodeInvalidArgument, "path parent directory is not accessible")
		}
		info, lstatErr := dirRoot.Lstat(filepath.Base(candidate))
		_ = dirRoot.Close()
		if lstatErr != nil {
			if errors.Is(lstatErr, os.ErrNotExist) || errors.Is(lstatErr, syscall.ENOENT) {
				continue
			}
			return Errorf(ErrorCodeOutsideWorkspace, "path could not be inspected within the workspace")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return Errorf(ErrorCodeOutsideWorkspace, "symlink paths are not permitted for git_commit")
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			return Errorf(ErrorCodeInvalidArgument, "git_commit paths must name regular files")
		}
	}
	return nil
}
