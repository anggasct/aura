package turnops

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type ModeResult struct {
	SessionID       string            `json:"session_id"`
	EffectiveMode   turn.DeliveryMode `json:"effective_mode"`
	SessionOverride turn.DeliveryMode `json:"session_override"`
	DefaultMode     turn.DeliveryMode `json:"default_mode"`
	Updated         bool              `json:"updated"`
}

func (o *Operations) handleMode(ctx context.Context, call *operation.Call) (operation.Result, error) {
	started := o.clock.Now()
	ctx, span := otel.Tracer(tracerName).Start(ctx, OperationMode)
	defer span.End()

	var in struct {
		Mode    string `json:"mode"`
		Session string `json:"session"`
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
	if turn.IsReservedSessionID(sessionID) {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "internal run sessions do not support delivery mode overrides")
	}
	if call.Caller.Class != "" && call.Caller.Class != principal.ClassOwner {
		return operation.Result{}, moduleFailure(fault.New(turnstore.ErrorCodePolicyDenied, "session access denied"))
	}
	callerPrincipal := strings.TrimSpace(call.Caller.PrincipalID)
	if o.db == nil || callerPrincipal == "" {
		return operation.Result{}, moduleFailure(fault.New(turnstore.ErrorCodePolicyDenied, "session access denied"))
	}

	rawMode := strings.TrimSpace(in.Mode)
	var parsed turn.DeliveryMode
	if rawMode != "" {
		var ok bool
		parsed, ok = turn.ParseSessionDeliveryMode(rawMode)
		if !ok {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "mode must be one of queue, steer, interrupt, or default")
		}
	}

	defaultMode := turn.ResolveDeliveryMode(turn.DeliveryModeDefault, o.defaultDeliveryMode)
	var modeRes ModeResult
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		sess, getErr := turnstore.NewSessionService(o.db).Get(txCtx, sessionID)
		if getErr != nil {
			return operation.Result{}, moduleFailure(getErr)
		}
		if sess.OwnerID != callerPrincipal {
			return operation.Result{}, moduleFailure(fault.New(turnstore.ErrorCodePolicyDenied, "session access denied"))
		}
		if rawMode == "" {
			modeRes = ModeResult{
				SessionID:       sess.ID,
				EffectiveMode:   turn.ResolveDeliveryMode(sess.DeliveryMode, defaultMode),
				SessionOverride: sess.DeliveryMode,
				DefaultMode:     defaultMode,
				Updated:         false,
			}
			return operation.JSONResult(modeRes)
		}
		if setErr := turnstore.NewTurnStore(o.db).SetSessionDeliveryMode(txCtx, sess.ID, parsed); setErr != nil {
			return operation.Result{}, moduleFailure(setErr)
		}
		modeRes = ModeResult{
			SessionID:       sess.ID,
			EffectiveMode:   turn.ResolveDeliveryMode(parsed, defaultMode),
			SessionOverride: parsed,
			DefaultMode:     defaultMode,
			Updated:         true,
		}
		return operation.JSONResult(modeRes)
	})
	if err != nil {
		return operation.Result{}, err
	}

	durationMS := o.clock.Now().Sub(started).Milliseconds()
	span.SetAttributes(
		attribute.String("component", componentName),
		attribute.String("session_id", modeRes.SessionID),
		attribute.String("effective_mode", string(modeRes.EffectiveMode)),
		attribute.Int64("duration_ms", durationMS),
		attribute.Bool("updated", modeRes.Updated),
	)
	o.logger.InfoContext(ctx, OperationMode,
		"component", componentName,
		"session_id", modeRes.SessionID,
		"effective_mode", string(modeRes.EffectiveMode),
		"session_override", string(modeRes.SessionOverride),
		"updated", modeRes.Updated,
		"duration_ms", durationMS,
	)
	return res, nil
}
