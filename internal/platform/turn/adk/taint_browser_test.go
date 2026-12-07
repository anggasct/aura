package runtimeadk

import (
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
)

func TestResultTaintDetailExtractsPostRedirectBrowserHost(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		tool      string
		args      string
		sourceURL string
		output    string
		want      string
		wantLabel string
	}{
		{
			name:      "browser_navigate uses post-redirect output url",
			tool:      "browser_navigate",
			args:      `{"url":"https://start.example.com/go"}`,
			output:    `{"url":"https://final.example.org/page","title":"x","text":"hi"}`,
			want:      "browser_navigate final.example.org",
			wantLabel: "a browser_navigate result from final.example.org",
		},
		{
			name:      "browser_navigate preserves post-redirect host when output is spilled to artifact",
			tool:      "browser_navigate",
			args:      `{"url":"https://start.example.com/go"}`,
			sourceURL: "https://spilled.example.net/large-page",
			output:    `{"artifact_id":"art-1","digest":"abc","size_bytes":99999,"truncated":false}`,
			want:      "browser_navigate spilled.example.net",
			wantLabel: "a browser_navigate result from spilled.example.net",
		},
		{
			name:      "browser_screenshot uses output url",
			tool:      "browser_screenshot",
			args:      `{}`,
			output:    `{"artifact_id":"a1","url":"https://media.example.net/view"}`,
			want:      "browser_screenshot media.example.net",
			wantLabel: "a browser_screenshot result from media.example.net",
		},
		{
			name:      "browser_click falls back to expected_url on failure",
			tool:      "browser_click",
			args:      `{"selector":"#go","expected_url":"https://app.example.com/form"}`,
			output:    `{"error":"browser_process_failed"}`,
			want:      "browser_click app.example.com",
			wantLabel: "a browser_click result from app.example.com",
		},
		{
			name:      "browser_fill uses post-action output url",
			tool:      "browser_fill",
			args:      `{"selector":"#q","expected_url":"https://app.example.com/form","value":"hi"}`,
			output:    `{"url":"https://app.example.com/done"}`,
			want:      "browser_fill app.example.com",
			wantLabel: "a browser_fill result from app.example.com",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resultTaintDetail(tc.tool, json.RawMessage(tc.args), tc.sourceURL, json.RawMessage(tc.output))
			if got != tc.want {
				t.Fatalf("resultTaintDetail = %q, want %q", got, tc.want)
			}
			mark := turn.TaintMark{Source: turn.TaintSourceToolResult, Detail: got}
			if label := mark.Label(); label != tc.wantLabel {
				t.Fatalf("TaintMark.Label() = %q, want %q", label, tc.wantLabel)
			}
		})
	}
}
