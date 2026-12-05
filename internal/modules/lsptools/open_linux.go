//go:build linux

package lsptools

import (
	"os"

	"github.com/anggasct/aura/internal/platform/workspace"
)

func openConfinedRegularFile(wsRoot, cleanRel string) (*os.File, error) {
	f, err := workspace.OpenRead(wsRoot, cleanRel)
	if err != nil {
		return nil, errLSP(ErrorCodePolicyDenied, "source file cannot be opened within workspace")
	}
	info, sErr := f.Stat()
	if sErr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, errLSP(ErrorCodePolicyDenied, "source file must be a regular file")
	}
	return f, nil
}
