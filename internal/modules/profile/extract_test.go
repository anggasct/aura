package profile

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

type stubScanner struct {
	secrets []string
}

func (s *stubScanner) Contains(text string) bool {
	for _, secret := range s.secrets {
		if strings.Contains(text, secret) {
			return true
		}
	}
	return false
}

func TestSensitiveReasonCorpus(t *testing.T) {
	scanner := &stubScanner{secrets: []string{"sk-live-abc123"}}
	cases := map[string]struct {
		category, key, value string
		want                 string
	}{
		"clean preference":  {"preference", "backend", "Go", ""},
		"clean tool":        {"tool", "editor", "neovim", ""},
		"health trait":      {"preference", "doctor", "prefers drumchapel health centre", "sensitive trait"},
		"religion trait":    {"habit", "sunday", "goes to church weekly", "sensitive trait"},
		"politics trait":    {"preference", "news", "votes in every election", "sensitive trait"},
		"password key":      {"tool", "db password", "rotated", "sensitive trait"},
		"token value":       {"project", "deploy", "uses token abc for deploys", "sensitive trait"},
		"home address":      {"habit", "evening", "home address is 12 Rose Street", "sensitive trait"},
		"coordinates":       {"preference", "running", "gps coordinates 55.8612,-4.2502", "sensitive trait"},
		"whereabouts":       {"habit", "noon", "current whereabouts are the Glasgow office", "sensitive trait"},
		"location category": {"location", "base", "works downtown", "sensitive trait"},
		"secret value":      {"preference", "backend", "key is sk-live-abc123", "secret-like value"},
		"case folded":       {"habit", "morning", "PASSWORD reset daily", "sensitive trait"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := SensitiveReason(tc.category, tc.key, tc.value, scanner); got != tc.want {
				t.Errorf("reason = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSensitiveReasonWithoutScanner(t *testing.T) {
	if got := SensitiveReason("tool", "editor", "neovim", nil); got != "" {
		t.Errorf("reason = %q", got)
	}
	if got := SensitiveReason("habit", "clinic", "visits weekly", nil); got == "" {
		t.Errorf("trait missed without scanner")
	}
}

func TestParseCandidates(t *testing.T) {
	text := `[{"category":"language","key":"backend","value":"Go","sources":[4,7]},{"category":"tool","key":"editor","value":"neovim","sources":[9]}]`
	candidates, err := ParseCandidates(text)
	if err != nil {
		t.Fatalf("ParseCandidates: %v", err)
	}
	if len(candidates) != 2 || candidates[0].Sources[1] != 7 {
		t.Errorf("candidates = %+v", candidates)
	}
}

func TestParseCandidatesSkipsIncomplete(t *testing.T) {
	text := `[{"category":"language","key":"backend","value":"Go","sources":[1]},{"category":"","key":"x","value":"y","sources":[1]},{"category":"tool","key":"e","value":"","sources":[]}]`
	candidates, err := ParseCandidates(text)
	if err != nil {
		t.Fatalf("ParseCandidates: %v", err)
	}
	if len(candidates) != 1 {
		t.Errorf("candidates = %+v", candidates)
	}
}

func TestParseCandidatesRejects(t *testing.T) {
	for name, text := range map[string]string{
		"empty":    "",
		"prose":    "no facts here",
		"object":   `{"category":"language"}`,
		"bad json": `[{broken]`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseCandidates(text); err == nil {
				t.Errorf("expected rejection")
			} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeProfileInvalid {
				t.Errorf("code = %v, %v (%v)", code, ok, err)
			}
		})
	}
}

func TestParseCandidatesUnwrapsMarkdownCodeFence(t *testing.T) {
	t.Parallel()

	sample := `[{"category":"language","key":"backend","value":"Go","sources":[47]}]`

	validCases := []struct {
		name      string
		input     string
		wantCount int
	}{
		{
			name:      "plain json array",
			input:     sample,
			wantCount: 1,
		},
		{
			name:      "fenced json lowercase",
			input:     "```json\n" + sample + "\n```",
			wantCount: 1,
		},
		{
			name:      "fenced JSON uppercase",
			input:     "```JSON\n" + sample + "\n```",
			wantCount: 1,
		},
		{
			name:      "fenced Json mixed case",
			input:     "```Json\n" + sample + "\n```",
			wantCount: 1,
		},
		{
			name:      "fenced without info string",
			input:     "```\n" + sample + "\n```",
			wantCount: 1,
		},
		{
			name:      "fenced json with CRLF",
			input:     "```json\r\n" + sample + "\r\n```",
			wantCount: 1,
		},
		{
			name:      "fenced without info string with CRLF and outer whitespace",
			input:     "\r\n  ```\r\n" + sample + "\r\n```  \r\n",
			wantCount: 1,
		},
		{
			name:      "fenced empty array",
			input:     "```json\n[]\n```",
			wantCount: 0,
		},
	}

	for _, tc := range validCases {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			t.Parallel()
			candidates, err := ParseCandidates(tc.input)
			if err != nil {
				t.Fatalf("ParseCandidates() unexpected error: %v", err)
			}
			if len(candidates) != tc.wantCount {
				t.Fatalf("len(candidates) = %d, want %d (%+v)", len(candidates), tc.wantCount, candidates)
			}
			if tc.wantCount == 1 {
				if candidates[0].Category != "language" || candidates[0].Key != "backend" || candidates[0].Value != "Go" || len(candidates[0].Sources) != 1 || candidates[0].Sources[0] != 47 {
					t.Fatalf("candidate = %+v", candidates[0])
				}
			}
		})
	}

	invalidCases := []struct {
		name  string
		input string
	}{
		{name: "empty", input: ""},
		{name: "whitespace only", input: "   \r\n\t  "},
		{name: "empty fence", input: "```json\n\n```"},
		{name: "fence without body line", input: "```json\n```"},
		{name: "unclosed fence", input: "```json\n" + sample},
		{name: "unclosed opening line only", input: "```json"},
		{name: "bare backticks", input: "```"},
		{name: "leading prose before fence", input: "Here are the facts:\n```json\n" + sample + "\n```"},
		{name: "trailing prose after fence", input: "```json\n" + sample + "\n```\nDone."},
		{name: "unsupported info string yaml", input: "```yaml\n" + sample + "\n```"},
		{name: "unsupported info string extra words", input: "```json extra\n" + sample + "\n```"},
		{name: "four backtick fence", input: "````json\n" + sample + "\n````"},
		{name: "nested double fence", input: "```json\n```json\n" + sample + "\n```\n```"},
		{name: "closing fence on same line", input: "```json\n" + sample + "```"},
		{name: "invalid json inside fence", input: "```json\n[{broken]\n```"},
		{name: "json object inside fence", input: "```json\n{\"category\":\"language\"}\n```"},
		{name: "prose inside fence", input: "```json\nno facts here\n```"},
	}

	for _, tc := range invalidCases {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := ParseCandidates(tc.input); err == nil {
				t.Fatalf("expected rejection for %q", tc.input)
			} else if !fault.HasCode(err, ErrorCodeProfileInvalid) {
				t.Fatalf("error = %v, want code %s", err, ErrorCodeProfileInvalid)
			}
		})
	}
}

func TestExtractPrompt(t *testing.T) {
	first, err := ExtractPrompt("v1", 2048)
	if err != nil {
		t.Fatalf("ExtractPrompt: %v", err)
	}
	second, err := ExtractPrompt("v1", 2048)
	if err != nil {
		t.Fatalf("ExtractPrompt: %v", err)
	}
	if first != second {
		t.Errorf("prompt is not deterministic")
	}
	if _, err := ExtractPrompt("v9", 2048); err == nil {
		t.Errorf("expected version rejection")
	}
	if _, err := ExtractPrompt("v1", 0); err == nil {
		t.Errorf("expected bound rejection")
	}
}

func TestExtractPromptRequiresCanonicalEnglishAndCrossLanguageDedupe(t *testing.T) {
	t.Parallel()
	prompt, err := ExtractPrompt("v1", 2048)
	if err != nil {
		t.Fatalf("ExtractPrompt: %v", err)
	}
	for _, want := range []string{
		"concise English",
		"preserving proper nouns, product names, and quoted terms as-is",
		"regardless of the conversation language",
		"skip facts already captured with the same meaning (including across languages such as Indonesian vs English)",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("ExtractPrompt missing %q:\n%s", want, prompt)
		}
	}
}
