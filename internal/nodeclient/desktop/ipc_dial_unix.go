//go:build unix

package desktop

import (
	"context"
	"io"
	"net"
	"time"
)

func dialLocalIPC(ctx context.Context, addr string) (io.ReadWriteCloser, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", addr)
	if err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "dial local astral unix socket")
	}
	return conn, nil
}
