package googleapi

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeText(t *testing.T) {
	in := "hello\x00\x07\x7F\u061C\u202Eworld\u2066\t\nline2"
	got := SanitizeText(in)
	want := "helloworld\t\nline2"
	if got != want {
		t.Fatalf("SanitizeText = %q, want %q", got, want)
	}
}

func TestTruncateRunesAndBytesUTF8(t *testing.T) {
	s := "héllo😀world"
	got, truncated := TruncateRunes(s, 6)
	if !truncated || got != "héllo😀" || !utf8.ValidString(got) {
		t.Fatalf("TruncateRunes = %q, %v", got, truncated)
	}
	full, truncated := TruncateRunes(s, 20)
	if truncated || full != s {
		t.Fatalf("TruncateRunes(20) = %q, %v", full, truncated)
	}

	bGot, bTrunc := TruncateBytesUTF8([]byte("a😀b"), 3)
	if !bTrunc || bGot != "a" || !utf8.ValidString(bGot) {
		t.Fatalf("TruncateBytesUTF8 = %q, %v", bGot, bTrunc)
	}
}

func TestMarshalOutputNoHTMLEscape(t *testing.T) {
	raw, err := MarshalOutput(map[string]string{"url": "https://example.com/?a=1&b=2"})
	if err != nil {
		t.Fatalf("MarshalOutput: %v", err)
	}
	if !strings.Contains(string(raw), "a=1&b=2") {
		t.Fatalf("MarshalOutput escaped HTML: %s", raw)
	}
}
