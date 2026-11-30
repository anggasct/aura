package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type AdaptiveRecorder struct {
	decisions metric.Int64Counter
}

func NewAdaptiveRecorder(mp metric.MeterProvider) (*AdaptiveRecorder, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(ScopeName)
	decisions, err := meter.Int64Counter(MetricModelAdaptiveDecisionsTotal,
		metric.WithDescription("adaptive model tier routing decisions by tier, reason, and escalation"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create adaptive decisions counter: %w", err)
	}
	return &AdaptiveRecorder{decisions: decisions}, nil
}

func (r *AdaptiveRecorder) RecordDecision(ctx context.Context, tier, reason string, escalated bool) {
	if r == nil || r.decisions == nil {
		return
	}
	r.decisions.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrModelAdaptiveTier, tier),
		attribute.String(AttrModelAdaptiveReason, reason),
		attribute.Bool(AttrModelAdaptiveEscalated, escalated),
	))
}
