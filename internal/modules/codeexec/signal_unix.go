//go:build unix

package codeexec

import "syscall"

func isPolicySignal(sig int) bool {
	return sig == int(syscall.SIGSYS)
}

func isCPULimitSignal(sig int) bool {
	return sig == int(syscall.SIGKILL) || sig == int(syscall.SIGXCPU)
}
