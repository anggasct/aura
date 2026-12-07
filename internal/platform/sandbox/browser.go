package sandbox

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

type BrowserSpec struct {
	WorkingDir     string
	ReadOnlyPaths  []string
	ReadWritePaths []string
	AllowEnv       []string
	Limits         Limits
	Command        string
	Args           []string
	SetupTimeout   time.Duration
}

func (s *BrowserSpec) validate() error {
	if s == nil {
		return Errorf(ErrorCodeInvalidArgument, "browser spec must not be nil")
	}
	if strings.TrimSpace(s.WorkingDir) == "" {
		return Errorf(ErrorCodeInvalidArgument, "working directory must not be empty")
	}
	if strings.TrimSpace(s.Command) == "" {
		return Errorf(ErrorCodeInvalidArgument, "browser command must not be empty")
	}
	if s.Limits.Timeout <= 0 {
		return Errorf(ErrorCodeInvalidArgument, "timeout must be positive")
	}
	return ProfileBrowser.requireLimits(&s.Limits)
}

type BrowserProcess struct {
	cdpIn     io.WriteCloser
	cdpOut    io.ReadCloser
	listener  net.Listener
	proxyPort int
	done      chan struct{}
	stderrFn  func() string
	closeOnce sync.Once
	closeFn   func() error
	closeErr  error
}

func (p *BrowserProcess) CDPWriter() io.WriteCloser {
	if p == nil {
		return nil
	}
	return p.cdpIn
}

func (p *BrowserProcess) CDPReader() io.ReadCloser {
	if p == nil {
		return nil
	}
	return p.cdpOut
}

func (p *BrowserProcess) Listener() net.Listener {
	if p == nil {
		return nil
	}
	return p.listener
}

func (p *BrowserProcess) ProxyPort() int {
	if p == nil {
		return 0
	}
	return p.proxyPort
}

func (p *BrowserProcess) Done() <-chan struct{} {
	if p == nil {
		return nil
	}
	return p.done
}

func (p *BrowserProcess) Stderr() string {
	if p == nil || p.stderrFn == nil {
		return ""
	}
	return p.stderrFn()
}

func (p *BrowserProcess) Close() error {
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

func LaunchBrowser(ctx context.Context, spec *BrowserSpec) (*BrowserProcess, error) {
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
	return launchBrowser(ctx, spec)
}
