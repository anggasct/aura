package speech

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type telemetryRecorder struct {
	requests     metric.Int64Counter
	latencyMS    metric.Float64Histogram
	audioSeconds metric.Int64Counter
	ttsChars     metric.Int64Counter
	fallbacks    metric.Int64Counter
}

func newTelemetryRecorder(meter metric.Meter) *telemetryRecorder {
	if meter == nil {
		meter = otel.Meter("github.com/anggasct/aura/internal/platform/speech")
	}
	req, _ := meter.Int64Counter("aura.speech.requests")
	lat, _ := meter.Float64Histogram("aura.speech.latency_ms")
	sec, _ := meter.Int64Counter("aura.speech.audio_seconds")
	chars, _ := meter.Int64Counter("aura.speech.tts_chars")
	fb, _ := meter.Int64Counter("aura.speech.fallback_total")
	return &telemetryRecorder{
		requests:     req,
		latencyMS:    lat,
		audioSeconds: sec,
		ttsChars:     chars,
		fallbacks:    fb,
	}
}

func (t *telemetryRecorder) recordRequest(ctx context.Context, op, provider, outcome string, d time.Duration) {
	if t == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("op", op),
		attribute.String("provider", provider),
		attribute.String("outcome", outcome),
	)
	if t.requests != nil {
		t.requests.Add(ctx, 1, attrs)
	}
	if t.latencyMS != nil {
		t.latencyMS.Record(ctx, float64(d.Milliseconds()), metric.WithAttributes(
			attribute.String("op", op),
			attribute.String("provider", provider),
		))
	}
}

func (t *telemetryRecorder) recordAudioSeconds(ctx context.Context, provider string, seconds int64) {
	if t == nil || t.audioSeconds == nil || seconds <= 0 {
		return
	}
	t.audioSeconds.Add(ctx, seconds, metric.WithAttributes(attribute.String("provider", provider)))
}

func (t *telemetryRecorder) recordTTSChars(ctx context.Context, provider string, chars int64) {
	if t == nil || t.ttsChars == nil || chars <= 0 {
		return
	}
	t.ttsChars.Add(ctx, chars, metric.WithAttributes(attribute.String("provider", provider)))
}

func (t *telemetryRecorder) recordFallback(ctx context.Context, op, fromProvider, toProvider string) {
	if t == nil || t.fallbacks == nil {
		return
	}
	t.fallbacks.Add(ctx, 1, metric.WithAttributes(
		attribute.String("op", op),
		attribute.String("from_provider", fromProvider),
		attribute.String("to_provider", toProvider),
	))
}
