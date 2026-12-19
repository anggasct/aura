package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type PrivacyRecorder struct {
	scrubReplacements metric.Int64Counter
	edgeRoutes        metric.Int64Counter
}

func NewPrivacyRecorder(mp metric.MeterProvider) (*PrivacyRecorder, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(ScopeName)
	scrubReplacements, err := meter.Int64Counter(MetricPrivacyScrubReplacementsTotal,
		metric.WithDescription("aggregate PII placeholder replacements performed before cloud egress by class"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create privacy scrub replacements counter: %w", err)
	}
	edgeRoutes, err := meter.Int64Counter(MetricEdgeRouteTotal,
		metric.WithDescription("edge and local model routing decisions by egress zone and reason"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create edge route counter: %w", err)
	}
	return &PrivacyRecorder{
		scrubReplacements: scrubReplacements,
		edgeRoutes:        edgeRoutes,
	}, nil
}

func (r *PrivacyRecorder) RecordScrubReplacements(ctx context.Context, piiClass string, count int) {
	if r == nil || r.scrubReplacements == nil || count <= 0 {
		return
	}
	r.scrubReplacements.Add(ctx, int64(count), metric.WithAttributes(
		attribute.String(AttrPrivacyPIIClass, piiClass),
	))
}

func (r *PrivacyRecorder) RecordEdgeRoute(ctx context.Context, zone, reason string) {
	if r == nil || r.edgeRoutes == nil {
		return
	}
	r.edgeRoutes.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrEdgeRouteZone, zone),
		attribute.String(AttrEdgeRouteReason, reason),
	))
}
