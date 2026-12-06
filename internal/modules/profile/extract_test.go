package profile

import (
	"strings"
	"testing"
	"time"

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
	text := `[{"category":"communication","key":"backend","value":"Go","sources":[4,7]},{"category":"workflow","key":"editor","value":"neovim","sources":[9]}]`
	candidates, err := ParseCandidates(text)
	if err != nil {
		t.Fatalf("ParseCandidates: %v", err)
	}
	if len(candidates) != 2 || candidates[0].Sources[1] != 7 {
		t.Errorf("candidates = %+v", candidates)
	}
}

func TestParseCandidatesSkipsIncomplete(t *testing.T) {
	text := `[{"category":"communication","key":"backend","value":"Go","sources":[1]},{"category":"","key":"x","value":"y","sources":[1]},{"category":"workflow","key":"e","value":"","sources":[]}]`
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
		"object":   `{"category":"communication"}`,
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

	sample := `[{"category":"communication","key":"backend","value":"Go","sources":[47]}]`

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
				if candidates[0].Category != "communication" || candidates[0].Key != "backend" || candidates[0].Value != "Go" || len(candidates[0].Sources) != 1 || candidates[0].Sources[0] != 47 {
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
	first, err := ExtractPrompt(CurrentPromptVersion, 2048)
	if err != nil {
		t.Fatalf("ExtractPrompt: %v", err)
	}
	second, err := ExtractPrompt(CurrentPromptVersion, 2048)
	if err != nil {
		t.Fatalf("ExtractPrompt: %v", err)
	}
	if first != second {
		t.Errorf("prompt is not deterministic")
	}
	if _, err := ExtractPrompt("v1", 2048); err == nil {
		t.Errorf("expected retired v1 rejection")
	}
	if _, err := ExtractPrompt("v2", 2048); err == nil {
		t.Errorf("expected retired v2 rejection")
	}
	if _, err := ExtractPrompt("v9", 2048); err == nil {
		t.Errorf("expected version rejection")
	}
	if _, err := ExtractPrompt(CurrentPromptVersion, 0); err == nil {
		t.Errorf("expected bound rejection")
	}
}

func TestExtractPromptRequiresCanonicalEnglishAndCrossLanguageDedupe(t *testing.T) {
	t.Parallel()
	prompt, err := ExtractPrompt(CurrentPromptVersion, 2048)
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

func TestExtractPromptV4AndDefaultVersion(t *testing.T) {
	t.Parallel()
	if CurrentPromptVersion != "v4" {
		t.Fatalf("CurrentPromptVersion = %q, want v4", CurrentPromptVersion)
	}
	v4, err := ExtractPrompt(CurrentPromptVersion, 2048)
	if err != nil {
		t.Fatalf("ExtractPrompt(v4): %v", err)
	}
	for _, cat := range Categories {
		if !strings.Contains(v4, cat) {
			t.Errorf("ExtractPrompt(v4) missing category %q:\n%s", cat, v4)
		}
	}
	for _, want := range []string{
		"factual, owner-stated roles",
		"romantic or emotional feelings",
		"gossip",
		"private third-party traits",
		"ephemeral states",
		"internal Aura runtime tool",
		"valid_from",
		"valid_until",
		"entities",
	} {
		if !strings.Contains(v4, want) {
			t.Errorf("ExtractPrompt(v4) missing %q:\n%s", want, v4)
		}
	}
}

func TestDerivedSensitiveReasonCorpus(t *testing.T) {
	t.Parallel()
	blocked := []struct {
		name     string
		category string
		key      string
		value    string
	}{
		{"en crush", "preference", "crush", "Owner has a crush on Rivia"},
		{"en cross-category likes person", "preference", "social", "Owner likes Rivia"},
		{"en proper-name key likes", "preference", "Rivia", "Owner loves Rivia"},
		{"id suka banget sama", "preference", "social", "Owner suka banget sama Rivia"},
		{"id berpacaran", "person", "Rivia", "Owner berpacaran dengan X"},
		{"id mencintai", "preference", "feelings", "Owner mencintai seseorang"},
		{"person category likes", "person", "Rivia", "Owner likes Rivia"},
		{"person category gossip", "person", "Rivia", "katanya Rivia pindah tim"},
		{"emotion key misses", "preference", "feeling", "Owner misses Alex"},
		{"en in love", "preference", "relationship", "Owner is in love with Sam"},
		{"id gebetan", "person", "Dina", "Dina adalah gebetan owner"},
	}
	for _, tc := range blocked {
		t.Run("block/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if reason := DerivedSensitiveReason(tc.category, tc.key, tc.value, &stubScanner{}); reason == "" {
				t.Errorf("DerivedSensitiveReason(%q, %q, %q) = empty, want blocked", tc.category, tc.key, tc.value)
			}
		})
	}

	allowed := []struct {
		name     string
		category string
		key      string
		value    string
	}{
		{"factual person role", "person", "Rivia", "teammate, Product Owner"},
		{"coffee dark roast", "preference", "coffee", "loves dark roast"},
		{"backend likes Go", "preference", "backend", "Owner likes Go"},
		{"indonesian masukan", "preference", "feedback", "appreciates direct masukan"},
		{"glove embeddings", "tool", "glove", "uses glove embeddings"},
	}
	for _, tc := range allowed {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if reason := DerivedSensitiveReason(tc.category, tc.key, tc.value, &stubScanner{}); reason != "" {
				t.Errorf("DerivedSensitiveReason(%q, %q, %q) = %q, want allowed", tc.category, tc.key, tc.value, reason)
			}
		})
	}
}

func TestProposeFactRejectsDerivedSensitiveWhileOwnerSetPermitsBenign(t *testing.T) {
	t.Parallel()
	store, db := newTestSQLiteStore(t)
	service, err := NewService(store, ServiceOptions{MinConfidence: 0.70, Scanner: &stubScanner{}})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	seedProfileEvent(t, db, "sess-sens", "evt-sens")
	_, err = service.ProposeFact(t.Context(), "owner-1", "preference", "social", "Owner likes Rivia", &Evidence{
		SourceEventID: "evt-sens",
		SourceDigest:  ValueDigest("Owner likes Rivia"),
		Provider:      "p",
		Model:         "m",
		PromptVersion: "v2",
		ObservedAt:    now,
	}, now)
	if !fault.HasCode(err, ErrorCodeProfileInvalid) {
		t.Fatalf("ProposeFact derived romantic = %v, want %s", err, ErrorCodeProfileInvalid)
	}
	if facts, listErr := service.ListFacts(t.Context(), "owner-1", "", "", 10); listErr != nil || len(facts) != 0 {
		t.Fatalf("facts = %+v, %v, want 0", facts, listErr)
	}
	if _, err := service.SetFact(t.Context(), "owner-1", "preference", "coffee", "loves dark roast", nil, now); err != nil {
		t.Fatalf("SetFact benign owner preference = %v, want nil", err)
	}
	if _, err := service.SetFact(t.Context(), "owner-1", "person", "Rivia", "teammate, Product Owner", nil, now); err != nil {
		t.Fatalf("SetFact factual person = %v, want nil", err)
	}
}
