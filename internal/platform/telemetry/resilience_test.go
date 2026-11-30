package telemetry

import (
	"context"
	"testing"
)

func TestResilienceRecorderEmitsCounters(t *testing.T) {
	t.Parallel()
	reader := newTestManualReader()
	mp := newTestMeterProvider(reader)
	rec, err := NewResilienceRecorder(mp)
	if err != nil {
		t.Fatalf("NewResilienceRecorder: %v", err)
	}
	ctx := context.Background()
	rec.RecordToolRetry(ctx, "web_fetch", "http_503", "recovered")
	rec.RecordCircuitTransition(ctx, "mcp", "closed", "open", false)
	rec.RecordCircuitRejection(ctx, "plugin", "quarantined")
	rec.RecordQuarantineAlert(ctx, "plugin", "sent")

	var nilRec *ResilienceRecorder
	nilRec.RecordToolRetry(ctx, "web_fetch", "http_503", "recovered")
	nilRec.RecordCircuitTransition(ctx, "mcp", "closed", "open", false)
	nilRec.RecordCircuitRejection(ctx, "plugin", "quarantined")
	nilRec.RecordQuarantineAlert(ctx, "plugin", "sent")

	rm := collectMetrics(t, reader)
	got := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			got[m.Name] = true
		}
	}
	for _, want := range []string{
		MetricResilienceToolRetriesTotal,
		MetricResilienceCircuitTransitionsTotal,
		MetricResilienceCircuitRejectionsTotal,
		MetricResilienceQuarantineAlertsTotal,
	} {
		if !got[want] {
			t.Errorf("missing expected metric %q", want)
		}
	}
}
