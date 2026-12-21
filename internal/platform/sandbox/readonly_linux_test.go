//go:build linux

package sandbox

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"golang.org/x/sys/unix"
)

func TestProfileReadOnlyBlocksWorkspaceWrites(t *testing.T) {
	ws := t.TempDir()

	invalidSpec := &Spec{
		Profile:        ProfileReadOnly,
		WorkingDir:     ws,
		ReadWritePaths: []string{ws},
		Limits:         Limits{Timeout: 5 * time.Second},
	}
	if err := invalidSpec.validate(); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("validate(ProfileReadOnly with ReadWritePaths) = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	primitives, err := Negotiate()
	if err != nil {
		t.Fatalf("Negotiate: %v", err)
	}
	target := filepath.Join(ws, "blocked.txt")
	spec := &Spec{
		Profile:    ProfileReadOnly,
		WorkingDir: ws,
		AllowEnv:   []string{"PATH=/usr/bin:/bin"},
		Limits: Limits{
			Timeout:        5 * time.Second,
			MaxOutputBytes: 4096,
		},
	}
	res, runErr := Run(t.Context(), spec, "/bin/sh", "-c", "printf 'nope' > blocked.txt")
	if Require(primitives) != nil {
		if !fault.HasCode(runErr, ErrorCodeSandboxUnavailable) {
			t.Fatalf("Run without primitives = %v, want %s", runErr, ErrorCodeSandboxUnavailable)
		}
		return
	}
	if runErr != nil {
		t.Fatalf("Run(ProfileReadOnly): %v", runErr)
	}
	if res.ExitCode == 0 || res.Signal != 0 || res.ExitCode == 128+int(unix.SIGSYS) {
		t.Fatalf("unexpected ProfileReadOnly write result: exit=%d signal=%d stderr=%q", res.ExitCode, res.Signal, res.Stderr)
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatalf("blocked.txt should not exist after ProfileReadOnly write attempt (stat err: %v)", statErr)
	}
}

func TestWorkingDirReadOnlyMixedMultiRootLandlockHelper(t *testing.T) {
	if os.Getenv("AURA_LANDLOCK_MIXED_HELPER") != "1" {
		return
	}
	docs := os.Getenv("AURA_LL_DOCS")
	code := os.Getenv("AURA_LL_CODE")
	outside := os.Getenv("AURA_LL_OUTSIDE")

	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		t.Fatalf("PR_SET_NO_NEW_PRIVS: %v", err)
	}
	spec := &Spec{
		Profile:            ProfileBase,
		WorkingDir:         docs,
		WorkingDirReadOnly: true,
		ReadWritePaths:     []string{code},
	}
	if err := applyLandlock(spec); err != nil {
		t.Fatalf("applyLandlock: %v", err)
	}

	gotDocs, err := os.ReadFile(filepath.Join(docs, "readme.txt"))
	if err != nil {
		t.Fatalf("read docs/readme.txt under WorkingDirReadOnly: %v", err)
	}
	if string(gotDocs) != "docs-canary" {
		t.Fatalf("docs/readme.txt = %q, want %q", string(gotDocs), "docs-canary")
	}

	if err := os.WriteFile(filepath.Join(code, "written.txt"), []byte("code-ok"), 0o600); err != nil {
		t.Fatalf("write code/written.txt in ReadWritePaths: %v", err)
	}

	if err := os.WriteFile(filepath.Join(docs, "mutated.txt"), []byte("nope"), 0o600); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("write docs/mutated.txt = %v, want permission denied", err)
	}

	if _, err := os.ReadFile(filepath.Join(outside, "secret.txt")); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("read outside/secret.txt = %v, want permission denied", err)
	}

	if err := os.WriteFile(filepath.Join(outside, "mutated.txt"), []byte("nope"), 0o600); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("write outside/mutated.txt = %v, want permission denied", err)
	}
}

func mixedMultiRootShellScript(code, outside string) string {
	return "IFS= read -r line < readme.txt; [ -n \"$line\" ] && printf '%s' \"$line\" && printf 'run-ok' > '" +
		filepath.Join(code, "run.txt") +
		"' && ! (printf 'nope' > blocked.txt) 2>/dev/null && ! (exec < '" +
		filepath.Join(outside, "secret.txt") +
		"') 2>/dev/null"
}

func TestWorkingDirReadOnlyMixedMultiRootShellHelper(t *testing.T) {
	if os.Getenv("AURA_LANDLOCK_MIXED_SHELL_HELPER") != "1" {
		return
	}
	runtime.LockOSThread()
	docs := os.Getenv("AURA_LL_DOCS")
	code := os.Getenv("AURA_LL_CODE")
	outside := os.Getenv("AURA_LL_OUTSIDE")

	t.Chdir(docs)
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		t.Fatalf("PR_SET_NO_NEW_PRIVS: %v", err)
	}
	spec := &Spec{
		Profile:            ProfileBase,
		WorkingDir:         docs,
		WorkingDirReadOnly: true,
		ReadWritePaths:     []string{code},
	}
	if err := applyLandlock(spec); err != nil {
		t.Fatalf("applyLandlock: %v", err)
	}
	if err := applySeccomp(ProfileBase); err != nil {
		t.Fatalf("applySeccomp: %v", err)
	}
	script := mixedMultiRootShellScript(code, outside)
	if err := unix.Exec("/bin/sh", []string{"/bin/sh", "-c", script}, []string{"PATH=/usr/bin:/bin"}); err != nil {
		t.Fatalf("exec /bin/sh: %v", err)
	}
}

func TestWorkingDirReadOnlyMixedMultiRootLandlock(t *testing.T) {
	docs := t.TempDir()
	code := t.TempDir()
	outside := t.TempDir()

	if err := os.WriteFile(filepath.Join(docs, "readme.txt"), []byte("docs-canary"), 0o600); err != nil {
		t.Fatalf("seed docs/readme.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside-secret"), 0o600); err != nil {
		t.Fatalf("seed outside/secret.txt: %v", err)
	}

	mixedSpec := &Spec{
		Profile:            ProfileBase,
		WorkingDir:         docs,
		WorkingDirReadOnly: true,
		ReadWritePaths:     []string{code},
		Limits:             Limits{Timeout: 5 * time.Second},
	}
	if err := mixedSpec.validate(); err != nil {
		t.Fatalf("validate mixed WorkingDirReadOnly spec: %v", err)
	}

	encoded, err := json.Marshal(childConfig{
		Profile:            mixedSpec.Profile,
		WorkingDir:         mixedSpec.WorkingDir,
		WorkingDirReadOnly: mixedSpec.WorkingDirReadOnly,
		ReadWritePaths:     mixedSpec.ReadWritePaths,
	})
	if err != nil {
		t.Fatalf("marshal childConfig: %v", err)
	}
	var decoded childConfig
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal childConfig: %v", err)
	}
	if !decoded.WorkingDirReadOnly {
		t.Fatalf("decoded childConfig.WorkingDirReadOnly = false, want true")
	}

	t.Run("kernel landlock enforces RO primary with RW sibling and denies outside", func(t *testing.T) {
		if !landlockAvailable() {
			if err := applyLandlock(mixedSpec); !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
				t.Fatalf("applyLandlock without kernel support = %v, want %s", err, ErrorCodeSandboxInitFailed)
			}
			return
		}
		cmd := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run=^TestWorkingDirReadOnlyMixedMultiRootLandlockHelper$", "-test.v")
		cmd.Env = append(os.Environ(),
			"AURA_LANDLOCK_MIXED_HELPER=1",
			"AURA_LL_DOCS="+docs,
			"AURA_LL_CODE="+code,
			"AURA_LL_OUTSIDE="+outside,
		)
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("landlock helper failed: %v\n%s", runErr, string(out))
		}
		gotCode, err := os.ReadFile(filepath.Join(code, "written.txt"))
		if err != nil {
			t.Fatalf("read written sibling file: %v", err)
		}
		if string(gotCode) != "code-ok" {
			t.Fatalf("code/written.txt = %q, want %q", string(gotCode), "code-ok")
		}
		if _, statErr := os.Stat(filepath.Join(docs, "mutated.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("docs/mutated.txt should not exist (stat err: %v)", statErr)
		}
		if _, statErr := os.Stat(filepath.Join(outside, "mutated.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("outside/mutated.txt should not exist (stat err: %v)", statErr)
		}
	})

	t.Run("kernel landlock and base seccomp execute mixed RO/RW shell script", func(t *testing.T) {
		if !landlockAvailable() || !seccompAvailable() {
			return
		}
		shellCode := t.TempDir()
		cmd := exec.CommandContext(t.Context(), "/proc/self/exe", "-test.run=^TestWorkingDirReadOnlyMixedMultiRootShellHelper$")
		cmd.Env = append(os.Environ(),
			"AURA_LANDLOCK_MIXED_SHELL_HELPER=1",
			"AURA_LL_DOCS="+docs,
			"AURA_LL_CODE="+shellCode,
			"AURA_LL_OUTSIDE="+outside,
		)
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("landlock+seccomp shell helper failed: %v\n%s", runErr, string(out))
		}
		if !strings.Contains(string(out), "docs-canary") {
			t.Fatalf("shell helper output = %q, want docs-canary", string(out))
		}
		if _, statErr := os.Stat(filepath.Join(docs, "blocked.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("docs/blocked.txt should not exist (stat err: %v)", statErr)
		}
		gotRun, err := os.ReadFile(filepath.Join(shellCode, "run.txt"))
		if err != nil || string(gotRun) != "run-ok" {
			t.Fatalf("shellCode/run.txt = (%q, %v), want %q", string(gotRun), err, "run-ok")
		}
	})

	t.Run("full Run enforces WorkingDirReadOnly when host primitives exist", func(t *testing.T) {
		primitives, err := Negotiate()
		if err != nil {
			t.Fatalf("Negotiate: %v", err)
		}
		runSpec := &Spec{
			Profile:            ProfileBase,
			WorkingDir:         docs,
			WorkingDirReadOnly: true,
			ReadWritePaths:     []string{code},
			AllowEnv:           []string{"PATH=/usr/bin:/bin"},
			Limits: Limits{
				Timeout:        5 * time.Second,
				MaxOutputBytes: 4096,
			},
		}
		script := mixedMultiRootShellScript(code, outside)
		res, runErr := Run(t.Context(), runSpec, "/bin/sh", "-c", script)
		if Require(primitives) != nil {
			if !fault.HasCode(runErr, ErrorCodeSandboxUnavailable) {
				t.Fatalf("Run without primitives = %v, want %s", runErr, ErrorCodeSandboxUnavailable)
			}
			return
		}
		if runErr != nil {
			t.Fatalf("Run(WorkingDirReadOnly): %v", runErr)
		}
		if res.Signal != 0 || res.ExitCode != 0 || !strings.Contains(res.Stdout, "docs-canary") {
			t.Fatalf("unexpected Run result: exit=%d signal=%d stdout=%q stderr=%q", res.ExitCode, res.Signal, res.Stdout, res.Stderr)
		}
		if _, statErr := os.Stat(filepath.Join(docs, "blocked.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("docs/blocked.txt should not exist (stat err: %v)", statErr)
		}
		gotRun, err := os.ReadFile(filepath.Join(code, "run.txt"))
		if err != nil || string(gotRun) != "run-ok" {
			t.Fatalf("code/run.txt = (%q, %v), want %q", string(gotRun), err, "run-ok")
		}
	})
}
