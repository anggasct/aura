//go:build unix

package skills

import (
	"strconv"
	"syscall"
)

func isScriptFileSizeSignal(sig int) bool {
	return syscall.Signal(sig) == syscall.SIGXFSZ
}

func isScriptSeccompSignal(sig int) bool {
	return syscall.Signal(sig) == syscall.SIGSYS
}

func isScriptCPULimitSignal(sig int) bool {
	return syscall.Signal(sig) == syscall.SIGXCPU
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
