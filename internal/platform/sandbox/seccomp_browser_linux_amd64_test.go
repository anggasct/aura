//go:build linux && amd64

package sandbox

import (
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestBrowserSeccompProfileEnforcesSocketAndNamespaceBoundaries(t *testing.T) {
	t.Parallel()
	filter := compiledProfile(t, ProfileBrowser, testPid)
	cases := []struct {
		name string
		call seccompCall
		want uint32
	}{
		{"socket AF_INET stream", nativeCall(unix.SYS_SOCKET, unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0), actionAllow},
		{"socket AF_INET dgram killed", nativeCall(unix.SYS_SOCKET, unix.AF_INET, unix.SOCK_DGRAM, 0), actionKill},
		{"socket AF_INET raw killed", nativeCall(unix.SYS_SOCKET, unix.AF_INET, unix.SOCK_RAW, 0), actionKill},
		{"socket AF_UNIX stream", nativeCall(unix.SYS_SOCKET, unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0), actionAllow},
		{"socket AF_UNIX dgram", nativeCall(unix.SYS_SOCKET, unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK, 0), actionAllow},
		{"socket AF_UNIX seqpacket", nativeCall(unix.SYS_SOCKET, unix.AF_UNIX, unix.SOCK_SEQPACKET, 0), actionAllow},
		{"socket AF_UNIX raw killed", nativeCall(unix.SYS_SOCKET, unix.AF_UNIX, unix.SOCK_RAW, 0), actionKill},
		{"socket AF_INET6 returns EAFNOSUPPORT", nativeCall(unix.SYS_SOCKET, unix.AF_INET6, unix.SOCK_STREAM, 0), actionErrno(syscall.EAFNOSUPPORT)},
		{"socket AF_NETLINK returns EACCES", nativeCall(unix.SYS_SOCKET, unix.AF_NETLINK, unix.SOCK_RAW, 0), actionErrno(syscall.EACCES)},
		{"socket AF_PACKET killed", nativeCall(unix.SYS_SOCKET, unix.AF_PACKET, unix.SOCK_RAW, 0), actionKill},
		{"socket high bits nonzero killed", nativeCall(unix.SYS_SOCKET, (uint64(1)<<32)|unix.AF_INET, unix.SOCK_STREAM, 0), actionKill},
		{"socketpair AF_UNIX seqpacket allowed", nativeCall(unix.SYS_SOCKETPAIR, unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0), actionAllow},
		{"socketpair AF_INET killed", nativeCall(unix.SYS_SOCKETPAIR, unix.AF_INET, unix.SOCK_STREAM, 0), actionKill},
		{"clone thread allowed", nativeCall(unix.SYS_CLONE, unix.CLONE_VM|unix.CLONE_THREAD|unix.CLONE_SIGHAND|unix.CLONE_FILES, 0), actionAllow},
		{"clone inner sandbox namespaces allowed", nativeCall(unix.SYS_CLONE, unix.CLONE_NEWUSER|unix.CLONE_NEWPID|unix.CLONE_NEWNET|unix.CLONE_NEWNS|uint64(unix.SIGCHLD), 0), actionAllow},
		{"clone CLONE_NEWCGROUP killed", nativeCall(unix.SYS_CLONE, unix.CLONE_NEWCGROUP, 0), actionKill},
		{"clone high bits nonzero killed", nativeCall(unix.SYS_CLONE, (uint64(1)<<32)|unix.CLONE_THREAD, 0), actionKill},
		{"unshare NEWUSER NEWNET allowed", nativeCall(unix.SYS_UNSHARE, unix.CLONE_NEWUSER|unix.CLONE_NEWNET), actionAllow},
		{"unshare NEWCGROUP killed", nativeCall(unix.SYS_UNSHARE, unix.CLONE_NEWCGROUP), actionKill},
		{"prctl PR_SET_NAME allowed", nativeCall(unix.SYS_PRCTL, unix.PR_SET_NAME, 0), actionAllow},
		{"prctl PR_SET_SECCOMP allowed", nativeCall(unix.SYS_PRCTL, unix.PR_SET_SECCOMP, 0), actionAllow},
		{"prctl PR_SET_KEEPCAPS returns EPERM", nativeCall(unix.SYS_PRCTL, unix.PR_SET_KEEPCAPS, 1), actionErrno(syscall.EPERM)},
		{"landlock_create_ruleset returns ENOSYS", nativeCall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, 0), actionErrno(syscall.ENOSYS)},
		{"seccomp allowed", nativeCall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, 0), actionAllow},
		{"chroot allowed", nativeCall(unix.SYS_CHROOT, 0), actionAllow},
		{"memfd_create allowed", nativeCall(unix.SYS_MEMFD_CREATE, 0, 0), actionAllow},
		{"ptrace killed", nativeCall(unix.SYS_PTRACE, 0, 0, 0, 0), actionKill},
		{"bpf killed", nativeCall(unix.SYS_BPF, 0, 0, 0), actionKill},
		{"mount killed", nativeCall(unix.SYS_MOUNT, 0, 0, 0, 0, 0), actionKill},
		{"umount2 killed", nativeCall(unix.SYS_UMOUNT2, 0, 0), actionKill},
		{"kexec_load killed", nativeCall(unix.SYS_KEXEC_LOAD, 0, 0, 0, 0), actionKill},
		{"init_module killed", nativeCall(unix.SYS_INIT_MODULE, 0, 0, 0), actionKill},
		{"process_vm_readv killed", nativeCall(unix.SYS_PROCESS_VM_READV, 0, 0, 0, 0, 0, 0), actionKill},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := evaluateFilter(t, filter, tc.call); got != tc.want {
				t.Fatalf("verdict = %#x, want %#x", got, tc.want)
			}
		})
	}
}

func TestSeccompChunkedAllowlistExceedsSingleJumpRange(t *testing.T) {
	t.Parallel()
	allow := make([]int, 0, 300)
	for i := range 300 {
		allow = append(allow, 1000+i)
	}
	filter, err := buildSeccompFilter(&seccompProfile{allow: allow})
	if err != nil {
		t.Fatalf("buildSeccompFilter: %v", err)
	}
	for _, nr := range []int{1000, 1253, 1254, 1299} {
		if got := evaluateFilter(t, filter, nativeCall(nr)); got != actionAllow {
			t.Fatalf("nr %d verdict = %#x, want ALLOW", nr, got)
		}
	}
	if got := evaluateFilter(t, filter, nativeCall(9999)); got != actionKill {
		t.Fatalf("unlisted nr verdict = %#x, want KILL", got)
	}
}
