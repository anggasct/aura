//go:build !unix

package lsptools

import "os/exec"

func configureUnconfinedProcessGroup(_ *exec.Cmd) {}

func killUnconfinedProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
