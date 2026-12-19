package telemetry

import (
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestBenchmarkRecorderBoundedCardinalityAndPrivacy(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(t.Context()) })

	rec, err := NewBenchmarkRecorder(mp)
	if err != nil {
		t.Fatalf("NewBenchmarkRecorder: %v", err)
	}

	rec.RecordBenchmarkRun(t.Context(), "offline_replay", "passed")
	rec.RecordBenchmarkRun(t.Context(), "session-secret-id", "slug-leak")
	rec.RecordBenchmarkTrial(t.Context(), "live_ab", "pass", true)
	rec.RecordBenchmarkABVerdict(t.Context(), "fail", "selfimprove")
	rec.RecordBenchmarkCost(t.Context(), "live_ab", 12500)
	rec.RecordBenchmarkCacheHitRatio(t.Context(), "live_ab", 0.75)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	seen := map[string]bool{}
	allowedKeys := map[string]bool{
		AttrBenchmarkMode:          true,
		AttrBenchmarkStatus:        true,
		AttrBenchmarkOutcome:       true,
		AttrBenchmarkLoopTriggered: true,
		AttrBenchmarkVerdict:       true,
		AttrBenchmarkSurface:       true,
	}
	forbiddenValues := map[string]bool{
		"session-secret-id": true,
		"slug-leak":         true,
	}

	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						if !allowedKeys[string(kv.Key)] {
							t.Errorf("metric %s has unexpected attribute key %q", m.Name, kv.Key)
						}
						if forbiddenValues[kv.Value.AsString()] {
							t.Errorf("metric %s leaked unnormalized attribute value %q", m.Name, kv.Value.AsString())
						}
					}
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						if !allowedKeys[string(kv.Key)] {
							t.Errorf("metric %s has unexpected attribute key %q", m.Name, kv.Key)
						}
					}
				}
			}
		}
	}

	for _, name := range []string{
		MetricBenchmarkRuns,
		MetricBenchmarkTrials,
		MetricBenchmarkABVerdicts,
		MetricBenchmarkCostMicros,
		MetricBenchmarkCacheHitRatio,
	} {
		if !seen[name] {
			t.Errorf("expected metric %s to be recorded", name)
		}
	}
}
