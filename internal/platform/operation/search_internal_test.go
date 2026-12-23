package operation

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

func TestDiscoveryResultEnforcesMaxLoadedPerSearchAndHonestOffered(t *testing.T) {
	total := MaxLoadedPerSearch + 4
	matches := make([]match, 0, total)
	for i := range total {
		desc := &Descriptor{
			ID:          fmt.Sprintf("grp.op%02d", i),
			Summary:     fmt.Sprintf("Op %d", i),
			Description: "Test op.",
			Exposure:    ExposureAgent,
			Risk:        RiskRead,
			Commit:      CommitNone,
			Surfaces:    []Surface{SurfaceCLI, SurfaceChat, SurfaceAgent},
			Output:      Output{Kind: OutputRecord, Fields: []OutputField{{Name: "ok"}}},
		}
		matches = append(matches, match{found: &entry{descriptor: desc}})
	}

	d := &Discovery{}
	view := &Turn{Kind: TurnAttended}
	scope := &SearchScope{Kind: TurnAttended, MaxLoaded: MaxLoaded}
	res, loadedTotal := d.result(matches, &searchArguments{load: true}, view, scope)

	if len(res.Loaded) != MaxLoadedPerSearch {
		t.Fatalf("len(res.Loaded) = %d, want MaxLoadedPerSearch (%d)", len(res.Loaded), MaxLoadedPerSearch)
	}
	if loadedTotal != MaxLoadedPerSearch {
		t.Fatalf("loadedTotal = %d, want %d", loadedTotal, MaxLoadedPerSearch)
	}
	if res.SessionFull {
		t.Fatal("SessionFull = true, want false when only per-search cap was hit")
	}

	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if recorded := RecordedLoads(decoded); !slices.Equal(recorded, res.Loaded) {
		t.Fatalf("RecordedLoads = %v, want %v", recorded, res.Loaded)
	}

	offeredTrue, offeredFalse := 0, 0
	for i := range res.Operations {
		op := &res.Operations[i]
		if op.Offered == nil {
			t.Fatalf("operation %s has nil Offered", op.ID)
		}
		if *op.Offered {
			offeredTrue++
		} else {
			offeredFalse++
		}
	}
	if offeredTrue != MaxLoadedPerSearch || offeredFalse != 4 {
		t.Fatalf("offered true=%d false=%d, want %d and 4", offeredTrue, offeredFalse, MaxLoadedPerSearch)
	}
}
