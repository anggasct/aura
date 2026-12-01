package gittools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/sandbox"
)

type localRunRequest struct {
	Workspace      string
	Subdir         string
	Writable       bool
	DisableHooks   bool
	CeilingDir     string
	Timeout        time.Duration
	MaxOutputBytes int64
	ExtraConfig    []string
	Args           []string
}

type pushRunRequest struct {
	RepoDir        string
	CeilingDir     string
	Timeout        time.Duration
	MaxOutputBytes int64
	Args           []string
}

type runOutput struct {
	Stdout          string
	Stderr          string
	ExitCode        int
	TimedOut        bool
	Truncated       bool
	StdoutTruncated bool
	StderrTruncated bool
}

type gitRunner interface {
	RunLocal(ctx context.Context, req *localRunRequest) (runOutput, error)
	RunPush(ctx context.Context, req *pushRunRequest) (runOutput, error)
}

type defaultGitRunner struct {
	sandboxRun func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
}

func newDefaultGitRunner() *defaultGitRunner {
	return &defaultGitRunner{sandboxRun: sandbox.Run}
}

func gitHardeningArgs(disableHooks bool) []string {
	args := []string{
		"-c", "protocol.ext.allow=never",
		"-c", "protocol.file.allow=never",
		"-c", "core.fsmonitor=false",
		"-c", "core.pager=cat",
		"-c", "diff.external=",
		"-c", "core.quotePath=false",
	}
	if disableHooks {
		args = append(args, "-c", "core.hooksPath=/dev/null")
	}
	return args
}

func gitBaseEnv(ceilingDir string) []string {
	pathEnv := os.Getenv("PATH")
	if strings.TrimSpace(pathEnv) == "" {
		pathEnv = "/usr/bin:/bin"
	}
	env := []string{
		"PATH=" + pathEnv,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"LC_ALL=C",
	}
	if ceilingDir != "" {
		env = append(env, "GIT_CEILING_DIRECTORIES="+ceilingDir)
	}
	return env
}

func (r *defaultGitRunner) RunLocal(ctx context.Context, req *localRunRequest) (runOutput, error) {
	if req == nil {
		return runOutput{}, Errorf(ErrorCodeInvalidArgument, "local git request must not be nil")
	}
	fullArgs := gitHardeningArgs(req.DisableHooks)
	fullArgs = append(fullArgs, req.ExtraConfig...)
	fullArgs = append(fullArgs, req.Args...)

	var rwPaths []string
	if req.Writable {
		rwPaths = []string{req.Workspace}
	}
	maxOut := req.MaxOutputBytes
	if maxOut <= 0 {
		maxOut = defaultMaxOutputBytes
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	spec := &sandbox.Spec{
		WorkingDir:     req.Workspace,
		Subdir:         req.Subdir,
		ReadWritePaths: rwPaths,
		AllowEnv:       gitBaseEnv(req.CeilingDir),
		AllowNetwork:   false,
		Limits: sandbox.Limits{
			Timeout:        timeout,
			MaxOutputBytes: maxOut,
		},
	}
	runner := r.sandboxRun
	if runner == nil {
		runner = sandbox.Run
	}
	res, err := runner(runCtx, spec, "git", fullArgs...)
	if err != nil {
		return runOutput{}, err
	}
	return runOutput{
		Stdout:          res.Stdout,
		Stderr:          res.Stderr,
		ExitCode:        res.ExitCode,
		TimedOut:        res.TimedOut,
		Truncated:       res.Truncated,
		StdoutTruncated: res.StdoutTruncated,
		StderrTruncated: res.StderrTruncated,
	}, nil
}

func capStringBytes(value string, limit int64) (string, bool) {
	if limit <= 0 || int64(len(value)) <= limit {
		return value, false
	}
	end := int(limit)
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end], true
}

func isWithinRoot(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
