package shellexec

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTailRingBufferWrapUTF8AndBounds(t *testing.T) {
	t.Parallel()
	rb := newTailRingBuffer(16)
	if n, err := rb.Write([]byte("hello world")); err != nil || n != 11 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	text, total, trunc := rb.Snapshot()
	if text != "hello world" || total != 11 || trunc {
		t.Fatalf("Snapshot = %q, %d, %v", text, total, trunc)
	}

	chunk := strings.Repeat("🔥", 20)
	if n, err := rb.Write([]byte(chunk)); err != nil || n != len(chunk) {
		t.Fatalf("Write utf8 = %d, %v", n, err)
	}
	text, total, trunc = rb.Snapshot()
	if !trunc || total != int64(11+len(chunk)) || !utf8.ValidString(text) || len(text) > 16 {
		t.Fatalf("wrapped Snapshot = %q (len=%d valid=%v) total=%d trunc=%v", text, len(text), utf8.ValidString(text), total, trunc)
	}

	rb2 := newTailRingBuffer(10)
	_, _ = rb2.Write([]byte("aaaa"))
	_, _ = rb2.Write([]byte("🔥🔥🔥"))
	text2, _, trunc2 := rb2.Snapshot()
	if !trunc2 || !utf8.ValidString(text2) || !strings.HasSuffix(text2, "🔥🔥") {
		t.Fatalf("boundary Snapshot = %q (valid=%v) trunc=%v", text2, utf8.ValidString(text2), trunc2)
	}
}
