//go:build !unix

package server

import (
	"context"
	"log/slog"
)

func replaceProcess(_ string, _ error, _, _ []string, logger *slog.Logger) int {
	if logger == nil {
		logger = slog.Default()
	}
	logger.InfoContext(context.Background(), "exiting for supervisor restart",
		"component", "server",
		"exit_code", ExitCodeRestartRequested,
	)
	return ExitCodeRestartRequested
}
