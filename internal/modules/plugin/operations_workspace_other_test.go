//go:build !linux

package plugin_test

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func assertAgentOutsideInstall(t *testing.T, f *pluginOpFixture, outside string) {
	t.Helper()
	rawOutside := mustJSONBytes(t, map[string]string{"path": outside})
	bad := f.rig.Execute(t.Context(), operationtest.RequestFor("aura_plugin_install", rawOutside, "agent:outside"))
	if bad.Class != toolbroker.ResultExecutionFailed || bad.Err == nil || !strings.Contains(bad.Err.Error(), "source_unavailable") {
		t.Errorf("agent outside install = %+v, want source_unavailable refusal", bad)
	}
	if bad.Err != nil && strings.Contains(bad.Err.Error(), f.workspace) {
		t.Errorf("error %q names the workspace path", bad.Err)
	}
}
