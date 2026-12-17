package llm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestGoldenEventJSONRoundTrip(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "runtime", "turn_message_golden.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var ev Event
	if err := json.Unmarshal(raw, &ev); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}
	if ev.ID != "golden-event-1" || ev.InvocationID != "invocation-9" || ev.Branch != "agent_1.agent_2" || ev.Author != "model" {
		t.Fatalf("unexpected metadata: %+v", ev)
	}
	if ev.Content == nil || ev.Content.Role != RoleModel || len(ev.Content.Parts) != 1 || ev.Content.Parts[0].Text != "golden answer" {
		t.Fatalf("unexpected content: %+v", ev.Content)
	}
	if ev.UsageMetadata == nil || ev.UsageMetadata.PromptTokenCount != 10 || ev.UsageMetadata.CandidatesTokenCount != 20 || ev.UsageMetadata.TotalTokenCount != 30 {
		t.Fatalf("unexpected usage: %+v", ev.UsageMetadata)
	}
	if !ev.Actions.Escalate || ev.Actions.TransferToAgent != "researcher" || ev.Actions.ArtifactDelta["report.txt"] != 2 {
		t.Fatalf("unexpected actions: %+v", ev.Actions)
	}
	encoded, err := json.Marshal(&ev)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	var wantMap, gotMap map[string]any
	if err := json.Unmarshal(raw, &wantMap); err != nil {
		t.Fatalf("unmarshal want: %v", err)
	}
	if err := json.Unmarshal(encoded, &gotMap); err != nil {
		t.Fatalf("unmarshal got: %v", err)
	}
	if !reflect.DeepEqual(wantMap, gotMap) {
		t.Fatalf("round-trip mismatch:\nwant: %#v\ngot:  %#v", wantMap, gotMap)
	}
}

func TestEventActionsNilVsEmptyMapJSON(t *testing.T) {
	nilActions := EventActions{}
	rawNil, err := json.Marshal(nilActions)
	if err != nil {
		t.Fatalf("marshal nil actions: %v", err)
	}
	if string(rawNil) != "{}" {
		t.Fatalf("nil actions = %s, want {}", rawNil)
	}

	emptyActions := EventActions{
		StateDelta:    map[string]any{},
		ArtifactDelta: map[string]int64{},
	}
	rawEmpty, err := json.Marshal(emptyActions)
	if err != nil {
		t.Fatalf("marshal empty actions: %v", err)
	}
	var decoded EventActions
	if err := json.Unmarshal(rawEmpty, &decoded); err != nil {
		t.Fatalf("unmarshal empty actions: %v", err)
	}
	if decoded.StateDelta == nil || decoded.ArtifactDelta == nil {
		t.Fatalf("expected non-nil empty maps, got %+v", decoded)
	}
}

func TestEventIsFinalResponse(t *testing.T) {
	cases := []struct {
		name string
		ev   *Event
		want bool
	}{
		{name: "nil", ev: nil, want: false},
		{name: "partial", ev: &Event{LLMResponse: LLMResponse{Partial: true, Content: NewContentFromText("hi", RoleModel)}}, want: false},
		{name: "tool_call", ev: &Event{LLMResponse: LLMResponse{Content: &Content{Role: RoleModel, Parts: []*Part{{FunctionCall: &FunctionCall{Name: "read"}}}}}}, want: false},
		{name: "tool_response", ev: &Event{LLMResponse: LLMResponse{Content: &Content{Role: RoleUser, Parts: []*Part{{FunctionResponse: &FunctionResponse{Name: "read"}}}}}}, want: false},
		{name: "final_text", ev: &Event{LLMResponse: LLMResponse{Content: NewContentFromText("done", RoleModel)}}, want: true},
		{name: "skip_summarization", ev: &Event{LLMResponse: LLMResponse{Partial: true}, Actions: EventActions{SkipSummarization: true}}, want: true},
		{name: "long_running", ev: &Event{LLMResponse: LLMResponse{Content: &Content{Role: RoleModel, Parts: []*Part{{FunctionCall: &FunctionCall{Name: "wait"}}}}}, LongRunningToolIDs: []string{"c1"}}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.ev.IsFinalResponse(); got != tc.want {
				t.Fatalf("IsFinalResponse() = %v, want %v", got, tc.want)
			}
		})
	}
}
