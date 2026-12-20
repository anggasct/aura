//go:build !unix

package codeexec

import (
	"errors"
	"io/fs"
	"os"
)

func refuseLinkCount(fs.FileInfo) Refusal {
	return RefusalUnreadable
}

func openOutput(string) (*os.File, error) {
	return nil, Errorf(ErrorCodeRunFailed, "artifact import requires a Unix platform")
}

func openRefusal(err error) Refusal {
	if errors.Is(err, fs.ErrNotExist) {
		return RefusalAbsent
	}
	return RefusalUnreadable
}
