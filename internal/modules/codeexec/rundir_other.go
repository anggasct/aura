//go:build !unix

package codeexec

import "os"

func lockDir(*os.File) error {
	return Errorf(ErrorCodeRunFailed, "run directory locking requires a Unix platform")
}
