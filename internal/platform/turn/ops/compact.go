package turnops

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type CompactProgress struct {
	Phase           string
	TotalChunks     int
	CompletedChunks int
	CachedChunks    int
	FailedChunks    int
	BeforeTokens    int
	AfterTokens     int
}

type CompactRequest struct {
	SessionID       string
	ExcludeTurnID   string
	KeepRecentTurns int
	OnProgress      func(CompactProgress)
}

type CompactReport struct {
	SessionID              string `json:"session_id"`
	Compacted              bool   `json:"compacted"`
	BeforeTokens           int    `json:"before_tokens"`
	AfterTokens            int    `json:"after_tokens"`
	SummariesWritten       int    `json:"summaries_written"`
	CoveredThroughSequence uint64 `json:"covered_through_sequence"`
	Degraded               bool   `json:"degraded"`
	Reason                 string `json:"reason"`
}

type SessionCompactor interface {
	CompactSession(ctx context.Context, req CompactRequest) (*CompactReport, error)
}

func (o *Operations) handleCompact(ctx context.Context, call *operation.Call) (operation.Result, error) {
	started := o.clock.Now()
	ctx, span := otel.Tracer(tracerName).Start(ctx, OperationCompact)
	defer span.End()

	var in struct {
		Session         string `json:"session"`
		KeepRecentTurns int    `json:"keep_recent_turns"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	sessionID := strings.TrimSpace(in.Session)
	if sessionID == "" {
		sessionID = strings.TrimSpace(call.Caller.SessionID)
	}
	if sessionID == "" {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "session id is required")
	}

	if call.Caller.Surface == operation.SurfaceAgent {
		callerSession := strings.TrimSpace(call.Caller.SessionID)
		if callerSession == "" || sessionID != callerSession {
			return operation.Result{}, moduleFailure(fault.New(turnstore.ErrorCodePolicyDenied, "session access denied"))
		}
	}

	if o.db == nil || strings.TrimSpace(call.Caller.PrincipalID) == "" {
		return operation.Result{}, moduleFailure(fault.New(turnstore.ErrorCodePolicyDenied, "session access denied"))
	}
	sess, err := turnstore.NewSessionService(o.db).Get(ctx, sessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return operation.Result{}, moduleFailure(fault.New(turnstore.ErrorCodeSessionNotFound, "session not found"))
		}
		return operation.Result{}, moduleFailure(err)
	}
	if sess.OwnerID != call.Caller.PrincipalID {
		return operation.Result{}, moduleFailure(fault.New(turnstore.ErrorCodePolicyDenied, "session access denied"))
	}

	var report *CompactReport
	if o.compactor == nil {
		report = &CompactReport{
			SessionID: sessionID,
			Compacted: false,
			Reason:    "compaction_disabled",
		}
	} else {
		report, err = o.compactor.CompactSession(ctx, CompactRequest{
			SessionID:       sessionID,
			ExcludeTurnID:   call.Caller.TurnID,
			KeepRecentTurns: in.KeepRecentTurns,
			OnProgress: func(p CompactProgress) {
				switch p.Phase {
				case "scanning":
					operation.ReportProgress(ctx, operation.ProgressUpdate{
						Message: "Compacting session (scanning history)...",
					})
				case "summarizing":
					msg := fmt.Sprintf("Compacting session (%d/%d chunks)...", p.CompletedChunks, p.TotalChunks)
					if p.CachedChunks > 0 {
						msg = fmt.Sprintf("Compacting session (%d/%d chunks, %d cached)...", p.CompletedChunks, p.TotalChunks, p.CachedChunks)
					}
					operation.ReportProgress(ctx, operation.ProgressUpdate{
						Message: msg,
						Done:    p.CompletedChunks,
						Total:   p.TotalChunks,
					})
				}
			},
		})
	}

	durationMS := o.clock.Now().Sub(started).Milliseconds()
	code := errorCodeString(err)
	attrs := []attribute.KeyValue{
		attribute.String("component", componentName),
		attribute.String("source_session_id", sessionID),
		attribute.Int64("duration_ms", durationMS),
		attribute.String("result_code", code),
	}
	logArgs := []any{
		"component", componentName,
		"source_session_id", sessionID,
		"duration_ms", durationMS,
		"result_code", code,
	}
	if report != nil {
		attrs = append(attrs,
			attribute.Bool("compacted", report.Compacted),
			attribute.Int("before_tokens", report.BeforeTokens),
			attribute.Int("after_tokens", report.AfterTokens),
			attribute.Int("summaries_written", report.SummariesWritten),
			attribute.Int64("covered_through_sequence", int64FromUint64Clamped(report.CoveredThroughSequence)),
			attribute.Bool("degraded", report.Degraded),
			attribute.String("reason", report.Reason),
		)
		logArgs = append(logArgs,
			"compacted", report.Compacted,
			"before_tokens", report.BeforeTokens,
			"after_tokens", report.AfterTokens,
			"summaries_written", report.SummariesWritten,
			"covered_through_sequence", report.CoveredThroughSequence,
			"degraded", report.Degraded,
			"reason", report.Reason,
		)
	}
	span.SetAttributes(attrs...)
	o.logger.InfoContext(ctx, OperationCompact, logArgs...)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(report)
}
