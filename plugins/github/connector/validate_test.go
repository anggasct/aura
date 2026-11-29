package connector

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
)

func TestGitHubRejectedInputNeverReachesAPI(t *testing.T) {
	api := newAPI(nil)
	badCalls := []struct {
		name string
		tool string
		raw  string
		key  string
	}{
		{name: "path traversal in repo", tool: toolGetPR, raw: `{"repo":"octo/..","number":1}`},
		{name: "dot repo", tool: toolGetPR, raw: `{"repo":"octo/.","number":1}`},
		{name: "extra slash in repo", tool: toolGetPR, raw: `{"repo":"octo/a/b","number":1}`},
		{name: "ref traversal", tool: toolGetCIStatus, raw: `{"repo":"octo/repo","ref":"main/../secret"}`},
		{name: "ref query smuggling", tool: toolGetCIStatus, raw: `{"repo":"octo/repo","ref":"main?x=1"}`},
		{name: "control char in title", tool: toolCreatePR, raw: `{"repo":"octo/repo","head":"feat","base":"main","title":"bad\u0000title"}`},
		{name: "control char in body", tool: toolComment, raw: `{"repo":"octo/repo","number":1,"body":"bad\u0007body"}`},
		{name: "unknown field", tool: toolGetPR, raw: `{"repo":"octo/repo","number":1,"extra":true}`},
		{name: "duplicate JSON key", tool: toolGetPR, raw: `{"repo":"octo/a","repo":"octo/b","number":1}`},
		{name: "case-variant JSON key", tool: toolGetPR, raw: `{"repo":"octo/a","Repo":"octo/b","number":1}`},
		{name: "non-object JSON", tool: toolGetPR, raw: `["octo/repo",1]`},
		{name: "trailing JSON token", tool: toolGetPR, raw: `{"repo":"octo/repo","number":1}{}`},
		{name: "zero per_page", tool: toolListPRs, raw: `{"repo":"octo/repo","per_page":0}`},
		{name: "comma in label", tool: toolListIssues, raw: `{"repo":"octo/repo","labels":["a,b"]}`},
		{name: "whitespace idempotency key", tool: toolComment, raw: `{"repo":"octo/repo","number":1,"body":"hi"}`, key: "bad key"},
	}
	for _, tc := range badCalls {
		t.Run(tc.name, func(t *testing.T) {
			key := tc.key
			if key == "" {
				key = "key-1"
			}
			_, err := New().Invoke(t.Context(), &wire.Call{
				Tool:           tc.tool,
				Arguments:      json.RawMessage(tc.raw),
				IdempotencyKey: key,
			}, api.do)
			mustCode(t, err, CodeInvalidArgument)
		})
	}

	for _, tool := range []string{toolCreatePR, toolComment, toolMerge} {
		t.Run("empty idempotency key on "+tool, func(t *testing.T) {
			_, err := New().Invoke(t.Context(), &wire.Call{
				Tool:      tool,
				Arguments: json.RawMessage(`{"repo":"octo/repo","number":1,"head":"a","base":"b","title":"t","body":"b","sha":"` + strings.Repeat("a", 40) + `","merge_method":"merge"}`),
			}, api.do)
			mustCode(t, err, CodeInvalidArgument)
		})
	}

	t.Run("unknown tool", func(t *testing.T) {
		_, err := invokeCall(t, api, &callSpec{tool: "delete_repo", args: map[string]any{"repo": "octo/repo"}})
		mustCode(t, err, CodeUnknownTool)
	})

	if len(api.seen()) != 0 {
		t.Fatalf("HTTP requests made on rejected inputs: %d", len(api.seen()))
	}
}

func TestGitHubToolsSchemaContract(t *testing.T) {
	tools := New().Tools()
	if len(tools) != 11 {
		t.Fatalf("Tools() count = %d, want 11", len(tools))
	}
	for _, tool := range tools {
		var schema map[string]any
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatalf("tool %s schema invalid JSON: %v", tool.Name, err)
		}
		if schema["type"] != "object" || schema["additionalProperties"] != false {
			t.Errorf("tool %s schema = %v, want strict object", tool.Name, schema)
		}
		if strings.TrimSpace(tool.Description) == "" {
			t.Errorf("tool %s missing description", tool.Name)
		}
	}
}
