package clarify

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

const defaultClarificationTimeout = 15 * time.Minute

type ScopeBinding struct {
	Channel     string
	AccountName string
	OwnerActor  string
	ScopeA      string
	ScopeB      string
}

type ScopeResolver func(origin turn.Origin, replyContext json.RawMessage) (ScopeBinding, bool)

type AdapterDeps struct {
	Store         durable.ClarificationStore
	Opener        durable.ClarificationOpener
	Closer        durable.ClarificationCloser
	Bridge        durable.ClarificationBridge
	Secrets       secret.Source
	Timeout       func(agentID string) time.Duration
	Clock         durable.Clock
	ScopeResolver ScopeResolver
}

type Adapter struct {
	store         durable.ClarificationStore
	opener        durable.ClarificationOpener
	closer        durable.ClarificationCloser
	bridge        durable.ClarificationBridge
	secrets       secret.Source
	timeout       func(agentID string) time.Duration
	clock         durable.Clock
	scopeResolver ScopeResolver
}

func NewAdapter(deps *AdapterDeps) *Adapter {
	var d AdapterDeps
	if deps != nil {
		d = *deps
	}
	clock := d.Clock
	if clock == nil {
		clock = durable.RealClock()
	}
	return &Adapter{
		store:         d.Store,
		opener:        d.Opener,
		closer:        d.Closer,
		bridge:        d.Bridge,
		secrets:       d.Secrets,
		timeout:       d.Timeout,
		clock:         clock,
		scopeResolver: d.ScopeResolver,
	}
}

type toolResultPayload struct {
	Status   string                        `json:"status"`
	Answers  []durable.ClarificationAnswer `json:"answers"`
	FreeText string                        `json:"free_text"`
}

func (a *Adapter) Execute(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	questions, err := a.validateAndGate(ctx, req)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	if a.bridge == nil {
		return toolbroker.ToolResult{}, fault.Wrap(
			toolbroker.ResultCapabilityUnavailable,
			"interactive clarification bridge is unavailable",
			fault.New(ErrorCodeUnavailable, "interactive clarification bridge is unavailable"),
		)
	}
	res, err := a.bridge.Ask(ctx, durable.ClarificationPrompt{
		Questions: questions,
		Timeout:   a.timeoutFor(req.AgentID),
	})
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return encodeResolutionResult(&res)
}

func (a *Adapter) OpenWait(ctx context.Context, req *toolbroker.DurableWaitOpenRequest) (toolbroker.DurableWaitOpenResult, error) {
	questions, err := a.validateAndGate(ctx, req.Request)
	if err != nil {
		return toolbroker.DurableWaitOpenResult{}, err
	}
	if a.store == nil {
		return toolbroker.DurableWaitOpenResult{}, fault.Wrap(
			toolbroker.ResultCapabilityUnavailable,
			"durable clarification store is unavailable",
			fault.New(ErrorCodeUnavailable, "durable clarification store is unavailable"),
		)
	}

	clarificationID := req.RunKey + ":" + req.SignalName
	existing, found, err := a.store.GetByClarificationID(ctx, clarificationID)
	if err != nil {
		return toolbroker.DurableWaitOpenResult{}, err
	}
	if found {
		if existing.State != durable.ClarificationStateOpening {
			return toolbroker.DurableWaitOpenResult{
				TokenID:    existing.TokenID,
				SignalName: existing.SignalName,
				OpenedAt:   existing.CreatedAt,
				ExpiresAt:  existing.ExpiresAt,
			}, nil
		}
		if err := a.deliverAndMarkPending(ctx, existing); err != nil {
			return toolbroker.DurableWaitOpenResult{}, err
		}
		return toolbroker.DurableWaitOpenResult{
			TokenID:    existing.TokenID,
			SignalName: existing.SignalName,
			OpenedAt:   existing.CreatedAt,
			ExpiresAt:  existing.ExpiresAt,
		}, nil
	}

	binding, ok := a.resolveScope(req.Request)
	if !ok {
		return toolbroker.DurableWaitOpenResult{}, fault.Wrap(
			toolbroker.ResultCapabilityUnavailable,
			"interactive clarification channel is unreachable for this session",
			fault.New(ErrorCodeUnavailable, "interactive clarification channel is unreachable"),
		)
	}
	if binding.Channel != durable.ClarificationChannelHTTP && binding.Channel != durable.ClarificationChannelApp && a.opener == nil {
		return toolbroker.DurableWaitOpenResult{}, fault.Wrap(
			toolbroker.ResultCapabilityUnavailable,
			"interactive clarification channel opener is unavailable",
			fault.New(ErrorCodeUnavailable, "interactive clarification channel opener is unavailable"),
		)
	}

	questionsJSON, err := json.Marshal(questions)
	if err != nil {
		return toolbroker.DurableWaitOpenResult{}, err
	}
	now := req.OpenedAt.UTC()
	if now.IsZero() {
		now = a.clock.Now().UTC()
	}
	expiresAt := now.Add(a.timeoutFor(req.Request.AgentID))
	if !req.ExplicitEnd.IsZero() && req.ExplicitEnd.Before(expiresAt) {
		expiresAt = req.ExplicitEnd.UTC()
	}
	tokenID, err := mintClarificationToken()
	if err != nil {
		return toolbroker.DurableWaitOpenResult{}, err
	}

	rec := &durable.PendingClarification{
		TokenID:          tokenID,
		ClarificationID:  clarificationID,
		RunKey:           req.RunKey,
		SignalName:       req.SignalName,
		SessionID:        req.Request.SessionID,
		TurnID:           req.Request.TurnID,
		PersonaID:        req.Request.AgentID,
		Channel:          binding.Channel,
		AccountName:      binding.AccountName,
		OwnerActor:       binding.OwnerActor,
		ScopeA:           binding.ScopeA,
		ScopeB:           binding.ScopeB,
		QuestionsJSON:    string(questionsJSON),
		DraftAnswersJSON: "{}",
		State:            durable.ClarificationStateOpening,
		CreatedAt:        now,
		ExpiresAt:        expiresAt,
	}
	if binding.Channel == durable.ClarificationChannelHTTP || (binding.Channel == durable.ClarificationChannelApp && a.opener == nil) {
		rec.State = durable.ClarificationStatePending
		rec.DeliveryClosed = true
	}

	if err := a.store.Create(ctx, rec); err != nil {
		if fault.HasCode(err, durablesqlite.ErrorCodeClarificationAlreadyPending) {
			return toolbroker.DurableWaitOpenResult{
				Refused: true,
				Failure: &toolbroker.DurableWaitFailure{
					Class:     toolbroker.ResultPolicyDenied,
					ErrorCode: ErrorCodeAlreadyPending,
					Detail:    "another clarification is already active for this session",
				},
			}, nil
		}
		return toolbroker.DurableWaitOpenResult{}, err
	}

	if binding.Channel != durable.ClarificationChannelHTTP && (binding.Channel != durable.ClarificationChannelApp || a.opener != nil) {
		if err := a.deliverAndMarkPending(ctx, rec); err != nil {
			return toolbroker.DurableWaitOpenResult{}, err
		}
	}

	return toolbroker.DurableWaitOpenResult{
		TokenID:    rec.TokenID,
		SignalName: rec.SignalName,
		OpenedAt:   rec.CreatedAt,
		ExpiresAt:  rec.ExpiresAt,
	}, nil
}

func (a *Adapter) FinishWait(
	ctx context.Context,
	open *toolbroker.DurableWaitOpenResult,
	payload []byte,
	timedOut bool,
	endedAt time.Time,
) (toolbroker.ToolResult, error) {
	if timedOut {
		if a.store != nil {
			_, updated, _ := a.store.TransitionTerminal(context.WithoutCancel(ctx), open.TokenID, durable.ClarificationStateExpired, "", endedAt)
			a.closeBestEffort(context.WithoutCancel(ctx), updated)
		}
		return encodeResolutionResult(&durable.ClarificationResolution{
			Status:  durable.ClarificationStateExpired,
			Answers: []durable.ClarificationAnswer{},
		})
	}
	res, ok := durable.DecodeClarificationResolution(payload)
	if !ok {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "clarification resolution payload is unreadable")
	}
	return encodeResolutionResult(&res)
}

func (a *Adapter) CancelWait(ctx context.Context, tokenID string, now time.Time) error {
	if a.store == nil || tokenID == "" {
		return nil
	}
	_, updated, err := a.store.TransitionTerminal(ctx, tokenID, durable.ClarificationStateCancelled, "", now)
	if err != nil {
		return err
	}
	a.closeBestEffort(ctx, updated)
	return nil
}

func (a *Adapter) deliverAndMarkPending(ctx context.Context, rec *durable.PendingClarification) error {
	if a.opener == nil {
		return fault.Wrap(
			toolbroker.ResultCapabilityUnavailable,
			"interactive clarification channel opener is unavailable",
			fault.New(ErrorCodeUnavailable, "interactive clarification channel opener is unavailable"),
		)
	}
	deliveryChannel, deliveryMessageID, err := a.opener.OpenPrompt(ctx, rec)
	if err != nil {
		_ = a.store.DeleteOpening(context.WithoutCancel(ctx), rec.TokenID)
		return err
	}
	return a.store.MarkPending(ctx, rec.TokenID, deliveryChannel, deliveryMessageID)
}

func (a *Adapter) closeBestEffort(ctx context.Context, rec *durable.PendingClarification) {
	if a.closer == nil || rec == nil || rec.DeliveryMessageID == "" || rec.DeliveryClosed {
		return
	}
	closeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := a.closer.ClosePrompt(closeCtx, rec); err == nil && a.store != nil {
		_ = a.store.MarkDeliveryClosed(closeCtx, rec.TokenID)
	}
}

func (a *Adapter) validateAndGate(ctx context.Context, req *toolbroker.ToolRequest) ([]durable.ClarificationQuestion, error) {
	if req == nil {
		return nil, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil")
	}
	if req.PrincipalClass != principal.ClassOwner {
		return nil, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "ask_question is only available to owner principals")
	}
	if req.Unattended || !IsInteractiveOrigin(req.Origin) {
		return nil, fault.Wrap(
			toolbroker.ResultCapabilityUnavailable,
			"ask_question is unavailable on unattended or non-interactive turns",
			fault.New(ErrorCodeUnavailableUnattended, "ask_question requires an interactive owner surface"),
		)
	}
	normalized, err := validateArguments(req.Arguments)
	if err != nil {
		return nil, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", err.Error())
	}
	var args askQuestionArgs
	if err := json.Unmarshal(normalized, &args); err != nil || len(args.Questions) == 0 {
		return nil, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid ask_question arguments")
	}
	if err := a.screenQuestions(ctx, args.Questions); err != nil {
		return nil, err
	}
	return args.Questions, nil
}

func (a *Adapter) screenQuestions(ctx context.Context, questions []durable.ClarificationQuestion) error {
	var vaultScreen secret.Screen
	if a.secrets != nil {
		screen, err := a.secrets.Snapshot(ctx)
		if err != nil {
			return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "clarification secret screening failed closed")
		}
		vaultScreen = screen
	}
	for _, q := range questions {
		if _, matched := secret.MatchSensitive(q.Prompt, vaultScreen); matched {
			return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "clarification prompt contains sensitive content and failed closed")
		}
		for _, opt := range q.Options {
			if _, matched := secret.MatchSensitive(opt.Label, vaultScreen); matched {
				return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "clarification option label contains sensitive content and failed closed")
			}
			if opt.Description != "" {
				if _, matched := secret.MatchSensitive(opt.Description, vaultScreen); matched {
					return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "clarification option description contains sensitive content and failed closed")
				}
			}
		}
	}
	return nil
}

func (a *Adapter) timeoutFor(agentID string) time.Duration {
	if a.timeout != nil {
		if d := a.timeout(agentID); d > 0 {
			return d
		}
	}
	return defaultClarificationTimeout
}

func (a *Adapter) resolveScope(req *toolbroker.ToolRequest) (ScopeBinding, bool) {
	if a.scopeResolver != nil {
		return a.scopeResolver(req.Origin, req.ReplyContext)
	}
	if req.Origin == turn.OriginHTTP {
		return ScopeBinding{Channel: durable.ClarificationChannelHTTP}, true
	}
	if req.Origin == turn.OriginApp || req.Origin.OnChannel(string(turn.OriginApp)) {
		return ScopeBinding{Channel: durable.ClarificationChannelApp}, true
	}
	origin := string(req.Origin)
	if strings.HasPrefix(origin, "telegram:") {
		return ScopeBinding{Channel: durable.ClarificationChannelTelegram, AccountName: strings.TrimPrefix(origin, "telegram:")}, true
	}
	if strings.HasPrefix(origin, "discord:") {
		return ScopeBinding{Channel: durable.ClarificationChannelDiscord, AccountName: strings.TrimPrefix(origin, "discord:")}, true
	}
	return ScopeBinding{}, false
}

func IsInteractiveOrigin(origin turn.Origin) bool {
	if origin == turn.OriginTerminal || origin == turn.OriginHTTP || origin == turn.OriginApp || origin.OnChannel(string(turn.OriginApp)) {
		return true
	}
	raw := string(origin)
	return strings.HasPrefix(raw, "telegram:") || strings.HasPrefix(raw, "discord:")
}

func encodeResolutionResult(res *durable.ClarificationResolution) (toolbroker.ToolResult, error) {
	answers := res.Answers
	if answers == nil {
		answers = []durable.ClarificationAnswer{}
	}
	encoded, err := json.Marshal(toolResultPayload{
		Status:   res.Status,
		Answers:  answers,
		FreeText: res.FreeText,
	})
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return toolbroker.ToolResult{
		Class:     toolbroker.ResultOK,
		Output:    encoded,
		Untrusted: false,
	}, nil
}

func mintClarificationToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", errors.New("mint clarification token: " + err.Error())
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])), nil
}
