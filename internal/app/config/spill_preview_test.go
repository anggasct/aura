package config

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestToolsSpillPreviewCrossFieldValidation(t *testing.T) {
	t.Run("valid spill preview within max_inline_result_bytes", func(t *testing.T) {
		tools := DefaultTools()
		tools.MaxInlineResultBytes = 8192
		tools.SpillPreview = &toolbroker.SpillPreviewConfig{
			HeadBytes: 2048,
			TailBytes: 2048,
		}
		if err := tools.Validate(); err != nil {
			t.Fatalf("Validate() = %v, want nil", err)
		}
	})

	t.Run("head plus tail exceeding max_inline_result_bytes fails", func(t *testing.T) {
		tools := DefaultTools()
		tools.MaxInlineResultBytes = 4096
		tools.SpillPreview = &toolbroker.SpillPreviewConfig{
			HeadBytes: 2048,
			TailBytes: 2048,
		}
		if err := tools.Validate(); err == nil {
			t.Fatal("Validate() = nil, want cross-field error")
		}
	})
}
