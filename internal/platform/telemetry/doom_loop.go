package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type DoomLoopRecorder struct {
	events metric.Int64Counter
}

func NewDoomLoopRecorder(mp metric.MeterProvider) (*DoomLoopRecorder, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(ScopeName)
	events, err := meter.Int64Counter(MetricTurnDoomLoopEventsTotal,
		metric.WithDescription("turn semantic doom-loop events by stage and kind"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create turn doom loop events counter: %w", err)
	}
	return &DoomLoopRecorder{events: events}, nil
}

func (r *DoomLoopRecorder) RecordEvent(ctx context.Context, stage, kind string) {
	if r == nil || r.events == nil {
		return
	}
	r.events.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrTurnDoomLoopStage, stage),
		attribute.String(AttrTurnDoomLoopKind, kind),
	))
}
