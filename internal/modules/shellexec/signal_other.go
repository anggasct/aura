//go:build !unix

package shellexec

import (
	"strconv"
	"syscall"

	"github.com/anggasct/aura/internal/platform/sandbox"
)

func isSeccompExit(*sandbox.Result) bool {
	return false
}

func isSeccompSignal(int) bool {
	return false
}

func isFileSizeSignal(int) bool {
	return false
}

func isCPULimitSignal(int) bool {
	return false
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
	case syscall.SIGTERM:
		return "SIGTERM"
	default:
		return "SIG" + strconv.Itoa(sig)
	}
}
