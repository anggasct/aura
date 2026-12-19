package telemetry

import (
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestAdaptiveRecorderEffortDecisions(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(t.Context()) })

	rec, err := NewAdaptiveRecorder(mp)
	if err != nil {
		t.Fatalf("NewAdaptiveRecorder: %v", err)
	}
	rec.RecordEffortDecision(t.Context(), "high", "effort_tool_error_escalate", true)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	allowed := AllowedMetricLabels(MetricModelEffortDecisionsTotal)
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != MetricModelEffortDecisionsTotal {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("unexpected metric data type %T", m.Data)
			}
			for _, dp := range sum.DataPoints {
				var level, reason string
				var escalated bool
				for _, attr := range dp.Attributes.ToSlice() {
					key := string(attr.Key)
					if !slices.Contains(allowed, key) {
						t.Errorf("unexpected attribute %q on %s", key, MetricModelEffortDecisionsTotal)
					}
					switch key {
					case AttrModelEffortLevel:
						level = attr.Value.AsString()
					case AttrModelEffortReason:
						reason = attr.Value.AsString()
					case AttrModelEffortEscalated:
						escalated = attr.Value.AsBool()
					}
				}
				if level == "high" && reason == "effort_tool_error_escalate" && escalated && dp.Value == 1 {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatalf("metric %s datapoint not found", MetricModelEffortDecisionsTotal)
	}
}
