package turn_test

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
)

func TestIsReservedSessionID(t *testing.T) {
	reserved := []string{
		"wf-run-1",
		"cron:daily",
		"child:ch-123",
		"child/ch-456",
		"broadcast:owner",
	}
	for _, id := range reserved {
		if !turn.IsReservedSessionID(id) {
			t.Errorf("IsReservedSessionID(%q) = false, want true", id)
		}
	}

	normal := []string{
		"main/app/0123456789abcdef",
		"researcher/app/abc",
		"childish-session",
		"my-child:session",
	}
	for _, id := range normal {
		if turn.IsReservedSessionID(id) {
			t.Errorf("IsReservedSessionID(%q) = true, want false", id)
		}
	}
}
