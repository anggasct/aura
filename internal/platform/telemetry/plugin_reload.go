package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type PluginReloadRecorder struct {
	events metric.Int64Counter
	drain  metric.Float64Histogram
}

func NewPluginReloadRecorder(mp metric.MeterProvider) (*PluginReloadRecorder, error) {
	if mp == nil {
		return &PluginReloadRecorder{}, nil
	}
	meter := mp.Meter(ScopeName)
	events, err := meter.Int64Counter(
		MetricPluginReloadEventsTotal,
		metric.WithUnit("{event}"),
		metric.WithDescription("Plugin hot-reload reconciliation events"),
	)
	if err != nil {
		return nil, err
	}
	drain, err := meter.Float64Histogram(
		MetricPluginReloadDrainDuration,
		metric.WithUnit("s"),
		metric.WithDescription("Plugin hot-reload in-flight drain duration in seconds"),
	)
	if err != nil {
		return nil, err
	}
	return &PluginReloadRecorder{events: events, drain: drain}, nil
}

func (r *PluginReloadRecorder) RecordEvent(ctx context.Context, action, outcome string) {
	if r == nil || r.events == nil {
		return
	}
	r.events.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrPluginReloadAction, action),
		attribute.String(AttrPluginReloadOutcome, outcome),
	))
}

func (r *PluginReloadRecorder) RecordDrain(ctx context.Context, action string, duration time.Duration) {
	if r == nil || r.drain == nil {
		return
	}
	r.drain.Record(ctx, duration.Seconds(), metric.WithAttributes(
		attribute.String(AttrPluginReloadAction, action),
	))
}
