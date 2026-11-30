//go:build linux

package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/anggasct/aura/internal/platform/fault"
	"golang.org/x/sys/unix"
)

func TestRunNetworkDeniedByDefault(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	spec := Spec{
		WorkingDir:   t.TempDir(),
		AllowEnv:     []string{"PATH=" + os.Getenv("PATH")},
		AllowNetwork: true,
		Limits:       Limits{Timeout: 5 * time.Second},
	}
	_, err := Run(ctx, &spec, "true")
	if !fault.HasCode(err, ErrorCodeSandboxUnavailable) {
		t.Fatalf("Run(AllowNetwork) = %v, want sandbox_unavailable", err)
	}
}

func TestRunInvalidSpecFailsClosed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Run(ctx, &Spec{Limits: Limits{Timeout: time.Second}}, "true")
	if !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("Run(empty workdir) = %v, want invalid_argument", err)
	}
	_, err = Run(ctx, &Spec{WorkingDir: t.TempDir()}, "true")
	if !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("Run(zero timeout) = %v, want invalid_argument", err)
	}
	for _, bad := range []string{"/etc", "../outside", "a/../..", `a\b`, "a\x00b"} {
		spec := &Spec{WorkingDir: t.TempDir(), Subdir: bad, Limits: Limits{Timeout: time.Second}}
		if err := spec.validate(); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("validate(Subdir=%q) = %v, want invalid_argument", bad, err)
		}
	}
}

func TestChdirSubdirConfinesToWorkingDir(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	nested := filepath.Join(root, "pkg", "sub")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}

	if err := chdirSubdir(root, "escape"); err == nil {
		t.Fatal("chdirSubdir followed symlink outside working dir")
	}
	if err := chdirSubdir(root, "../outside"); err == nil {
		t.Fatal("chdirSubdir allowed parent traversal")
	}
	if err := chdirSubdir(root, "pkg/sub"); err != nil {
		t.Fatalf("chdirSubdir valid subdir: %v", err)
	}
	got, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(nested)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("cwd after chdirSubdir = %q, want %q", got, want)
	}
}

func TestNegotiateReportsPrimitives(t *testing.T) {
	primitives, err := Negotiate()
	if err != nil {
		t.Fatalf("Negotiate: %v", err)
	}
	if !primitives.ProcessGroups {
		t.Fatal("process groups must always be available on Linux")
	}
	action := unix.SECCOMP_RET_ALLOW
	_, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_GET_ACTION_AVAIL, 0, uintptr(unsafe.Pointer(&action)))
	want := errno != syscall.ENOSYS
	if primitives.Seccomp != want {
		t.Fatalf("Negotiate seccomp=%v, kernel reports %v", primitives.Seccomp, want)
	}
	if primitives.UserNamespace != usernsExpected() {
		t.Fatalf("Negotiate userns=%v, sysctl reports %v", primitives.UserNamespace, usernsExpected())
	}
	t.Logf("primitives: userns=%v seccomp=%v cgroupv2=%v landlock=%v", primitives.UserNamespace, primitives.Seccomp, primitives.CgroupV2, primitives.Landlock)
}

func usernsExpected() bool {
	data, err := os.ReadFile("/proc/sys/user/max_user_namespaces")
	if err != nil {
		return false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || n <= 0 {
		return false
	}
	if gate, err := os.ReadFile("/proc/sys/kernel/unprivileged_userns_clone"); err == nil && strings.TrimSpace(string(gate)) == "0" {
		return false
	}
	return true
}
