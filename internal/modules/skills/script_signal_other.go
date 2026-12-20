//go:build !unix

package skills

import (
	"strconv"
	"syscall"
)

func isScriptFileSizeSignal(int) bool {
	return false
}

func isScriptSeccompSignal(int) bool {
	return false
}

func isScriptCPULimitSignal(int) bool {
	return false
}

func scriptSignalName(sig int) string {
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
