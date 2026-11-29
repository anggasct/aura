//go:build linux

package workflow_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func assertAgentValidateAuthority(t *testing.T, f *workflowOpFixture, wantCLIOutput, outside string) {
	t.Helper()
	agentValidate := func(path, key string) operationtest.Outcome {
		raw, err := json.Marshal(map[string]string{"file": path})
		if err != nil {
			t.Fatalf("marshal file: %v", err)
		}
		return f.rig.Execute(t.Context(), operationtest.RequestFor("aura_workflow_validate", raw, key))
	}
	res := agentValidate("sample.yaml", "val-1")
	if res.Err != nil || res.Class != toolbroker.ResultOK || res.Output != wantCLIOutput || !strings.Contains(res.Output, `"valid":true`) {
		t.Fatalf("agent validate workspace file = %+v, want %s", res, wantCLIOutput)
	}
	if bad := agentValidate(outside, "val-2"); bad.Class != toolbroker.ResultPolicyDenied {
		t.Errorf("agent validate outside workspace = %+v, want %s", bad, toolbroker.ResultPolicyDenied)
	}
}
