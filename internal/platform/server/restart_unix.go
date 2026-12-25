//go:build unix

package server

import (
	"context"
	"log/slog"
	"strings"
	"syscall"
)

func replaceProcess(execPath string, execErr error, argv, envv []string, logger *slog.Logger) int {
	return replaceProcessWith(execPath, execErr, argv, envv, logger, syscall.Exec)
}

func replaceProcessWith(
	execPath string,
	execErr error,
	argv, envv []string,
	logger *slog.Logger,
	execFn func(argv0 string, argv, envv []string) error,
) int {
	if logger == nil {
		logger = slog.Default()
	}
	if execErr != nil || strings.TrimSpace(execPath) == "" {
		logger.ErrorContext(context.Background(), "failed to resolve executable for restart",
			"component", "server",
			"error", execErr,
			"exit_code", ExitCodeRestartRequested,
		)
		return ExitCodeRestartRequested
	}
	if err := execFn(execPath, argv, envv); err != nil {
		logger.ErrorContext(context.Background(), "process self-replace failed",
			"component", "server",
			"error", err,
			"exit_code", ExitCodeRestartRequested,
		)
		return ExitCodeRestartRequested
	}
	return 0
}
