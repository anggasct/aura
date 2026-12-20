//go:build !unix

package config

import (
	"errors"
	"io/fs"
	"os"
)

func openInitTempFile(root *os.Root, tmpName string) (*os.File, error) {
	if _, err := root.Lstat(tmpName); err == nil {
		return nil, fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	tmpFile, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	lstatInfo, lstatErr := root.Lstat(tmpName)
	fileInfo, statErr := tmpFile.Stat()
	if lstatErr != nil || statErr != nil || lstatInfo.Mode()&fs.ModeSymlink != 0 || !lstatInfo.Mode().IsRegular() || !os.SameFile(fileInfo, lstatInfo) {
		_ = tmpFile.Close()
		_ = root.Remove(tmpName)
		return nil, errors.New("starter config temp file failed non-symlink verification")
	}
	return tmpFile, nil
}
