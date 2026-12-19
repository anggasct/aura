package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"iter"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type testMicroCompactor struct {
	mu           sync.Mutex
	keepRecent   int
	batchStride  int
	minMaskBytes int
	pressureStep int
	spillCalls   int
	spilledBlobs map[string][]byte
}

func (c *testMicroCompactor) stepIndices(req *MicroCompactRequest) []int {
	start := max(req.TurnStartContentIdx, 0)
	var out []int
	for i := start; i < len(req.Contents); i++ {
		if hasFunctionResponse(req.Contents[i]) {
			out = append(out, i)
		}
	}
	return out
}

func (c *testMicroCompactor) ShouldAdvance(req *MicroCompactRequest) (advance bool, trigger string, err error) {
	steps := c.stepIndices(req)
	eligible := max(len(steps)-c.keepRecent, 0)
	prev := 0
	if req.State != nil {
		prev = req.State.MaskedThroughStep
	}
	if eligible <= prev {
		return false, "", nil
	}
	if c.pressureStep > 0 && len(steps) >= c.pressureStep {
		return true, "pressure", nil
	}
	if eligible-prev >= c.batchStride {
		return true, "stride", nil
	}
	return false, "", nil
}

func (c *testMicroCompactor) MicroCompact(_ context.Context, req *MicroCompactRequest) (*MicroCompactResult, error) {
	steps := c.stepIndices(req)
	state := req.State.Clone()
	prev := state.MaskedThroughStep

	adv, trigger, err := c.ShouldAdvance(req)
	if err != nil {
		return nil, err
	}
	target := prev
	if adv {
		target = max(len(steps)-c.keepRecent, 0)
	}
	if target == 0 {
		return &MicroCompactResult{Contents: req.Contents, State: state}, nil
	}

	out := make([]*llm.Content, len(req.Contents))
	copy(out, req.Contents)
	maskedParts := 0
	var savedBytes int64

	for stepIdx := range min(target, len(steps)) {
		contentIdx := steps[stepIdx]
		orig := req.Contents[contentIdx]
		if orig == nil {
			continue
		}
		parts := make([]*llm.Part, len(orig.Parts))
		copy(parts, orig.Parts)
		modified := false
		for pIdx, p := range orig.Parts {
			if p == nil || p.FunctionResponse == nil {
				continue
			}
			fr := p.FunctionResponse
			if fr.Name == "plan_submit" || fr.Name == "todo_write" {
				continue
			}
			raw, err := json.Marshal(fr.Response)
			if err != nil {
				return nil, err
			}
			if len(raw) < c.minMaskBytes {
				continue
			}
			key := fr.ID
			if key == "" {
				key = fmt.Sprintf("step:%d:part:%d", stepIdx+1, pIdx)
			}
			rec, exists := state.SpilledArtifacts[key]
			if !exists {
				sum := sha256.Sum256(raw)
				sha16 := hex.EncodeToString(sum[:])[:16]
				if artID, ok := fr.Response["artifact_id"].(string); ok && artID != "" {
					rec = MicroCompactSpillRecord{ArtifactID: artID, SHA256: sha16}
				} else {
					c.mu.Lock()
					c.spillCalls++
					artID := fmt.Sprintf("art_%s_%d", fr.Name, c.spillCalls)
					if c.spilledBlobs == nil {
						c.spilledBlobs = make(map[string][]byte)
					}
					c.spilledBlobs[artID] = append([]byte(nil), raw...)
					c.mu.Unlock()
					rec = MicroCompactSpillRecord{ArtifactID: artID, SHA256: sha16}
				}
				if state.SpilledArtifacts == nil {
					state.SpilledArtifacts = make(map[string]MicroCompactSpillRecord)
				}
				state.SpilledArtifacts[key] = rec
			}
			stub := map[string]any{
				"micro_compacted": true,
				"tool_name":       fr.Name,
				"artifact_id":     rec.ArtifactID,
				"sha256":          rec.SHA256,
				"original_bytes":  len(raw),
				"head_preview":    string(raw[:min(64, len(raw))]),
				"hint":            "Output masked to preserve context budget. Call artifact_read or artifact_grep with artifact_id if needed.",
			}
			stubBytes, err := json.Marshal(stub)
			if err != nil {
				return nil, err
			}
			pCopy := *p
			frCopy := *fr
			frCopy.Response = stub
			pCopy.FunctionResponse = &frCopy
			parts[pIdx] = &pCopy
			modified = true
			if stepIdx+1 > prev {
				maskedParts++
				if delta := int64(len(raw)) - int64(len(stubBytes)); delta > 0 {
					savedBytes += delta
				}
			}
		}
		if modified {
			cCopy := *orig
			cCopy.Parts = parts
			out[contentIdx] = &cCopy
		}
	}

	state.MaskedThroughStep = target
	return &MicroCompactResult{
		Contents:     out,
		State:        state,
		Advanced:     adv,
		Trigger:      trigger,
		MaskedParts:  maskedParts,
		SavedBytes:   savedBytes,
		NewWatermark: target,
	}, nil
}

type scriptedMultiStepModel struct {
	mu        sync.Mutex
	totalCall int
	requests  [][]*llm.Content
}

func (m *scriptedMultiStepModel) Name() string { return "scripted-micro" }

func (m *scriptedMultiStepModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.mu.Lock()
		step := len(m.requests) + 1
		snap := make([]*llm.Content, len(req.Contents))
		copy(snap, req.Contents)
		m.requests = append(m.requests, snap)
		m.mu.Unlock()

		if step <= m.totalCall {
			toolName := "read_file"
			if step == 2 {
				toolName = "plan_submit"
			}
			yield(&llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{
						{
							FunctionCall: &llm.FunctionCall{
								ID:   fmt.Sprintf("call-%d", step),
								Name: toolName,
								Args: map[string]any{"step": step},
							},
						},
					},
				},
			}, nil)
			return
		}
		yield(&llm.LLMResponse{
			Content: llm.NewContentFromText("all done", llm.RoleModel),
		}, nil)
	}
}

type staticLargeTool struct {
	name string
}

func (t staticLargeTool) Name() string        { return t.name }
func (t staticLargeTool) Description() string { return "test tool" }
func (t staticLargeTool) Declaration() *llm.FunctionDeclaration {
	return &llm.FunctionDeclaration{Name: t.name, Description: "test tool"}
}
func (t staticLargeTool) Run(_ context.Context, _ *CallMeta, _ map[string]any) (map[string]any, error) {
	return map[string]any{"stdout": strings.Repeat("A", 1200)}, nil
}

type recordingMicroObserver struct {
	mu       sync.Mutex
	triggers []string
	parts    int
	saved    int64
}

func (o *recordingMicroObserver) RecordMicroCompact(_ context.Context, trigger string, maskedParts int, savedBytes int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.triggers = append(o.triggers, trigger)
	o.parts += maskedParts
	o.saved += savedBytes
}

func TestHarnessMicroCompactionPrefixStabilityAndSQLiteImmutability(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), principal.Schema())
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	now := time.Now().UTC()
	if err := sessions.Create(t.Context(), &turn.Session{
		ID:        "sess-mc-1",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "terminal",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	model := &scriptedMultiStepModel{totalCall: 12}
	mc := &testMicroCompactor{
		keepRecent:   4,
		batchStride:  4,
		minMaskBytes: 512,
	}
	obs := &recordingMicroObserver{}
	exec, err := NewExecutor(
		"aura",
		"scripted-micro",
		singleModelSource{llm: model},
		sessions,
		&fakeBroker{},
		[]Tool{staticLargeTool{name: "read_file"}, staticLargeTool{name: "plan_submit"}},
		slog.New(slog.DiscardHandler),
		WithMicroCompactor(mc),
		WithMicroCompactObserver(obs),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	req := &turn.TurnRequest{
		SessionID:      "sess-mc-1",
		TurnID:         "turn-mc-1",
		AgentID:        "main",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "run 12 tool steps"}},
	}
	var seq uint64
	for ev, err := range exec.Execute(t.Context(), req) {
		if err != nil {
			t.Fatalf("exec.Execute: %v", err)
		}
		seq++
		ev.Sequence = seq
		if err := events.Append(t.Context(), &ev); err != nil {
			t.Fatalf("append event: %v", err)
		}
	}

	if len(model.requests) != 13 {
		t.Fatalf("model calls = %d, want 13", len(model.requests))
	}

	for i := 1; i < len(model.requests); i++ {
		if i == 8 || i == 12 {
			continue
		}
		prevRaw, err := json.Marshal(model.requests[i-1])
		if err != nil {
			t.Fatalf("marshal prev request %d: %v", i-1, err)
		}
		currPrefix, err := json.Marshal(model.requests[i][:len(model.requests[i-1])])
		if err != nil {
			t.Fatalf("marshal curr prefix %d: %v", i, err)
		}
		if !bytes.Equal(prevRaw, currPrefix) {
			t.Fatalf("model call %d mutated prompt prefix between stride boundaries", i+1)
		}
	}

	if len(obs.triggers) != 2 || obs.triggers[0] != "stride" || obs.triggers[1] != "stride" {
		t.Fatalf("triggers = %v, want [stride stride]", obs.triggers)
	}

	finalReq := model.requests[len(model.requests)-1]
	foundMasked := 0
	foundExemptPlan := false
	for _, c := range finalReq {
		for _, p := range c.Parts {
			if p == nil || p.FunctionResponse == nil {
				continue
			}
			if p.FunctionResponse.Name == "plan_submit" {
				if _, ok := p.FunctionResponse.Response["micro_compacted"]; ok {
					t.Fatal("exempt plan_submit was masked")
				}
				foundExemptPlan = true
			}
			if p.FunctionResponse.Response["micro_compacted"] == true {
				foundMasked++
			}
		}
	}
	if !foundExemptPlan {
		t.Fatal("missing plan_submit response in final request")
	}
	if foundMasked != 7 {
		t.Fatalf("masked responses in final request = %d, want 7 (steps 1..8 excluding step 2 plan_submit)", foundMasked)
	}

	storedEvents, err := sessions.ListEvents(t.Context(), "sess-mc-1", 0, 100)
	if err != nil {
		t.Fatalf("sessions.ListEvents: %v", err)
	}
	for _, ev := range storedEvents {
		if strings.Contains(string(ev.Payload), `"micro_compacted":true`) {
			t.Fatalf("persisted SQLite runtime_event was mutated with micro_compacted stub: seq=%d", ev.Sequence)
		}
	}
}

func TestHarnessMicroCompactionDurableReplayDeterminism(t *testing.T) {
	inv := &journalInvocation{}
	ctx := scopedContext(t, inv)

	mc1 := &testMicroCompactor{
		keepRecent:   4,
		batchStride:  4,
		minMaskBytes: 512,
	}
	cb1 := withMicroCompaction(mc1, nil, 100000, "sess-durable-1")

	buildReq := func(toolSteps int) *llm.LLMRequest {
		contents := []*llm.Content{llm.NewContentFromText("prompt", llm.RoleUser)}
		for s := 1; s <= toolSteps; s++ {
			contents = append(contents,
				llm.NewContentFromText(fmt.Sprintf("call-%d", s), llm.RoleModel),
				&llm.Content{
					Role: llm.RoleUser,
					Parts: []*llm.Part{
						{
							FunctionResponse: &llm.FunctionResponse{
								ID:       fmt.Sprintf("call-%d", s),
								Name:     "read_file",
								Response: map[string]any{"stdout": strings.Repeat("Z", 1200)},
							},
						},
					},
				},
			)
		}
		return &llm.LLMRequest{Contents: contents}
	}

	var firstRunOutputs [][]byte
	for step := 1; step <= 9; step++ {
		req := buildReq(step)
		if _, err := cb1(ctx, &CallMeta{SessionID: "sess-durable-1"}, req); err != nil {
			t.Fatalf("run1 step %d: %v", step, err)
		}
		raw, err := json.Marshal(req.Contents)
		if err != nil {
			t.Fatalf("marshal run1 step %d: %v", step, err)
		}
		firstRunOutputs = append(firstRunOutputs, raw)
	}

	inv.mu.Lock()
	journalKeys := make([]string, 0, len(inv.journal))
	for k := range inv.journal {
		journalKeys = append(journalKeys, k)
	}
	inv.mu.Unlock()

	if len(journalKeys) != 1 || journalKeys[0] != "micro-compact-8" {
		t.Fatalf("durable journal keys = %v, want [micro-compact-8] (zero actions on non-advancing steps)", journalKeys)
	}
	if mc1.spillCalls != 4 {
		t.Fatalf("run1 spillCalls = %d, want 4", mc1.spillCalls)
	}

	mc2 := &testMicroCompactor{
		keepRecent:   4,
		batchStride:  4,
		minMaskBytes: 512,
	}
	cb2 := withMicroCompaction(mc2, nil, 100000, "sess-durable-1")

	for step := 1; step <= 9; step++ {
		req := buildReq(step)
		if _, err := cb2(ctx, &CallMeta{SessionID: "sess-durable-1"}, req); err != nil {
			t.Fatalf("replay step %d: %v", step, err)
		}
		raw, err := json.Marshal(req.Contents)
		if err != nil {
			t.Fatalf("marshal replay step %d: %v", step, err)
		}
		if !bytes.Equal(raw, firstRunOutputs[step-1]) {
			t.Fatalf("replay step %d diverged from original run", step)
		}
	}

	if mc2.spillCalls != 0 {
		t.Fatalf("replay created %d duplicate artifact blobs, want 0", mc2.spillCalls)
	}
}

func TestHarnessMicroCompactionMidTurnCompactionAnchorStability(t *testing.T) {
	mc := &testMicroCompactor{
		keepRecent:   2,
		batchStride:  2,
		minMaskBytes: 512,
	}
	cb := withMicroCompaction(mc, nil, 100000, "sess-anchor-1")

	priorUser1 := llm.NewContentFromText("prior-user-1", llm.RoleUser)
	priorModel1 := llm.NewContentFromText("prior-model-1", llm.RoleModel)
	priorUser2 := llm.NewContentFromText("prior-user-2", llm.RoleUser)
	priorModel2 := llm.NewContentFromText("prior-model-2", llm.RoleModel)
	priorSummary := llm.NewContentFromText("compacted summary", llm.RoleUser)

	activeTurnUser := llm.NewContentFromText("active turn prompt", llm.RoleUser)
	activeSteps := make([]*llm.Content, 0, 10)
	for s := 1; s <= 5; s++ {
		activeSteps = append(activeSteps,
			llm.NewContentFromText(fmt.Sprintf("call-%d", s), llm.RoleModel),
			&llm.Content{
				Role: llm.RoleUser,
				Parts: []*llm.Part{
					{
						FunctionResponse: &llm.FunctionResponse{
							ID:       fmt.Sprintf("call-%d", s),
							Name:     "read_file",
							Response: map[string]any{"stdout": strings.Repeat("M", 1200)},
						},
					},
				},
			},
		)
	}

	req1 := &llm.LLMRequest{
		Contents: []*llm.Content{priorUser1, priorModel1, priorUser2, priorModel2, activeTurnUser},
	}
	if _, err := cb(t.Context(), &CallMeta{SessionID: "sess-anchor-1"}, req1); err != nil {
		t.Fatalf("step 1: %v", err)
	}

	req2Contents := append([]*llm.Content{priorUser1, priorModel1, priorUser2, priorModel2, activeTurnUser}, activeSteps[:8]...)
	req2 := &llm.LLMRequest{Contents: req2Contents}
	if _, err := cb(t.Context(), &CallMeta{SessionID: "sess-anchor-1"}, req2); err != nil {
		t.Fatalf("step 2: %v", err)
	}
	if req2.Contents[6].Parts[0].FunctionResponse.Response["micro_compacted"] != true ||
		req2.Contents[8].Parts[0].FunctionResponse.Response["micro_compacted"] != true {
		t.Fatalf("expected active steps 1 and 2 to be masked at stride boundary")
	}

	compactedPrior := []*llm.Content{priorSummary, activeTurnUser}
	compactedPrior = append(compactedPrior, activeSteps...)
	req3 := &llm.LLMRequest{Contents: compactedPrior}
	if _, err := cb(t.Context(), &CallMeta{SessionID: "sess-anchor-1"}, req3); err != nil {
		t.Fatalf("step 3 after mid-turn compaction: %v", err)
	}
	if req3.Contents[3].Parts[0].FunctionResponse.Response["micro_compacted"] != true ||
		req3.Contents[5].Parts[0].FunctionResponse.Response["micro_compacted"] != true {
		t.Fatalf("mid-turn history compaction shifted anchor and unmasked active steps 1 and 2")
	}
	if _, masked := req3.Contents[7].Parts[0].FunctionResponse.Response["micro_compacted"]; masked {
		t.Fatalf("step 3 should remain unmasked until next stride")
	}
}
