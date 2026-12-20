//go:build unix

package shellexec

import (
	"strconv"
	"syscall"

	"github.com/anggasct/aura/internal/platform/sandbox"
)

func isSeccompExit(r *sandbox.Result) bool {
	return syscall.Signal(r.Signal) == syscall.SIGSYS || (r.Signal == 0 && r.ExitCode == 128+int(syscall.SIGSYS))
}

func isSeccompSignal(sig int) bool {
	return syscall.Signal(sig) == syscall.SIGSYS
}

func isFileSizeSignal(sig int) bool {
	return syscall.Signal(sig) == syscall.SIGXFSZ
}

func isCPULimitSignal(sig int) bool {
	return syscall.Signal(sig) == syscall.SIGXCPU
}

func signalName(sig int) string {
	switch syscall.Signal(sig) {
	case syscall.SIGABRT:
		return "SIGABRT"
	case syscall.SIGALRM:
		return "SIGALRM"
	case syscall.SIGBUS:
		return "SIGBUS"
	case syscall.SIGFPE:
		return "SIGFPE"
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGILL:
		return "SIGILL"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGKILL:
		return "SIGKILL"
	case syscall.SIGPIPE:
		return "SIGPIPE"
	case syscall.SIGQUIT:
		return "SIGQUIT"
	case syscall.SIGSEGV:
		return "SIGSEGV"
	case syscall.SIGSYS:
		return "SIGSYS"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGXCPU:
		return "SIGXCPU"
	case syscall.SIGXFSZ:
		return "SIGXFSZ"
	default:
		return "SIG" + strconv.Itoa(sig)
	}
}
