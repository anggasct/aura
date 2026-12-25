package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type budgetRefusalTTYOutput struct {
	bytes.Buffer
}

func (b *budgetRefusalTTYOutput) WriteContext(_ context.Context, p []byte) (int, error) {
	return b.Write(p)
}

func (b *budgetRefusalTTYOutput) Close() error { return nil }

func TestPlainAndTTYRendererBudgetRefusalText(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name:    "daily",
			payload: `{"code":"budget_exhausted","reason":"daily","limit_micros":10000000,"resets_at":"2026-06-15T17:00:00Z","provider":"OpenAI"}`,
			want:    "Today's $10 limit is reached. Nothing more goes to OpenAI until midnight unless you allow it.",
		},
		{
			name:    "monthly",
			payload: `{"code":"budget_exhausted","reason":"monthly","limit_micros":50000000,"resets_at":"2026-07-01T00:00:00Z","provider":"Anthropic"}`,
			want:    "This month's $50 limit is reached. Nothing more goes to Anthropic until next month unless you allow it.",
		},
		{
			name:    "principal",
			payload: `{"code":"budget_exhausted","reason":"principal","resets_at":"2026-06-16T00:00:00Z"}`,
			want:    "A spending limit stopped this. You can adjust limits in Settings, Budget.",
		},
		{
			name:    "pool",
			payload: `{"code":"budget_exhausted","reason":"pool","limit_micros":1000000,"resets_at":"2026-06-16T00:00:00Z"}`,
			want:    "A spending limit stopped this. You can adjust limits in Settings, Budget.",
		},
		{
			name:    "scope",
			payload: `{"code":"scope_budget_exhausted","reason":"scope","limit_micros":2000000}`,
			want:    "A spending limit stopped this. You can adjust limits in Settings, Budget.",
		},
		{
			name:    "ordinary failure",
			payload: `{"code":"runtime_internal","detail":"boom"}`,
			want:    "turn failed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ev := Event{Kind: "turn.failed", Payload: json.RawMessage(tc.payload)}
			_, diags, term := (PlainRenderer{}).RenderTurn([]Event{ev})
			if !term || len(diags) != 1 || diags[0] != tc.want {
				t.Fatalf("PlainRenderer = (diags=%q, term=%v), want [%q]", diags, term, tc.want)
			}

			out := &budgetRefusalTTYOutput{}
			r := NewTTYRenderer(TTYOptions{Out: out, Width: func() int { return 120 }, Styling: false})
			r.Begin()
			r.Observe(ev)
			if err := r.finalize(t.Context(), true, false); err != nil {
				t.Fatalf("TTYRenderer.finalize: %v", err)
			}
			got := strings.TrimSpace(out.String())
			if got != tc.want {
				t.Fatalf("TTYRenderer = %q, want %q", got, tc.want)
			}
		})
	}
}
