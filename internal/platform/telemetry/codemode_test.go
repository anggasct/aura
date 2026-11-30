package telemetry

import (
	"testing"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestCodeModeRecorderRecordsMetrics(t *testing.T) {
	reader := newTestManualReader()
	mp := newTestMeterProvider(reader)
	rec, err := NewCodeModeRecorder(mp)
	if err != nil {
		t.Fatalf("NewCodeModeRecorder: %v", err)
	}
	rec.RecordRun(t.Context(), "ok", true, 0.42, 3)
	rec.RecordInnerCall(t.Context(), "ok")
	rec.RecordInnerCall(t.Context(), "code_mode_approval_required")

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	seen := make(map[string]bool)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
		}
	}
	for _, want := range []string{
		MetricCodeModeRunsTotal,
		MetricCodeModeInnerCallsTotal,
		MetricCodeModeRunDuration,
		MetricCodeModeCallsPerRun,
	} {
		if !seen[want] {
			t.Errorf("missing metric %q in collected output", want)
		}
	}
}
