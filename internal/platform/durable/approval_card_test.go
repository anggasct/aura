package durable

import (
	"strings"
	"testing"
)

func TestScrubbedApprovalCardText(t *testing.T) {
	argsDigest := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	previewDigest := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	cases := []struct {
		name          string
		toolName      string
		toolVersion   string
		state         string
		decision      string
		argsDigest    string
		previewDigest string
		want          string
	}{
		{
			name:        "resolved with decision and args digest",
			toolName:    "exec",
			toolVersion: "v1",
			state:       ApprovalCardStateResolved,
			decision:    ApprovalDecisionApproved,
			argsDigest:  argsDigest,
			want:        "exec@v1 · resolved (approved) · sha256:0123456789ab",
		},
		{
			name:          "resolved with preview digest",
			toolName:      "aura_schedule_delete",
			toolVersion:   "v1",
			state:         ApprovalCardStateResolved,
			decision:      ApprovalDecisionRejected,
			argsDigest:    argsDigest,
			previewDigest: previewDigest,
			want:          "aura_schedule_delete@v1 · resolved (rejected) · sha256:0123456789ab · preview:sha256:fedcba987654",
		},
		{
			name:        "expired without decision",
			toolName:    "exec",
			toolVersion: "v1",
			state:       ApprovalCardStateExpired,
			argsDigest:  argsDigest,
			want:        "exec@v1 · expired · sha256:0123456789ab",
		},
		{
			name:       "cancelled without version",
			toolName:   "write_file",
			state:      ApprovalCardStateCancelled,
			argsDigest: argsDigest,
			want:       "write_file · cancelled · sha256:0123456789ab",
		},
		{
			name: "empty fallbacks remain non-empty",
			want: "tool · closed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ScrubbedApprovalCardText(tc.toolName, tc.toolVersion, tc.state, tc.decision, tc.argsDigest, tc.previewDigest)
			if got != tc.want {
				t.Fatalf("ScrubbedApprovalCardText = %q, want %q", got, tc.want)
			}
			if strings.TrimSpace(got) == "" {
				t.Fatalf("ScrubbedApprovalCardText returned empty string")
			}
		})
	}
}
