//go:build linux

package skills_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func assertAgentValidateAuthority(t *testing.T, f *skillsOpFixture, outside string) {
	t.Helper()
	agentValidate := func(path, key string) operationtest.Outcome {
		raw, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatalf("marshal path: %v", err)
		}
		return f.rig.Execute(t.Context(), operationtest.RequestFor("aura_skills_validate", raw, key))
	}
	res := agentValidate("my-skill", "agent:val-1")
	if res.Err != nil || res.Class != toolbroker.ResultOK || !strings.Contains(res.Output, `"valid":true`) {
		t.Fatalf("agent validate workspace skill = %+v", res)
	}
	if bad := agentValidate(outside, "agent:val-2"); bad.Class != toolbroker.ResultPolicyDenied {
		t.Errorf("agent validate outside workspace = %+v, want %s", bad, toolbroker.ResultPolicyDenied)
	}
}
