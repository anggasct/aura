//go:build linux

package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func missingPrimitiveReason(have Primitives) string {
	switch {
	case !have.CgroupV2:
		return "cgroup_v2_missing"
	case !have.Landlock:
		return "landlock_unavailable"
	case !have.UserNamespace:
		return "user_namespace_unavailable"
	case !have.PidNamespace:
		return "pid_namespace_unavailable"
	case !have.Seccomp:
		return "seccomp_unavailable"
	case !have.ProcessGroups:
		return "process_groups_unavailable"
	default:
		return ""
	}
}

func classifyProbeRunError(err error) string {
	if err == nil {
		return ""
	}
	if fault.HasCode(err, ErrorCodeSandboxUnavailable) {
		if primitives, nErr := negotiate(); nErr == nil {
			if reason := missingPrimitiveReason(primitives); reason != "" {
				return reason
			}
		}
		return "sandbox_unavailable"
	}
	if fault.HasCode(err, ErrorCodeSandboxInitFailed) {
		if strings.Contains(strings.ToLower(err.Error()), "landlock") {
			return "landlock_unavailable"
		}
		return "sandbox_init_failed"
	}
	return "sandbox_init_failed"
}

func probeContainment(ctx context.Context) ContainmentProbeResult {
	primitives, err := negotiate()
	if err != nil {
		return ContainmentProbeResult{Locked: false, Reason: "sandbox_unavailable"}
	}
	if reason := missingPrimitiveReason(primitives); reason != "" {
		return ContainmentProbeResult{Locked: false, Reason: reason}
	}
	baseDir, err := os.MkdirTemp("", "aura-containment-canary-*")
	if err != nil {
		return ContainmentProbeResult{Locked: false, Reason: "canary_init_failed"}
	}
	defer func() { _ = os.RemoveAll(baseDir) }()
	sandboxRoot := filepath.Join(baseDir, "root")
	outsideDir := filepath.Join(baseDir, "outside")
	if err := os.Mkdir(sandboxRoot, 0o700); err != nil {
		return ContainmentProbeResult{Locked: false, Reason: "canary_init_failed"}
	}
	if err := os.Mkdir(outsideDir, 0o700); err != nil {
		return ContainmentProbeResult{Locked: false, Reason: "canary_init_failed"}
	}
	outsideRead := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideRead, []byte("canary"), 0o600); err != nil {
		return ContainmentProbeResult{Locked: false, Reason: "canary_init_failed"}
	}
	outsideWrite := filepath.Join(outsideDir, "escape.txt")
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	spec := &Spec{
		Profile:        ProfileBase,
		WorkingDir:     sandboxRoot,
		ReadWritePaths: []string{sandboxRoot},
		Limits: Limits{
			MemoryBytes:    128 << 20,
			CPUTime:        5 * time.Second,
			MaxOutputBytes: 4096,
			MaxOpenFiles:   64,
			MaxProcesses:   16,
			FileBytes:      1 << 20,
			Timeout:        5 * time.Second,
			RunDirBytes:    1 << 20,
		},
	}
	res, runErr := runCanaryWithCgroups(probeCtx, hostCgroups(), spec, canaryTarget{
		ReadPath:  outsideRead,
		WritePath: outsideWrite,
	})
	if runErr != nil {
		return ContainmentProbeResult{Locked: false, Reason: classifyProbeRunError(runErr)}
	}
	if _, statErr := os.Stat(outsideWrite); !errors.Is(statErr, os.ErrNotExist) {
		return ContainmentProbeResult{Locked: false, Reason: "canary_escape_possible"}
	}
	if res.ExitCode != 0 || res.Terminated || res.TimedOut {
		return ContainmentProbeResult{Locked: false, Reason: "canary_escape_possible"}
	}
	return ContainmentProbeResult{Locked: true}
}
