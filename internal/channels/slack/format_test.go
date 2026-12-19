package slack

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFormatMessagesDeterministicAndBounded(t *testing.T) {
	input := strings.Repeat("Paragraph one with multi-byte rune 日本語 and words. ", 100) + "\n\n" +
		strings.Repeat("Paragraph two with more content. ", 120)

	first, err := FormatMessages(input)
	if err != nil {
		t.Fatalf("FormatMessages() error = %v", err)
	}
	second, err := FormatMessages(input)
	if err != nil {
		t.Fatalf("second FormatMessages() error = %v", err)
	}
	if len(first) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(first))
	}
	if len(first) != len(second) {
		t.Fatalf("chunk count not deterministic: %d vs %d", len(first), len(second))
	}
	for i := range first {
		if first[i].FallbackText != second[i].FallbackText {
			t.Fatalf("chunk %d fallback text not deterministic", i)
		}
		if !utf8.ValidString(first[i].FallbackText) {
			t.Fatalf("chunk %d fallback text invalid UTF-8", i)
		}
		if utf8.RuneCountInString(first[i].FallbackText) > maxFallbackTextRunes {
			t.Fatalf("chunk %d fallback exceeds limit", i)
		}
		if err := ValidateFormattedMessage(&first[i]); err != nil {
			t.Fatalf("chunk %d failed validation: %v", i, err)
		}
	}
}

func TestSanitizeStripsBidiAndControlRunes(t *testing.T) {
	raw := "hello\x00\u202Eworld\x07\r\nline2"
	got := sanitizeInboundText(raw)
	if strings.ContainsRune(got, '\x00') || strings.ContainsRune(got, '\u202E') || strings.ContainsRune(got, '\x07') {
		t.Fatalf("sanitizeInboundText left unsafe runes: %q", got)
	}
	if got != "helloworld\nline2" {
		t.Fatalf("sanitizeInboundText = %q, want %q", got, "helloworld\nline2")
	}
}

func TestValidateFormattedMessageRejectsInvalidBlocks(t *testing.T) {
	if err := ValidateFormattedMessage(&FormattedMessage{FallbackText: ""}); err == nil {
		t.Fatal("missing fallback text should fail")
	}
	blocks := make([]Block, maxBlocksPerMessage+1)
	for i := range blocks {
		blocks[i] = Block{Type: "section", Text: &TextObject{Type: "mrkdwn", Text: "ok"}}
	}
	if err := ValidateFormattedMessage(&FormattedMessage{FallbackText: "ok", Blocks: blocks}); err == nil {
		t.Fatal("exceeding max blocks should fail")
	}
}

func FuzzFormatMessages(f *testing.F) {
	f.Add("hello world")
	f.Add(strings.Repeat("a", 5000))
	f.Add("line1\x00\u202e\n\nline2 日本語")
	f.Fuzz(func(t *testing.T, input string) {
		msgs, err := FormatMessages(input)
		if err != nil {
			return
		}
		for i := range msgs {
			if err := ValidateFormattedMessage(&msgs[i]); err != nil {
				t.Fatalf("FormatMessages produced invalid message %d: %v", i, err)
			}
		}
	})
}
