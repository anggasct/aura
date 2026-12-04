package sandbox

import (
	"context"
	"strings"
)

func (s *Spec) validateUnconfined() error {
	if strings.TrimSpace(s.WorkingDir) == "" {
		return Errorf(ErrorCodeInvalidArgument, "working directory must not be empty")
	}
	if strings.ContainsRune(s.WorkingDir, 0) {
		return Errorf(ErrorCodeInvalidArgument, "working directory must not contain NUL bytes")
	}
	if strings.ContainsRune(s.Subdir, 0) {
		return Errorf(ErrorCodeInvalidArgument, "subdir must not contain NUL bytes")
	}
	if s.Limits.Timeout <= 0 {
		return Errorf(ErrorCodeInvalidArgument, "timeout must be positive")
	}
	return nil
}

func RunUnconfined(ctx context.Context, spec *Spec, command string, args ...string) (Result, error) {
	if ctx == nil {
		return Result{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if spec == nil {
		return Result{}, Errorf(ErrorCodeInvalidArgument, "spec must not be nil")
	}
	if err := spec.validateUnconfined(); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(command) == "" {
		return Result{}, Errorf(ErrorCodeInvalidArgument, "command must not be empty")
	}
	return runUnconfined(ctx, spec, command, args...)
}

func StartProcessUnconfined(ctx context.Context, spec *Spec, opts ProcessOptions, command string, args ...string) (*Process, error) {
	if ctx == nil {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "context is required")
	}
	if spec == nil {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "sandbox spec is required")
	}
	if err := spec.validateUnconfined(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(command) == "" {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "command is required")
	}
	impl, err := startProcessUnconfined(ctx, spec, opts, command, args...)
	if err != nil {
		return nil, err
	}
	return &Process{impl: impl}, nil
}
