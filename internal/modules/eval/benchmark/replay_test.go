package benchmark

import (
	"context"
	"encoding/json"
	"testing"
)

func TestRecordedToolExecutorOrderedPlaybackAndStrictDeny(t *testing.T) {
	t.Parallel()

	args1, digest1, err := CanonicalArgsDigest(map[string]any{"b": 2, "a": 1})
	if err != nil {
		t.Fatalf("CanonicalArgsDigest: %v", err)
	}
	records := []RecordedToolCall{
		{
			ToolName:      "fetch_data",
			ArgsDigest:    digest1,
			ArgsCanonical: args1,
			ResultJSON:    json.RawMessage(`{"attempt":1,"value":"first"}`),
		},
		{
			ToolName:      "fetch_data",
			ArgsDigest:    digest1,
			ArgsCanonical: args1,
			ResultJSON:    json.RawMessage(`{"attempt":2,"value":"second"}`),
		},
	}

	hostCalled := false
	hostSentinel := func(_ context.Context, _ *ToolReplayRequest) (json.RawMessage, error) {
		hostCalled = true
		return nil, errorf(ErrorCodeRunFailed, "host broker must never be invoked during strict_deny replay")
	}
	exec := NewRecordedToolExecutorWithReadOnlyFallback(records, ToolReplayPolicyStrictDeny, nil, hostSentinel)

	res1, err := exec.Execute(t.Context(), &ToolReplayRequest{
		ToolName:  "fetch_data",
		Arguments: json.RawMessage(`{"a":1,"b":2}`),
	})
	if err != nil {
		t.Fatalf("first replay Execute: %v", err)
	}
	if string(res1) != `{"attempt":1,"value":"first"}` {
		t.Fatalf("first replay output = %s", res1)
	}

	res2, err := exec.Execute(t.Context(), &ToolReplayRequest{
		ToolName:  "fetch_data",
		Arguments: json.RawMessage(`{"b":2,"a":1}`),
	})
	if err != nil {
		t.Fatalf("second replay Execute: %v", err)
	}
	if string(res2) != `{"attempt":2,"value":"second"}` {
		t.Fatalf("second replay output = %s", res2)
	}

	res3, err := exec.Execute(t.Context(), &ToolReplayRequest{
		ToolName:  "fetch_data",
		Arguments: json.RawMessage(`{"a":1,"b":2}`),
	})
	if err != nil {
		t.Fatalf("unrecorded replay Execute: %v", err)
	}
	var errBody map[string]any
	if err := json.Unmarshal(res3, &errBody); err != nil {
		t.Fatalf("unmarshal unrecorded error: %v", err)
	}
	if errBody["error_code"] != ErrorCodeToolUnrecorded {
		t.Fatalf("unrecorded error_code = %v, want %s", errBody["error_code"], ErrorCodeToolUnrecorded)
	}
	if hostCalled {
		t.Fatal("sentinel host broker was called during strict_deny replay")
	}
	replayed, unrecorded := exec.Stats()
	if replayed != 2 || unrecorded != 1 {
		t.Fatalf("Stats() = (%d, %d), want (2, 1)", replayed, unrecorded)
	}
}
