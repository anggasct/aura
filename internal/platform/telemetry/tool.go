package telemetry

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

type ToolObservation struct {
	Name          string
	Status        string
	PolicyOutcome string
	Approval      string
	Executor      string
	Duration      time.Duration
	OutputBytes   int64
	OperationID   string

	WorkflowRunID  string
	WorkflowStepID string
}

type ToolRecorder struct {
	tracer            trace.Tracer
	calls             metric.Int64Counter
	duration          metric.Float64Histogram
	taintRelief       metric.Int64Counter
	taintedTrustGrant metric.Int64Counter
	readCacheEvents   metric.Int64Counter
	outputOffloaded   metric.Int64Counter
	artifactInspect   metric.Int64Counter
}

func NewToolRecorder(tp trace.TracerProvider, mp metric.MeterProvider) (*ToolRecorder, error) {
	if tp == nil {
		tp = otel.GetTracerProvider()
	}
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(ScopeName)
	calls, err := meter.Int64Counter(MetricToolCallsTotal, metric.WithDescription("completed tool calls by name, status, and output bucket"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create tool calls counter: %w", err)
	}
	duration, err := meter.Float64Histogram(MetricToolCallDuration, metric.WithUnit("s"), metric.WithDescription("tool call duration in seconds"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create tool duration histogram: %w", err)
	}
	taintRelief, err := meter.Int64Counter(MetricToolBrokerTaintReliefTotal, metric.WithDescription("tainted web tool relief evaluations"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create taint relief counter: %w", err)
	}
	taintedTrustGrant, err := meter.Int64Counter(MetricToolBrokerTaintedTrustGrantTotal, metric.WithDescription("tainted trust grant outcomes"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create tainted trust grant counter: %w", err)
	}
	readCacheEvents, err := meter.Int64Counter(MetricToolCacheEventsTotal, metric.WithDescription("toolbroker read cache events by outcome and domain"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create tool cache events counter: %w", err)
	}
	outputOffloaded, err := meter.Int64Counter(MetricToolOutputOffloadedTotal, metric.WithDescription("oversized tool outputs offloaded or degraded by tool name"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create tool output offloaded counter: %w", err)
	}
	artifactInspect, err := meter.Int64Counter(MetricToolArtifactInspectTotal, metric.WithDescription("artifact inspection tool calls by tool name and outcome"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create artifact inspect counter: %w", err)
	}
	return &ToolRecorder{
		tracer:            tp.Tracer(ScopeName),
		calls:             calls,
		duration:          duration,
		taintRelief:       taintRelief,
		taintedTrustGrant: taintedTrustGrant,
		readCacheEvents:   readCacheEvents,
		outputOffloaded:   outputOffloaded,
		artifactInspect:   artifactInspect,
	}, nil
}

func (r *ToolRecorder) RecordTaintRelief(ctx context.Context, toolName, relief, outcome string) {
	if r == nil || r.taintRelief == nil {
		return
	}
	r.taintRelief.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrAuraToolName, toolName),
		attribute.String(AttrTaintRelief, relief),
		attribute.String(AttrOutcome, outcome),
	))
}

func (r *ToolRecorder) RecordTaintedTrustGrant(ctx context.Context, outcome string) {
	if r == nil || r.taintedTrustGrant == nil {
		return
	}
	r.taintedTrustGrant.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrOutcome, outcome),
	))
}

func (r *ToolRecorder) RecordReadCacheEvent(ctx context.Context, outcome, domain string) {
	if r == nil || r.readCacheEvents == nil {
		return
	}
	r.readCacheEvents.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrToolCacheOutcome, outcome),
		attribute.String(AttrToolCacheDomain, domain),
	))
}

func (r *ToolRecorder) RecordOutputOffloaded(ctx context.Context, toolName string, stored bool) {
	if r == nil || r.outputOffloaded == nil {
		return
	}
	r.outputOffloaded.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrToolNameLabel, toolName),
		attribute.Bool(AttrToolOutputStored, stored),
	))
}

func (r *ToolRecorder) RecordArtifactInspect(ctx context.Context, toolName, outcome string) {
	if r == nil || r.artifactInspect == nil {
		return
	}
	r.artifactInspect.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrToolNameLabel, toolName),
		attribute.String(AttrOutcome, outcome),
	))
}

func (r *ToolRecorder) Record(ctx context.Context, observation *ToolObservation) {
	end := time.Now()
	start := end.Add(-observation.Duration)
	labels := metric.WithAttributes(
		attribute.String(AttrToolName, observation.Name),
		attribute.String(AttrToolStatus, observation.Status),
		attribute.String(AttrToolPolicyOutcome, observation.PolicyOutcome),
		attribute.String(AttrToolApproval, observation.Approval),
		attribute.String(AttrToolExecutor, observation.Executor),
		attribute.String(AttrToolOutputBucket, OutputByteBucket(observation.OutputBytes)),
	)
	spanAttrs := []attribute.KeyValue{
		attribute.String(AttrToolName, observation.Name),
		attribute.String(AttrToolStatus, observation.Status),
		attribute.String(AttrToolPolicyOutcome, observation.PolicyOutcome),
		attribute.String(AttrToolApproval, observation.Approval),
		attribute.String(AttrToolExecutor, observation.Executor),
		attribute.Int64(AttrToolOutputBytes, observation.OutputBytes),
		attribute.String(AttrSemconvVersion, SemconvVersion),
	}
	if observation.OperationID != "" {
		spanAttrs = append(spanAttrs, attribute.String(AttrOperationID, observation.OperationID))
	}
	if observation.WorkflowRunID != "" {
		spanAttrs = append(spanAttrs, attribute.String(AttrWorkflowRunID, observation.WorkflowRunID))
	}
	if observation.WorkflowStepID != "" {
		spanAttrs = append(spanAttrs, attribute.String(AttrWorkflowStepID, observation.WorkflowStepID))
	}
	_, span := r.tracer.Start(ctx, SpanTool, trace.WithTimestamp(start), trace.WithAttributes(spanAttrs...))
	if observation.Status == "ok" {
		span.SetStatus(codes.Ok, "")
	} else {
		span.SetStatus(codes.Error, "")
	}
	span.End(trace.WithTimestamp(end))
	r.calls.Add(ctx, 1, labels)
	r.duration.Record(ctx, observation.Duration.Seconds(), labels)
}

var byteBucketBounds = []int64{
	1 << 10,
	4 << 10,
	16 << 10,
	64 << 10,
	256 << 10,
	1 << 20,
	4 << 20,
}

func OutputByteBucket(bytes int64) string {
	if bytes <= 0 {
		return "0"
	}
	for _, bound := range byteBucketBounds {
		if bytes <= bound {
			return byteBucketLabel(bound)
		}
	}
	return "gt4m"
}

func byteBucketLabel(bound int64) string {
	switch {
	case bound >= 1<<20:
		return fmt.Sprintf("%dm", bound/(1<<20))
	default:
		return fmt.Sprintf("%dk", bound/(1<<10))
	}
}
