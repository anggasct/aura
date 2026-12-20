//go:build !unix && !windows

package skills

import "os"

func isHardLinked(*os.File) bool {
	return true
}
