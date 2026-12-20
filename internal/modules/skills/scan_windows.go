//go:build windows

package skills

import (
	"os"
	"syscall"
)

func isHardLinked(handle *os.File) bool {
	conn, err := handle.SyscallConn()
	if err != nil {
		return true
	}
	var info syscall.ByHandleFileInformation
	var sysErr error
	if err := conn.Control(func(fd uintptr) {
		sysErr = syscall.GetFileInformationByHandle(syscall.Handle(fd), &info)
	}); err != nil || sysErr != nil {
		return true
	}
	return info.NumberOfLinks > 1
}
