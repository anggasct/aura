package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type BenchmarkRecorder struct {
	runs          metric.Int64Counter
	trials        metric.Int64Counter
	abVerdicts    metric.Int64Counter
	costMicros    metric.Int64Counter
	cacheHitRatio metric.Float64Histogram
}

func NewBenchmarkRecorder(mp metric.MeterProvider) (*BenchmarkRecorder, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(ScopeName)
	runs, err := meter.Int64Counter(MetricBenchmarkRuns,
		metric.WithDescription("replay benchmark runs by mode and status"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create benchmark runs counter: %w", err)
	}
	trials, err := meter.Int64Counter(MetricBenchmarkTrials,
		metric.WithDescription("replay benchmark trials by mode, outcome, and loop trigger"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create benchmark trials counter: %w", err)
	}
	abVerdicts, err := meter.Int64Counter(MetricBenchmarkABVerdicts,
		metric.WithDescription("replay benchmark A/B comparison verdicts by verdict and surface"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create benchmark ab verdicts counter: %w", err)
	}
	costMicros, err := meter.Int64Counter(MetricBenchmarkCostMicros,
		metric.WithDescription("replay benchmark spend in microdollars by mode"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create benchmark cost counter: %w", err)
	}
	cacheHitRatio, err := meter.Float64Histogram(MetricBenchmarkCacheHitRatio,
		metric.WithDescription("replay benchmark prompt-cache hit ratio by mode"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create benchmark cache hit ratio histogram: %w", err)
	}
	return &BenchmarkRecorder{
		runs:          runs,
		trials:        trials,
		abVerdicts:    abVerdicts,
		costMicros:    costMicros,
		cacheHitRatio: cacheHitRatio,
	}, nil
}

func (r *BenchmarkRecorder) RecordBenchmarkRun(ctx context.Context, mode, status string) {
	if r == nil || r.runs == nil {
		return
	}
	r.runs.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrBenchmarkMode, normalizeBenchmarkMode(mode)),
		attribute.String(AttrBenchmarkStatus, normalizeBenchmarkStatus(status)),
	))
}

func (r *BenchmarkRecorder) RecordBenchmarkTrial(ctx context.Context, mode, outcome string, loopTriggered bool) {
	if r == nil || r.trials == nil {
		return
	}
	r.trials.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrBenchmarkMode, normalizeBenchmarkMode(mode)),
		attribute.String(AttrBenchmarkOutcome, normalizeBenchmarkOutcome(outcome)),
		attribute.Bool(AttrBenchmarkLoopTriggered, loopTriggered),
	))
}

func (r *BenchmarkRecorder) RecordBenchmarkABVerdict(ctx context.Context, verdict, surface string) {
	if r == nil || r.abVerdicts == nil {
		return
	}
	r.abVerdicts.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrBenchmarkVerdict, normalizeBenchmarkVerdict(verdict)),
		attribute.String(AttrBenchmarkSurface, normalizeBenchmarkSurface(surface)),
	))
}

func (r *BenchmarkRecorder) RecordBenchmarkCost(ctx context.Context, mode string, costMicros int64) {
	if r == nil || r.costMicros == nil || costMicros <= 0 {
		return
	}
	r.costMicros.Add(ctx, costMicros, metric.WithAttributes(
		attribute.String(AttrBenchmarkMode, normalizeBenchmarkMode(mode)),
	))
}

func (r *BenchmarkRecorder) RecordBenchmarkCacheHitRatio(ctx context.Context, mode string, ratio float64) {
	if r == nil || r.cacheHitRatio == nil {
		return
	}
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	r.cacheHitRatio.Record(ctx, ratio, metric.WithAttributes(
		attribute.String(AttrBenchmarkMode, normalizeBenchmarkMode(mode)),
	))
}

func normalizeBenchmarkMode(mode string) string {
	switch mode {
	case "offline_replay", "live_ab":
		return mode
	default:
		return "other"
	}
}

func normalizeBenchmarkStatus(status string) string {
	switch status {
	case "passed", "failed", "budget_exhausted":
		return status
	default:
		return "other"
	}
}

func normalizeBenchmarkOutcome(outcome string) string {
	switch outcome {
	case "pass", "fail":
		return outcome
	default:
		return "other"
	}
}

func normalizeBenchmarkVerdict(verdict string) string {
	switch verdict {
	case "pass", "fail", "inconclusive_budget":
		return verdict
	default:
		return "other"
	}
}

func normalizeBenchmarkSurface(surface string) string {
	switch surface {
	case "cli", "chat", "agent", "selfimprove":
		return surface
	default:
		return "other"
	}
}
