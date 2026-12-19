package desktop

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type telemetryRecorder struct {
	sessionsTotal      metric.Int64Counter
	actionsTotal       metric.Int64Counter
	actionDurationMs   metric.Float64Histogram
	panicAbortsTotal   metric.Int64Counter
	doomLoopsTotal     metric.Int64Counter
	previewFramesTotal metric.Int64Counter
}

func newTelemetryRecorder(meter metric.Meter) *telemetryRecorder {
	if meter == nil {
		return &telemetryRecorder{}
	}
	sessionsTotal, _ := meter.Int64Counter("desktop.sessions.total")
	actionsTotal, _ := meter.Int64Counter("desktop.actions.total")
	actionDurationMs, _ := meter.Float64Histogram("desktop.action.duration")
	panicAbortsTotal, _ := meter.Int64Counter("desktop.panic_aborts.total")
	doomLoopsTotal, _ := meter.Int64Counter("desktop.doom_loops.total")
	previewFramesTotal, _ := meter.Int64Counter("desktop.preview.frames.total")
	return &telemetryRecorder{
		sessionsTotal:      sessionsTotal,
		actionsTotal:       actionsTotal,
		actionDurationMs:   actionDurationMs,
		panicAbortsTotal:   panicAbortsTotal,
		doomLoopsTotal:     doomLoopsTotal,
		previewFramesTotal: previewFramesTotal,
	}
}

func (t *telemetryRecorder) recordSession(ctx context.Context, target TargetKind, endState SessionState) {
	if t == nil || t.sessionsTotal == nil {
		return
	}
	t.sessionsTotal.Add(ctx, 1, metric.WithAttributes(
		attribute.String("target_kind", string(target)),
		attribute.String("end_state", string(endState)),
	))
}

func (t *telemetryRecorder) recordAction(ctx context.Context, op string, target TargetKind, commitClass CommitClass, outcome ActionOutcome, duration time.Duration) {
	if t == nil {
		return
	}
	if t.actionsTotal != nil {
		t.actionsTotal.Add(ctx, 1, metric.WithAttributes(
			attribute.String("operation", op),
			attribute.String("commit_class", string(commitClass)),
			attribute.String("outcome", string(outcome)),
		))
	}
	if t.actionDurationMs != nil {
		t.actionDurationMs.Record(ctx, float64(duration.Milliseconds()), metric.WithAttributes(
			attribute.String("operation", op),
			attribute.String("target_kind", string(target)),
		))
	}
}

func (t *telemetryRecorder) recordPanicAbort(ctx context.Context, source string) {
	if t == nil || t.panicAbortsTotal == nil {
		return
	}
	t.panicAbortsTotal.Add(ctx, 1, metric.WithAttributes(
		attribute.String("source", source),
	))
}

func (t *telemetryRecorder) recordDoomLoop(ctx context.Context) {
	if t == nil || t.doomLoopsTotal == nil {
		return
	}
	t.doomLoopsTotal.Add(ctx, 1)
}

func (t *telemetryRecorder) recordPreviewFrame(ctx context.Context, outcome string) {
	if t == nil || t.previewFramesTotal == nil {
		return
	}
	t.previewFramesTotal.Add(ctx, 1, metric.WithAttributes(
		attribute.String("outcome", outcome),
	))
}
