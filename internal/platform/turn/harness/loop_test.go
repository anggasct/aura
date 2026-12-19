package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestEventsToContentsPrunesOrphansRelocatesResponsesAndStripsNilParts(t *testing.T) {
	events := []*llm.Event{
		{
			ID:     "e1",
			Author: userAuthor,
			LLMResponse: llm.LLMResponse{
				Content: &llm.Content{
					Role:  llm.RoleUser,
					Parts: []*llm.Part{nil, {}, {Text: "hello"}},
				},
			},
		},
		{
			ID:     "e2-orphan-call",
			Author: "aura",
			LLMResponse: llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{
						{FunctionCall: &llm.FunctionCall{ID: "call_orphan", Name: "read_file"}},
					},
				},
			},
		},
		{
			ID:     "e3-orphan-resp",
			Author: "aura",
			LLMResponse: llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleUser,
					Parts: []*llm.Part{
						{FunctionResponse: &llm.FunctionResponse{ID: "call_missing", Name: "read_file", Response: map[string]any{"ok": true}}},
					},
				},
			},
		},
		{
			ID:     "e4-paired-call",
			Author: "aura",
			LLMResponse: llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{
						{FunctionCall: &llm.FunctionCall{ID: "call_ok", Name: "list_dir"}},
					},
				},
			},
		},
		{
			ID:     "e5-interleaved-note",
			Author: userAuthor,
			LLMResponse: llm.LLMResponse{
				Content: llm.NewContentFromText("follow-up", llm.RoleUser),
			},
		},
		{
			ID:     "e6-late-resp-no-role",
			Author: "aura",
			LLMResponse: llm.LLMResponse{
				Content: &llm.Content{
					Parts: []*llm.Part{
						{FunctionResponse: &llm.FunctionResponse{ID: "call_ok", Name: "list_dir", Response: map[string]any{"entries": []string{"a"}}}},
					},
				},
			},
		},
		{
			ID:                 "e7-long-running",
			Author:             "aura",
			LongRunningToolIDs: []string{"call_lr"},
			LLMResponse: llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{
						{FunctionCall: &llm.FunctionCall{ID: "call_lr", Name: "wait_job"}},
					},
				},
			},
		},
	}

	got := eventsToContents(events)
	if len(got) != 5 {
		t.Fatalf("len(contents) = %d, want 5: %+v", len(got), got)
	}
	if len(got[0].Parts) != 1 || got[0].Parts[0].Text != "hello" {
		t.Fatalf("contents[0] = %+v, want single text part", got[0])
	}
	if got[1].Parts[0].FunctionCall == nil || got[1].Parts[0].FunctionCall.ID != "call_ok" {
		t.Fatalf("contents[1] = %+v, want call_ok", got[1])
	}
	if got[2].Role != llm.RoleUser || got[2].Parts[0].FunctionResponse == nil || got[2].Parts[0].FunctionResponse.ID != "call_ok" {
		t.Fatalf("contents[2] = %+v, want relocated user FunctionResponse for call_ok", got[2])
	}
	if got[3].Parts[0].Text != "follow-up" {
		t.Fatalf("contents[3] = %+v, want follow-up", got[3])
	}
	if got[4].Parts[0].FunctionCall == nil || got[4].Parts[0].FunctionCall.ID != "call_lr" {
		t.Fatalf("contents[4] = %+v, want retained long-running call_lr", got[4])
	}
}

type stepFuncModel struct {
	name  string
	steps []func(req *llm.LLMRequest) iter.Seq2[*llm.LLMResponse, error]
	seen  []*llm.LLMRequest
}

func (m *stepFuncModel) Name() string { return m.name }

func (m *stepFuncModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	idx := len(m.seen)
	m.seen = append(m.seen, req)
	if idx < len(m.steps) {
		return m.steps[idx](req)
	}
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(&llm.LLMResponse{Content: llm.NewContentFromText("done", llm.RoleModel), TurnComplete: true}, nil)
	}
}

func TestTurnLoopPreservesErrorResponseAndRejectsPartialOnlyStream(t *testing.T) {
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-err")
	svc, err := NewSessionService(sessions)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}

	t.Run("error response metadata preserved", func(t *testing.T) {
		wantErr := errors.New("provider failed after metadata")
		model := &stepFuncModel{
			name: "err-model",
			steps: []func(*llm.LLMRequest) iter.Seq2[*llm.LLMResponse, error]{
				func(*llm.LLMRequest) iter.Seq2[*llm.LLMResponse, error] {
					return func(yield func(*llm.LLMResponse, error) bool) {
						yield(&llm.LLMResponse{
							ModelVersion:  "v1",
							UsageMetadata: &llm.UsageMetadata{PromptTokenCount: 11, TotalTokenCount: 11},
						}, wantErr)
					}
				},
			},
		}
		loop := &turnLoop{agentName: "aura", model: model, sessions: svc}
		var gotErrEv *llm.Event
		var gotErr error
		for ev, runErr := range loop.run(t.Context(), "user-1", "sess-err", llm.NewContentFromText("hi", llm.RoleUser)) {
			if runErr != nil {
				gotErrEv = ev
				gotErr = runErr
			}
		}
		if !errors.Is(gotErr, wantErr) {
			t.Fatalf("err = %v, want %v", gotErr, wantErr)
		}
		if gotErrEv == nil || gotErrEv.UsageMetadata == nil || gotErrEv.UsageMetadata.TotalTokenCount != 11 {
			t.Fatalf("error event = %+v, want preserved usage metadata", gotErrEv)
		}
	})

	t.Run("partial-only stream fails closed", func(t *testing.T) {
		model := &stepFuncModel{
			name: "partial-only",
			steps: []func(*llm.LLMRequest) iter.Seq2[*llm.LLMResponse, error]{
				func(*llm.LLMRequest) iter.Seq2[*llm.LLMResponse, error] {
					return func(yield func(*llm.LLMResponse, error) bool) {
						yield(&llm.LLMResponse{
							Partial: true,
							Content: llm.NewContentFromText("half...", llm.RoleModel),
						}, nil)
					}
				},
			},
		}
		loop := &turnLoop{agentName: "aura", model: model, sessions: svc, stream: true}
		var gotErr error
		for _, runErr := range loop.run(t.Context(), "user-1", "sess-err", llm.NewContentFromText("hi", llm.RoleUser)) {
			if runErr != nil {
				gotErr = runErr
			}
		}
		if !fault.HasCode(gotErr, turn.ErrorCodeRuntimeInternal) {
			t.Fatalf("partial-only err = %v, want %s", gotErr, turn.ErrorCodeRuntimeInternal)
		}
	})
}

func TestTurnLoopThoughtOnlyContinuationAppendsSyntheticUserTurn(t *testing.T) {
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-thought")
	svc, err := NewSessionService(sessions)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	model := &stepFuncModel{
		name: "thought-model",
		steps: []func(*llm.LLMRequest) iter.Seq2[*llm.LLMResponse, error]{
			func(*llm.LLMRequest) iter.Seq2[*llm.LLMResponse, error] {
				return func(yield func(*llm.LLMResponse, error) bool) {
					yield(&llm.LLMResponse{
						Content: &llm.Content{
							Role:  llm.RoleModel,
							Parts: []*llm.Part{{Text: "thinking...", Thought: true}},
						},
						TurnComplete: true,
					}, nil)
				}
			},
			func(*llm.LLMRequest) iter.Seq2[*llm.LLMResponse, error] {
				return func(yield func(*llm.LLMResponse, error) bool) {
					yield(&llm.LLMResponse{
						Content:      llm.NewContentFromText("final answer", llm.RoleModel),
						TurnComplete: true,
					}, nil)
				}
			},
		},
	}
	loop := &turnLoop{agentName: "aura", model: model, sessions: svc}
	for _, runErr := range loop.run(t.Context(), "user-1", "sess-thought", llm.NewContentFromText("solve it", llm.RoleUser)) {
		if runErr != nil {
			t.Fatalf("loop.run: %v", runErr)
		}
	}
	if len(model.seen) != 2 {
		t.Fatalf("model calls = %d, want 2", len(model.seen))
	}
	second := model.seen[1].Contents
	last := second[len(second)-1]
	if last.Role != llm.RoleUser || len(last.Parts) != 1 || last.Parts[0].Text != thoughtOnlyContinuationPrompt {
		t.Fatalf("second call last content = %+v, want synthetic user continuation", last)
	}
}

func TestResolveLoopInvocationIDStableAcrossDurableReplay(t *testing.T) {
	inv := &journalInvocation{}
	firstCtx := withTurnID(durable.WithTurnScope(t.Context(), durable.NewTurnScopeWithin(inv, "step-a/")), "turn-42")
	firstID := resolveLoopInvocationID(firstCtx)
	replayCtx := withTurnID(durable.WithTurnScope(t.Context(), durable.NewTurnScopeWithin(inv, "step-a/")), "turn-42")
	replayID := resolveLoopInvocationID(replayCtx)
	otherStepCtx := withTurnID(durable.WithTurnScope(t.Context(), durable.NewTurnScopeWithin(inv, "step-b/")), "turn-42")
	otherStepID := resolveLoopInvocationID(otherStepCtx)
	if firstID == "" || firstID != replayID {
		t.Fatalf("durable invocation IDs = (%q, %q), want identical non-empty IDs", firstID, replayID)
	}
	if firstID == otherStepID {
		t.Fatalf("distinct durable scopes collided on %q", firstID)
	}
}

func TestNewFunctionToolAndNilSessionServiceFailClosed(t *testing.T) {
	if _, err := NewFunctionTool("x", "desc", nil, nil); !fault.HasCode(err, turn.ErrorCodeInvalidArgument) {
		t.Fatalf("nil fn err = %v, want invalid_argument", err)
	}
	var nilTool *FunctionTool
	if nilTool.Name() != "" || nilTool.Description() != "" || nilTool.Declaration() != nil {
		t.Fatal("nil FunctionTool accessors should return zero values")
	}
	if _, err := nilTool.Run(t.Context(), nil, nil); !fault.HasCode(err, turn.ErrorCodeInvalidArgument) {
		t.Fatalf("nil FunctionTool.Run err = %v, want invalid_argument", err)
	}
	var nilSvc *SessionService
	if _, err := nilSvc.Create(t.Context(), &CreateSessionRequest{UserID: "u"}); !fault.HasCode(err, turn.ErrorCodeInvalidArgument) {
		t.Fatalf("nil SessionService.Create err = %v, want invalid_argument", err)
	}
	if _, err := nilSvc.Get(t.Context(), "s"); !fault.HasCode(err, turn.ErrorCodeInvalidArgument) {
		t.Fatalf("nil SessionService.Get err = %v, want invalid_argument", err)
	}
	if _, err := nilSvc.CurrentEvents("s"); !fault.HasCode(err, turn.ErrorCodeInvalidArgument) {
		t.Fatalf("nil SessionService.CurrentEvents err = %v, want invalid_argument", err)
	}
	if err := nilSvc.AppendEvent(t.Context(), nil, nil); !fault.HasCode(err, turn.ErrorCodeInvalidArgument) {
		t.Fatalf("nil SessionService.AppendEvent err = %v, want invalid_argument", err)
	}
}

type recordingLoopModel struct {
	reqs      []*llm.LLMRequest
	responses []*llm.LLMResponse
}

func (m *recordingLoopModel) Name() string { return "recording-model" }

func (m *recordingLoopModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		idx := len(m.reqs)
		m.reqs = append(m.reqs, req)
		if idx < len(m.responses) {
			yield(m.responses[idx], nil)
		}
	}
}

func TestTurnLoopPromptCacheKeyAndThinkingToolRoundTrip(t *testing.T) {
	sig := []byte("sig-tool-loop")
	mdl := &recordingLoopModel{
		responses: []*llm.LLMResponse{
			{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{
						{
							Text:             "need to call echo",
							Thought:          true,
							ThoughtSignature: sig,
							PartMetadata: map[string]any{
								"provider_protocol":   "anthropic_messages",
								"provider_block_type": "thinking",
							},
						},
						{FunctionCall: &llm.FunctionCall{ID: "call_1", Name: "echo", Args: map[string]any{"msg": "hi"}}},
					},
				},
				TurnComplete: true,
			},
			{
				Content:      llm.NewContentFromText("done", llm.RoleModel),
				TurnComplete: true,
			},
		},
	}

	echoTool, err := NewFunctionTool("echo", "Echo message", &llm.Schema{Type: llm.TypeObject}, func(_ context.Context, _ *CallMeta, args map[string]any) (map[string]any, error) {
		return map[string]any{"echoed": args["msg"]}, nil
	})
	if err != nil {
		t.Fatalf("NewFunctionTool: %v", err)
	}

	_, storeSessions, _ := newSessionTestDB(t)
	sessions, err := NewSessionService(storeSessions)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	if _, err := sessions.Create(t.Context(), &CreateSessionRequest{SessionID: "sess-cache-1", UserID: "u1"}); err != nil {
		t.Fatalf("sessions.Create: %v", err)
	}

	loop := &turnLoop{
		agentName:   "aura",
		instruction: "Be concise.",
		model:       mdl,
		tools:       []Tool{echoTool},
		sessions:    sessions,
	}

	for _, runErr := range loop.run(t.Context(), "u1", "sess-cache-1", llm.NewContentFromText("ping", llm.RoleUser)) {
		if runErr != nil {
			t.Fatalf("loop.run: %v", runErr)
		}
	}
	if len(mdl.reqs) != 2 {
		t.Fatalf("model calls = %d, want 2", len(mdl.reqs))
	}

	key1 := mdl.reqs[0].Config.PromptCacheKey
	key2 := mdl.reqs[1].Config.PromptCacheKey
	if !strings.HasPrefix(key1, "aura-v1-") || len(key1) != len("aura-v1-")+32 {
		t.Fatalf("PromptCacheKey = %q, want aura-v1-<32 hex chars>", key1)
	}
	if key1 != key2 {
		t.Fatalf("PromptCacheKey drifted across steps: %q != %q", key1, key2)
	}
	if other := buildPromptCacheKey("sess-cache-2", "aura"); other == key1 {
		t.Fatalf("distinct session collided on PromptCacheKey %q", key1)
	}
	if otherAgent := buildPromptCacheKey("sess-cache-1", "other"); otherAgent == key1 {
		t.Fatalf("distinct agent collided on PromptCacheKey %q", key1)
	}

	sys0, err := json.Marshal(mdl.reqs[0].Config.SystemInstruction)
	if err != nil {
		t.Fatalf("marshal sys0: %v", err)
	}
	sys1, err := json.Marshal(mdl.reqs[1].Config.SystemInstruction)
	if err != nil {
		t.Fatalf("marshal sys1: %v", err)
	}
	if !bytes.Equal(sys0, sys1) {
		t.Fatalf("SystemInstruction drifted across tool-loop steps")
	}
	tools0, err := json.Marshal(mdl.reqs[0].Config.Tools)
	if err != nil {
		t.Fatalf("marshal tools0: %v", err)
	}
	tools1, err := json.Marshal(mdl.reqs[1].Config.Tools)
	if err != nil {
		t.Fatalf("marshal tools1: %v", err)
	}
	if !bytes.Equal(tools0, tools1) {
		t.Fatalf("Tools drifted across tool-loop steps")
	}

	if len(mdl.reqs[1].Contents) < 3 {
		t.Fatalf("step 2 contents = %d, want >= 3", len(mdl.reqs[1].Contents))
	}
	modelTurn := mdl.reqs[1].Contents[1]
	if len(modelTurn.Parts) != 2 {
		t.Fatalf("step 2 model parts = %d, want 2", len(modelTurn.Parts))
	}
	if !modelTurn.Parts[0].Thought || !bytes.Equal(modelTurn.Parts[0].ThoughtSignature, sig) || modelTurn.Parts[0].PartMetadata["provider_protocol"] != "anthropic_messages" {
		t.Fatalf("thinking part lost across tool loop: %+v", modelTurn.Parts[0])
	}
}

func TestEventsToContentsOrphanThoughtPruning(t *testing.T) {
	events := []*llm.Event{
		{
			ID:     "u1",
			Author: userAuthor,
			LLMResponse: llm.LLMResponse{
				Content: llm.NewContentFromText("start", llm.RoleUser),
			},
		},
		{
			ID:     "m-orphan-thought-call",
			Author: "aura",
			LLMResponse: llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{
						{Text: "orphan thinking", Thought: true, ThoughtSignature: []byte("sig-o")},
						{FunctionCall: &llm.FunctionCall{ID: "call_orphan", Name: "missing"}},
					},
				},
			},
		},
		{
			ID:     "m-valid-thought-call",
			Author: "aura",
			LLMResponse: llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{
						{Text: "valid thinking", Thought: true, ThoughtSignature: []byte("sig-v")},
						{FunctionCall: &llm.FunctionCall{ID: "call_ok", Name: "ok"}},
					},
				},
			},
		},
		{
			ID:     "t-valid-resp",
			Author: "aura",
			LLMResponse: llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleUser,
					Parts: []*llm.Part{
						{FunctionResponse: &llm.FunctionResponse{ID: "call_ok", Name: "ok", Response: map[string]any{"done": true}}},
					},
				},
			},
		},
	}

	contents := eventsToContents(events)
	if len(contents) != 3 {
		t.Fatalf("contents = %d, want 3 (user + valid thought/call + tool response)", len(contents))
	}
	if len(contents[1].Parts) != 2 || !contents[1].Parts[0].Thought || contents[1].Parts[0].Text != "valid thinking" {
		t.Fatalf("contents[1].Parts = %+v, want valid thinking + functionCall", contents[1].Parts)
	}
}
