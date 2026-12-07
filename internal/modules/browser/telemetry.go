package browser

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type telemetryRecorder struct {
	actionsTotal   metric.Int64Counter
	actionDuration metric.Float64Histogram
	egressTotal    metric.Int64Counter
	queueDepth     metric.Int64UpDownCounter
	artifactBytes  metric.Int64Counter
}

func newTelemetryRecorder(meter metric.Meter) *telemetryRecorder {
	if meter == nil {
		return &telemetryRecorder{}
	}
	actionsTotal, _ := meter.Int64Counter("browser.actions.total")
	actionDuration, _ := meter.Float64Histogram("browser.action.duration")
	egressTotal, _ := meter.Int64Counter("browser.egress.total")
	queueDepth, _ := meter.Int64UpDownCounter("browser.queue.depth")
	artifactBytes, _ := meter.Int64Counter("browser.artifacts.bytes")
	return &telemetryRecorder{
		actionsTotal:   actionsTotal,
		actionDuration: actionDuration,
		egressTotal:    egressTotal,
		queueDepth:     queueDepth,
		artifactBytes:  artifactBytes,
	}
}

func (t *telemetryRecorder) recordAction(ctx context.Context, op, resultClass string, duration time.Duration) {
	if t == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("operation", op),
		attribute.String("result_class", resultClass),
	)
	if t.actionsTotal != nil {
		t.actionsTotal.Add(ctx, 1, attrs)
	}
	if t.actionDuration != nil {
		t.actionDuration.Record(ctx, duration.Seconds(), attrs)
	}
}

func (t *telemetryRecorder) recordEgress(ctx context.Context, outcome string) {
	if t == nil || t.egressTotal == nil {
		return
	}
	t.egressTotal.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

func (t *telemetryRecorder) recordQueueDelta(ctx context.Context, delta int64) {
	if t == nil || t.queueDepth == nil {
		return
	}
	t.queueDepth.Add(ctx, delta)
}

func (t *telemetryRecorder) recordArtifactBytes(ctx context.Context, kind string, size int64) {
	if t == nil || t.artifactBytes == nil || size <= 0 {
		return
	}
	t.artifactBytes.Add(ctx, size, metric.WithAttributes(attribute.String("kind", kind)))
}
