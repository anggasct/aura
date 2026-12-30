package turnops

import (
	"encoding/json"
	"strings"
	"testing"

	turn "github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestNewestBlocksKeepTheEndOfALongChat(t *testing.T) {
	said := func(text string) turn.Event {
		return turn.Event{Kind: turnstore.EventKindMessage, Payload: json.RawMessage(`{"content":{"role":"user","parts":[{"text":"` + text + `"}]}}`)}
	}
	blocks, cut := newestBlocks([]turn.Event{said("first"), said("second"), said("third")}, nil, 120)
	got := strings.Join(blocks, "")
	if !cut || strings.Contains(got, "first") || !strings.Contains(got, "second") || strings.Index(got, "second") > strings.Index(got, "third") {
		t.Errorf("cut = %v, blocks = %q", cut, got)
	}
}
