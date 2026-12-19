//go:build linux

package sandbox

import (
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestDesktopVirtualSandboxContainmentAndEgress(t *testing.T) {
	t.Parallel()

	t.Run("profile_validation_and_limits", func(t *testing.T) {
		t.Parallel()
		if err := ProfileDesktop.validate(); err != nil {
			t.Fatalf("ProfileDesktop.validate() = %v", err)
		}
		valid := Limits{
			Timeout:         5 * time.Minute,
			MemoryBytes:     512 << 20,
			MaxProcesses:    64,
			FileBytes:       64 << 20,
			MaxOpenFiles:    256,
			RunDirBytes:     128 << 20,
			CPUQuotaPercent: 200,
		}
		if err := ProfileDesktop.requireLimits(&valid); err != nil {
			t.Fatalf("valid desktop limits rejected: %v", err)
		}

		cases := []struct {
			name   string
			mutate func(*Limits)
		}{
			{name: "low_memory", mutate: func(l *Limits) { l.MemoryBytes = 256 << 20 }},
			{name: "low_pids", mutate: func(l *Limits) { l.MaxProcesses = 32 }},
			{name: "zero_file_bytes", mutate: func(l *Limits) { l.FileBytes = 0 }},
			{name: "low_open_files", mutate: func(l *Limits) { l.MaxOpenFiles = 64 }},
			{name: "low_run_dir", mutate: func(l *Limits) { l.RunDirBytes = 64 << 20 }},
			{name: "excess_cpu", mutate: func(l *Limits) { l.CPUQuotaPercent = 2000 }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				l := valid
				tc.mutate(&l)
				err := ProfileDesktop.requireLimits(&l)
				if !fault.HasCode(err, ErrorCodeInvalidArgument) {
					t.Fatalf("expected invalid_argument for %s, got %v", tc.name, err)
				}
			})
		}
	})

	t.Run("namespaces_landlock_and_clean_env", func(t *testing.T) {
		t.Parallel()
		attr := desktopChildSysProcAttr()
		wantFlags := uintptr(syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID | syscall.CLONE_NEWNET | syscall.CLONE_NEWNS)
		if attr.Cloneflags&wantFlags != wantFlags {
			t.Fatalf("missing required namespace cloneflags: got %#x want %#x", attr.Cloneflags, wantFlags)
		}
		if !attr.Setpgid {
			t.Fatal("expected Setpgid=true")
		}
		devices := landlockDeviceRules(ProfileDesktop, 4)
		if len(devices) < 3 {
			t.Fatalf("expected desktop landlock device rules, got %d", len(devices))
		}
		roots := landlockRuntimeRoots(ProfileDesktop)
		if len(roots) == 0 {
			t.Fatal("expected non-empty desktop landlock runtime roots")
		}
		if env := cleanBrowserEnv(nil); len(env) != 0 {
			t.Fatalf("expected clean empty env, got %v", env)
		}
		allow := []string{"DISPLAY=:99"}
		cloned := cleanBrowserEnv(allow)
		if !slices.Equal(cloned, allow) {
			t.Fatalf("unexpected cloned env: %v", cloned)
		}
	})

	t.Run("spec_validation_fails_closed", func(t *testing.T) {
		t.Parallel()
		if _, err := LaunchDesktop(t.Context(), nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("expected invalid_argument for nil spec, got %v", err)
		}
		spec := &DesktopSpec{
			WorkingDir: t.TempDir(),
			Command:    "/bin/true",
			Limits: Limits{
				Timeout:      0,
				MemoryBytes:  512 << 20,
				MaxProcesses: 64,
				FileBytes:    64 << 20,
				MaxOpenFiles: 256,
				RunDirBytes:  128 << 20,
			},
		}
		if _, err := LaunchDesktop(t.Context(), spec); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("expected invalid_argument for zero timeout, got %v", err)
		}
	})
}
