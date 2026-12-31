package runtimeengine

import (
	"context"
	"errors"
	"strings"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/ingress"
)

var _ runtimeingress.IngressSink = (*Engine)(nil)

func (e *Engine) Accept(ctx context.Context, env *runtimeingress.IngressEnvelope) (runtimeingress.TurnRef, error) {
	if env == nil {
		return runtimeingress.TurnRef{}, invalidArgument("ingress envelope must not be nil")
	}
	req, err := turnRequestFromEnvelope(env)
	if err != nil {
		return runtimeingress.TurnRef{}, err
	}
	if e.deps.OwnerHeard != nil && req.PrincipalClass == principal.ClassOwner {
		e.deps.OwnerHeard(ctx)
	}
	return e.Admit(ctx, req)
}

// heardThroughRun covers the owner's terminal and HTTP chat, which run a turn
// directly instead of arriving through a channel.
func (e *Engine) heardThroughRun(ctx context.Context, req *turn.TurnRequest) {
	if e.deps.OwnerHeard == nil || req.PrincipalClass != principal.ClassOwner || req.InputTainted {
		return
	}
	if req.Origin == turn.OriginTerminal || req.Origin == turn.OriginHTTP {
		e.deps.OwnerHeard(ctx)
	}
}

func (e *Engine) Admit(ctx context.Context, req *turn.TurnRequest) (runtimeingress.TurnRef, error) {
	if req == nil {
		return runtimeingress.TurnRef{}, invalidArgument("turn request must not be nil")
	}
	copied := *req
	res, err := e.claim(ctx, &copied, nil)
	if err != nil {
		return runtimeingress.TurnRef{}, err
	}
	if res.steered {
		return runtimeingress.TurnRef{
			TurnID:       res.targetTurnID,
			SessionID:    copied.SessionID,
			Replayed:     res.replay,
			Steered:      true,
			SteerID:      res.steerID,
			TargetTurnID: res.targetTurnID,
		}, nil
	}
	if res.replay {
		e.releasePending()
		return runtimeingress.TurnRef{TurnID: res.originalTurnID, SessionID: copied.SessionID, Replayed: true}, nil
	}
	if len(res.cancelledQueued) > 0 {
		e.notifyInterruptedQueued(res.cancelledQueued)
	}
	if e.sessionStore != nil {
		e.stageDurable(context.WithoutCancel(ctx), &durableStaging{req: &copied, accepted: &res.accepted, granted: res.granted})
	}
	if res.interruptTurnID != "" {
		_, _ = e.CancelTurn(context.WithoutCancel(ctx), copied.SessionID, res.interruptTurnID)
	}
	return runtimeingress.TurnRef{TurnID: copied.TurnID, SessionID: copied.SessionID}, nil
}

func turnRequestFromEnvelope(env *runtimeingress.IngressEnvelope) (*turn.TurnRequest, error) {
	var problems []error
	if env.Source == "" {
		problems = append(problems, invalidArgument("ingress source must not be empty"))
	}
	if env.ExternalID == "" {
		problems = append(problems, invalidArgument("ingress external id must not be empty"))
	}
	if env.PrincipalID == "" {
		problems = append(problems, invalidArgument("ingress principal must not be empty"))
	}
	if env.AgentID == "" {
		problems = append(problems, invalidArgument("ingress persona must not be empty"))
	}
	if env.ConversationID == "" {
		problems = append(problems, invalidArgument("ingress conversation must not be empty"))
	} else if env.AgentID != "" && env.Source != "" && !strings.HasPrefix(env.ConversationID, runtimeingress.SessionKey(env.AgentID, env.Source, "")) {
		problems = append(problems, invalidArgument("ingress conversation must be scoped to its persona and source"))
	}
	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}
	return &turn.TurnRequest{
		SessionID:            env.ConversationID,
		PrincipalID:          env.PrincipalID,
		PrincipalClass:       principal.ParseClass(env.PrincipalClass),
		Origin:               turn.Origin(env.Source),
		Parts:                env.Parts,
		ReplyContext:         env.ReplyContext,
		IdempotencyKey:       env.ExternalID,
		TraceParent:          env.TraceParent,
		AgentID:              env.AgentID,
		BotVersionID:         env.BotVersionID,
		Skill:                env.Skill,
		TierHint:             env.TierHint,
		EffortHint:           env.EffortHint,
		BudgetScopeKey:       env.BudgetScopeKey,
		BudgetScopeCapMicros: env.BudgetScopeCapMicros,
	}, nil
}
