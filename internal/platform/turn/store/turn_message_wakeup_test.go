package turnstore

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestRuntimeEventFromLLMRoundTripsWakeupMetadataAndPreservesContent(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		prompt string
		wakeup *turn.WakeupMeta
	}{
		{
			name:   "child_result",
			prompt: "Background subagent ch-1 (generation 1) finished with state succeeded.\n[untrusted_child_result]\nDraft ready.\n[/untrusted_child_result]",
			wakeup: &turn.WakeupMeta{
				Source:         turn.WakeupSourceChildResult,
				ChildID:        "ch-1",
				SpecialistID:   "writer",
				SpecialistName: "Writer",
				ChildState:     "succeeded",
			},
		},
		{
			name:   "staff_clarification",
			prompt: "Delegated specialist Writer (writer) paused to ask a clarification question.\ntoken_id: tok-1\nchild_id: ch-1\n[untrusted_specialist_question]\nQuestion: Formal or casual?\n[/untrusted_specialist_question]",
			wakeup: &turn.WakeupMeta{
				Source:         turn.WakeupSourceStaffClarification,
				ChildID:        "ch-1",
				SpecialistID:   "writer",
				SpecialistName: "Writer",
				TokenID:        "tok-1",
			},
		},
		{
			name:   "exec_result",
			prompt: "Background command job-1 finished with state failed.\n[untrusted_exec_result]\nexit 1\n[/untrusted_exec_result]",
			wakeup: &turn.WakeupMeta{
				Source:   turn.WakeupSourceExecResult,
				JobID:    "job-1",
				JobState: "failed",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ev := &llm.Event{
				ID:           "ev-" + tc.name,
				Timestamp:    time.Date(2026, time.December, 25, 3, 0, 0, 0, time.UTC),
				InvocationID: "inv-1",
				Author:       "user",
				LLMResponse: llm.LLMResponse{
					Content: &llm.Content{
						Role:  "user",
						Parts: []*llm.Part{{Text: tc.prompt}},
					},
					CustomMetadata: map[string]any{
						"wakeup": tc.wakeup,
					},
				},
			}

			stored, err := RuntimeEventFromLLM("sess-1", "turn-1", ev)
			if err != nil {
				t.Fatalf("RuntimeEventFromLLM: %v", err)
			}

			var decoded struct {
				Content *llm.Content     `json:"content"`
				Wakeup  *turn.WakeupMeta `json:"wakeup"`
			}
			if err := json.Unmarshal(stored.Payload, &decoded); err != nil {
				t.Fatalf("unmarshal payload: %v", err)
			}
			if decoded.Wakeup == nil || !reflect.DeepEqual(*decoded.Wakeup, *tc.wakeup) {
				t.Fatalf("stored wakeup = %+v, want %+v", decoded.Wakeup, tc.wakeup)
			}
			if decoded.Content == nil || len(decoded.Content.Parts) != 1 || decoded.Content.Parts[0].Text != tc.prompt {
				t.Fatalf("stored prompt text altered: %+v", decoded.Content)
			}

			restored, err := RuntimeEventToLLM(&stored)
			if err != nil {
				t.Fatalf("RuntimeEventToLLM: %v", err)
			}
			if restored.Content == nil || len(restored.Content.Parts) != 1 || restored.Content.Parts[0].Text != tc.prompt {
				t.Fatalf("restored prompt text altered: %+v", restored.Content)
			}
			gotWakeup, ok := restored.CustomMetadata["wakeup"].(*turn.WakeupMeta)
			if !ok || gotWakeup == nil || !reflect.DeepEqual(*gotWakeup, *tc.wakeup) {
				t.Fatalf("restored wakeup = %+v, want %+v", restored.CustomMetadata["wakeup"], tc.wakeup)
			}
		})
	}
}
