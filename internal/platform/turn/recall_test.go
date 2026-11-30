package turn

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRenderUntrustedRecallBoundedRespectsPostQuotingCapAndUTF8(t *testing.T) {
	recall := &UntrustedRecall{
		Query: "check deployment",
		Documents: []UntrustedDocument{
			{ID: "doc-1", Trust: "derived_untrusted", FromSequence: 1, ToSequence: 2, Content: strings.Repeat("<script>&😀", 300)},
			{ID: "doc-2", Trust: "derived_untrusted", FromSequence: 3, ToSequence: 4, Content: "second doc"},
		},
		Summary: "short summary",
	}

	const capBytes = 512
	got := RenderUntrustedRecallBounded(recall, capBytes)
	if got == "" || len(got) > capBytes {
		t.Fatalf("len(RenderUntrustedRecallBounded) = %d, want 1..%d", len(got), capBytes)
	}
	if !utf8.ValidString(got) {
		t.Fatal("rendered output is not valid UTF-8")
	}
	if !strings.HasPrefix(got, recallHeaderLine) || !strings.HasSuffix(got, RecallEvidenceEnd) {
		t.Fatalf("framing broken:\n%s", got)
	}
	if strings.Contains(got, "doc-2") {
		t.Fatalf("trailing doc-2 should have been dropped:\n%s", got)
	}

	unbounded := RenderUntrustedRecall(recall)
	if len(unbounded) <= capBytes {
		t.Fatalf("expected unbounded render > %d bytes, got %d", capBytes, len(unbounded))
	}

	tooSmall := RenderUntrustedRecallBounded(recall, len(recallHeaderLine)+len(RecallEvidenceEnd)+10)
	if tooSmall != "" {
		t.Fatalf("expected empty output when no evidence or summary fits, got %q", tooSmall)
	}
	if zero := RenderUntrustedRecallBounded(recall, 0); zero != "" {
		t.Fatalf("expected empty output for maxBytes=0, got %q", zero)
	}
	if neg := RenderUntrustedRecallBounded(recall, -1); neg != "" {
		t.Fatalf("expected empty output for maxBytes=-1, got %q", neg)
	}
}
