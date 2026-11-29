package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	MetricLimitationsRecordedTotal           = "limitations.recorded.total"
	MetricLimitationsTriagedTotal            = "limitations.triaged.total"
	MetricLimitationsReportsRateLimitedTotal = "limitations.reports.rate_limited.total"
)

const (
	AttrLimitationSource   = "aura.limitation.source"
	AttrLimitationCategory = "aura.limitation.category"
	AttrLimitationStatus   = "aura.limitation.status"
	AttrLimitationTainted  = "aura.limitation.tainted"
	AttrLimitationToStatus = "aura.limitation.to_status"
	AttrLimitationScope    = "aura.limitation.scope"
)

type LimitationRecorder struct {
	recorded    metric.Int64Counter
	triaged     metric.Int64Counter
	rateLimited metric.Int64Counter
}

func NewLimitationRecorder(mp metric.MeterProvider) (*LimitationRecorder, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(ScopeName)
	var err error
	recorder := &LimitationRecorder{}
	if recorder.recorded, err = meter.Int64Counter(MetricLimitationsRecordedTotal,
		metric.WithDescription("limitations recorded by source, category, status, and taint")); err != nil {
		return nil, fmt.Errorf("telemetry: create limitations recorded counter: %w", err)
	}
	if recorder.triaged, err = meter.Int64Counter(MetricLimitationsTriagedTotal,
		metric.WithDescription("limitations triaged by target status")); err != nil {
		return nil, fmt.Errorf("telemetry: create limitations triaged counter: %w", err)
	}
	if recorder.rateLimited, err = meter.Int64Counter(MetricLimitationsReportsRateLimitedTotal,
		metric.WithDescription("self-reported limitations rejected by rate limit scope")); err != nil {
		return nil, fmt.Errorf("telemetry: create limitations rate limited counter: %w", err)
	}
	return recorder, nil
}

func (r *LimitationRecorder) RecordLimitation(ctx context.Context, source, category, status string, tainted bool) {
	if r == nil {
		return
	}
	r.recorded.Add(ctx, 1, metric.WithAttributeSet(attribute.NewSet(
		attribute.String(AttrLimitationSource, source),
		attribute.String(AttrLimitationCategory, category),
		attribute.String(AttrLimitationStatus, status),
		attribute.Bool(AttrLimitationTainted, tainted),
	)))
}

func (r *LimitationRecorder) RecordTriage(ctx context.Context, toStatus string) {
	if r == nil {
		return
	}
	r.triaged.Add(ctx, 1, metric.WithAttributeSet(attribute.NewSet(
		attribute.String(AttrLimitationToStatus, toStatus),
	)))
}

func (r *LimitationRecorder) RecordRateLimited(ctx context.Context, scope string) {
	if r == nil {
		return
	}
	r.rateLimited.Add(ctx, 1, metric.WithAttributeSet(attribute.NewSet(
		attribute.String(AttrLimitationScope, scope),
	)))
}
