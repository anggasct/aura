package approval

import (
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestReplaceRulesValidatesBeforeMutating(t *testing.T) {
	engine := newTestEngine(t)

	invalid := Rule{ToolName: "", ToolVersion: "v1"}
	if err := engine.ReplaceRules([]string{"read_file"}, []Rule{invalid}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("ReplaceRules(invalid) = %v, want invalid_argument", err)
	}
	if _, ok := engine.Policy().Rules["read_file"]; !ok {
		t.Fatal("ReplaceRules(invalid) removed existing rule before validation")
	}

	dup := []Rule{
		{ToolName: "plugin_demo_a", ToolVersion: "v1", AllowedTrust: []TrustLabel{TrustOwnerInput}, Constraints: Constraints{MaxOutputBytes: 1024, Timeout: time.Second}},
		{ToolName: "plugin_demo_a", ToolVersion: "v1", AllowedTrust: []TrustLabel{TrustOwnerInput}, Constraints: Constraints{MaxOutputBytes: 1024, Timeout: time.Second}},
	}
	if err := engine.ReplaceRules([]string{"read_file"}, dup); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("ReplaceRules(duplicate) = %v, want invalid_argument", err)
	}
	if _, ok := engine.Policy().Rules["read_file"]; !ok {
		t.Fatal("ReplaceRules(duplicate) removed existing rule before validation")
	}
}

func TestReplaceRulesAtomicUnderConcurrentEvaluate(t *testing.T) {
	engine := newTestEngine(t)
	ruleA := Rule{
		ToolName:     "plugin_demo_a",
		ToolVersion:  "v1",
		AllowedTrust: []TrustLabel{TrustOwnerInput},
		Constraints:  Constraints{MaxOutputBytes: 1024, Timeout: time.Second},
	}
	ruleB := Rule{
		ToolName:         "plugin_demo_b",
		ToolVersion:      "v1",
		AllowedTrust:     []TrustLabel{TrustOwnerInput},
		RequiresApproval: true,
		Constraints:      Constraints{MaxOutputBytes: 1024, Timeout: time.Second},
	}
	if err := engine.ReplaceRules(nil, []Rule{ruleA}); err != nil {
		t.Fatalf("initial ReplaceRules: %v", err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reqA := testRequest("plugin_demo_a")
			reqB := testRequest("plugin_demo_b")
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = engine.Evaluate(t.Context(), &reqA)
					_, _ = engine.Evaluate(t.Context(), &reqB)
				}
			}
		}()
	}

	for range 50 {
		if err := engine.ReplaceRules([]string{"plugin_demo_a"}, []Rule{ruleB}); err != nil {
			t.Fatalf("ReplaceRules(a->b): %v", err)
		}
		if err := engine.ReplaceRules([]string{"plugin_demo_b"}, []Rule{ruleA}); err != nil {
			t.Fatalf("ReplaceRules(b->a): %v", err)
		}
	}
	close(stop)
	wg.Wait()

	if err := engine.ReplaceRules([]string{"plugin_demo_a"}, nil); err != nil {
		t.Fatalf("ReplaceRules(remove-only): %v", err)
	}
	policy := engine.Policy()
	if _, ok := policy.Rules["plugin_demo_a"]; ok {
		t.Fatal("plugin_demo_a still present after remove-only ReplaceRules")
	}
	if _, ok := policy.Rules["plugin_demo_b"]; ok {
		t.Fatal("plugin_demo_b still present after ReplaceRules")
	}
}
