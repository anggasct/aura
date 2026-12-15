//go:build linux && integration

package app

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/connector"
	"github.com/anggasct/aura/internal/platform/sandbox"
)

func TestIntegrationGitHubConnectorRunsInsideTheSandbox(t *testing.T) {
	t.Parallel()
	f := newGitHubPluginFixture(t, connector.NewSandboxStarter(sandbox.Start))

	res, err := f.invoke(t, &githubCallReq{
		tool: "get_pr",
		id:   "sandbox-get-pr",
		args: map[string]any{"repo": "octo/repo", "number": 42},
	})
	if err != nil || !strings.Contains(string(res.Output), `"Fix race"`) {
		t.Fatalf("get_pr inside sandbox = %s (%v)", res.Output, err)
	}

	res, err = f.invoke(t, &githubCallReq{
		tool: "comment",
		id:   "sandbox-comment",
		args: map[string]any{"repo": "octo/repo", "number": 42, "body": "Ship it"},
	})
	if err != nil || !strings.Contains(string(res.Output), `"id":777`) {
		t.Fatalf("comment inside sandbox = %s (%v)", res.Output, err)
	}
	if countEffectsIn(t, f.h.db, "succeeded") != 1 {
		t.Fatal("comment was not journaled as succeeded")
	}
	for _, call := range f.api.recorded() {
		if call.Authorization != "Bearer "+githubPluginBearer {
			t.Fatalf("call without host-injected credential: %+v", call)
		}
	}
}
