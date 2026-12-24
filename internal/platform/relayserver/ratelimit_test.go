package relayserver

import (
	"fmt"
	"testing"
)

func TestAdaptivePoWBoundedIPMapUnderFlood(t *testing.T) {
	t.Parallel()

	p := newAdaptivePoW(0, DefaultPoWBitsBase, DefaultPoWAutoThreshold, DefaultPoWPerIPBurst)
	elevatedCount := 0
	for i := range 10000 {
		ip := fmt.Sprintf("198.51.%d.%d", i/256, i%256)
		bits := p.Difficulty(ip, 0)
		if i >= maxAdaptiveIPSlots && bits >= DefaultPoWBitsBase {
			elevatedCount++
		}
	}

	p.mu.Lock()
	mapSize := len(p.ipWindows)
	p.mu.Unlock()

	if mapSize > maxAdaptiveIPSlots {
		t.Fatalf("ipWindows map size = %d, want <= %d", mapSize, maxAdaptiveIPSlots)
	}
	wantElevated := 10000 - maxAdaptiveIPSlots
	if elevatedCount != wantElevated {
		t.Fatalf("elevated PoW responses past cap = %d, want %d", elevatedCount, wantElevated)
	}
}
