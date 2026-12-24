//go:build windows

package desktop

import (
	"context"
	"io"
	"os"
)

func dialLocalIPC(ctx context.Context, addr string) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "dial local astral named pipe")
	}
	f, err := os.OpenFile(addr, os.O_RDWR, 0)
	if err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "open local astral named pipe")
	}
	return f, nil
}
