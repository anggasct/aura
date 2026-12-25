package server

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

const (
	ExitCodeRestartRequested = 75
	updateModeDesktopSidecar = "desktop_sidecar"
)

var ErrRestartRequested = errors.New("server restart requested")

func ResolveExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err == nil && strings.TrimSpace(resolved) != "" {
		return resolved, nil
	}
	return exe, nil
}

func PerformRestart(execPath string, execErr error, argv, envv []string, updateMode string, logger *slog.Logger) int {
	return performRestartWith(execPath, execErr, argv, envv, updateMode, logger, replaceProcess)
}

func performRestartWith(
	execPath string,
	execErr error,
	argv, envv []string,
	updateMode string,
	logger *slog.Logger,
	replace func(string, error, []string, []string, *slog.Logger) int,
) int {
	if logger == nil {
		logger = slog.Default()
	}
	if strings.EqualFold(strings.TrimSpace(updateMode), updateModeDesktopSidecar) {
		logger.InfoContext(context.Background(), "exiting for desktop sidecar restart",
			"component", "server",
			"exit_code", ExitCodeRestartRequested,
		)
		return ExitCodeRestartRequested
	}
	return replace(execPath, execErr, argv, envv, logger)
}
