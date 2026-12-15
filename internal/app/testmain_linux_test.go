//go:build linux && !integration

package app

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	code := m.Run()
	cleanupCachedConnectors()
	os.Exit(code)
}
