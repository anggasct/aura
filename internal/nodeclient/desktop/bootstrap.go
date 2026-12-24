package desktop

import (
	"encoding/json"
	"io"
	"os"
	"strings"
)

const maxIPCBootstrapBytes = 4096

type IPCBootstrap struct {
	IPCAddr string `json:"ipc_addr"`
	Token   string `json:"token"`
}

func ReadIPCBootstrapFromFD(fd int64) (IPCBootstrap, error) {
	if fd < 3 {
		return IPCBootstrap{}, Errorf(ErrorCodeInvalidArgument, "astral ipc bootstrap fd must be >= 3")
	}
	f := os.NewFile(uintptr(fd), "astral-ipc-bootstrap")
	if f == nil {
		return IPCBootstrap{}, Errorf(ErrorCodeBackendFailed, "invalid astral ipc bootstrap fd")
	}
	defer func() {
		_ = f.Close()
	}()
	return ReadIPCBootstrap(f)
}

func ReadIPCBootstrap(r io.Reader) (IPCBootstrap, error) {
	if r == nil {
		return IPCBootstrap{}, Errorf(ErrorCodeInvalidArgument, "bootstrap reader must not be nil")
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxIPCBootstrapBytes+1))
	defer clear(raw)
	if err != nil {
		return IPCBootstrap{}, Wrapf(ErrorCodeBackendFailed, err, "read astral ipc bootstrap")
	}
	if len(raw) > maxIPCBootstrapBytes {
		return IPCBootstrap{}, Errorf(ErrorCodeInvalidArgument, "astral ipc bootstrap payload exceeds limit")
	}
	var payload IPCBootstrap
	if err := json.Unmarshal(raw, &payload); err != nil {
		return IPCBootstrap{}, Wrapf(ErrorCodeInvalidArgument, err, "decode astral ipc bootstrap")
	}
	payload.IPCAddr = strings.TrimSpace(payload.IPCAddr)
	payload.Token = strings.TrimSpace(payload.Token)
	if payload.IPCAddr == "" || len(payload.Token) < 32 {
		return IPCBootstrap{}, Errorf(ErrorCodeInvalidArgument, "astral ipc bootstrap missing ipc_addr or token")
	}
	return payload, nil
}
