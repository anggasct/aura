//go:build linux && !integration

package app

import (
	"os"
	"testing"

	"github.com/anggasct/aura/internal/platform/sandbox"
)

func TestMain(m *testing.M) {
	if sandbox.IsChild(os.Args) {
		os.Exit(sandbox.RunChild())
	}
	if len(os.Args) >= 5 && os.Args[1] == appConnectorTestJailArg {
		os.Exit(runAppConnectorTestJail(os.Args[2], os.Args[3], os.Args[4], os.Args[5:]))
	}
	code := m.Run()
	cleanupCachedConnectors()
	os.Exit(code)
}
