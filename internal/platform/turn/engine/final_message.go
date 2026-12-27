package runtimeengine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	"github.com/anggasct/aura/internal/platform/usage"
)

const finalMessageAction = "final-message"

type finalKind string

const (
	finalAnswer      finalKind = "answer"
	finalTurnEmpty   finalKind = "turn_empty"
	finalTurnTimeout finalKind = "turn_timeout"
	finalTurnFailed  finalKind = "turn_failed"
	finalNone        finalKind = "none"
)

type budgetFailure struct {
	Reason      string `json:"reason,omitempty"`
	LimitMicros int64  `json:"limit_micros,omitempty"`
	ResetsAt    string `json:"resets_at,omitempty"`
	Provider    string `json:"provider,omitempty"`
}

type finalMessage struct {
	Kind    finalKind                           `json:"kind"`
	Code    turn.ErrorCode                      `json:"code,omitempty"`
	Detail  string                              `json:"detail,omitempty"`
	Budget  *budgetFailure                      `json:"budget,omitempty"`
	Parts   []string                            `json:"parts"`
	Audio   *runtimechannelhost.AudioAttachment `json:"audio,omitempty"`
	Tainted bool                                `json:"tainted,omitempty"`
}

type speechReplyRecord struct {
	Audio  *runtimechannelhost.AudioAttachment `json:"audio,omitempty"`
	Failed bool                                `json:"failed,omitempty"`
	Detail string                              `json:"detail,omitempty"`
}

func hasInboundVoice(req *turn.TurnRequest) bool {
	if req == nil {
		return false
	}
	for i := range req.Parts {
		if len(req.Parts[i].Audio) > 0 || req.Parts[i].Source == turn.PartSourceVoiceTranscript {
			return true
		}
	}
	return false
}

func (e *Engine) shouldSynthesizeSpeech(req *turn.TurnRequest, final *finalMessage) bool {
	return e.deps.SpeechReplySynthesizer != nil &&
		req != nil &&
		final != nil &&
		final.Kind == finalAnswer &&
		hasChannelDestination(req) &&
		len(final.Parts) > 0
}

func (e *Engine) runSpeechReply(ctx context.Context, req *turn.TurnRequest, final *finalMessage) speechReplyRecord {
	if !e.shouldSynthesizeSpeech(req, final) {
		return speechReplyRecord{}
	}
	text := strings.Join(final.Parts, "\n\n")
	if strings.TrimSpace(text) == "" {
		return speechReplyRecord{}
	}
	audio, err := e.deps.SpeechReplySynthesizer.MaybeSynthesizeReply(ctx, &SpeechReplyRequest{
		SessionID:      req.SessionID,
		Channel:        string(req.Origin),
		AgentID:        e.agentID(req),
		PrincipalID:    req.PrincipalID,
		PrincipalClass: string(req.PrincipalClass),
		TurnID:         req.TurnID,
		InboundVoice:   hasInboundVoice(req),
		Text:           text,
	})
	if err != nil {
		e.logger.ErrorContext(ctx, "turn speech reply synthesis failed", "error", err, "turn_id", req.TurnID)
		return speechReplyRecord{Failed: true, Detail: err.Error()}
	}
	return speechReplyRecord{Audio: audio}
}

type turnEnd struct {
	cancelled bool
	code      turn.ErrorCode
	detail    string
	budget    *budgetFailure
}

func (e *Engine) endOf(ctxErr, execErr error) turnEnd {
	switch {
	case errors.Is(ctxErr, context.Canceled):
		return turnEnd{cancelled: true}
	case errors.Is(ctxErr, context.DeadlineExceeded):
		return turnEnd{code: turn.ErrorCodeTurnDeadlineExceeded, detail: "turn deadline elapsed"}
	case execErr != nil:
		code, ok := fault.CodeOf[turn.ErrorCode](execErr)
		if !ok {
			switch {
			case fault.HasCode(execErr, usage.ErrorCodeGroupBudgetExceeded):
				code = turn.ErrorCodeGroupBudgetExhausted
			case fault.HasCode(execErr, usage.ErrorCodeScopeBudgetExceeded):
				code = turn.ErrorCodeScopeBudgetExhausted
			case fault.HasCode(execErr, usage.ErrorCodePoolBudgetExceeded), fault.HasCode(execErr, usage.ErrorCodeBudgetExceeded):
				code = turn.ErrorCodeBudgetExhausted
			default:
				code = turn.ErrorCodeRuntimeInternal
			}
		}
		var budget *budgetFailure
		if refusal, hasRefusal := usage.BudgetRefusalOf(execErr); hasRefusal {
			resetsAt := ""
			if !refusal.ResetsAt.IsZero() {
				resetsAt = refusal.ResetsAt.UTC().Format(time.RFC3339)
			}
			budget = &budgetFailure{
				Reason:      string(refusal.Reason),
				LimitMicros: refusal.LimitMicros,
				ResetsAt:    resetsAt,
			}
		}
		return turnEnd{code: code, detail: "turn execution failed: " + execErr.Error(), budget: budget}
	default:
		return turnEnd{}
	}
}

func (m *finalMessage) failed() bool {
	return m.Code != ""
}

func (m *finalMessage) valid() bool {
	switch m.Kind {
	case finalAnswer, finalTurnEmpty, finalTurnTimeout, finalTurnFailed, finalNone:
		return true
	default:
		return false
	}
}

func (m *finalMessage) terminal(agentID string, delivered deliveryRecord) (kind string, payload []byte) {
	if m.failed() {
		return turn.EventKindTurnFailed, failedPayloadWithBudget(m.Code, m.Detail, nil, agentID, m.Budget)
	}
	return delivered.terminal(agentID)
}

func (e *Engine) providerDisplayName(req *turn.TurnRequest) string {
	if e == nil || e.deps.ProviderDisplayName == nil {
		return ""
	}
	return strings.TrimSpace(e.deps.ProviderDisplayName(e.agentID(req)))
}

func (e *Engine) planFinalMessage(ctx context.Context, req *turn.TurnRequest, events []turn.Event, end turnEnd) finalMessage {
	var budget *budgetFailure
	if end.budget != nil {
		copied := *end.budget
		if copied.Provider == "" {
			copied.Provider = e.providerDisplayName(req)
		}
		budget = &copied
	}
	final := finalMessage{
		Code:    end.code,
		Detail:  end.detail,
		Budget:  budget,
		Parts:   []string{},
		Tainted: e.isTurnTainted(ctx, req, events),
	}
	switch {
	case !hasChannelDestination(req):
		final.Kind = finalNone
	case end.code == turn.ErrorCodeTurnDeadlineExceeded:
		final.Kind = finalTurnTimeout
		final.Parts = []string{e.fallbackText(req, agent.MessageTurnTimeout)}
	case end.code != "":
		final.Kind = finalTurnFailed
		if end.code == turn.ErrorCodeScopeBudgetExhausted && req.PrincipalClass != principal.ClassOwner && e.deps.BotSpendExceeded != nil {
			var limitMicros int64
			if budget != nil {
				limitMicros = budget.LimitMicros
			}
			if replyText, handled := e.deps.BotSpendExceeded(ctx, e.agentID(req), req.PrincipalID, limitMicros); handled {
				if strings.TrimSpace(replyText) == "" {
					final.Kind = finalNone
					final.Parts = nil
				} else {
					final.Parts = []string{replyText}
				}
				break
			}
		}
		if budget != nil {
			if msg := usage.FormatBudgetRefusalText(usage.RefusalReason(budget.Reason), budget.LimitMicros, budget.Provider); msg != "" {
				final.Parts = []string{msg}
				break
			}
		}
		final.Parts = []string{e.fallbackText(req, agent.MessageTurnFailed)}
	default:
		e.planCompletedMessage(req, events, &final)
	}
	return final
}

func (e *Engine) isTurnTainted(ctx context.Context, req *turn.TurnRequest, events []turn.Event) bool {
	if req == nil {
		return false
	}
	if req.Tainted() {
		return true
	}
	for i := range events {
		if events[i].Kind != turn.EventKindSessionTainted {
			continue
		}
		mark, ok := turn.DecodeTaintMark(events[i].Payload)
		if !ok {
			return true
		}
		if mark.Source == turn.TaintSourceOtherPrincipal && mark.Principal == req.PrincipalID {
			continue
		}
		return true
	}
	if e.taintReader != nil && req.SessionID != "" {
		_, tainted, err := e.taintReader.SessionTaint(ctx, req.SessionID, "", req.PrincipalID)
		if err != nil || tainted {
			return true
		}
	}
	return false
}

func (e *Engine) planCompletedMessage(req *turn.TurnRequest, events []turn.Event, final *finalMessage) {
	switch texts := extractDeliveryTexts(events); {
	case len(texts) > 0:
		final.Kind = finalAnswer
		final.Parts = texts
	case e.repliedToRequester(events):
		final.Kind = finalNone
	default:
		final.Kind = finalTurnEmpty
		final.Parts = []string{e.fallbackText(req, agent.MessageTurnEmpty)}
	}
}

func (e *Engine) startFailureMessage(ctx context.Context, req *turn.TurnRequest, code turn.ErrorCode, detail string) finalMessage {
	return finalMessage{
		Kind:    finalTurnFailed,
		Code:    code,
		Detail:  detail,
		Parts:   []string{e.fallbackText(req, agent.MessageTurnFailed)},
		Tainted: e.isTurnTainted(ctx, req, nil),
	}
}

func (e *Engine) fallbackText(req *turn.TurnRequest, key string) string {
	if e.deps.Personas != nil {
		if text := e.deps.Personas.Message(e.agentID(req), key); strings.TrimSpace(text) != "" {
			return text
		}
	}
	return agent.PersonaMessageDefaults()[key]
}

func (e *Engine) repliedToRequester(events []turn.Event) bool {
	if e.deps.RepliesToRequester == nil {
		return false
	}
	for i := range events {
		for _, response := range functionResponses(&events[i]) {
			if e.deps.RepliesToRequester(response.Name) && !turn.IsToolError(response.Response) {
				return true
			}
		}
	}
	return false
}

func (e *Engine) journalFinalMessage(ctx context.Context, scope *durable.TurnScope, done *endedTurn, end turnEnd) (finalMessage, error) {
	if done == nil || done.req == nil {
		return finalMessage{}, invalidArgument("final message requires the ended turn")
	}
	raw, err := scope.Invocation().RunAction(ctx, finalMessageAction, func(actionCtx context.Context) ([]byte, error) {
		return json.Marshal(e.planFinalMessage(actionCtx, done.req, done.events, end))
	})
	if err != nil {
		return finalMessage{}, codedError(turn.ErrorCodeStorageUnavailable, "failed to journal the final message", err)
	}
	var final finalMessage
	if err := json.Unmarshal(raw, &final); err != nil || !final.valid() {
		return finalMessage{}, codedError(turn.ErrorCodeStorageUnavailable, "failed to decode the final message", err)
	}
	return final, nil
}
