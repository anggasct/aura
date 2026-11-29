//go:build !unix

package plugin_test

import (
	"errors"
	"os"
)

func holdExclusiveLockForTest(*os.File) error {
	return errors.New("unsupported")
}
