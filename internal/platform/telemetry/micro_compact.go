package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type MicroCompactRecorder struct {
	maskedParts       metric.Int64Counter
	savedBytes        metric.Int64Counter
	watermarkAdvances metric.Int64Counter
}

func NewMicroCompactRecorder(mp metric.MeterProvider) (*MicroCompactRecorder, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(ScopeName)
	maskedParts, err := meter.Int64Counter(MetricContextMicroCompactMaskedPartsTotal,
		metric.WithDescription("tool response parts masked by mid-turn micro-compaction"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create micro-compact masked parts counter: %w", err)
	}
	savedBytes, err := meter.Int64Counter(MetricContextMicroCompactSavedBytesTotal,
		metric.WithUnit("By"),
		metric.WithDescription("bytes saved by mid-turn micro-compaction"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create micro-compact saved bytes counter: %w", err)
	}
	watermarkAdvances, err := meter.Int64Counter(MetricContextMicroCompactWatermarkAdvancesTotal,
		metric.WithDescription("mid-turn micro-compaction watermark advances by trigger"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: create micro-compact watermark advances counter: %w", err)
	}
	return &MicroCompactRecorder{
		maskedParts:       maskedParts,
		savedBytes:        savedBytes,
		watermarkAdvances: watermarkAdvances,
	}, nil
}

func (r *MicroCompactRecorder) RecordMicroCompact(ctx context.Context, trigger string, maskedParts int, savedBytes int64) {
	if r == nil {
		return
	}
	if r.watermarkAdvances != nil {
		r.watermarkAdvances.Add(ctx, 1, metric.WithAttributes(
			attribute.String(AttrMicroCompactTrigger, trigger),
		))
	}
	if maskedParts > 0 && r.maskedParts != nil {
		r.maskedParts.Add(ctx, int64(maskedParts), metric.WithAttributes(
			attribute.String(AttrMicroCompactTrigger, trigger),
		))
	}
	if savedBytes > 0 && r.savedBytes != nil {
		r.savedBytes.Add(ctx, savedBytes)
	}
}
