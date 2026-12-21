package compaction

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
)

func TestMapEventStripsThoughtParts(t *testing.T) {
	cases := []struct {
		name      string
		payload   string
		wantText  string
		wantTool  bool
		wantMedia string
	}{
		{
			name:     "thought only",
			payload:  `{"content":{"parts":[{"text":"secret chain of thought","thought":true}]}}`,
			wantText: "",
		},
		{
			name:     "mixed thought and visible text",
			payload:  `{"content":{"parts":[{"text":"internal reasoning","thought":true},{"text":"visible answer"}]}}`,
			wantText: "visible answer",
		},
		{
			name:     "thought before function call and response",
			payload:  `{"content":{"parts":[{"text":"let me check","thought":true},{"functionCall":{"id":"c1","name":"read_file","args":{"path":"a.txt"}}},{"functionResponse":{"id":"c1","name":"read_file","response":{"ok":true}}}]}}`,
			wantText: `read_file{"path":"a.txt"}{"ok":true}`,
			wantTool: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := MapEvent(&turn.Event{
				ID:       "ev-1",
				Sequence: 1,
				TurnID:   "turn-1",
				Kind:     "turn.message",
				Payload:  json.RawMessage(tc.payload),
			})
			if got.Text != tc.wantText {
				t.Fatalf("Text = %q, want %q", got.Text, tc.wantText)
			}
			if strings.Contains(got.Text, "secret") || strings.Contains(got.Text, "internal reasoning") || strings.Contains(got.Text, "let me check") {
				t.Fatalf("thought leaked into mapped text: %q", got.Text)
			}
			if got.ToolResult != tc.wantTool {
				t.Fatalf("ToolResult = %v, want %v", got.ToolResult, tc.wantTool)
			}
		})
	}
}

func TestExtractRowContentPartsSkipsThoughtsAndKeepsIndices(t *testing.T) {
	raw := json.RawMessage(`{"content":{"parts":[{"text":"hidden CoT","thought":true},{"text":"visible"},{"functionResponse":{"id":"c1","name":"search","response":{"hits":["a"]}}}]}}`)
	parts := extractRowContentParts(raw)
	if len(parts) != 2 {
		t.Fatalf("parts len = %d, want 2: %+v", len(parts), parts)
	}
	if parts[0].PartIndex != 1 || parts[0].Text != "visible" || parts[0].IsFunctionResponse {
		t.Fatalf("parts[0] = %+v, want PartIndex=1 visible text", parts[0])
	}
	if parts[1].PartIndex != 2 || !parts[1].IsFunctionResponse || parts[1].Text != `{"hits":["a"]}` {
		t.Fatalf("parts[1] = %+v, want PartIndex=2 functionResponse", parts[1])
	}
}
