package trigger

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	defaultRunnerPath   = "/usr/bin:/bin"
	maxShebangBytes     = 256
	runnerMemoryBytes   = 128 << 20
	runnerMaxProcesses  = 16
	runnerFileBytes     = 4 << 20
	runnerMaxOpenFiles  = 128
	runnerRunDirBytes   = 8 << 20
	stagedScriptSubName = "script"
)

type SandboxRunnerConfig struct {
	Scripts     ScriptSource
	StagingRoot string
	Path        string
	Vault       *secret.Vault
	Now         func() time.Time
	runCmd      func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
}

type SandboxRunner struct {
	scripts     ScriptSource
	stagingRoot string
	path        string
	vault       *secret.Vault
	now         func() time.Time
	runCmd      func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
}

func NewSandboxRunner(cfg *SandboxRunnerConfig) *SandboxRunner {
	if cfg == nil {
		cfg = &SandboxRunnerConfig{}
	}
	stagingRoot := strings.TrimSpace(cfg.StagingRoot)
	if stagingRoot == "" {
		stagingRoot = filepath.Join(os.TempDir(), "aura-trigger-runs")
	}
	if abs, err := filepath.Abs(stagingRoot); err == nil {
		stagingRoot = filepath.Clean(abs)
	} else {
		stagingRoot = filepath.Clean(stagingRoot)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	runCmd := cfg.runCmd
	if runCmd == nil {
		runCmd = sandbox.Run
	}
	return &SandboxRunner{
		scripts:     cfg.Scripts,
		stagingRoot: stagingRoot,
		path:        SanitizeRunnerPath(cfg.Path),
		vault:       cfg.Vault,
		now:         now,
		runCmd:      runCmd,
	}
}

func (r *SandboxRunner) Evaluate(ctx context.Context, spec *Spec, input *Input) Outcome {
	started := r.now()
	elapsed := func() int64 {
		d := r.now().Sub(started).Milliseconds()
		if d < 0 {
			return 0
		}
		return d
	}
	fail := func(code string) Outcome {
		return Outcome{
			Status:     StatusScriptFailed,
			ErrorCode:  code,
			DurationMS: elapsed(),
		}
	}

	if r == nil || r.scripts == nil {
		return fail("skill_unavailable")
	}
	if spec == nil || strings.TrimSpace(spec.SkillID) == "" || ValidateScriptPath(spec.Script) != nil || !ValidSHA256(spec.ScriptSHA256) {
		return fail("invalid_spec")
	}
	mode := spec.Mode
	if mode == "" {
		mode = ModeLLMTurn
	}
	if !ValidMode(mode) {
		return fail("invalid_spec")
	}
	if input == nil {
		input = &Input{Timestamp: r.now().UTC()}
	}

	stdinBytes, err := json.Marshal(input)
	if err != nil {
		return fail("invalid_input")
	}
	if len(stdinBytes) > MaxStdinBytes {
		return fail("input_too_large")
	}

	content, actualSHA256, err := r.scripts.ResolveAndVerify(ctx, spec.SkillID, spec.Script, spec.ScriptSHA256)
	if err != nil {
		if fault.HasCode(err, ErrorCodeDigestMismatch) {
			return fail("digest_mismatch")
		}
		return fail("skill_unavailable")
	}
	sum := sha256.Sum256(content)
	computedHex := hex.EncodeToString(sum[:])
	if computedHex != spec.ScriptSHA256 || (actualSHA256 != "" && actualSHA256 != spec.ScriptSHA256) {
		return fail("digest_mismatch")
	}

	interpreter := ClassifyInterpreter(spec.Script, content)
	if interpreter == "unsupported" {
		return fail("unsupported_interpreter")
	}

	stagingRoot, err := filepath.Abs(r.stagingRoot)
	if err != nil {
		return fail("staging_failed")
	}
	if err := os.MkdirAll(stagingRoot, 0o700); err != nil {
		return fail("staging_failed")
	}
	runDir, err := os.MkdirTemp(stagingRoot, "trigger-*")
	if err != nil {
		return fail("staging_failed")
	}
	roDir := filepath.Join(runDir, "ro")
	scratchDir := filepath.Join(runDir, "scratch")
	chmodRO := func(mode os.FileMode) error {
		root, openErr := os.OpenRoot(runDir)
		if openErr != nil {
			return openErr
		}
		defer func() { _ = root.Close() }()
		f, openErr := root.Open("ro")
		if openErr != nil {
			return openErr
		}
		defer func() { _ = f.Close() }()
		return f.Chmod(mode)
	}
	defer func() {
		_ = chmodRO(0o700)
		_ = os.RemoveAll(runDir)
	}()
	if err := os.Mkdir(roDir, 0o700); err != nil {
		return fail("staging_failed")
	}
	if err := os.Mkdir(scratchDir, 0o700); err != nil {
		return fail("staging_failed")
	}
	stagedPath := filepath.Join(roDir, stagedScriptSubName+path.Ext(spec.Script))
	if err := os.WriteFile(stagedPath, content, 0o400); err != nil {
		return fail("staging_failed")
	}
	if err := chmodRO(0o500); err != nil {
		return fail("staging_failed")
	}

	cmd, argv := BuildInterpreterCommand(interpreter, stagedPath)
	timeout := clampTimeout(spec.Timeout)
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fail("timeout")
		}
		if remaining < timeout {
			timeout = remaining
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	readOnly := make([]string, 0, 6)
	readOnly = append(readOnly, roDir)
	readOnly = append(readOnly, ExistingRuntimeRoots()...)

	sbSpec := &sandbox.Spec{
		Profile:        sandbox.ProfileInterpreter,
		WorkingDir:     scratchDir,
		ReadOnlyPaths:  readOnly,
		ReadWritePaths: nil,
		AllowNetwork:   false,
		AllowEnv: []string{
			"PATH=" + r.path,
			"HOME=" + scratchDir,
			"TMPDIR=" + scratchDir,
		},
		Stdin: stdinBytes,
		Limits: sandbox.Limits{
			Timeout:         timeout,
			CPUTime:         max(time.Second, timeout),
			MemoryBytes:     runnerMemoryBytes,
			MaxProcesses:    runnerMaxProcesses,
			NoProcessRlimit: true,
			FileBytes:       runnerFileBytes,
			MaxOpenFiles:    runnerMaxOpenFiles,
			MaxOutputBytes:  MaxStdoutBytes,
			RunDirBytes:     runnerRunDirBytes,
			MaxCoreSize:     0,
		},
	}

	sbResult, err := r.runCmd(runCtx, sbSpec, cmd, argv...)
	if err != nil {
		if fault.HasCode(err, sandbox.ErrorCodeSandboxUnavailable) {
			return fail("sandbox_unavailable")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fail("timeout")
		}
		return fail("sandbox_failed")
	}

	if code := ClassifySandboxFailure(&sbResult); code != "" {
		return fail(code)
	}
	if sbResult.StdoutTruncated || len(sbResult.Stdout) > MaxStdoutBytes {
		return fail("output_too_large")
	}

	return r.decodeOutcome([]byte(sbResult.Stdout), mode, elapsed())
}

type scriptResponse struct {
	Triggered *bool           `json:"triggered"`
	Summary   string          `json:"summary,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

func (r *SandboxRunner) decodeOutcome(stdout []byte, mode string, durationMS int64) Outcome {
	fail := func(code string) Outcome {
		return Outcome{
			Status:     StatusScriptFailed,
			ErrorCode:  code,
			DurationMS: durationMS,
		}
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fail("invalid_output")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var resp scriptResponse
	if err := dec.Decode(&resp); err != nil {
		return fail("invalid_output")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fail("invalid_output")
	}
	if resp.Triggered == nil {
		return fail("invalid_output")
	}

	summary, truncated := capUTF8(turn.NeutralizeUntrustedMarkers(secret.RedactSensitive(resp.Summary, r.vault)), MaxSummaryBytes)
	if !*resp.Triggered {
		return Outcome{
			Status:     StatusNoop,
			Summary:    summary,
			DurationMS: durationMS,
			Truncated:  truncated,
		}
	}

	var payload json.RawMessage
	if trimmedPayload := bytes.TrimSpace(resp.Payload); len(trimmedPayload) > 0 && !bytes.Equal(trimmedPayload, []byte("null")) {
		if len(trimmedPayload) > MaxPayloadBytes {
			return fail("payload_too_large")
		}
		redacted := turn.NeutralizeUntrustedMarkers(secret.RedactSensitive(string(trimmedPayload), r.vault))
		if len(redacted) > MaxPayloadBytes {
			return fail("payload_too_large")
		}
		if json.Valid([]byte(redacted)) {
			payload = json.RawMessage(redacted)
		} else {
			quoted, err := json.Marshal(redacted)
			if err != nil || len(quoted) > MaxPayloadBytes {
				return fail("payload_too_large")
			}
			payload = json.RawMessage(quoted)
		}
	}

	if mode == ModeDirectBroadcast && strings.TrimSpace(summary) == "" && len(bytes.TrimSpace(payload)) == 0 {
		return fail("empty_broadcast")
	}

	return Outcome{
		Status:     StatusTriggered,
		Summary:    summary,
		Payload:    payload,
		DurationMS: durationMS,
		Truncated:  truncated,
	}
}

func ClassifySandboxFailure(r *sandbox.Result) string {
	switch {
	case r.TimedOut:
		return "timeout"
	case r.OOMKilled:
		return "oom_killed"
	case r.PidsLimited:
		return "pids_limited"
	case r.DiskLimited:
		return "disk_limited"
	case r.FileLimited:
		return "file_limited"
	case r.Terminated || r.Signal > 0:
		return "terminated"
	case r.ExitCode != 0:
		return "exit_nonzero"
	default:
		return ""
	}
}

func clampTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultTimeout
	}
	if d > MaxTimeout {
		return MaxTimeout
	}
	return d
}

func SanitizeRunnerPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return defaultRunnerPath
	}
	return trimmed
}

func ExistingRuntimeRoots() []string {
	candidates := []string{"/usr", "/bin", "/lib", "/lib64", "/sbin"}
	out := make([]string, 0, len(candidates))
	for _, root := range candidates {
		if _, err := os.Stat(root); err == nil {
			out = append(out, root)
		}
	}
	return out
}

func ClassifyInterpreter(relPath string, content []byte) string {
	if !utf8.Valid(content) {
		return "unsupported"
	}
	if len(content) >= 2 && content[0] == '#' && content[1] == '!' {
		firstLine := string(content)
		if idx := strings.IndexByte(firstLine, '\n'); idx >= 0 {
			firstLine = firstLine[:idx]
		}
		firstLine = strings.TrimRight(firstLine, "\r")
		if len(firstLine) > maxShebangBytes {
			return "unsupported"
		}
		for i := range len(firstLine) {
			if firstLine[i] < 0x20 || firstLine[i] > 0x7e {
				return "unsupported"
			}
		}
		switch firstLine {
		case "#!/bin/sh", "#!/usr/bin/env sh":
			return "sh"
		case "#!/bin/bash", "#!/usr/bin/env bash":
			return "bash"
		case "#!/usr/bin/env python3", "#!/usr/bin/python3":
			return "python3"
		case "#!/usr/bin/env node", "#!/usr/bin/node":
			return "node"
		default:
			return "unsupported"
		}
	}
	switch strings.ToLower(path.Ext(relPath)) {
	case ".sh":
		return "sh"
	case ".bash":
		return "bash"
	case ".py":
		return "python3"
	case ".js", ".mjs":
		return "node"
	default:
		return "unsupported"
	}
}

func BuildInterpreterCommand(interpreter, stagedPath string) (cmd string, argv []string) {
	switch interpreter {
	case "sh":
		return "/bin/sh", []string{stagedPath}
	case "bash":
		return "bash", []string{stagedPath}
	case "python3":
		return "python3", []string{"-I", stagedPath}
	case "node":
		return "node", []string{stagedPath}
	default:
		return "", nil
	}
}
