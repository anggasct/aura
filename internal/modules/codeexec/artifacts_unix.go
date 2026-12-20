//go:build unix

package codeexec

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

const (
	openOutputFlags = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	soleLink        = 1
)

func refuseLinkCount(info fs.FileInfo) Refusal {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return RefusalUnreadable
	}
	if stat.Nlink != soleLink {
		return RefusalHardLink
	}
	return ""
}

func openOutput(target string) (*os.File, error) {
	fd, err := syscall.Open(target, openOutputFlags|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), outputDirName), nil
}

func openRefusal(err error) Refusal {
	switch {
	case errors.Is(err, syscall.ELOOP):
		return RefusalSymlink
	case errors.Is(err, fs.ErrNotExist):
		return RefusalAbsent
	default:
		return RefusalUnreadable
	}
}
