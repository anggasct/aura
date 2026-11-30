package sandbox

import (
	"context"
	"io"
	"strings"
	"time"
)

type ProcessOptions struct {
	Stdout       io.Writer
	Stderr       io.Writer
	SetupTimeout time.Duration
}

type processImpl interface {
	done() <-chan struct{}
	wait() Result
	stop(ctx context.Context, grace time.Duration) Result
}

type Process struct {
	impl processImpl
}

func StartProcess(ctx context.Context, spec *Spec, opts ProcessOptions, command string, args ...string) (*Process, error) {
	if ctx == nil {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "context is required")
	}
	if spec == nil {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "sandbox spec is required")
	}
	if err := spec.validate(); err != nil {
		return nil, err
	}
	if spec.AllowNetwork {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "background sandbox process cannot enable network access")
	}
	if strings.TrimSpace(command) == "" {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "command is required")
	}
	impl, err := startProcess(ctx, spec, opts, command, args...)
	if err != nil {
		return nil, err
	}
	return &Process{impl: impl}, nil
}

func (p *Process) Done() <-chan struct{} {
	if p == nil || p.impl == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return p.impl.done()
}

func (p *Process) Wait() Result {
	if p == nil || p.impl == nil {
		return Result{}
	}
	return p.impl.wait()
}

func (p *Process) Stop(ctx context.Context, grace time.Duration) Result {
	if p == nil || p.impl == nil {
		return Result{}
	}
	return p.impl.stop(ctx, grace)
}
