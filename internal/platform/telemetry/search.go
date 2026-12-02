package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type SearchRecorder struct {
	requests metric.Int64Counter
	attempts metric.Int64Counter
	duration metric.Float64Histogram
}

func NewSearchRecorder(mp metric.MeterProvider) (*SearchRecorder, error) {
	if mp == nil {
		return &SearchRecorder{}, nil
	}
	meter := mp.Meter(ScopeName)
	requests, err := meter.Int64Counter(
		MetricSearchRequestsTotal,
		metric.WithUnit("{request}"),
		metric.WithDescription("Web search requests completed"),
	)
	if err != nil {
		return nil, err
	}
	attempts, err := meter.Int64Counter(
		MetricSearchProviderAttemptsTotal,
		metric.WithUnit("{attempt}"),
		metric.WithDescription("Web search provider attempts"),
	)
	if err != nil {
		return nil, err
	}
	duration, err := meter.Float64Histogram(
		MetricSearchProviderDuration,
		metric.WithUnit("s"),
		metric.WithDescription("Web search provider attempt duration in seconds"),
	)
	if err != nil {
		return nil, err
	}
	return &SearchRecorder{
		requests: requests,
		attempts: attempts,
		duration: duration,
	}, nil
}

func (r *SearchRecorder) RecordSearchRequest(ctx context.Context, provider, outcome, fallbackCount string) {
	if r == nil || r.requests == nil {
		return
	}
	r.requests.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrSearchProvider, provider),
		attribute.String(AttrOutcome, outcome),
		attribute.String(AttrSearchFallbackCount, fallbackCount),
	))
}

func (r *SearchRecorder) RecordSearchAttempt(ctx context.Context, provider, outcome string, duration time.Duration) {
	if r == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String(AttrSearchProvider, provider),
		attribute.String(AttrOutcome, outcome),
	)
	if r.attempts != nil {
		r.attempts.Add(ctx, 1, attrs)
	}
	if r.duration != nil {
		r.duration.Record(ctx, duration.Seconds(), attrs)
	}
}
