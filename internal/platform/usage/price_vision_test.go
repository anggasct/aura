package usage

import (
	"testing"
	"time"
)

func TestPriceVisionFrameAccounting(t *testing.T) {
	p := Price{
		ModelDefinitionID:    "omni-realtime",
		Currency:             "USD",
		MicrosPerAudioSecond: 500,
		MicrosPerVisionFrame: 2500,
		EffectiveFrom:        time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		MaxReservationRate:   100,
	}
	if !p.valid() {
		t.Fatal("expected price with MicrosPerVisionFrame to be valid")
	}

	reserved := p.ReserveRequestCostMicros(&ReserveRequest{
		EstimatedAudioSeconds: 10,
		EstimatedVisionFrames: 4,
	})
	if reserved != 15000 {
		t.Fatalf("ReserveRequestCostMicros = %d, want 15000", reserved)
	}

	cost := p.CostMicros(&Usage{
		AudioSeconds: 6,
		VisionFrames: 3,
	})
	if cost != 10500 {
		t.Fatalf("CostMicros = %d, want 10500", cost)
	}

	if (&Usage{VisionFrames: -1}).valid() {
		t.Fatal("expected negative VisionFrames to be invalid")
	}
}
