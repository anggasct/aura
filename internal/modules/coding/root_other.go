//go:build !linux

package coding

import (
	"errors"
	"os"
	"path"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type portableRepoRoot struct {
	root *os.Root
}

func openRepoRoot(hostPath string) (repoRoot, error) {
	root, err := workspace.OpenHostDir(hostPath)
	if err != nil {
		if fault.HasCode(err, workspace.ErrorCodeSymlink) {
			return nil, errorf(ErrorCodePolicyDenied, "repository root must not be a symbolic link")
		}
		return nil, errorf(ErrorCodeUnavailable, "repository root is unavailable")
	}
	return &portableRepoRoot{root: root}, nil
}

func (r *portableRepoRoot) verifyNoSymlink(relPath string) (os.FileInfo, error) {
	if relPath == "." || relPath == "" {
		info, err := r.root.Lstat(".")
		if err != nil {
			return nil, errorf(ErrorCodeUnavailable, "directory could not be inspected")
		}
		return info, nil
	}
	parts := strings.Split(relPath, "/")
	prefix := ""
	var lastInfo os.FileInfo
	for i, part := range parts {
		if i == 0 {
			prefix = part
		} else {
			prefix = path.Join(prefix, part)
		}
		info, err := r.root.Lstat(prefix)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, errorf(ErrorCodeNotFound, "path not found")
			}
			return nil, errorf(ErrorCodePolicyDenied, "path could not be inspected safely")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errorf(ErrorCodePolicyDenied, "path traverses a symbolic link")
		}
		lastInfo = info
	}
	return lastInfo, nil
}

func (r *portableRepoRoot) openFile(relPath string) (*os.File, error) {
	expected, err := r.verifyNoSymlink(relPath)
	if err != nil {
		return nil, err
	}
	if !expected.Mode().IsRegular() {
		return nil, errorf(ErrorCodeInvalidArgument, "path is not a regular file")
	}
	file, err := r.root.Open(relPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errorf(ErrorCodeNotFound, "file not found")
		}
		return nil, errorf(ErrorCodePolicyDenied, "file could not be opened safely")
	}
	actual, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, errorf(ErrorCodeUnavailable, "file could not be inspected")
	}
	if !os.SameFile(expected, actual) {
		_ = file.Close()
		return nil, errorf(ErrorCodePolicyDenied, "file changed while opening")
	}
	if !actual.Mode().IsRegular() {
		_ = file.Close()
		return nil, errorf(ErrorCodeInvalidArgument, "path is not a regular file")
	}
	return file, nil
}

func (r *portableRepoRoot) openDir(relPath string) (*os.File, error) {
	target := relPath
	if target == "" {
		target = "."
	}
	expected, err := r.verifyNoSymlink(target)
	if err != nil {
		return nil, err
	}
	if !expected.IsDir() {
		return nil, errorf(ErrorCodeInvalidArgument, "path is not a directory")
	}
	file, err := r.root.Open(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errorf(ErrorCodeNotFound, "directory not found")
		}
		return nil, errorf(ErrorCodePolicyDenied, "directory could not be opened safely")
	}
	actual, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, errorf(ErrorCodeUnavailable, "directory could not be inspected")
	}
	if !os.SameFile(expected, actual) {
		_ = file.Close()
		return nil, errorf(ErrorCodePolicyDenied, "directory changed while opening")
	}
	if !actual.IsDir() {
		_ = file.Close()
		return nil, errorf(ErrorCodeInvalidArgument, "path is not a directory")
	}
	return file, nil
}

func (r *portableRepoRoot) close() error {
	return r.root.Close()
}
