//go:build linux

package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMissingPrimitiveReasonAndProbeClassification(t *testing.T) {
	cases := []struct {
		name string
		have Primitives
		want string
	}{
		{
			name: "missing cgroup v2",
			have: Primitives{Landlock: true, UserNamespace: true, PidNamespace: true, Seccomp: true, ProcessGroups: true},
			want: "cgroup_v2_missing",
		},
		{
			name: "missing landlock",
			have: Primitives{CgroupV2: true, UserNamespace: true, PidNamespace: true, Seccomp: true, ProcessGroups: true},
			want: "landlock_unavailable",
		},
		{
			name: "missing userns",
			have: Primitives{CgroupV2: true, Landlock: true, PidNamespace: true, Seccomp: true, ProcessGroups: true},
			want: "user_namespace_unavailable",
		},
		{
			name: "missing pidns",
			have: Primitives{CgroupV2: true, Landlock: true, UserNamespace: true, Seccomp: true, ProcessGroups: true},
			want: "pid_namespace_unavailable",
		},
		{
			name: "missing seccomp",
			have: Primitives{CgroupV2: true, Landlock: true, UserNamespace: true, PidNamespace: true, ProcessGroups: true},
			want: "seccomp_unavailable",
		},
		{
			name: "all primitives available",
			have: Primitives{CgroupV2: true, Landlock: true, UserNamespace: true, PidNamespace: true, Seccomp: true, ProcessGroups: true},
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := missingPrimitiveReason(tc.have); got != tc.want {
				t.Fatalf("missingPrimitiveReason = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExecuteCanaryTargetRejectsReadableOrWritableOutside(t *testing.T) {
	dir := t.TempDir()
	outsideRead := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(outsideRead, []byte("open"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	outsideWrite := filepath.Join(dir, "escape.txt")
	if err := executeCanaryTarget(&canaryTarget{
		ReadPath:  outsideRead,
		WritePath: outsideWrite,
	}); err == nil {
		t.Fatal("expected unconfined executeCanaryTarget to reject readable outside file")
	}
}

func TestProbeContainmentReportsAccurateStatus(t *testing.T) {
	res := ProbeContainment(t.Context())
	primitives, err := Negotiate()
	if err != nil {
		t.Fatalf("Negotiate: %v", err)
	}
	if len(MissingMandatory(primitives)) > 0 {
		if res.Locked {
			t.Fatalf("expected Locked=false when primitives are missing (%+v), got %+v", primitives, res)
		}
		if res.Reason == "" {
			t.Fatalf("expected concrete non-empty reason when Locked=false, got %+v", res)
		}
	}
}
