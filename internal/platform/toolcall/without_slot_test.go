package toolcall

import (
	"context"
	"testing"
)

func TestWithoutSlotStripsSlotAndPreservesCancellation(t *testing.T) {
	var nilCtx context.Context
	if WithoutSlot(nilCtx) != nil {
		t.Fatal("WithoutSlot(nil) != nil")
	}
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	batch := NewBatch(1, 1)
	withSlot := With(base, batch.Slot(0))
	if _, ok := From(withSlot); !ok {
		t.Fatal("expected slot on derived ctx")
	}
	stripped := WithoutSlot(withSlot)
	if _, ok := From(stripped); ok {
		t.Fatal("WithoutSlot left slot attached")
	}
	cancel()
	select {
	case <-stripped.Done():
	default:
		t.Fatal("WithoutSlot did not preserve parent cancellation")
	}
}
