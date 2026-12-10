package agent_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestRegistryInstructionOverlaysAndConcurrentClone(t *testing.T) {
	t.Parallel()

	reg, err := agent.Build(nil, nil, nil, nil, "en")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	baseDef, ok := reg.Lookup(agent.DefaultID)
	if !ok {
		t.Fatalf("Lookup(%q) failed", agent.DefaultID)
	}
	baseInstr, ok := reg.BaseInstructions(agent.DefaultID)
	if !ok || baseInstr != baseDef.Instructions {
		t.Fatalf("BaseInstructions = (%q, %v), want %q", baseInstr, ok, baseDef.Instructions)
	}
	baseDigest := baseDef.EvalDigest()

	ov := agent.InstructionOverlay{
		RevisionID:  "ov-1",
		OverlayText: "Always include concise verification steps.",
		UpdatedAt:   time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC),
	}
	clonedReg, clonedDef, err := reg.CloneWithInstructionOverlay(agent.DefaultID, ov)
	if err != nil {
		t.Fatalf("CloneWithInstructionOverlay: %v", err)
	}
	if !strings.Contains(clonedDef.Instructions, ov.OverlayText) {
		t.Fatalf("cloned instructions missing overlay: %q", clonedDef.Instructions)
	}
	if clonedDef.EvalDigest() == baseDigest {
		t.Fatal("overlay must change EvalDigest")
	}
	liveAfterClone, _ := reg.Lookup(agent.DefaultID)
	if liveAfterClone.Instructions != baseInstr || liveAfterClone.EvalDigest() != baseDigest {
		t.Fatal("CloneWithInstructionOverlay mutated live registry")
	}
	if _, ok := clonedReg.InstructionOverlayFor(agent.DefaultID); !ok {
		t.Fatal("cloned registry missing recorded overlay")
	}

	oversized := agent.InstructionOverlay{
		RevisionID:  "ov-huge",
		OverlayText: strings.Repeat("a", agent.MaxSoulBytes+1),
	}
	if _, err := reg.ApplyInstructionOverlay(agent.DefaultID, oversized); !fault.HasCode(err, agent.ErrorCodeDefinitionInvalid) {
		t.Fatalf("oversized overlay err = %v, want %s", err, agent.ErrorCodeDefinitionInvalid)
	}

	appliedDef, err := reg.ApplyInstructionOverlay(agent.DefaultID, ov)
	if err != nil {
		t.Fatalf("ApplyInstructionOverlay: %v", err)
	}
	if appliedDef.EvalDigest() != clonedDef.EvalDigest() {
		t.Fatalf("applied EvalDigest %s != cloned %s", appliedDef.EvalDigest(), clonedDef.EvalDigest())
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				_, _ = reg.Lookup(agent.DefaultID)
				_ = reg.List()
				_, _ = reg.ApplyInstructionOverlay(agent.DefaultID, ov)
				_, _ = reg.ClearInstructionOverlay(agent.DefaultID)
			}
		}()
	}
	wg.Wait()

	clearedDef, err := reg.ClearInstructionOverlay(agent.DefaultID)
	if err != nil {
		t.Fatalf("ClearInstructionOverlay: %v", err)
	}
	if clearedDef.Instructions != baseInstr || clearedDef.EvalDigest() != baseDigest {
		t.Fatal("ClearInstructionOverlay did not restore base instructions and digest")
	}
}
