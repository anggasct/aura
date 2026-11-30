package sandbox

import (
	"context"
	"io"
	"sync"
	"time"
)

type BridgeOptions struct {
	Stderr       io.Writer
	SetupTimeout time.Duration
}

type Bridge struct {
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	done     chan struct{}
	stopOnce sync.Once
	stopFn   func(ctx context.Context, grace time.Duration)
	result   Result
}

func StartBridge(ctx context.Context, spec *Spec, opts BridgeOptions, command string, args ...string) (*Bridge, error) {
	if ctx == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if spec == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "spec must not be nil")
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
	return startBridge(ctx, spec, opts, command, args...)
}

func (b *Bridge) Stdin() io.WriteCloser {
	if b == nil {
		return nil
	}
	return b.stdin
}

func (b *Bridge) Stdout() io.ReadCloser {
	if b == nil {
		return nil
	}
	return b.stdout
}

func (b *Bridge) Done() <-chan struct{} {
	if b == nil {
		return nil
	}
	return b.done
}

func (b *Bridge) Wait() Result {
	if b == nil {
		return Result{}
	}
	<-b.done
	return b.result
}

func (b *Bridge) Stop(ctx context.Context, grace time.Duration) Result {
	if b == nil {
		return Result{}
	}
	b.stopOnce.Do(func() {
		if b.stopFn != nil {
			b.stopFn(ctx, grace)
		}
	})
	<-b.done
	return b.result
}
