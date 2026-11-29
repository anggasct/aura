package workflow

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestNewRunIDMatchesApprovalBound(t *testing.T) {
	if MaxRunIDLen != approval.MaxWorkflowRunIDLen {
		t.Fatalf("MaxRunIDLen = %d, want %d", MaxRunIDLen, approval.MaxWorkflowRunIDLen)
	}
	for range 32 {
		id := newID(runIDPrefix)
		if !strings.HasPrefix(id, runIDPrefix+"-") {
			t.Fatalf("newID(%q) = %q, missing prefix", runIDPrefix, id)
		}
		if len(id) != MaxRunIDLen {
			t.Fatalf("len(%q) = %d, want %d", id, len(id), MaxRunIDLen)
		}
		if escaped := tools.EscapeDisplayText(id); escaped != id {
			t.Fatalf("EscapeDisplayText(%q) = %q, want unchanged", id, escaped)
		}
	}
}
