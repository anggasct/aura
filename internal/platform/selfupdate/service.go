package selfupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

var validServiceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,127}$`)

const (
	maxProbeOutputBytes = 64 << 10
	verifyExecTimeout   = 10 * time.Second
	readinessPollStep   = 250 * time.Millisecond
	readinessReqTimeout = 2 * time.Second
)

type ServiceController interface {
	IsActive(ctx context.Context, serviceName string) (bool, error)
	Restart(ctx context.Context, serviceName string) error
	WaitReady(ctx context.Context, probeURL string, timeout time.Duration) error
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
	cmd := exec.CommandContext(ctx, systemctlPath, "--user", "restart", "--", serviceName)
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return fault.Wrap(ErrorCodeHealthCheckFailed, "failed to restart "+serviceName, err)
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

func (c *SystemdController) WaitReady(ctx context.Context, probeURL string, timeout time.Duration) error {
	if c == nil {
		return fault.New(ErrorCodeInvalidArgument, "service controller is nil")
	}
	if strings.TrimSpace(probeURL) == "" {
		return fault.New(ErrorCodeInvalidArgument, "probe URL must not be empty")
	}
	if timeout <= 0 {
		timeout = defaultReadyTimeout
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		if err := c.probeOnce(ctx, probeURL); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fault.Wrap(ErrorCodeHealthCheckFailed, "service did not become ready before timeout", lastErr)
		}
		timer := time.NewTimer(readinessPollStep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fault.Wrap(ErrorCodeHealthCheckFailed, "readiness wait cancelled", ctx.Err())
		case <-timer.C:
		}
	}
}

func (c *SystemdController) probeOnce(ctx context.Context, probeURL string) error {
	if c.client == nil {
		return fault.New(ErrorCodeInvalidArgument, "service controller HTTP client is nil")
	}
	reqCtx, cancel := context.WithTimeout(ctx, readinessReqTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, probeURL, http.NoBody)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return nil
	}
	return fmt.Errorf("probe returned status %d", resp.StatusCode)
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
		if runErr == nil || !errors.Is(runErr, syscall.ETXTBSY) || attempt == 4 {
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
