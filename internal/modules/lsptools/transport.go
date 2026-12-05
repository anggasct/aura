package lsptools

import (
	"context"
	"io"
	"path/filepath"
	"time"

	"github.com/anggasct/aura/internal/platform/sandbox"
)

const (
	sandboxMaxOpenFiles = 256
	sandboxMemoryBytes  = 512 << 20
	sandboxMaxProcesses = 64
	sandboxFileBytes    = 1 << 20
)

type StdioTransport interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Close(ctx context.Context) error
}

type StartTransportFunc func(ctx context.Context, profile *Profile, executable, workspaceRoot string, cfg *Config) (StdioTransport, error)

type bridgeTransport struct {
	bridge *sandbox.Bridge
}

func (b *bridgeTransport) Stdin() io.WriteCloser {
	return b.bridge.Stdin()
}

func (b *bridgeTransport) Stdout() io.ReadCloser {
	return b.bridge.Stdout()
}

func (b *bridgeTransport) Close(ctx context.Context) error {
	if b == nil || b.bridge == nil {
		return nil
	}
	b.bridge.Stop(ctx, 2*time.Second)
	_ = b.bridge.Stdout().Close()
	return nil
}

func buildSandboxSpec(profile *Profile, executable, workspaceRoot string, cfg *Config) *sandbox.Spec {
	readOnly := make([]string, 0, len(profile.ReadOnlyPaths)+2)
	readOnly = append(readOnly, profile.ReadOnlyPaths...)
	readOnly = append(readOnly, workspaceRoot, filepath.Dir(executable))
	maxLifetime := max(time.Duration(cfg.IdleTimeout)*4, time.Hour)
	return &sandbox.Spec{
		Profile:       sandbox.ProfileReadOnly,
		WorkingDir:    workspaceRoot,
		ReadOnlyPaths: readOnly,
		AllowNetwork:  false,
		AllowEnv:      []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/tmp"},
		Limits: sandbox.Limits{
			MemoryBytes:     sandboxMemoryBytes,
			MaxOpenFiles:    sandboxMaxOpenFiles,
			MaxProcesses:    sandboxMaxProcesses,
			MaxCoreSize:     0,
			FileBytes:       sandboxFileBytes,
			MaxOutputBytes:  int64(cfg.MaxMessageBytes),
			Timeout:         maxLifetime,
			NoProcessRlimit: true,
		},
	}
}

func defaultSandboxStarter(ctx context.Context, profile *Profile, executable, workspaceRoot string, cfg *Config) (StdioTransport, error) {
	spec := buildSandboxSpec(profile, executable, workspaceRoot, cfg)
	bridge, err := sandbox.StartBridge(ctx, spec, sandbox.BridgeOptions{
		Stderr:       io.Discard,
		SetupTimeout: time.Duration(cfg.StartupTimeout),
	}, executable, profile.Args...)
	if err != nil {
		return nil, errLSP(ErrorCodeCapabilityUnavailable, "failed to start sandboxed LSP server")
	}
	return &bridgeTransport{bridge: bridge}, nil
}
