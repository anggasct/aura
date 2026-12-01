package gittools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type resolvedRepo struct {
	canonicalWorkspace string
	subdir             string
	repoDir            string
	topLevel           string
	gitDir             string
	gitCommonDir       string
	ceilingDir         string
}

func resolveWorkspaceRepo(ctx context.Context, runner gitRunner, wsRoot, repoPath string, timeout time.Duration, maxOut int64) (resolvedRepo, error) {
	cleanRepo, err := validateRepoPath(repoPath)
	if err != nil {
		return resolvedRepo{}, Errorf(ErrorCodeInvalidArgument, "%v", err)
	}
	canonicalWS, err := filepath.EvalSymlinks(wsRoot)
	if err != nil {
		return resolvedRepo{}, Wrap(ErrorCodeOutsideWorkspace, "workspace path could not be resolved", err)
	}
	wsInfo, err := os.Stat(canonicalWS)
	if err != nil || !wsInfo.IsDir() {
		return resolvedRepo{}, Errorf(ErrorCodeOutsideWorkspace, "workspace is not an accessible directory")
	}

	opened, err := workspace.OpenDir(canonicalWS, cleanRepo)
	if err != nil {
		if fault.HasCode(err, workspace.ErrorCodeUnsupported) {
			return resolvedRepo{}, Wrap(ErrorCodeCapabilityUnavailable, "workspace git confinement requires Linux", err)
		}
		if fault.HasCode(err, workspace.ErrorCodeOutside) {
			return resolvedRepo{}, Wrap(ErrorCodeOutsideWorkspace, "repo_path is outside the workspace or uses a symlink", err)
		}
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			return resolvedRepo{}, Wrap(ErrorCodeRepoNotFound, "repo_path does not name an existing workspace directory", err)
		}
		return resolvedRepo{}, Wrap(ErrorCodeOutsideWorkspace, "repo_path is not accessible", err)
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

	resolveRepoRelPath := func(rawPath string) (string, error) {
		trimmed := strings.TrimSpace(rawPath)
		if trimmed == "" {
			return "", Errorf(ErrorCodeOutsideWorkspace, "empty git repository path")
		}
		if !filepath.IsAbs(trimmed) {
			trimmed = filepath.Join(resolvedRepoDir, trimmed)
		}
		evaluated, evalErr := filepath.EvalSymlinks(trimmed)
		if evalErr != nil {
			return "", Wrap(ErrorCodeOutsideWorkspace, "git repository path could not be resolved", evalErr)
		}
		if !isWithinRoot(canonicalWS, evaluated) {
			return "", Errorf(ErrorCodeOutsideWorkspace, "git repository path escapes the workspace")
		}
		return evaluated, nil
	}

	topLevel, err := resolveRepoRelPath(lines[0])
	if err != nil {
		return resolvedRepo{}, err
	}
	gitDir, err := resolveRepoRelPath(lines[1])
	if err != nil {
		return resolvedRepo{}, err
	}
	gitCommonDir, err := resolveRepoRelPath(lines[2])
	if err != nil {
		return resolvedRepo{}, err
	}

	return resolvedRepo{
		canonicalWorkspace: canonicalWS,
		subdir:             subdir,
		repoDir:            resolvedRepoDir,
		topLevel:           topLevel,
		gitDir:             gitDir,
		gitCommonDir:       gitCommonDir,
		ceilingDir:         ceilingDir,
	}, nil
}

func verifyPathsWithinRepo(repo *resolvedRepo, paths []string) error {
	for _, p := range paths {
		clean, err := validatePathspec(p, "paths")
		if err != nil {
			return Errorf(ErrorCodeInvalidArgument, "%v", err)
		}
		candidate := filepath.Join(repo.repoDir, filepath.FromSlash(clean))
		relFromWS, err := filepath.Rel(repo.canonicalWorkspace, candidate)
		if err != nil || relFromWS == ".." || strings.HasPrefix(relFromWS, ".."+string(filepath.Separator)) {
			return Errorf(ErrorCodeOutsideWorkspace, "path escapes the workspace")
		}
		parentRel := filepath.ToSlash(filepath.Dir(relFromWS))
		dirRoot, err := workspace.OpenDir(repo.canonicalWorkspace, parentRel)
		if err != nil {
			if fault.HasCode(err, workspace.ErrorCodeUnsupported) {
				return Wrap(ErrorCodeCapabilityUnavailable, "workspace path confinement requires Linux", err)
			}
			if fault.HasCode(err, workspace.ErrorCodeOutside) {
				return Wrap(ErrorCodeOutsideWorkspace, "path escapes the workspace or traverses a symlink", err)
			}
			return Wrap(ErrorCodeInvalidArgument, "path parent directory is not accessible", err)
		}
		info, lstatErr := dirRoot.Lstat(filepath.Base(candidate))
		_ = dirRoot.Close()
		if lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
			target, evalErr := filepath.EvalSymlinks(candidate)
			if evalErr != nil || !isWithinRoot(repo.canonicalWorkspace, target) || !isWithinRoot(repo.topLevel, target) {
				return Errorf(ErrorCodeOutsideWorkspace, "symlink path target escapes the repository or workspace")
			}
		}
	}
	return nil
}
