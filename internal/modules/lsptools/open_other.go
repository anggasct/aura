//go:build !linux

package lsptools

import (
	"os"
	"path/filepath"
)

func openConfinedRegularFile(wsRoot, cleanRel string) (*os.File, error) {
	root, openErr := os.OpenRoot(wsRoot)
	if openErr != nil {
		return nil, errLSP(ErrorCodeCapabilityUnavailable, "workspace root cannot be opened")
	}
	defer func() { _ = root.Close() }()

	relPath := filepath.FromSlash(cleanRel)
	linfo, lErr := root.Lstat(relPath)
	if lErr != nil {
		return nil, errLSP(ErrorCodePolicyDenied, "source file cannot be opened within workspace")
	}
	if !linfo.Mode().IsRegular() {
		return nil, errLSP(ErrorCodePolicyDenied, "source file must be a regular file")
	}
	f, fErr := root.Open(relPath)
	if fErr != nil {
		return nil, errLSP(ErrorCodePolicyDenied, "source file cannot be opened within workspace")
	}
	info, sErr := f.Stat()
	if sErr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, errLSP(ErrorCodePolicyDenied, "source file must be a regular file")
	}
	return f, nil
}
