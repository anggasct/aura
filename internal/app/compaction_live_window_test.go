package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
)

type stubEventKindReader struct {
	events []turn.Event
	calls  int
}

func (r *stubEventKindReader) LatestByKind(_ context.Context, _, _ string, _ int) ([]turn.Event, error) {
	r.calls++
	return r.events, nil
}

func TestCompactionLiveWindowRespectsEnabledFlag(t *testing.T) {
	t.Parallel()
	reader := &stubEventKindReader{
		events: []turn.Event{
			{Kind: "context.summary.v1", Payload: json.RawMessage(`{"source":{"end_sequence":42}}`)},
		},
	}

	disabled := &compactionLiveWindow{events: reader, enabled: false}
	endSeq, compacted, err := disabled.CompactedUpTo(t.Context(), "sess-1")
	if err != nil {
		t.Fatalf("disabled.CompactedUpTo(): %v", err)
	}
	if endSeq != 0 || compacted {
		t.Fatalf("disabled.CompactedUpTo() = (%d, %v), want (0, false)", endSeq, compacted)
	}
	if reader.calls != 0 {
		t.Fatalf("disabled reader calls = %d, want 0", reader.calls)
	}

	enabled := &compactionLiveWindow{events: reader, enabled: true}
	endSeq, compacted, err = enabled.CompactedUpTo(t.Context(), "sess-1")
	if err != nil {
		t.Fatalf("enabled.CompactedUpTo(): %v", err)
	}
	if endSeq != 42 || !compacted {
		t.Fatalf("enabled.CompactedUpTo() = (%d, %v), want (42, true)", endSeq, compacted)
	}
	if reader.calls != 1 {
		t.Fatalf("enabled reader calls = %d, want 1", reader.calls)
	}
}
