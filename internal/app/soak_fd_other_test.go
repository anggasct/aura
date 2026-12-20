//go:build soak && !linux

package app

func soakOpenFDCount() (int, bool) {
	return 0, false
}
