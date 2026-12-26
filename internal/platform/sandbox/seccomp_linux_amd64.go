//go:build linux && amd64

package sandbox

import (
	"math"
	"slices"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func seccompAvailable() bool {
	action := unix.SECCOMP_RET_ALLOW
	_, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_GET_ACTION_AVAIL, 0, uintptr(unsafe.Pointer(&action)))
	return errno != syscall.ENOSYS
}

const (
	seccompOffsetNr       = 0
	seccompOffsetArch     = 4
	seccompOffsetArgs     = 16
	seccompArgStride      = 8
	seccompMaxJump        = math.MaxUint8
	seccompAllowChunkMax  = seccompMaxJump - 1
	seccompNamespaceFlags = unix.CLONE_NEWNS | unix.CLONE_NEWCGROUP | unix.CLONE_NEWUTS | unix.CLONE_NEWIPC |
		unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET | unix.CLONE_NEWTIME
	seccompRenameAllowedFlags = unix.RENAME_NOREPLACE | unix.RENAME_EXCHANGE
	browserSocketTypeMask     = ^uint32(unix.SOCK_NONBLOCK | unix.SOCK_CLOEXEC)
	browserCloneAllowedFlags  = unix.CLONE_VM | unix.CLONE_FS | unix.CLONE_FILES | unix.CLONE_SIGHAND |
		unix.CLONE_VFORK | unix.CLONE_THREAD | unix.CLONE_SYSVSEM | unix.CLONE_SETTLS |
		unix.CLONE_PARENT_SETTID | unix.CLONE_CHILD_CLEARTID | unix.CLONE_CHILD_SETTID |
		unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET | unix.CLONE_NEWNS |
		uint32(unix.SIGCHLD)
	browserUnshareAllowedFlags uint32 = unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET | unix.CLONE_NEWNS | unix.CLONE_FS | unix.CLONE_FILES
)

type seccompCheckKind int

const (
	checkArgEquals seccompCheckKind = iota
	checkArgEquals64
	checkArgIn64
	checkArgNotIn
	checkMaskClear
	checkMaskSet
	checkArgMaskedEquals64
)

type seccompCheck struct {
	kind   seccompCheckKind
	arg    int
	mask   uint32
	values []uint32
}

func arg0Equals(value uint32) seccompCheck {
	return seccompCheck{kind: checkArgEquals, arg: 0, values: []uint32{value}}
}

func arg0Equals64(value uint32) seccompCheck {
	return seccompCheck{kind: checkArgEquals64, arg: 0, values: []uint32{value}}
}

func argIn64(arg int, values ...uint32) seccompCheck {
	return seccompCheck{kind: checkArgIn64, arg: arg, values: values}
}

func argNotIn(arg int, values ...uint32) seccompCheck {
	return seccompCheck{kind: checkArgNotIn, arg: arg, values: values}
}

func maskClear(arg int, mask uint32) seccompCheck {
	return seccompCheck{kind: checkMaskClear, arg: arg, values: []uint32{mask}}
}

func maskSet(arg int, mask uint32) seccompCheck {
	return seccompCheck{kind: checkMaskSet, arg: arg, values: []uint32{mask}}
}

func socketTypeIn(values ...uint32) seccompCheck {
	return seccompCheck{kind: checkArgMaskedEquals64, arg: 1, mask: browserSocketTypeMask, values: values}
}

type seccompBranch struct {
	checks []seccompCheck
	action uint32
}

func matchAllow(checks ...seccompCheck) seccompBranch {
	return seccompBranch{checks: checks, action: unix.SECCOMP_RET_ALLOW}
}

func matchErrno(errno syscall.Errno, checks ...seccompCheck) seccompBranch {
	return seccompBranch{checks: checks, action: unix.SECCOMP_RET_ERRNO | (uint32(errno) & unix.SECCOMP_RET_DATA)}
}

type seccompRule struct {
	nr             int
	errno          uint32
	checks         []seccompCheck
	branches       []seccompBranch
	fallbackAction uint32
}

func allowWhen(nr int, checks ...seccompCheck) seccompRule {
	return seccompRule{nr: nr, checks: checks}
}

func allowAnyOf(nr int, fallbackAction uint32, branches ...seccompBranch) seccompRule {
	return seccompRule{nr: nr, branches: branches, fallbackAction: fallbackAction}
}

func failWith(nr int, errno syscall.Errno) seccompRule {
	return seccompRule{nr: nr, errno: uint32(errno)}
}

type seccompProfile struct {
	allow []int
	rules []seccompRule
}

func baseSyscalls() []int {
	return []int{
		unix.SYS_READ, unix.SYS_WRITE, unix.SYS_OPENAT, unix.SYS_CLOSE, unix.SYS_CLOSE_RANGE,
		unix.SYS_LSEEK, unix.SYS_PREAD64, unix.SYS_PWRITE64, unix.SYS_READV, unix.SYS_WRITEV,
		unix.SYS_PREADV, unix.SYS_PWRITEV, unix.SYS_FSTAT, unix.SYS_NEWFSTATAT, unix.SYS_STATX,
		unix.SYS_STAT, unix.SYS_LSTAT, unix.SYS_ACCESS, unix.SYS_FACCESSAT, unix.SYS_FACCESSAT2,
		unix.SYS_READLINK, unix.SYS_READLINKAT, unix.SYS_GETCWD, unix.SYS_GETDENTS64,
		unix.SYS_DUP, unix.SYS_DUP2, unix.SYS_DUP3, unix.SYS_FADVISE64,
		unix.SYS_TRUNCATE, unix.SYS_FTRUNCATE, unix.SYS_FCHMOD, unix.SYS_FCHMODAT,
		unix.SYS_FCHOWN, unix.SYS_FCHOWNAT, unix.SYS_CHDIR, unix.SYS_FCHDIR, unix.SYS_UMASK,
		unix.SYS_GETPID, unix.SYS_GETTID, unix.SYS_GETPPID,
		unix.SYS_GETUID, unix.SYS_GETEUID, unix.SYS_GETGID, unix.SYS_GETEGID,
		unix.SYS_GETRESUID, unix.SYS_GETRESGID, unix.SYS_GETGROUPS,
		unix.SYS_PIPE, unix.SYS_PIPE2, unix.SYS_SELECT, unix.SYS_PSELECT6,
		unix.SYS_POLL, unix.SYS_PPOLL, unix.SYS_EPOLL_CREATE1, unix.SYS_EPOLL_CTL, unix.SYS_EPOLL_WAIT,
		unix.SYS_IOCTL, unix.SYS_FUTEX,
		unix.SYS_BRK, unix.SYS_MMAP, unix.SYS_MPROTECT, unix.SYS_MUNMAP, unix.SYS_MREMAP,
		unix.SYS_MADVISE, unix.SYS_MSYNC, unix.SYS_MINCORE,
		unix.SYS_RT_SIGACTION, unix.SYS_RT_SIGPROCMASK, unix.SYS_RT_SIGRETURN, unix.SYS_SIGALTSTACK,
		unix.SYS_FORK, unix.SYS_VFORK, unix.SYS_EXIT, unix.SYS_EXIT_GROUP, unix.SYS_WAIT4,
		unix.SYS_SET_TID_ADDRESS, unix.SYS_SET_ROBUST_LIST, unix.SYS_RSEQ, unix.SYS_ARCH_PRCTL,
		unix.SYS_GETRLIMIT, unix.SYS_GETRUSAGE, unix.SYS_TIMES,
		unix.SYS_CLOCK_GETTIME, unix.SYS_CLOCK_GETRES, unix.SYS_CLOCK_NANOSLEEP, unix.SYS_NANOSLEEP,
		unix.SYS_SCHED_YIELD, unix.SYS_SCHED_GETAFFINITY, unix.SYS_UNAME, unix.SYS_SYSINFO,
		unix.SYS_GETRANDOM, unix.SYS_EXECVE, unix.SYS_STATFS, unix.SYS_FSTATFS,
		unix.SYS_MKDIR, unix.SYS_MKDIRAT, unix.SYS_RMDIR,
		unix.SYS_UNLINK, unix.SYS_UNLINKAT,
		unix.SYS_RENAME, unix.SYS_RENAMEAT,
	}
}

func sharedRules() []seccompRule {
	return []seccompRule{
		allowWhen(unix.SYS_PRLIMIT64, arg0Equals(0)),
		allowWhen(unix.SYS_FCNTL, argNotIn(1, unix.F_SETOWN, unix.F_SETOWN_EX, unix.F_SETSIG)),
		allowWhen(unix.SYS_RENAMEAT2, maskClear(4, ^uint32(seccompRenameAllowedFlags))),
		failWith(unix.SYS_CLONE3, syscall.ENOSYS),
	}
}

func metadataSyscalls() []int {
	return []int{
		unix.SYS_CHMOD, unix.SYS_FCHMOD, unix.SYS_FCHMODAT, unix.SYS_FCHMODAT2,
		unix.SYS_CHOWN, unix.SYS_FCHOWN, unix.SYS_LCHOWN, unix.SYS_FCHOWNAT,
		unix.SYS_UTIME, unix.SYS_UTIMES, unix.SYS_FUTIMESAT, unix.SYS_UTIMENSAT,
	}
}

func interpreterAdditions() []int {
	return []int{
		unix.SYS_CAPGET, unix.SYS_EPOLL_PWAIT, unix.SYS_EVENTFD2, unix.SYS_GETSOCKNAME, unix.SYS_GETPEERNAME, unix.SYS_GETSOCKOPT,
		unix.SYS_SCHED_GETSCHEDULER, unix.SYS_SCHED_GETPARAM,
		unix.SYS_SENDTO, unix.SYS_RECVFROM,
		unix.SYS_FSYNC, unix.SYS_SENDFILE, unix.SYS_TGKILL,
		unix.SYS_FLOCK, unix.SYS_FALLOCATE, unix.SYS_COPY_FILE_RANGE, unix.SYS_WAITID, unix.SYS_RESTART_SYSCALL,
	}
}

func browserAdditions() []int {
	return []int{
		unix.SYS_ACCEPT, unix.SYS_ACCEPT4, unix.SYS_BIND, unix.SYS_CONNECT, unix.SYS_LISTEN,
		unix.SYS_GETSOCKNAME, unix.SYS_GETPEERNAME, unix.SYS_GETSOCKOPT, unix.SYS_SETSOCKOPT, unix.SYS_SHUTDOWN,
		unix.SYS_SENDTO, unix.SYS_RECVFROM, unix.SYS_SENDMSG, unix.SYS_RECVMSG,
		unix.SYS_EPOLL_PWAIT, unix.SYS_EVENTFD2, unix.SYS_SIGNALFD4,
		unix.SYS_TIMERFD_CREATE, unix.SYS_TIMERFD_SETTIME, unix.SYS_TIMERFD_GETTIME,
		unix.SYS_CAPGET, unix.SYS_CAPSET, unix.SYS_CHROOT, unix.SYS_SECCOMP, unix.SYS_MEMFD_CREATE,
		unix.SYS_TGKILL, unix.SYS_KILL, unix.SYS_FSYNC, unix.SYS_FDATASYNC,
		unix.SYS_FALLOCATE, unix.SYS_FLOCK, unix.SYS_WAITID,
		unix.SYS_PREADV2, unix.SYS_PWRITEV2,
		unix.SYS_INOTIFY_INIT1, unix.SYS_INOTIFY_ADD_WATCH, unix.SYS_INOTIFY_RM_WATCH,
		unix.SYS_SCHED_GETSCHEDULER, unix.SYS_SCHED_GETPARAM, unix.SYS_SCHED_SETSCHEDULER,
		unix.SYS_SCHED_GET_PRIORITY_MIN, unix.SYS_SCHED_GET_PRIORITY_MAX,
		unix.SYS_GETPRIORITY, unix.SYS_SETPRIORITY,
		unix.SYS_SETPGID, unix.SYS_GETPGID, unix.SYS_SETSID, unix.SYS_GETSID,
		unix.SYS_SYMLINK, unix.SYS_SYMLINKAT, unix.SYS_LINK, unix.SYS_LINKAT,
		unix.SYS_SHMGET, unix.SYS_SHMAT, unix.SYS_SHMDT, unix.SYS_SHMCTL,
		unix.SYS_SENDFILE, unix.SYS_COPY_FILE_RANGE, unix.SYS_RESTART_SYSCALL,
	}
}

func failAll(errno syscall.Errno, calls ...int) []seccompRule {
	rules := make([]seccompRule, 0, len(calls))
	for _, nr := range calls {
		rules = append(rules, failWith(nr, errno))
	}
	return rules
}

func interpreterProfile() seccompProfile {
	allow := slices.DeleteFunc(baseSyscalls(), func(nr int) bool { return slices.Contains(metadataSyscalls(), nr) })
	allow = append(allow, interpreterAdditions()...)
	rules := append(sharedRules(),
		allowWhen(unix.SYS_CLONE, maskClear(0, seccompNamespaceFlags)),
		failWith(unix.SYS_PRCTL, syscall.EPERM),
		allowWhen(unix.SYS_SOCKETPAIR, arg0Equals(unix.AF_UNIX)),
	)
	rules = append(rules, failAll(syscall.EACCES, unix.SYS_SOCKET, unix.SYS_CONNECT, unix.SYS_BIND)...)
	rules = append(rules, failAll(syscall.ENOSYS, unix.SYS_IO_URING_SETUP, unix.SYS_PIDFD_OPEN, unix.SYS_PIDFD_SEND_SIGNAL, unix.SYS_OPEN)...)
	rules = append(rules, failAll(syscall.EPERM, metadataSyscalls()...)...)
	return seccompProfile{allow: allow, rules: rules}
}

func browserProfile() seccompProfile {
	allow := append(baseSyscalls(), browserAdditions()...)
	rules := append(sharedRules(),
		allowAnyOf(unix.SYS_SOCKET, unix.SECCOMP_RET_KILL_PROCESS,
			matchAllow(
				arg0Equals64(unix.AF_INET),
				socketTypeIn(unix.SOCK_STREAM),
			),
			matchAllow(
				arg0Equals64(unix.AF_UNIX),
				socketTypeIn(unix.SOCK_STREAM, unix.SOCK_DGRAM, unix.SOCK_SEQPACKET),
			),
			matchErrno(syscall.EAFNOSUPPORT, arg0Equals64(unix.AF_INET6)),
			matchErrno(syscall.EACCES, arg0Equals64(unix.AF_NETLINK)),
		),
		allowWhen(unix.SYS_SOCKETPAIR,
			arg0Equals64(unix.AF_UNIX),
			socketTypeIn(unix.SOCK_STREAM, unix.SOCK_DGRAM, unix.SOCK_SEQPACKET),
		),
		allowWhen(unix.SYS_CLONE, maskClear(0, ^browserCloneAllowedFlags)),
		allowWhen(unix.SYS_UNSHARE, maskClear(0, ^browserUnshareAllowedFlags)),
		allowAnyOf(unix.SYS_PRCTL, unix.SECCOMP_RET_ERRNO|uint32(syscall.EPERM),
			matchAllow(argIn64(0,
				unix.PR_SET_NAME, unix.PR_GET_NAME,
				unix.PR_SET_NO_NEW_PRIVS, unix.PR_GET_NO_NEW_PRIVS,
				unix.PR_SET_SECCOMP, unix.PR_GET_SECCOMP,
				unix.PR_SET_DUMPABLE, unix.PR_GET_DUMPABLE,
				unix.PR_SET_PDEATHSIG, unix.PR_CAPBSET_READ,
				unix.PR_SET_TIMERSLACK, unix.PR_SET_VMA,
			)),
		),
		failWith(unix.SYS_LANDLOCK_CREATE_RULESET, syscall.ENOSYS),
		failWith(unix.SYS_IO_URING_SETUP, syscall.ENOSYS),
	)
	return seccompProfile{allow: allow, rules: rules}
}

func mcpNodeProfile() seccompProfile {
	allow := slices.DeleteFunc(baseSyscalls(), func(nr int) bool { return slices.Contains(metadataSyscalls(), nr) })
	allow = append(allow, interpreterAdditions()...)
	allow = append(allow,
		unix.SYS_CONNECT,
		unix.SYS_SETSOCKOPT,
		unix.SYS_SHUTDOWN,
		unix.SYS_SENDMSG,
		unix.SYS_RECVMSG,
	)
	rules := append(sharedRules(),
		allowWhen(unix.SYS_CLONE, maskClear(0, seccompNamespaceFlags)),
		failWith(unix.SYS_PRCTL, syscall.EPERM),
		allowWhen(unix.SYS_SOCKETPAIR, arg0Equals(unix.AF_UNIX)),
		allowAnyOf(unix.SYS_SOCKET, unix.SECCOMP_RET_KILL_PROCESS,
			matchAllow(
				arg0Equals64(unix.AF_INET),
				socketTypeIn(unix.SOCK_STREAM),
			),
			matchAllow(
				arg0Equals64(unix.AF_UNIX),
				socketTypeIn(unix.SOCK_STREAM, unix.SOCK_DGRAM),
			),
			matchErrno(syscall.EAFNOSUPPORT, arg0Equals64(unix.AF_INET6)),
			matchErrno(syscall.EACCES, arg0Equals64(unix.AF_NETLINK)),
		),
	)
	rules = append(rules, failAll(syscall.EACCES, unix.SYS_BIND, unix.SYS_LISTEN)...)
	rules = append(rules, failAll(syscall.ENOSYS, unix.SYS_IO_URING_SETUP, unix.SYS_PIDFD_OPEN, unix.SYS_PIDFD_SEND_SIGNAL, unix.SYS_OPEN)...)
	rules = append(rules, failAll(syscall.EPERM, metadataSyscalls()...)...)
	return seccompProfile{allow: allow, rules: rules}
}

func buildProfile(profile Profile, pid uint32) (seccompProfile, error) {
	switch profile {
	case ProfileBase, ProfileReadOnly:
		rules := append(sharedRules(),
			allowWhen(unix.SYS_CLONE, maskClear(0, seccompNamespaceFlags)),
			failWith(unix.SYS_PRCTL, syscall.EPERM),
			failWith(unix.SYS_TGKILL, syscall.EPERM),
		)
		return seccompProfile{allow: baseSyscalls(), rules: rules}, nil
	case ProfileConnector:
		allow := slices.DeleteFunc(baseSyscalls(), func(nr int) bool { return nr == unix.SYS_FORK || nr == unix.SYS_VFORK })
		allow = append(allow, unix.SYS_EPOLL_PWAIT, unix.SYS_EVENTFD2)
		rules := append(sharedRules(),
			allowWhen(unix.SYS_CLONE, maskClear(0, seccompNamespaceFlags), maskSet(0, unix.CLONE_THREAD)),
			failWith(unix.SYS_PRCTL, syscall.EPERM),
			allowWhen(unix.SYS_TGKILL, arg0Equals(pid)),
		)
		return seccompProfile{allow: allow, rules: rules}, nil
	case ProfileInterpreter:
		return interpreterProfile(), nil
	case ProfileMCPNode:
		return mcpNodeProfile(), nil
	case ProfileBrowser, ProfileDesktop:
		return browserProfile(), nil
	default:
		return seccompProfile{}, Errorf(ErrorCodeInvalidArgument, "unknown sandbox profile")
	}
}

func buildSeccompFilter(profile *seccompProfile) ([]unix.SockFilter, error) {
	seen := map[int]struct{}{}
	for _, nr := range profile.allow {
		if _, dup := seen[nr]; dup {
			return nil, Errorf(ErrorCodeSandboxInitFailed, "seccomp profile lists syscall %d twice", nr)
		}
		seen[nr] = struct{}{}
	}
	for i := range profile.rules {
		nr := profile.rules[i].nr
		if _, dup := seen[nr]; dup {
			return nil, Errorf(ErrorCodeSandboxInitFailed, "seccomp profile lists syscall %d twice", nr)
		}
		seen[nr] = struct{}{}
	}
	filter := make([]unix.SockFilter, 0, len(profile.allow)+16*len(profile.rules)+16)
	filter = append(filter,
		bpfStmt(unix.BPF_LD|unix.BPF_W|unix.BPF_ABS, seccompOffsetArch),
		bpfJump(unix.BPF_JMP|unix.BPF_JEQ|unix.BPF_K, unix.AUDIT_ARCH_X86_64, 1, 0),
		bpfStmt(unix.BPF_RET|unix.BPF_K, unix.SECCOMP_RET_KILL_PROCESS),
		bpfStmt(unix.BPF_LD|unix.BPF_W|unix.BPF_ABS, seccompOffsetNr),
	)
	for i := range profile.rules {
		block, err := ruleBlock(&profile.rules[i])
		if err != nil {
			return nil, err
		}
		filter = append(filter, block...)
	}
	if len(profile.allow) == 0 {
		filter = append(filter, bpfStmt(unix.BPF_RET|unix.BPF_K, unix.SECCOMP_RET_KILL_PROCESS))
		return filter, nil
	}
	for start := 0; start < len(profile.allow); start += seccompAllowChunkMax {
		end := min(start+seccompAllowChunkMax, len(profile.allow))
		chunk := profile.allow[start:end]
		isLast := end == len(profile.allow)
		for i, nr := range chunk {
			filter = append(filter, bpfJump(unix.BPF_JMP|unix.BPF_JEQ|unix.BPF_K, uint32(nr), uint8(len(chunk)-i), 0))
		}
		if isLast {
			filter = append(filter, bpfStmt(unix.BPF_RET|unix.BPF_K, unix.SECCOMP_RET_KILL_PROCESS))
		} else {
			filter = append(filter, bpfStmt(unix.BPF_JMP|unix.BPF_JA, 1))
		}
		filter = append(filter, bpfStmt(unix.BPF_RET|unix.BPF_K, unix.SECCOMP_RET_ALLOW))
	}
	return filter, nil
}

func ruleBlock(rule *seccompRule) ([]unix.SockFilter, error) {
	if len(rule.branches) > 0 {
		return multiBranchBlock(rule)
	}
	if rule.errno != 0 {
		return errnoBlock(rule), nil
	}
	return checkedBlock(rule)
}

func errnoBlock(rule *seccompRule) []unix.SockFilter {
	return []unix.SockFilter{
		bpfJump(unix.BPF_JMP|unix.BPF_JEQ|unix.BPF_K, uint32(rule.nr), 0, 1),
		bpfStmt(unix.BPF_RET|unix.BPF_K, unix.SECCOMP_RET_ERRNO|(rule.errno&unix.SECCOMP_RET_DATA)),
	}
}

func multiBranchBlock(rule *seccompRule) ([]unix.SockFilter, error) {
	totalBody := 1
	branchLengths := make([]int, len(rule.branches))
	for i, branch := range rule.branches {
		blen := 1
		for _, check := range branch.checks {
			blen += check.length()
		}
		if blen > seccompMaxJump {
			return nil, Errorf(ErrorCodeSandboxInitFailed, "seccomp branch exceeds the jump range")
		}
		branchLengths[i] = blen
		totalBody += blen
	}
	if totalBody > seccompMaxJump {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "seccomp rule exceeds the jump range")
	}
	fallback := rule.fallbackAction
	if fallback == 0 {
		fallback = unix.SECCOMP_RET_KILL_PROCESS
	}
	block := make([]unix.SockFilter, 0, totalBody+1)
	block = append(block, bpfJump(unix.BPF_JMP|unix.BPF_JEQ|unix.BPF_K, uint32(rule.nr), 0, uint8(totalBody)))
	offset := 0
	for i, branch := range rule.branches {
		failAt := offset + branchLengths[i]
		for _, check := range branch.checks {
			block = append(block, check.instructions(len(block)-1, failAt)...)
		}
		block = append(block, bpfStmt(unix.BPF_RET|unix.BPF_K, branch.action))
		offset = failAt
	}
	block = append(block, bpfStmt(unix.BPF_RET|unix.BPF_K, fallback))
	return block, nil
}

func checkedBlock(rule *seccompRule) ([]unix.SockFilter, error) {
	return multiBranchBlock(&seccompRule{
		nr:             rule.nr,
		branches:       []seccompBranch{matchAllow(rule.checks...)},
		fallbackAction: unix.SECCOMP_RET_KILL_PROCESS,
	})
}

func (c seccompCheck) length() int {
	switch c.kind {
	case checkArgNotIn:
		return 1 + len(c.values)
	case checkArgEquals64, checkMaskClear:
		return 4
	case checkArgIn64:
		return 3 + len(c.values)
	case checkArgMaskedEquals64:
		return 4 + len(c.values)
	default:
		return 2
	}
}

func (c seccompCheck) instructions(base, failAt int) []unix.SockFilter {
	toFail := func(position int) uint8 { return uint8(failAt - (base + position) - 1) }
	loadLo := bpfStmt(unix.BPF_LD|unix.BPF_W|unix.BPF_ABS, uint32(seccompOffsetArgs+seccompArgStride*c.arg))
	loadHi := bpfStmt(unix.BPF_LD|unix.BPF_W|unix.BPF_ABS, uint32(seccompOffsetArgs+seccompArgStride*c.arg+4))
	jeq := uint16(unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K)
	jset := uint16(unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K)
	switch c.kind {
	case checkArgEquals:
		return []unix.SockFilter{loadLo, bpfJump(jeq, c.values[0], 0, toFail(1))}
	case checkArgEquals64:
		return []unix.SockFilter{
			loadHi,
			bpfJump(jeq, 0, 0, toFail(1)),
			loadLo,
			bpfJump(jeq, c.values[0], 0, toFail(3)),
		}
	case checkArgIn64:
		out := make([]unix.SockFilter, 0, 3+len(c.values))
		out = append(out, loadHi, bpfJump(jeq, 0, 0, toFail(1)), loadLo)
		for i, value := range c.values {
			remaining := len(c.values) - 1 - i
			if remaining > 0 {
				out = append(out, bpfJump(jeq, value, uint8(remaining), 0))
			} else {
				out = append(out, bpfJump(jeq, value, 0, toFail(3+i)))
			}
		}
		return out
	case checkArgNotIn:
		out := make([]unix.SockFilter, 0, 1+len(c.values))
		out = append(out, loadLo)
		for i, value := range c.values {
			out = append(out, bpfJump(jeq, value, toFail(1+i), 0))
		}
		return out
	case checkMaskClear:
		return []unix.SockFilter{
			loadHi,
			bpfJump(jeq, 0, 0, toFail(1)),
			loadLo,
			bpfJump(jset, c.values[0], toFail(3), 0),
		}
	case checkMaskSet:
		return []unix.SockFilter{loadLo, bpfJump(jset, c.values[0], 0, toFail(1))}
	case checkArgMaskedEquals64:
		out := make([]unix.SockFilter, 0, 4+len(c.values))
		out = append(out,
			loadHi,
			bpfJump(jeq, 0, 0, toFail(1)),
			loadLo,
			bpfStmt(unix.BPF_ALU|unix.BPF_AND|unix.BPF_K, c.mask),
		)
		for i, value := range c.values {
			remaining := len(c.values) - 1 - i
			if remaining > 0 {
				out = append(out, bpfJump(jeq, value, uint8(remaining), 0))
			} else {
				out = append(out, bpfJump(jeq, value, 0, toFail(4+i)))
			}
		}
		return out
	default:
		return []unix.SockFilter{loadLo, bpfStmt(unix.BPF_RET|unix.BPF_K, unix.SECCOMP_RET_KILL_PROCESS)}
	}
}

func bpfStmt(code uint16, k uint32) unix.SockFilter {
	return unix.SockFilter{Code: code, K: k}
}

func bpfJump(code uint16, k uint32, jt, jf uint8) unix.SockFilter {
	return unix.SockFilter{Code: code, Jt: jt, Jf: jf, K: k}
}

func applySeccomp(profile Profile) error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return Errorf(ErrorCodeSandboxInitFailed, "set no_new_privs: %v", err)
	}
	resolved, err := buildProfile(profile, uint32(unix.Getpid()))
	if err != nil {
		return err
	}
	filter, err := buildSeccompFilter(&resolved)
	if err != nil {
		return err
	}
	prog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	if _, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, uintptr(unsafe.Pointer(&prog))); errno != 0 {
		return Errorf(ErrorCodeSandboxInitFailed, "install seccomp filter: %v", errno)
	}
	return nil
}
