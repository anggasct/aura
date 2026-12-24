package selfupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
)

var validServiceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,127}$`)

const (
	maxProbeOutputBytes  = 64 << 10
	verifyExecTimeout    = 10 * time.Second
	readinessPollStep    = 250 * time.Millisecond
	readinessReqTimeout  = 2 * time.Second
	inactivePollStep     = 200 * time.Millisecond
	defaultStopTimeout   = 25 * time.Second
	finalizeReadyTimeout = 30 * time.Second
)

type ServiceController interface {
	IsActive(ctx context.Context, serviceName string) (bool, error)
	Restart(ctx context.Context, serviceName string) error
	WaitReady(ctx context.Context, probeURL string, timeout time.Duration) error
}

type LifecycleServiceController interface {
	ServiceController
	Stop(ctx context.Context, serviceName string) error
	Start(ctx context.Context, serviceName string) error
	ResetFailed(ctx context.Context, serviceName string) error
	WaitInactive(ctx context.Context, serviceName string, timeout time.Duration) error
	WaitReadyMatch(ctx context.Context, probeURL string, timeout time.Duration, expectedVersion, expectedCommit string) (health.ProbeBody, error)
	SpawnWatchdog(ctx context.Context, unitName, backupBinaryPath, configPath string) error
}

type BinaryVerifier interface {
	Verify(ctx context.Context, binaryPath string) (BuildMeta, error)
}

type SystemdController struct {
	client *http.Client
	goos   string
}

func NewSystemdController(client *http.Client) *SystemdController {
	if client == nil {
		client = &http.Client{Timeout: readinessReqTimeout}
	}
	return &SystemdController{
		client: client,
		goos:   runtime.GOOS,
	}
}

func (c *SystemdController) IsActive(ctx context.Context, serviceName string) (bool, error) {
	if c == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "service controller is nil")
	}
	if c.goos != "linux" {
		return false, nil
	}
	if !validServiceNamePattern.MatchString(serviceName) {
		return false, fault.New(ErrorCodeInvalidArgument, "service name is invalid")
	}
	systemctlPath, ok := lookupSystemctl()
	if !ok {
		return false, nil
	}
	cmd := exec.CommandContext(ctx, systemctlPath, "--user", "is-active", "--quiet", "--", serviceName)
	cmd.Env = envWithRuntimeDir(os.Environ(), "")
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	if ctx.Err() != nil {
		return false, fault.Wrap(ErrorCodeSwapFailed, "systemd service check cancelled", ctx.Err())
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return false, nil
	}
	return false, fault.Wrap(ErrorCodeSwapFailed, "failed to check systemd service state", err)
}

func (c *SystemdController) Restart(ctx context.Context, serviceName string) error {
	return c.runSystemctlAction(ctx, "restart", serviceName, ErrorCodeHealthCheckFailed)
}

func (c *SystemdController) Stop(ctx context.Context, serviceName string) error {
	return c.runSystemctlAction(ctx, "stop", serviceName, ErrorCodeSwapFailed)
}

func (c *SystemdController) Start(ctx context.Context, serviceName string) error {
	return c.runSystemctlAction(ctx, "start", serviceName, ErrorCodeHealthCheckFailed)
}

func (c *SystemdController) ResetFailed(ctx context.Context, serviceName string) error {
	if c == nil {
		return fault.New(ErrorCodeInvalidArgument, "service controller is nil")
	}
	if c.goos != "linux" {
		return nil
	}
	if !validServiceNamePattern.MatchString(serviceName) {
		return fault.New(ErrorCodeInvalidArgument, "service name is invalid")
	}
	systemctlPath, ok := lookupSystemctl()
	if !ok {
		return fault.New(ErrorCodeSwapFailed, "systemctl is not installed")
	}
	cmd := exec.CommandContext(ctx, systemctlPath, "--user", "reset-failed", "--", serviceName)
	cmd.Env = envWithRuntimeDir(os.Environ(), "")
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fault.Wrap(ErrorCodeSwapFailed, "reset-failed cancelled", ctx.Err())
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil
		}
		return fault.Wrap(ErrorCodeSwapFailed, "failed to reset-failed "+serviceName, err)
	}
	return nil
}

func (c *SystemdController) WaitInactive(ctx context.Context, serviceName string, timeout time.Duration) error {
	if c == nil {
		return fault.New(ErrorCodeInvalidArgument, "service controller is nil")
	}
	if c.goos != "linux" {
		return nil
	}
	if timeout <= 0 {
		timeout = defaultStopTimeout
	}
	deadline := time.Now().Add(timeout)
	for {
		active, err := c.IsActive(ctx, serviceName)
		if err != nil {
			return err
		}
		if !active {
			return nil
		}
		if time.Now().After(deadline) {
			return fault.New(ErrorCodeSwapFailed, "service did not become inactive before timeout")
		}
		timer := time.NewTimer(inactivePollStep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fault.Wrap(ErrorCodeSwapFailed, "wait for inactive service cancelled", ctx.Err())
		case <-timer.C:
		}
	}
}

func (c *SystemdController) SpawnWatchdog(ctx context.Context, unitName, backupBinaryPath, configPath string) error {
	if c == nil {
		return fault.New(ErrorCodeInvalidArgument, "service controller is nil")
	}
	if c.goos != "linux" {
		return fault.New(ErrorCodeModeUnsupported, "detached systemd watchdog requires linux")
	}
	if !validServiceNamePattern.MatchString(unitName) {
		return fault.New(ErrorCodeInvalidArgument, "watchdog unit name is invalid")
	}
	if strings.TrimSpace(backupBinaryPath) == "" {
		return fault.New(ErrorCodeInvalidArgument, "backup binary path must not be empty")
	}
	systemdRunPath, ok := lookupSystemdRun()
	if !ok {
		return fault.New(ErrorCodeModeUnsupported, "systemd-run is not installed")
	}
	args := []string{
		"--user",
		"--unit=" + unitName,
		"--property=CollectMode=inactive-or-failed",
		"--",
		backupBinaryPath,
	}
	if strings.TrimSpace(configPath) != "" {
		args = append(args, "--config", configPath)
	}
	args = append(args, "update", "--finalize-job")
	cmd := exec.CommandContext(ctx, systemdRunPath, args...)
	cmd.Env = envWithRuntimeDir(os.Environ(), "")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return fault.Wrap(ErrorCodeSwapFailed, "failed to launch detached update watchdog", err)
	}
	return nil
}

func (c *SystemdController) runSystemctlAction(ctx context.Context, action, serviceName string, failCode ErrorCode) error {
	if c == nil {
		return fault.New(ErrorCodeInvalidArgument, "service controller is nil")
	}
	if c.goos != "linux" {
		return nil
	}
	if !validServiceNamePattern.MatchString(serviceName) {
		return fault.New(ErrorCodeInvalidArgument, "service name is invalid")
	}
	systemctlPath, ok := lookupSystemctl()
	if !ok {
		return fault.New(ErrorCodeSwapFailed, "systemctl is not installed")
	}
	cmd := exec.CommandContext(ctx, systemctlPath, "--user", action, "--", serviceName)
	cmd.Env = envWithRuntimeDir(os.Environ(), "")
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return fault.Wrap(failCode, "failed to "+action+" "+serviceName, err)
	}
	return nil
}

func lookupSystemctl() (string, bool) {
	p, err := exec.LookPath("systemctl")
	if err != nil {
		return "", false
	}
	return p, true
}

func lookupSystemdRun() (string, bool) {
	p, err := exec.LookPath("systemd-run")
	if err != nil {
		return "", false
	}
	return p, true
}

func defaultSystemdUnitActive(ctx context.Context, serviceName, runtimeDir string) bool {
	if !validServiceNamePattern.MatchString(serviceName) {
		return false
	}
	systemctlPath, ok := lookupSystemctl()
	if !ok {
		return false
	}
	cmd := exec.CommandContext(ctx, systemctlPath, "--user", "is-active", "--quiet", "--", serviceName)
	cmd.Env = envWithRuntimeDir(os.Environ(), runtimeDir)
	return cmd.Run() == nil
}

func defaultSystemdUnitExecStart(ctx context.Context, serviceName, runtimeDir string) (string, error) {
	if !validServiceNamePattern.MatchString(serviceName) {
		return "", fault.New(ErrorCodeInvalidArgument, "service name is invalid")
	}
	systemctlPath, ok := lookupSystemctl()
	if !ok {
		return "", fault.New(ErrorCodeModeUnsupported, "systemctl is not installed")
	}
	var stdout bytes.Buffer
	cmd := exec.CommandContext(ctx, systemctlPath, "--user", "show", "-p", "ExecStart", "--value", "--", serviceName)
	cmd.Env = envWithRuntimeDir(os.Environ(), runtimeDir)
	cmd.Stdout = &limitedBuffer{buf: &stdout, remaining: maxProbeOutputBytes}
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSpace(stdout.String()), nil
}

func envWithRuntimeDir(base []string, explicitRuntimeDir string) []string {
	runtimeDir := strings.TrimSpace(explicitRuntimeDir)
	if runtimeDir == "" {
		runtimeDir = resolveRuntimeDir(os.Getenv, os.Geteuid, defaultDirOwnedBy)
	}
	if runtimeDir == "" {
		return base
	}
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, entry := range base {
		if strings.HasPrefix(entry, "XDG_RUNTIME_DIR=") {
			out = append(out, "XDG_RUNTIME_DIR="+runtimeDir)
			replaced = true
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, "XDG_RUNTIME_DIR="+runtimeDir)
	}
	return out
}

func (c *SystemdController) WaitReady(ctx context.Context, probeURL string, timeout time.Duration) error {
	_, err := c.WaitReadyMatch(ctx, probeURL, timeout, "", "")
	return err
}

func (c *SystemdController) WaitReadyMatch(ctx context.Context, probeURL string, timeout time.Duration, expectedVersion, expectedCommit string) (health.ProbeBody, error) {
	if c == nil {
		return health.ProbeBody{}, fault.New(ErrorCodeInvalidArgument, "service controller is nil")
	}
	if strings.TrimSpace(probeURL) == "" {
		return health.ProbeBody{}, fault.New(ErrorCodeInvalidArgument, "probe URL must not be empty")
	}
	if timeout <= 0 {
		timeout = defaultReadyTimeout
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		body, err := c.probeOnce(ctx, probeURL)
		if err == nil {
			if matchErr := verifyProbeIdentity(&body, expectedVersion, expectedCommit); matchErr == nil {
				return body, nil
			} else {
				lastErr = matchErr
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return health.ProbeBody{}, fault.Wrap(ErrorCodeHealthCheckFailed, "service did not become ready before timeout", lastErr)
		}
		timer := time.NewTimer(readinessPollStep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return health.ProbeBody{}, fault.Wrap(ErrorCodeHealthCheckFailed, "readiness wait cancelled", ctx.Err())
		case <-timer.C:
		}
	}
}

func verifyProbeIdentity(body *health.ProbeBody, expectedVersion, expectedCommit string) error {
	expVer := strings.TrimSpace(expectedVersion)
	expCommit := strings.TrimSpace(expectedCommit)
	if expVer != "" && strings.TrimSpace(body.Version) != expVer {
		return fmt.Errorf("probe version %q does not match expected %q", body.Version, expVer)
	}
	if expCommit != "" && !commitsMatch(body.Commit, expCommit) {
		return fmt.Errorf("probe commit %q does not match expected %q", body.Commit, expCommit)
	}
	return nil
}

func (c *SystemdController) probeOnce(ctx context.Context, probeURL string) (health.ProbeBody, error) {
	if c.client == nil {
		return health.ProbeBody{}, fault.New(ErrorCodeInvalidArgument, "service controller HTTP client is nil")
	}
	reqCtx, cancel := context.WithTimeout(ctx, readinessReqTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, probeURL, http.NoBody)
	if err != nil {
		return health.ProbeBody{}, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return health.ProbeBody{}, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return health.ProbeBody{}, fmt.Errorf("probe returned status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeOutputBytes))
	if err != nil {
		return health.ProbeBody{}, err
	}
	var body health.ProbeBody
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			return health.ProbeBody{}, fmt.Errorf("invalid probe JSON: %w", err)
		}
	}
	return body, nil
}

type ExecVersionVerifier struct{}

func NewExecVersionVerifier() *ExecVersionVerifier {
	return &ExecVersionVerifier{}
}

func (v *ExecVersionVerifier) Verify(ctx context.Context, binaryPath string) (BuildMeta, error) {
	if v == nil {
		return BuildMeta{}, fault.New(ErrorCodeInvalidArgument, "binary verifier is nil")
	}
	if strings.TrimSpace(binaryPath) == "" {
		return BuildMeta{}, fault.New(ErrorCodeInvalidArgument, "binary path must not be empty")
	}
	execCtx, cancel := context.WithTimeout(ctx, verifyExecTimeout)
	defer cancel()
	var stdout bytes.Buffer
	var runErr error
	for attempt := range 5 {
		stdout.Reset()
		cmd := exec.CommandContext(execCtx, binaryPath, "version", "--json")
		cmd.Stdout = &limitedBuffer{buf: &stdout, remaining: maxProbeOutputBytes}
		runErr = cmd.Run()
		if runErr == nil || !isTextFileBusy(runErr) || attempt == 4 {
			break
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-execCtx.Done():
			timer.Stop()
			runErr = execCtx.Err()
		case <-timer.C:
		}
		if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
			break
		}
	}
	if runErr != nil {
		return BuildMeta{}, fault.Wrap(ErrorCodeBinaryInvalid, "staged binary failed version verification", runErr)
	}
	var payload struct {
		Version  string `json:"version"`
		Commit   string `json:"commit"`
		Built    string `json:"built"`
		Platform string `json:"platform"`
		Profile  string `json:"profile"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		return BuildMeta{}, fault.Wrap(ErrorCodeBinaryInvalid, "staged binary returned invalid version JSON", err)
	}
	if strings.TrimSpace(payload.Version) == "" && strings.TrimSpace(payload.Commit) == "" {
		return BuildMeta{}, fault.New(ErrorCodeBinaryInvalid, "staged binary returned empty version metadata")
	}
	return BuildMeta{
		Version:  strings.TrimSpace(payload.Version),
		Commit:   strings.TrimSpace(payload.Commit),
		Built:    strings.TrimSpace(payload.Built),
		Platform: strings.TrimSpace(payload.Platform),
		Profile:  strings.TrimSpace(payload.Profile),
	}, nil
}

type limitedBuffer struct {
	buf       *bytes.Buffer
	remaining int64
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.remaining <= 0 {
		return len(p), nil
	}
	n := int64(len(p))
	if n > l.remaining {
		_, _ = l.buf.Write(p[:l.remaining])
		l.remaining = 0
		return len(p), nil
	}
	_, _ = l.buf.Write(p)
	l.remaining -= n
	return len(p), nil
}
