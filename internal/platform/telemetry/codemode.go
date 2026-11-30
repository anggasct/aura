package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type CodeModeRecorder struct {
	runs        metric.Int64Counter
	innerCalls  metric.Int64Counter
	duration    metric.Float64Histogram
	callsPerRun metric.Int64Histogram
}

func NewCodeModeRecorder(mp metric.MeterProvider) (*CodeModeRecorder, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(ScopeName)
	var err error
	recorder := &CodeModeRecorder{}
	if recorder.runs, err = meter.Int64Counter(MetricCodeModeRunsTotal,
		metric.WithDescription("code_mode_run executions by outcome and taint state")); err != nil {
		return nil, fmt.Errorf("telemetry: create code mode runs counter: %w", err)
	}
	if recorder.innerCalls, err = meter.Int64Counter(MetricCodeModeInnerCallsTotal,
		metric.WithDescription("code_mode_run inner tool calls by outcome")); err != nil {
		return nil, fmt.Errorf("telemetry: create code mode inner calls counter: %w", err)
	}
	if recorder.duration, err = meter.Float64Histogram(MetricCodeModeRunDuration,
		metric.WithUnit("s"), metric.WithDescription("code_mode_run wall-clock duration in seconds")); err != nil {
		return nil, fmt.Errorf("telemetry: create code mode duration histogram: %w", err)
	}
	if recorder.callsPerRun, err = meter.Int64Histogram(MetricCodeModeCallsPerRun,
		metric.WithDescription("number of inner tool calls executed per code_mode_run")); err != nil {
		return nil, fmt.Errorf("telemetry: create code mode calls-per-run histogram: %w", err)
	}
	return recorder, nil
}

func (r *CodeModeRecorder) RecordRun(ctx context.Context, outcome string, tainted bool, durationSeconds float64, callsMade int) {
	if r == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String(AttrCodeModeOutcome, outcome),
		attribute.Bool(AttrCodeModeTainted, tainted),
	)
	r.runs.Add(ctx, 1, attrs)
	r.duration.Record(ctx, durationSeconds, attrs)
	r.callsPerRun.Record(ctx, int64(callsMade), attrs)
}

func (r *CodeModeRecorder) RecordInnerCall(ctx context.Context, outcome string) {
	if r == nil {
		return
	}
	r.innerCalls.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrCodeModeOutcome, outcome),
	))
}
