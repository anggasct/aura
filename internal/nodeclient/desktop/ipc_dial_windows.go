//go:build windows

package desktop

import (
	"context"
	"errors"
	"io"
	"os"
	"syscall"
	"time"
	"unsafe"
)

const (
	securitySQOSPresent    uint32 = 0x00100000
	securityIdentification uint32 = 0x00010000
	errorPipeBusy                 = syscall.Errno(231)
)

var procWaitNamedPipeW = syscall.NewLazyDLL("kernel32.dll").NewProc("WaitNamedPipeW")

func dialLocalIPC(ctx context.Context, addr string) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "dial local astral named pipe")
	}
	pathPtr, err := syscall.UTF16PtrFromString(addr)
	if err != nil {
		return nil, Wrapf(ErrorCodeInvalidArgument, err, "encode named pipe path")
	}
	flags := uint32(syscall.FILE_FLAG_OVERLAPPED) | securitySQOSPresent | securityIdentification
	for {
		if err := ctx.Err(); err != nil {
			return nil, Wrapf(ErrorCodeBackendFailed, err, "dial local astral named pipe")
		}
		h, openErr := syscall.CreateFile(
			pathPtr,
			syscall.GENERIC_READ|syscall.GENERIC_WRITE,
			0,
			nil,
			syscall.OPEN_EXISTING,
			flags,
			0,
		)
		if openErr == nil {
			return os.NewFile(uintptr(h), addr), nil
		}
		if !errors.Is(openErr, errorPipeBusy) {
			return nil, Wrapf(ErrorCodeBackendFailed, openErr, "open local astral named pipe")
		}
		waitMs := uint32(100)
		if deadline, hasDeadline := ctx.Deadline(); hasDeadline {
			rem := time.Until(deadline)
			if rem <= 0 {
				return nil, Wrapf(ErrorCodeBackendFailed, context.DeadlineExceeded, "wait for local astral named pipe")
			}
			if rem < 100*time.Millisecond {
				waitMs = uint32(rem.Milliseconds())
				if waitMs == 0 {
					waitMs = 1
				}
			}
		}
		_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(pathPtr)), uintptr(waitMs))
	}
}
