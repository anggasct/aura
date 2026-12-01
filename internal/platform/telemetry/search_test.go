package telemetry

import (
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestSearchRecorderNilMeterProviderIsNoop(t *testing.T) {
	rec, err := NewSearchRecorder(nil)
	if err != nil {
		t.Fatalf("NewSearchRecorder(nil): %v", err)
	}
	rec.RecordSearchRequest(t.Context(), "duckduckgo", "ok", "0")
	rec.RecordSearchAttempt(t.Context(), "duckduckgo", "ok", 50*time.Millisecond)
	var nilRec *SearchRecorder
	nilRec.RecordSearchRequest(t.Context(), "duckduckgo", "ok", "0")
	nilRec.RecordSearchAttempt(t.Context(), "duckduckgo", "ok", 50*time.Millisecond)
}

func TestSearchRecorderEmitsBoundedMetricsAndUnits(t *testing.T) {
	reader := newTestManualReader()
	mp := newTestMeterProvider(reader)
	rec, err := NewSearchRecorder(mp)
	if err != nil {
		t.Fatalf("NewSearchRecorder: %v", err)
	}
	rec.RecordSearchAttempt(t.Context(), "searxng", "rate_limited", 120*time.Millisecond)
	rec.RecordSearchAttempt(t.Context(), "brave", "ok", 80*time.Millisecond)
	rec.RecordSearchRequest(t.Context(), "brave", "fallback_ok", "1")

	rm := collectMetrics(t, reader)
	got := map[string]metricdata.Metrics{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			got[m.Name] = m
		}
	}
	for _, name := range []string{MetricSearchRequestsTotal, MetricSearchProviderAttemptsTotal, MetricSearchProviderDuration} {
		if _, ok := got[name]; !ok {
			t.Fatalf("missing metric %q in %v", name, got)
		}
	}
	if got[MetricSearchProviderDuration].Unit != "s" {
		t.Fatalf("duration unit = %q, want s", got[MetricSearchProviderDuration].Unit)
	}
}
