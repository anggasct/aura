package lsptools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	maxLSPBinaryBytes   int64 = 512 << 20
	maxProbeOutputBytes       = 4096
	maxProbeReasonRunes       = 200
	defaultProbeTimeout       = 3 * time.Second
)

type Profile struct {
	Name           string
	LanguageID     string
	Binary         string
	Args           []string
	ProbeArgs      []string
	ProbeStdio     bool
	Extensions     []string
	ExpectedSHA256 string
	ReadOnlyPaths  []string
}

var reviewedProfiles = []Profile{
	{
		Name:       "go",
		LanguageID: "go",
		Binary:     "gopls",
		Args:       []string{"serve"},
		ProbeArgs:  []string{"version"},
		Extensions: []string{".go"},
	},
	{
		Name:       "typescript",
		LanguageID: "typescript",
		Binary:     "typescript-language-server",
		Args:       []string{"--stdio"},
		ProbeArgs:  []string{"--version"},
		Extensions: []string{".ts", ".tsx", ".js", ".jsx", ".mts", ".cts", ".mjs", ".cjs"},
	},
	{
		Name:       "python",
		LanguageID: "python",
		Binary:     "pyright-langserver",
		Args:       []string{"--stdio"},
		ProbeStdio: true,
		Extensions: []string{".py", ".pyi"},
	},
	{
		Name:       "rust",
		LanguageID: "rust",
		Binary:     "rust-analyzer",
		Args:       nil,
		ProbeArgs:  []string{"--version"},
		Extensions: []string{".rs"},
	},
	{
		Name:       "cpp",
		LanguageID: "cpp",
		Binary:     "clangd",
		Args:       nil,
		ProbeArgs:  []string{"--version"},
		Extensions: []string{".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".hxx"},
	},
	{
		Name:       "bash",
		LanguageID: "shellscript",
		Binary:     "bash-language-server",
		Args:       []string{"start"},
		ProbeArgs:  []string{"--version"},
		Extensions: []string{".sh", ".bash"},
	},
}

func ReviewedProfileNames() []string {
	out := make([]string, len(reviewedProfiles))
	for i := range reviewedProfiles {
		out[i] = reviewedProfiles[i].Name
	}
	return out
}

func LookupProfile(name string) (Profile, bool) {
	return LookupProfileExact(strings.TrimSpace(name))
}

func LookupProfileExact(name string) (Profile, bool) {
	for i := range reviewedProfiles {
		if reviewedProfiles[i].Name != name {
			continue
		}
		p := reviewedProfiles[i]
		p.Args = slices.Clone(p.Args)
		p.ProbeArgs = slices.Clone(p.ProbeArgs)
		p.Extensions = slices.Clone(p.Extensions)
		p.ReadOnlyPaths = slices.Clone(p.ReadOnlyPaths)
		return p, true
	}
	return Profile{}, false
}

func (p *Profile) SupportsFile(filePath string) bool {
	if p == nil || filePath == "" {
		return false
	}
	ext := strings.ToLower(filepath.Ext(filePath))
	return slices.Contains(p.Extensions, ext)
}

func resolveProfileExecutable(p *Profile) (string, error) {
	if p == nil || strings.TrimSpace(p.Binary) == "" {
		return "", errLSP(ErrorCodeCapabilityUnavailable, "reviewed LSP profile is unavailable")
	}
	if strings.Contains(p.Binary, "/") || strings.Contains(p.Binary, "\\") {
		return "", errLSP(ErrorCodeCapabilityUnavailable, "LSP profile binary must be a reviewed executable name")
	}
	found, err := exec.LookPath(p.Binary)
	if err != nil {
		return "", errLSP(ErrorCodeCapabilityUnavailable, fmt.Sprintf("LSP binary %q is not installed", p.Binary))
	}
	resolved, err := filepath.EvalSymlinks(found)
	if err != nil {
		return "", errLSP(ErrorCodeCapabilityUnavailable, fmt.Sprintf("LSP binary %q could not be resolved", p.Binary))
	}
	if !filepath.IsAbs(resolved) {
		return "", errLSP(ErrorCodeCapabilityUnavailable, "LSP binary path must be absolute")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", errLSP(ErrorCodeCapabilityUnavailable, fmt.Sprintf("LSP binary %q is not a regular executable", p.Binary))
	}
	if info.Mode().Perm()&0o002 != 0 {
		return "", errLSP(ErrorCodeCapabilityUnavailable, fmt.Sprintf("LSP binary %q must not be world-writable", p.Binary))
	}
	if p.ExpectedSHA256 != "" {
		if err := verifyFileSHA256(resolved, p.ExpectedSHA256); err != nil {
			return "", err
		}
	}
	return resolved, nil
}

func verifyFileSHA256(path, expectedHex string) error {
	expected := strings.TrimSpace(expectedHex)
	if !isValidSHA256Hex(expected) {
		return errLSP(ErrorCodeInvalidArgument, "LSP binary checksum must be a 64-character hexadecimal SHA-256 digest")
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return errLSP(ErrorCodeCapabilityUnavailable, "open LSP binary directory for checksum verification")
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.Base(path))
	if err != nil {
		return errLSP(ErrorCodeCapabilityUnavailable, "open LSP binary for checksum verification")
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errLSP(ErrorCodeCapabilityUnavailable, "LSP binary must be a regular file for checksum verification")
	}
	if info.Size() > maxLSPBinaryBytes {
		return errLSP(ErrorCodeCapabilityUnavailable, "LSP binary exceeds maximum allowed size")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxLSPBinaryBytes+1))
	if err != nil {
		return errLSP(ErrorCodeCapabilityUnavailable, "hash LSP binary")
	}
	if n > maxLSPBinaryBytes {
		return errLSP(ErrorCodeCapabilityUnavailable, "LSP binary exceeds maximum allowed size")
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, expected) {
		return errLSP(ErrorCodeCapabilityUnavailable, "LSP binary checksum mismatch")
	}
	return nil
}

type limitedProbeBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *limitedProbeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = b.buf.Write(p[:rem])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedProbeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func defaultProfileProber(ctx context.Context, p *Profile, executable string) error {
	return probeProfileExecutable(ctx, p, executable, defaultProbeTimeout)
}

func buildProbeCommand(p *Profile, executable string) *exec.Cmd {
	return buildProbeCommandWithArgs(p, executable, p.ProbeArgs)
}

func buildProbeCommandWithArgs(p *Profile, executable string, args []string) *exec.Cmd {
	cmd := &exec.Cmd{
		Path: executable,
		Args: append([]string{p.Binary}, args...),
		Env:  buildUnconfinedLSPEnv(executable),
	}
	configureUnconfinedProcessGroup(cmd)
	return cmd
}

func probeProfileExecutable(ctx context.Context, p *Profile, executable string, timeout time.Duration) error {
	if p == nil {
		return nil
	}
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	if p.ProbeStdio {
		return probeStdioLSPExecutable(ctx, p, executable, timeout)
	}
	if len(p.ProbeArgs) == 0 {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := buildProbeCommand(p, executable)
	out := &limitedProbeBuffer{limit: maxProbeOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = out

	if err := cmd.Start(); err != nil {
		return errLSP(ErrorCodeServerUnavailable, fmt.Sprintf("LSP profile %q binary %q probe failed: %s", p.Name, p.Binary, sanitizeProbeReason(err.Error())))
	}
	waitErrCh := make(chan error, 1)
	go func() {
		waitErrCh <- cmd.Wait()
	}()

	var waitErr error
	select {
	case waitErr = <-waitErrCh:
	case <-probeCtx.Done():
		killUnconfinedProcessGroup(cmd)
		<-waitErrCh
		return errLSP(ErrorCodeServerUnavailable, fmt.Sprintf("LSP profile %q binary %q probe timed out", p.Name, p.Binary))
	}
	if waitErr != nil {
		reason := sanitizeProbeReason(out.String())
		if reason == "" {
			reason = sanitizeProbeReason(waitErr.Error())
		}
		return errLSP(ErrorCodeServerUnavailable, fmt.Sprintf("LSP profile %q binary %q probe failed: %s", p.Name, p.Binary, reason))
	}
	return nil
}

func probeStdioLSPExecutable(ctx context.Context, p *Profile, executable string, timeout time.Duration) error {
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return errLSP(ErrorCodeServerUnavailable, fmt.Sprintf("LSP profile %q binary %q probe failed: create stdin pipe", p.Name, p.Binary))
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return errLSP(ErrorCodeServerUnavailable, fmt.Sprintf("LSP profile %q binary %q probe failed: create stdout pipe", p.Name, p.Binary))
	}

	stderrBuf := &limitedProbeBuffer{limit: maxProbeOutputBytes}
	cmd := buildProbeCommandWithArgs(p, executable, p.Args)
	cmd.Dir = os.TempDir()
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return errLSP(ErrorCodeServerUnavailable, fmt.Sprintf("LSP profile %q binary %q probe failed: %s", p.Name, p.Binary, sanitizeProbeReason(err.Error())))
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()

	waitCh := make(chan struct{})
	go func() {
		defer close(waitCh)
		_ = cmd.Wait()
	}()

	transport := &unconfinedTransport{
		cmd:    cmd,
		stdin:  stdinW,
		stdout: stdoutR,
		waitCh: waitCh,
	}
	client := newJSONRPCClient(transport, DefaultMaxMessageBytes, nil)

	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	_, initErr := client.Call(probeCtx, "initialize", map[string]any{
		"processId":    nil,
		"rootUri":      nil,
		"capabilities": map[string]any{},
	})
	timedOut := errors.Is(probeCtx.Err(), context.DeadlineExceeded)
	cancel()

	closeCtx, closeCancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	_ = client.Close(closeCtx)
	closeCancel()

	if initErr != nil {
		if timedOut {
			return errLSP(ErrorCodeServerUnavailable, fmt.Sprintf("LSP profile %q binary %q probe timed out", p.Name, p.Binary))
		}
		reason := sanitizeProbeReason(stderrBuf.String())
		if reason == "" {
			reason = sanitizeProbeReason(initErr.Error())
		}
		return errLSP(ErrorCodeServerUnavailable, fmt.Sprintf("LSP profile %q binary %q probe failed: %s", p.Name, p.Binary, reason))
	}
	return nil
}

func sanitizeProbeReason(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		cleaned := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				if r == '\t' {
					return ' '
				}
				return -1
			}
			return r
		}, line)
		cleaned = strings.TrimSpace(cleaned)
		if cleaned == "" {
			continue
		}
		runes := []rune(cleaned)
		if len(runes) > maxProbeReasonRunes {
			return string(runes[:maxProbeReasonRunes]) + "..."
		}
		return cleaned
	}
	return ""
}
