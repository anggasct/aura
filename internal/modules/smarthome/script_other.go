//go:build !linux

package smarthome

func platformScriptSandboxSupported() bool {
	return false
}
