package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	MetricWebhookTriggersTotal = "webhook.triggers.total"
	AttrWebhookResult          = "webhook.result"
)

type WebhookRecorder struct {
	triggers metric.Int64Counter
}

func NewWebhookRecorder(mp metric.MeterProvider) (*WebhookRecorder, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(ScopeName)
	counter, err := meter.Int64Counter(MetricWebhookTriggersTotal,
		metric.WithDescription("webhook trigger pre-check outcomes"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create webhook triggers counter: %w", err)
	}
	return &WebhookRecorder{triggers: counter}, nil
}

func (r *WebhookRecorder) RecordTrigger(ctx context.Context, result string) {
	if r == nil || result == "" {
		return
	}
	r.triggers.Add(ctx, 1, metric.WithAttributeSet(attribute.NewSet(
		attribute.String(AttrWebhookResult, result),
	)))
}
