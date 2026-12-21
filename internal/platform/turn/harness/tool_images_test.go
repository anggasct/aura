package harness

import (
	"context"
	"encoding/json"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/vision"
)

func TestWithToolImageAttachmentsCurrentTurnOnlyAndNoMutation(t *testing.T) {
	t.Parallel()
	envOld := testImageEnvelope(t, "")
	envNew := testImageEnvelope(t, "diagram")

	reg := newToolImageRegistry()
	reg.record(callIDPrefix+"old", []json.RawMessage{envOld})
	reg.record(callIDPrefix+"new", []json.RawMessage{envNew})

	oldFRContent := &llm.Content{
		Role: llm.RoleUser,
		Parts: []*llm.Part{{
			FunctionResponse: &llm.FunctionResponse{
				ID:       callIDPrefix + "old",
				Name:     inspectImageToolName,
				Response: map[string]any{"attached": true},
			},
		}},
	}
	newFRContent := &llm.Content{
		Role: llm.RoleUser,
		Parts: []*llm.Part{{
			FunctionResponse: &llm.FunctionResponse{
				ID:       callIDPrefix + "new",
				Name:     inspectImageToolName,
				Response: map[string]any{"attached": true},
			},
		}},
	}

	req := &llm.LLMRequest{
		Contents: []*llm.Content{
			{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "turn 1"}}},
			oldFRContent,
			{Role: llm.RoleModel, Parts: []*llm.Part{{Text: "turn 1 answer"}}},
			{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "turn 2"}}},
			newFRContent,
		},
	}

	cb := withToolImageAttachments(reg)
	if _, err := cb(t.Context(), &CallMeta{}, req); err != nil {
		t.Fatalf("withToolImageAttachments: %v", err)
	}

	if len(req.Contents[1].Parts) != 1 {
		t.Fatalf("prior turn FunctionResponse was mutated: len=%d", len(req.Contents[1].Parts))
	}
	if len(newFRContent.Parts) != 1 {
		t.Fatalf("original Content was mutated in place: len=%d", len(newFRContent.Parts))
	}
	if len(req.Contents[4].Parts) != 3 {
		t.Fatalf("current turn parts = %d, want 3 (FunctionResponse + FileData + AltText)", len(req.Contents[4].Parts))
	}
	filePart := req.Contents[4].Parts[1]
	if filePart.FileData == nil || filePart.FileData.FileURI != "artifact://art-test-1" {
		t.Fatalf("unexpected FileData: %+v", filePart.FileData)
	}
	if filePart.PartMetadata[vision.PartMetadataKey] != string(envNew) {
		t.Fatalf("unexpected PartMetadata: %+v", filePart.PartMetadata)
	}
}

func TestWithToolImageAttachmentsDurableResumeFallback(t *testing.T) {
	t.Parallel()
	env := testImageEnvelope(t, "")
	var refMap map[string]any
	if err := json.Unmarshal(env, &refMap); err != nil {
		t.Fatalf("Unmarshal env: %v", err)
	}

	req := &llm.LLMRequest{
		Contents: []*llm.Content{
			{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "resumed turn"}}},
			{
				Role: llm.RoleUser,
				Parts: []*llm.Part{
					{
						FunctionResponse: &llm.FunctionResponse{
							ID:       callIDPrefix + "resumed_1",
							Name:     inspectImageToolName,
							Response: map[string]any{"attached": true, "image_ref": refMap},
						},
					},
					{
						FunctionResponse: &llm.FunctionResponse{
							ID:       "forged_no_prefix",
							Name:     inspectImageToolName,
							Response: map[string]any{"attached": true, "image_ref": refMap},
						},
					},
				},
			},
		},
	}

	cb := withToolImageAttachments(newToolImageRegistry())
	if _, err := cb(t.Context(), &CallMeta{}, req); err != nil {
		t.Fatalf("withToolImageAttachments: %v", err)
	}
	if len(req.Contents[1].Parts) != 3 {
		t.Fatalf("parts = %d, want 3 (2 FunctionResponses + 1 trusted FileData)", len(req.Contents[1].Parts))
	}
	if req.Contents[1].Parts[2].FileData == nil || req.Contents[1].Parts[2].FileData.FileURI != "artifact://art-test-1" {
		t.Fatalf("unexpected resumed FileData: %+v", req.Contents[1].Parts[2])
	}
}

type visionToolScriptedModel struct {
	visionSupported bool
	calls           int
	seenRequests    []*llm.LLMRequest
}

func (m *visionToolScriptedModel) Name() string { return "vision-scripted" }

func (m *visionToolScriptedModel) SupportsVision() bool { return m.visionSupported }

func (m *visionToolScriptedModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.seenRequests = append(m.seenRequests, req)
		m.calls++
		if m.calls == 1 {
			yield(&llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{{
						FunctionCall: &llm.FunctionCall{
							ID:   "call_inspect_1",
							Name: inspectImageToolName,
							Args: map[string]any{"path": "shot.png"},
						},
					}},
				},
				FinishReason: llm.FinishReasonStop,
				TurnComplete: true,
			}, nil)
			return
		}
		yield(&llm.LLMResponse{
			Content: &llm.Content{
				Role:  llm.RoleModel,
				Parts: []*llm.Part{{Text: "I see the diagram."}},
			},
			FinishReason: llm.FinishReasonStop,
			TurnComplete: true,
		}, nil)
	}
}

type inspectImageBuiltinStub struct {
	env            json.RawMessage
	sawVisionFlag  bool
	recordedVision bool
}

func (s *inspectImageBuiltinStub) Definitions() []BuiltinToolDefinition {
	return []BuiltinToolDefinition{{
		Name:           inspectImageToolName,
		Version:        "v1",
		Description:    "inspect image",
		Schema:         json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"additionalProperties":false}`),
		OutputCanTaint: true,
	}}
}

func (s *inspectImageBuiltinStub) Execute(_ context.Context, req *BuiltinToolRequest) (BuiltinToolResult, error) {
	s.sawVisionFlag = true
	s.recordedVision = req.VisionSupported
	return BuiltinToolResult{
		Output:    json.RawMessage(`{"attached":true,"source":"workspace"}`),
		ImageRefs: []json.RawMessage{s.env},
		Untrusted: true,
	}, nil
}

func TestExecutorInspectImageAttachesRefTaintsAndPropagatesVisionCapability(t *testing.T) {
	t.Parallel()
	env := testImageEnvelope(t, "")

	for _, tc := range []struct {
		name            string
		visionSupported bool
	}{
		{name: "vision supported model", visionSupported: true},
		{name: "non-vision model", visionSupported: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, sessions, _ := newSessionTestDB(t)
			t.Cleanup(func() { _ = db.Close() })
			mustCreateSession(t, db, "session-1")

			scripted := &visionToolScriptedModel{visionSupported: tc.visionSupported}
			stub := &inspectImageBuiltinStub{env: env}
			def := auraagent.Definition{
				ID:           "default",
				Name:         "Default",
				Instructions: "Test",
				Tools:        []string{inspectImageToolName},
			}
			executor, err := NewExecutor(
				"aura",
				"vision-scripted",
				auramodel.Set{"vision-scripted": scripted},
				sessions,
				&fakeBroker{},
				nil,
				nil,
				WithBuiltinToolExecutor(stub),
				WithAgentResolver(&stubResolver{definition: def}, nil),
			)
			if err != nil {
				t.Fatalf("NewExecutor: %v", err)
			}

			req := &turn.TurnRequest{
				TurnID:         "turn-img-1",
				SessionID:      "session-1",
				AgentID:        "default",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Parts:          []runtimeingress.InputPart{{Text: "inspect shot.png"}},
			}

			var sawTaintEvent bool
			for ev, iterErr := range executor.Execute(t.Context(), req) {
				if iterErr != nil {
					t.Fatalf("Execute: %v", iterErr)
				}
				if ev.Kind == turn.EventKindSessionTainted {
					sawTaintEvent = true
				}
			}

			if !stub.sawVisionFlag || stub.recordedVision != tc.visionSupported {
				t.Fatalf("VisionSupported propagated = (%v, %v), want (true, %v)", stub.sawVisionFlag, stub.recordedVision, tc.visionSupported)
			}
			if !sawTaintEvent {
				t.Fatal("expected session.tainted.v1 event after inspect_image")
			}
			if len(scripted.seenRequests) != 2 {
				t.Fatalf("model calls = %d, want 2", len(scripted.seenRequests))
			}
			followUp := scripted.seenRequests[1]
			attached := false
			for _, content := range followUp.Contents {
				for _, part := range content.Parts {
					if part != nil && part.FileData != nil && part.FileData.FileURI == "artifact://art-test-1" {
						if part.PartMetadata[vision.PartMetadataKey] == string(env) {
							attached = true
						}
					}
				}
			}
			if !attached {
				t.Fatal("follow-up model request did not receive attached image_ref FileData part")
			}
		})
	}
}

func TestWithToolImageAttachmentsSurvivesMidTurnSteerRoleUser(t *testing.T) {
	t.Parallel()
	env := testImageEnvelope(t, "screenshot")
	reg := newToolImageRegistry()
	reg.record(callIDPrefix+"img_1", []json.RawMessage{env})

	turnStartPart := &llm.Part{Text: "inspect this image"}
	cb := withToolImageAttachments(reg)

	step1 := &llm.LLMRequest{
		Contents: []*llm.Content{
			{Role: llm.RoleUser, Parts: []*llm.Part{turnStartPart}},
		},
	}
	if _, err := cb(t.Context(), &CallMeta{}, step1); err != nil {
		t.Fatalf("step 1: %v", err)
	}

	step2 := &llm.LLMRequest{
		Contents: []*llm.Content{
			{Role: llm.RoleUser, Parts: []*llm.Part{turnStartPart}},
			{Role: llm.RoleModel, Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: callIDPrefix + "img_1", Name: inspectImageToolName}}}},
			{Role: llm.RoleUser, Parts: []*llm.Part{{FunctionResponse: &llm.FunctionResponse{ID: callIDPrefix + "img_1", Name: inspectImageToolName, Response: map[string]any{"attached": true}}}}},
			{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "also check the header"}}},
		},
	}
	if _, err := cb(t.Context(), &CallMeta{}, step2); err != nil {
		t.Fatalf("step 2: %v", err)
	}
	if len(step2.Contents[2].Parts) != 3 {
		t.Fatalf("inspect_image tool response parts after mid-turn steer = %d, want 3 (FunctionResponse + FileData + AltText)", len(step2.Contents[2].Parts))
	}
	if step2.Contents[2].Parts[1].FileData == nil || step2.Contents[2].Parts[1].FileData.FileURI != "artifact://art-test-1" {
		t.Fatalf("unexpected FileData after steer: %+v", step2.Contents[2].Parts[1])
	}
}
