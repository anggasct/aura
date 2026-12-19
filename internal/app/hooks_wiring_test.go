package app

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/operation"
)

func TestHooksOperationsRegisteredOwnerOnly(t *testing.T) {
	t.Parallel()

	var foundList, foundTest bool
	for _, cat := range operationCatalogs() {
		if cat.Group.Name != "hooks" {
			continue
		}
		for i := range cat.Descriptors {
			d := &cat.Descriptors[i]
			if d.Exposure != operation.ExposureOwner {
				t.Fatalf("hooks op %q exposure = %q, want %q", d.ID, d.Exposure, operation.ExposureOwner)
			}
			if d.GeneratesTool() {
				t.Fatalf("hooks op %q must never generate an agent tool", d.ID)
			}
			switch d.ID {
			case "hooks.list":
				foundList = true
			case "hooks.test":
				foundTest = true
			}
		}
	}
	if !foundList || !foundTest {
		t.Fatalf("expected hooks.list and hooks.test in operationCatalogs(), got list=%v test=%v", foundList, foundTest)
	}
}
