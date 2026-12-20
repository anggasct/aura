//go:build !unix

package codeexec

import "syscall"

func isPolicySignal(int) bool {
	return false
}

func isCPULimitSignal(sig int) bool {
	return sig == int(syscall.SIGKILL)
}
