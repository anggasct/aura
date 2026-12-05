package lsptools

import (
	"context"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/sandbox"
)

const (
	sandboxMaxOpenFiles = 1024
	sandboxMemoryBytes  = 2 << 30
	sandboxMaxProcesses = 128
	sandboxFileBytes    = 256 << 20
	sandboxRunDirBytes  = 256 << 20
)

type StdioTransport interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Close(ctx context.Context) error
}

type StartTransportFunc func(ctx context.Context, profile *Profile, executable, workspaceRoot string, cfg *Config) (StdioTransport, error)

type bridgeTransport struct {
	bridge     *sandbox.Bridge
	scratchDir string
	once       sync.Once
}

func (b *bridgeTransport) Stdin() io.WriteCloser {
	return b.bridge.Stdin()
}

func (b *bridgeTransport) Stdout() io.ReadCloser {
	return b.bridge.Stdout()
}

func (b *bridgeTransport) Close(ctx context.Context) error {
	if b == nil {
		return nil
	}
	b.once.Do(func() {
		if b.bridge != nil {
			b.bridge.Stop(ctx, 2*time.Second)
			_ = b.bridge.Stdout().Close()
		}
		if b.scratchDir != "" {
			_ = os.RemoveAll(b.scratchDir)
		}
	})
	return nil
}

type unconfinedTransport struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	waitCh chan struct{}
	once   sync.Once
}

func (u *unconfinedTransport) Stdin() io.WriteCloser { return u.stdin }
func (u *unconfinedTransport) Stdout() io.ReadCloser { return u.stdout }

func (u *unconfinedTransport) Close(ctx context.Context) error {
	if u == nil {
		return nil
	}
	u.once.Do(func() {
		if u.stdin != nil {
			_ = u.stdin.Close()
		}
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-u.waitCh:
		case <-timer.C:
			killUnconfinedProcessGroup(u.cmd)
			<-u.waitCh
		case <-ctx.Done():
			killUnconfinedProcessGroup(u.cmd)
			<-u.waitCh
		}
		if u.stdout != nil {
			_ = u.stdout.Close()
		}
	})
	return nil
}

func buildSandboxSpec(profile *Profile, executable, workspaceRoot, scratchDir string, cfg *Config) *sandbox.Spec {
	readOnly := collectSandboxReadOnlyPaths(profile, executable, workspaceRoot)
	maxLifetime := max(time.Duration(cfg.IdleTimeout)*4, time.Hour)
	return &sandbox.Spec{
		Profile:       sandbox.ProfileBase,
		WorkingDir:    scratchDir,
		ReadOnlyPaths: readOnly,
		AllowNetwork:  false,
		AllowEnv:      buildSandboxEnv(profile, executable, scratchDir),
		Limits: sandbox.Limits{
			MemoryBytes:     sandboxMemoryBytes,
			MaxOpenFiles:    sandboxMaxOpenFiles,
			MaxProcesses:    sandboxMaxProcesses,
			MaxCoreSize:     0,
			FileBytes:       sandboxFileBytes,
			RunDirBytes:     sandboxRunDirBytes,
			MaxOutputBytes:  int64(cfg.MaxMessageBytes),
			Timeout:         maxLifetime,
			NoProcessRlimit: true,
		},
	}
}

func collectSandboxReadOnlyPaths(profile *Profile, executable, workspaceRoot string) []string {
	seen := make(map[string]struct{})
	var out []string
	addPath := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || !filepath.IsAbs(p) {
			return
		}
		clean := filepath.Clean(p)
		if _, dup := seen[clean]; dup {
			return
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	addExistingDir := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || !filepath.IsAbs(p) {
			return
		}
		clean := filepath.Clean(p)
		if clean == string(filepath.Separator) {
			return
		}
		root, err := os.OpenRoot(filepath.Dir(clean))
		if err != nil {
			return
		}
		defer func() { _ = root.Close() }()
		info, err := root.Stat(filepath.Base(clean))
		if err != nil || !info.IsDir() {
			return
		}
		addPath(clean)
	}

	for _, p := range profile.ReadOnlyPaths {
		addExistingDir(p)
	}
	addPath(workspaceRoot)
	addPath(filepath.Dir(executable))

	home, _ := os.UserHomeDir()
	switch profile.Name {
	case "go":
		addExistingDir("/usr/local/go")
		addExistingDir(os.Getenv("GOROOT"))
		gopath := resolveHostGOPATH(home)
		addExistingDir(gopath)
		addExistingDir(resolveHostGOMODCACHE(gopath))
	case "rust":
		if home != "" {
			addExistingDir(filepath.Join(home, ".rustup"))
		}
		addExistingDir(os.Getenv("RUSTUP_HOME"))
		cargoHome := strings.TrimSpace(os.Getenv("CARGO_HOME"))
		if cargoHome == "" && home != "" {
			cargoHome = filepath.Join(home, ".cargo")
		}
		if cargoHome != "" {
			addExistingDir(filepath.Join(cargoHome, "bin"))
			addExistingDir(filepath.Join(cargoHome, "registry"))
			addExistingDir(filepath.Join(cargoHome, "git"))
		}
	case "typescript", "python":
		if home != "" {
			addExistingDir(filepath.Join(home, ".nvm"))
			addExistingDir(filepath.Join(home, ".local", "bin"))
			addExistingDir(filepath.Join(home, ".local", "lib"))
			addExistingDir(filepath.Join(home, ".local", "pipx"))
			addExistingDir(filepath.Join(home, ".local", "share", "virtualenvs"))
		}
		addExistingDir(os.Getenv("NVM_DIR"))
		addExistingDir(os.Getenv("VIRTUAL_ENV"))
	}
	return out
}

func buildSandboxEnv(profile *Profile, executable, scratchDir string) []string {
	home, _ := os.UserHomeDir()
	pathEntries := []string{filepath.Dir(executable)}
	if profile.Name == "go" {
		if goroot := strings.TrimSpace(os.Getenv("GOROOT")); goroot != "" {
			pathEntries = append(pathEntries, filepath.Join(goroot, "bin"))
		}
		pathEntries = append(pathEntries, "/usr/local/go/bin")
	}
	if profile.Name == "rust" && home != "" {
		pathEntries = append(pathEntries, filepath.Join(home, ".cargo", "bin"))
	}
	pathEntries = append(pathEntries, "/usr/local/bin", "/usr/bin", "/bin")

	envMap := map[string]string{
		"PATH":           dedupePath(pathEntries),
		"HOME":           scratchDir,
		"TMPDIR":         scratchDir,
		"XDG_CACHE_HOME": filepath.Join(scratchDir, "cache"),
	}
	switch profile.Name {
	case "go":
		gopath := resolveHostGOPATH(home)
		gomodcache := resolveHostGOMODCACHE(gopath)
		envMap["GOCACHE"] = filepath.Join(scratchDir, "go-build")
		envMap["GOPROXY"] = "off"
		if gopath != "" {
			envMap["GOPATH"] = gopath
		}
		if gomodcache != "" {
			envMap["GOMODCACHE"] = gomodcache
		}
	case "rust":
		if v := strings.TrimSpace(os.Getenv("RUSTUP_HOME")); v != "" {
			envMap["RUSTUP_HOME"] = v
		} else if home != "" {
			envMap["RUSTUP_HOME"] = filepath.Join(home, ".rustup")
		}
		if v := strings.TrimSpace(os.Getenv("CARGO_HOME")); v != "" {
			envMap["CARGO_HOME"] = v
		} else if home != "" {
			envMap["CARGO_HOME"] = filepath.Join(home, ".cargo")
		}
	}
	keys := slices.Sorted(maps.Keys(envMap))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

var safeUnconfinedLSPEnvKeys = []string{
	"HOME",
	"USER",
	"LOGNAME",
	"PATH",
	"LANG",
	"LC_ALL",
	"LC_CTYPE",
	"TERM",
	"TMPDIR",
	"SHELL",
	"XDG_CONFIG_HOME",
	"XDG_DATA_HOME",
	"XDG_CACHE_HOME",
	"XDG_STATE_HOME",
	"GOROOT",
	"GOPATH",
	"GOMODCACHE",
	"GOCACHE",
	"GOPROXY",
	"GOTOOLCHAIN",
	"RUSTUP_HOME",
	"CARGO_HOME",
	"NVM_DIR",
	"VIRTUAL_ENV",
}

func buildUnconfinedLSPEnv(executable string) []string {
	merged := make(map[string]string, len(safeUnconfinedLSPEnvKeys)+1)
	for _, k := range safeUnconfinedLSPEnvKeys {
		if val, ok := os.LookupEnv(k); ok {
			merged[k] = val
		}
	}
	execDir := filepath.Dir(executable)
	pathParts := []string{execDir, "/usr/local/go/bin"}
	if existing := merged["PATH"]; existing != "" {
		pathParts = append(pathParts, filepath.SplitList(existing)...)
	} else {
		pathParts = append(pathParts, "/usr/local/bin", "/usr/bin", "/bin")
	}
	merged["PATH"] = dedupePath(pathParts)
	keys := slices.Sorted(maps.Keys(merged))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out
}

func resolveHostGOPATH(home string) string {
	if v := strings.TrimSpace(os.Getenv("GOPATH")); v != "" {
		parts := filepath.SplitList(v)
		if len(parts) > 0 && filepath.IsAbs(parts[0]) {
			return parts[0]
		}
	}
	if home != "" {
		return filepath.Join(home, "go")
	}
	return ""
}

func resolveHostGOMODCACHE(gopath string) string {
	if v := strings.TrimSpace(os.Getenv("GOMODCACHE")); v != "" && filepath.IsAbs(v) {
		return v
	}
	if gopath != "" {
		return filepath.Join(gopath, "pkg", "mod")
	}
	return ""
}

func dedupePath(parts []string) string {
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return strings.Join(out, string(os.PathListSeparator))
}

func defaultSandboxStarter(ctx context.Context, profile *Profile, executable, workspaceRoot string, cfg *Config) (StdioTransport, error) {
	scratchDir, err := os.MkdirTemp("", "aura-lsp-*")
	if err != nil {
		return nil, errLSP(ErrorCodeCapabilityUnavailable, "failed to create LSP scratch directory")
	}
	if err := os.MkdirAll(filepath.Join(scratchDir, "cache"), 0o700); err != nil {
		_ = os.RemoveAll(scratchDir)
		return nil, errLSP(ErrorCodeCapabilityUnavailable, "failed to initialize LSP scratch cache")
	}
	if err := os.MkdirAll(filepath.Join(scratchDir, "go-build"), 0o700); err != nil {
		_ = os.RemoveAll(scratchDir)
		return nil, errLSP(ErrorCodeCapabilityUnavailable, "failed to initialize LSP build cache")
	}
	spec := buildSandboxSpec(profile, executable, workspaceRoot, scratchDir, cfg)
	bridge, err := sandbox.StartBridge(ctx, spec, sandbox.BridgeOptions{
		Stderr:       io.Discard,
		SetupTimeout: time.Duration(cfg.StartupTimeout),
	}, executable, profile.Args...)
	if err != nil {
		_ = os.RemoveAll(scratchDir)
		return nil, errLSP(ErrorCodeCapabilityUnavailable, "failed to start sandboxed LSP server")
	}
	return &bridgeTransport{bridge: bridge, scratchDir: scratchDir}, nil
}

func defaultUnconfinedStarter(ctx context.Context, profile *Profile, executable, workspaceRoot string, _ *Config) (StdioTransport, error) {
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, errLSP(ErrorCodeCapabilityUnavailable, "failed to create LSP stdin pipe")
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, errLSP(ErrorCodeCapabilityUnavailable, "failed to create LSP stdout pipe")
	}

	cmd := exec.CommandContext(ctx, executable, profile.Args...)
	cmd.Dir = workspaceRoot
	cmd.Env = buildUnconfinedLSPEnv(executable)
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = io.Discard
	configureUnconfinedProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, errLSP(ErrorCodeCapabilityUnavailable, "failed to start LSP server")
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()

	waitCh := make(chan struct{})
	go func() {
		defer close(waitCh)
		_ = cmd.Wait()
	}()
	return &unconfinedTransport{
		cmd:    cmd,
		stdin:  stdinW,
		stdout: stdoutR,
		waitCh: waitCh,
	}, nil
}
