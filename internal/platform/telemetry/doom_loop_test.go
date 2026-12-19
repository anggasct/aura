package telemetry

import (
	"testing"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestDoomLoopRecorderRecordsStageAndKind(t *testing.T) {
	reader := newTestManualReader()
	mp := newTestMeterProvider(reader)
	rec, err := NewDoomLoopRecorder(mp)
	if err != nil {
		t.Fatalf("NewDoomLoopRecorder: %v", err)
	}
	rec.RecordEvent(t.Context(), "nudge", "repeat")
	rec.RecordEvent(t.Context(), "kill", "repeat")
	rec.RecordEvent(t.Context(), "nudge", "oscillation")

	rm := collectMetrics(t, reader)
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != MetricTurnDoomLoopEventsTotal {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s data type = %T, want Sum[int64]", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				var stage, kind string
				for _, kv := range dp.Attributes.ToSlice() {
					switch string(kv.Key) {
					case AttrTurnDoomLoopStage:
						stage = kv.Value.AsString()
					case AttrTurnDoomLoopKind:
						kind = kv.Value.AsString()
					}
				}
				counts[stage+"/"+kind] += dp.Value
			}
		}
	}
	for _, want := range []string{"nudge/repeat", "kill/repeat", "nudge/oscillation"} {
		if counts[want] != 1 {
			t.Errorf("metric %s[%s] = %d, want 1 (all=%v)", MetricTurnDoomLoopEventsTotal, want, counts[want], counts)
		}
	}
}
