//go:build !linux

package workflow_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func assertAgentValidateAuthority(t *testing.T, f *workflowOpFixture, _, outside string) {
	t.Helper()
	agentValidate := func(path, key string) operationtest.Outcome {
		raw, err := json.Marshal(map[string]string{"file": path})
		if err != nil {
			t.Fatalf("marshal file: %v", err)
		}
		return f.rig.Execute(t.Context(), operationtest.RequestFor("aura_workflow_validate", raw, key))
	}
	for _, tc := range []struct {
		name string
		path string
		key  string
	}{
		{name: "workspace file", path: "sample.yaml", key: "val-1"},
		{name: "outside workspace", path: outside, key: "val-2"},
	} {
		bad := agentValidate(tc.path, tc.key)
		if bad.Class != toolbroker.ResultExecutionFailed || bad.Err == nil || !strings.Contains(bad.Err.Error(), "source_unavailable") {
			t.Errorf("agent validate %s = %+v, want source_unavailable refusal", tc.name, bad)
		}
		if bad.Err != nil && strings.Contains(bad.Err.Error(), f.workspaceDir) {
			t.Errorf("error %q names the workspace path", bad.Err)
		}
	}
}
