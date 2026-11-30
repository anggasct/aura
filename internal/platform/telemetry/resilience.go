package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	MetricResilienceToolRetriesTotal        = "resilience.tool_retries.total"
	MetricResilienceCircuitTransitionsTotal = "resilience.circuit.transitions.total"
	MetricResilienceCircuitRejectionsTotal  = "resilience.circuit.rejections.total"
	MetricResilienceQuarantineAlertsTotal   = "resilience.quarantine.alerts.total"
)

const (
	AttrResilienceRetryReason    = "resilience.retry_reason"
	AttrResilienceOutcome        = "resilience.outcome"
	AttrResilienceDependencyKind = "resilience.dependency_kind"
	AttrResilienceFromState      = "resilience.from_state"
	AttrResilienceToState        = "resilience.to_state"
	AttrResilienceQuarantined    = "resilience.quarantined"
	AttrResilienceCircuitState   = "resilience.circuit_state"
	AttrResilienceAlertOutcome   = "resilience.alert_outcome"
)

type ResilienceRecorder struct {
	toolRetries        metric.Int64Counter
	circuitTransitions metric.Int64Counter
	circuitRejections  metric.Int64Counter
	quarantineAlerts   metric.Int64Counter
}

func NewResilienceRecorder(mp metric.MeterProvider) (*ResilienceRecorder, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(ScopeName)
	var err error
	r := &ResilienceRecorder{}
	if r.toolRetries, err = meter.Int64Counter(MetricResilienceToolRetriesTotal,
		metric.WithDescription("toolbroker transient retry outcomes by tool, reason, and outcome")); err != nil {
		return nil, fmt.Errorf("telemetry: create resilience tool retries counter: %w", err)
	}
	if r.circuitTransitions, err = meter.Int64Counter(MetricResilienceCircuitTransitionsTotal,
		metric.WithDescription("dependency circuit breaker state transitions")); err != nil {
		return nil, fmt.Errorf("telemetry: create resilience circuit transitions counter: %w", err)
	}
	if r.circuitRejections, err = meter.Int64Counter(MetricResilienceCircuitRejectionsTotal,
		metric.WithDescription("dependency calls fast-failed by open or quarantined circuits")); err != nil {
		return nil, fmt.Errorf("telemetry: create resilience circuit rejections counter: %w", err)
	}
	if r.quarantineAlerts, err = meter.Int64Counter(MetricResilienceQuarantineAlertsTotal,
		metric.WithDescription("owner broadcast alerts triggered by crash-loop quarantine")); err != nil {
		return nil, fmt.Errorf("telemetry: create resilience quarantine alerts counter: %w", err)
	}
	return r, nil
}

func (r *ResilienceRecorder) RecordToolRetry(ctx context.Context, toolName, reason, outcome string) {
	if r == nil {
		return
	}
	r.toolRetries.Add(ctx, 1, metric.WithAttributeSet(attribute.NewSet(
		attribute.String(AttrToolName, toolName),
		attribute.String(AttrResilienceRetryReason, reason),
		attribute.String(AttrResilienceOutcome, outcome),
	)))
}

func (r *ResilienceRecorder) RecordCircuitTransition(ctx context.Context, kind, fromState, toState string, quarantined bool) {
	if r == nil {
		return
	}
	r.circuitTransitions.Add(ctx, 1, metric.WithAttributeSet(attribute.NewSet(
		attribute.String(AttrResilienceDependencyKind, kind),
		attribute.String(AttrResilienceFromState, fromState),
		attribute.String(AttrResilienceToState, toState),
		attribute.Bool(AttrResilienceQuarantined, quarantined),
	)))
}

func (r *ResilienceRecorder) RecordCircuitRejection(ctx context.Context, kind, circuitState string) {
	if r == nil {
		return
	}
	r.circuitRejections.Add(ctx, 1, metric.WithAttributeSet(attribute.NewSet(
		attribute.String(AttrResilienceDependencyKind, kind),
		attribute.String(AttrResilienceCircuitState, circuitState),
	)))
}

func (r *ResilienceRecorder) RecordQuarantineAlert(ctx context.Context, kind, alertOutcome string) {
	if r == nil {
		return
	}
	r.quarantineAlerts.Add(ctx, 1, metric.WithAttributeSet(attribute.NewSet(
		attribute.String(AttrResilienceDependencyKind, kind),
		attribute.String(AttrResilienceAlertOutcome, alertOutcome),
	)))
}
