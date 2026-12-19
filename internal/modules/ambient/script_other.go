//go:build !linux

package ambient

func platformScriptSandboxSupported() bool {
	return false
}
