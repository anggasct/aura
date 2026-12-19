package sandbox

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

type DesktopSpec struct {
	WorkingDir     string
	ReadOnlyPaths  []string
	ReadWritePaths []string
	AllowEnv       []string
	Limits         Limits
	Command        string
	Args           []string
	SetupTimeout   time.Duration
}

func (s *DesktopSpec) validate() error {
	if s == nil {
		return Errorf(ErrorCodeInvalidArgument, "desktop spec must not be nil")
	}
	if strings.TrimSpace(s.WorkingDir) == "" {
		return Errorf(ErrorCodeInvalidArgument, "working directory must not be empty")
	}
	if strings.TrimSpace(s.Command) == "" {
		return Errorf(ErrorCodeInvalidArgument, "desktop command must not be empty")
	}
	if s.Limits.Timeout <= 0 {
		return Errorf(ErrorCodeInvalidArgument, "timeout must be positive")
	}
	return ProfileDesktop.requireLimits(&s.Limits)
}

type DesktopProcess struct {
	controlIn  io.WriteCloser
	controlOut io.ReadCloser
	listener   net.Listener
	proxyPort  int
	done       chan struct{}
	stderrFn   func() string
	closeOnce  sync.Once
	closeFn    func() error
	closeErr   error
}

func (p *DesktopProcess) ControlWriter() io.WriteCloser {
	if p == nil {
		return nil
	}
	return p.controlIn
}

func (p *DesktopProcess) ControlReader() io.ReadCloser {
	if p == nil {
		return nil
	}
	return p.controlOut
}

func (p *DesktopProcess) Listener() net.Listener {
	if p == nil {
		return nil
	}
	return p.listener
}

func (p *DesktopProcess) ProxyPort() int {
	if p == nil {
		return 0
	}
	return p.proxyPort
}

func (p *DesktopProcess) Done() <-chan struct{} {
	if p == nil {
		return nil
	}
	return p.done
}

func (p *DesktopProcess) Stderr() string {
	if p == nil || p.stderrFn == nil {
		return ""
	}
	return p.stderrFn()
}

func (p *DesktopProcess) Close() error {
	if p == nil {
		return nil
	}
	p.closeOnce.Do(func() {
		if p.closeFn != nil {
			p.closeErr = p.closeFn()
		}
	})
	return p.closeErr
}

func LaunchDesktop(ctx context.Context, spec *DesktopSpec) (*DesktopProcess, error) {
	if ctx == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := spec.validate(); err != nil {
		return nil, err
	}
	primitives, err := negotiate()
	if err != nil {
		return nil, err
	}
	if err := Require(primitives); err != nil {
		return nil, err
	}
	return launchDesktop(ctx, spec)
}
