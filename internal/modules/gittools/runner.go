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
	RepoDir        string
	ExtraGitDir    string
	Unconfined     bool
	Writable       bool
	DisableHooks   bool
	CeilingDir     string
	Timeout        time.Duration
	MaxOutputBytes int64
	ExtraConfig    []string
	Args           []string
}

type pushRunRequest struct {
	Workspace       string
	Subdir          string
	RepoDir         string
	Unconfined      bool
	CeilingDir      string
	Timeout         time.Duration
	MaxOutputBytes  int64
	SSHIdentityFile string
	ExtraConfig     []string
	Args            []string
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
	sandboxRun    func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
	unconfinedRun func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
}

func newDefaultGitRunner() *defaultGitRunner {
	return &defaultGitRunner{
		sandboxRun:    sandbox.Run,
		unconfinedRun: sandbox.RunUnconfined,
	}
}

func gitHardeningArgs(disableHooks, allowPushProtocols, readOnly bool, sshIdentityFile string) []string {
	sshCmd := "/usr/bin/ssh -F /dev/null -o BatchMode=yes -o ProxyCommand=none -o StrictHostKeyChecking=yes"
	if allowPushProtocols && sshIdentityFile != "" {
		sshCmd += " -i " + sshIdentityFile + " -o IdentitiesOnly=yes"
	}
	args := []string{
		"-c", "protocol.allow=never",
		"-c", "protocol.ext.allow=never",
		"-c", "protocol.file.allow=never",
		"-c", "core.fsmonitor=false",
		"-c", "core.pager=cat",
		"-c", "diff.external=",
		"-c", "core.quotePath=false",
		"-c", "credential.helper=",
		"-c", "core.askPass=",
		"-c", "push.gpgSign=false",
		"-c", "push.recurseSubmodules=no",
		"-c", "submodule.recurse=false",
		"-c", "http.proxy=",
		"-c", "https.proxy=",
		"-c", "http.followRedirects=false",
		"-c", "http.sslVerify=true",
		"-c", "ssh.variant=ssh",
		"-c", "core.sshCommand=" + sshCmd,
	}
	if allowPushProtocols {
		args = append(args,
			"-c", "protocol.https.allow=always",
			"-c", "protocol.ssh.allow=always",
		)
	}
	if disableHooks {
		args = append(args, "-c", "core.hooksPath=/dev/null")
	}
	if readOnly {
		args = append(args, "-c", "core.attributesFile=/dev/null")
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
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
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
	fullArgs := gitHardeningArgs(req.DisableHooks, false, !req.Writable, "")
	fullArgs = append(fullArgs, req.ExtraConfig...)
	fullArgs = append(fullArgs, req.Args...)

	profile := sandbox.ProfileReadOnly
	var roPaths []string
	var rwPaths []string
	if req.Writable {
		profile = sandbox.ProfileBase
		rwPaths = []string{req.Workspace}
		if req.ExtraGitDir != "" {
			rwPaths = append(rwPaths, req.ExtraGitDir)
		}
	} else if req.ExtraGitDir != "" {
		roPaths = []string{req.ExtraGitDir}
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

	var spec *sandbox.Spec
	var runner func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
	if req.Unconfined {
		workDir := req.RepoDir
		if workDir == "" {
			workDir = req.Workspace
		}
		spec = &sandbox.Spec{
			WorkingDir: workDir,
			AllowEnv:   gitBaseEnv(req.CeilingDir),
			Limits: sandbox.Limits{
				Timeout:        timeout,
				MaxOutputBytes: maxOut,
			},
		}
		runner = r.unconfinedRun
		if runner == nil {
			runner = sandbox.RunUnconfined
		}
	} else {
		spec = &sandbox.Spec{
			Profile:        profile,
			WorkingDir:     req.Workspace,
			Subdir:         req.Subdir,
			ReadOnlyPaths:  roPaths,
			ReadWritePaths: rwPaths,
			AllowEnv:       gitBaseEnv(req.CeilingDir),
			AllowNetwork:   false,
			Limits: sandbox.Limits{
				Timeout:        timeout,
				MaxOutputBytes: maxOut,
			},
		}
		runner = r.sandboxRun
		if runner == nil {
			runner = sandbox.Run
		}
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

func capStringBytes(value string, limit int64) string {
	if limit <= 0 || int64(len(value)) <= limit {
		return value
	}
	end := int(limit)
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end]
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
