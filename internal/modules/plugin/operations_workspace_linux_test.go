//go:build linux

package plugin_test

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func assertAgentOutsideInstall(t *testing.T, f *pluginOpFixture, outside string) {
	t.Helper()
	rawOutside := mustJSONBytes(t, map[string]string{"path": outside})
	if bad := f.rig.Execute(t.Context(), operationtest.RequestFor("aura_plugin_install", rawOutside, "agent:outside")); bad.Class != toolbroker.ResultPolicyDenied {
		t.Errorf("agent outside install = %+v, want %s", bad, toolbroker.ResultPolicyDenied)
	}
}
