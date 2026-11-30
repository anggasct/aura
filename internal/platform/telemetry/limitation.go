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
	MetricCapabilityEvalRunsTotal            = "capability_eval.runs.total"
	MetricCapabilityEvalCasesTotal           = "capability_eval.cases.total"
	MetricCapabilityEvalCostMicrosTotal      = "capability_eval.cost_micros.total"
)

const (
	AttrLimitationSource      = "aura.limitation.source"
	AttrLimitationCategory    = "aura.limitation.category"
	AttrLimitationStatus      = "aura.limitation.status"
	AttrLimitationTainted     = "aura.limitation.tainted"
	AttrLimitationToStatus    = "aura.limitation.to_status"
	AttrLimitationScope       = "aura.limitation.scope"
	AttrCapabilityEvalMode    = "aura.capability_eval.mode"
	AttrCapabilityEvalStatus  = "aura.capability_eval.status"
	AttrCapabilityEvalKind    = "aura.capability_eval.kind"
	AttrCapabilityEvalOutcome = "aura.capability_eval.outcome"
)

type LimitationRecorder struct {
	recorded    metric.Int64Counter
	triaged     metric.Int64Counter
	rateLimited metric.Int64Counter
	evalRuns    metric.Int64Counter
	evalCases   metric.Int64Counter
	evalCost    metric.Int64Counter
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
	if recorder.evalRuns, err = meter.Int64Counter(MetricCapabilityEvalRunsTotal,
		metric.WithDescription("capability eval runs by mode and final status")); err != nil {
		return nil, fmt.Errorf("telemetry: create capability eval runs counter: %w", err)
	}
	if recorder.evalCases, err = meter.Int64Counter(MetricCapabilityEvalCasesTotal,
		metric.WithDescription("capability eval case executions by kind and outcome")); err != nil {
		return nil, fmt.Errorf("telemetry: create capability eval cases counter: %w", err)
	}
	if recorder.evalCost, err = meter.Int64Counter(MetricCapabilityEvalCostMicrosTotal,
		metric.WithDescription("capability eval spend in microdollars by mode")); err != nil {
		return nil, fmt.Errorf("telemetry: create capability eval cost counter: %w", err)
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

func (r *LimitationRecorder) RecordEvalRun(ctx context.Context, mode, status string) {
	if r == nil {
		return
	}
	r.evalRuns.Add(ctx, 1, metric.WithAttributeSet(attribute.NewSet(
		attribute.String(AttrCapabilityEvalMode, mode),
		attribute.String(AttrCapabilityEvalStatus, status),
	)))
}

func (r *LimitationRecorder) RecordEvalCase(ctx context.Context, kind, outcome string) {
	if r == nil {
		return
	}
	r.evalCases.Add(ctx, 1, metric.WithAttributeSet(attribute.NewSet(
		attribute.String(AttrCapabilityEvalKind, kind),
		attribute.String(AttrCapabilityEvalOutcome, outcome),
	)))
}

func (r *LimitationRecorder) RecordEvalCost(ctx context.Context, mode string, costMicros int64) {
	if r == nil || costMicros <= 0 {
		return
	}
	r.evalCost.Add(ctx, costMicros, metric.WithAttributeSet(attribute.NewSet(
		attribute.String(AttrCapabilityEvalMode, mode),
	)))
}
