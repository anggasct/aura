package nodes

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type telemetry struct {
	commandsTotal      metric.Int64Counter
	commandDurationSec metric.Float64Histogram
	eventsIngested     metric.Int64Counter
	policyDenials      metric.Int64Counter
	onlineCount        metric.Int64UpDownCounter
}

func newTelemetry() *telemetry {
	meter := otel.Meter("aura/nodes")
	cmds, _ := meter.Int64Counter("aura_node_commands_total")
	dur, _ := meter.Float64Histogram("aura_node_command_duration_seconds")
	evts, _ := meter.Int64Counter("aura_node_events_ingested_total")
	denials, _ := meter.Int64Counter("aura_node_policy_denials_total")
	online, _ := meter.Int64UpDownCounter("aura_node_online_count")
	return &telemetry{
		commandsTotal:      cmds,
		commandDurationSec: dur,
		eventsIngested:     evts,
		policyDenials:      denials,
		onlineCount:        online,
	}
}

func (t *telemetry) recordCommand(ctx context.Context, nodeClass, capabilityID, status string, d time.Duration) {
	if t == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("node_class", nodeClass),
		attribute.String("capability_id", capabilityID),
		attribute.String("status", status),
	)
	if t.commandsTotal != nil {
		t.commandsTotal.Add(ctx, 1, attrs)
	}
	if t.commandDurationSec != nil {
		t.commandDurationSec.Record(ctx, d.Seconds(), attrs)
	}
}

func (t *telemetry) recordEvent(ctx context.Context, nodeClass, capabilityID, status string) {
	if t == nil || t.eventsIngested == nil {
		return
	}
	t.eventsIngested.Add(ctx, 1, metric.WithAttributes(
		attribute.String("node_class", nodeClass),
		attribute.String("capability_id", capabilityID),
		attribute.String("status", status),
	))
}

func (t *telemetry) recordPolicyDenial(ctx context.Context, nodeClass, capabilityID, status string) {
	if t == nil || t.policyDenials == nil {
		return
	}
	t.policyDenials.Add(ctx, 1, metric.WithAttributes(
		attribute.String("node_class", nodeClass),
		attribute.String("capability_id", capabilityID),
		attribute.String("status", status),
	))
}

func (t *telemetry) addOnline(ctx context.Context, nodeClass string, delta int64) {
	if t == nil || t.onlineCount == nil {
		return
	}
	t.onlineCount.Add(ctx, delta, metric.WithAttributes(
		attribute.String("node_class", nodeClass),
	))
}
