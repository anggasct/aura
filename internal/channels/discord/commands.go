package discord

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/anggasct/aura/internal/channels/kit/chatcommand"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func CommandBinding() command.Binding {
	return command.Binding{
		Channel: principal.ChannelDiscord,
		Style:   command.StyleMessenger,
		Names:   command.MessengerNames(),
	}
}

type commandScope struct {
	conversationKey string
	sessionID       string
	effectSession   string
}

func (a *Adapter) commandInvocation(msg *messagePayload) (command.Invocation, bool) {
	if msg == nil || (msg.MessageReference != nil && msg.MessageReference.Type == referenceTypeForward) {
		return command.Invocation{}, false
	}
	inv, ok := command.Parse(stripLeadingMentions(msg.Content, a.selfID))
	if !ok {
		return command.Invocation{}, false
	}
	if inv.Name == command.NameForgetMe {
		return inv, a.access.Erasure != nil
	}
	if a.commands == nil || !a.commands.Registry().Recognized(principal.ChannelDiscord, inv.Name) {
		return command.Invocation{}, false
	}
	return inv, true
}

func stripLeadingMentions(text, selfID string) string {
	rest := strings.TrimLeftFunc(text, unicode.IsSpace)
	if selfID == "" {
		return rest
	}
	mentions := []string{"<@" + selfID + ">", "<@!" + selfID + ">"}
	for {
		stripped := false
		for _, mention := range mentions {
			if strings.HasPrefix(rest, mention) {
				rest = strings.TrimLeftFunc(rest[len(mention):], unicode.IsSpace)
				stripped = true
			}
		}
		if !stripped {
			return rest
		}
	}
}

func (a *Adapter) conversationScope(ctx context.Context, envelope *runtimeingress.IngressEnvelope, msg *messagePayload) (commandScope, error) {
	key := a.sessionKey(envelope.AgentID, envelope.ConversationID)
	scope := commandScope{conversationKey: key, effectSession: key}
	if msg.GuildID != "" && !strings.HasPrefix(envelope.ConversationID, "thread:") {
		return scope, nil
	}
	active, err := a.activeSession(ctx, key)
	if err != nil {
		return commandScope{}, err
	}
	scope.sessionID, scope.effectSession = active, active
	return scope, nil
}

func (a *Adapter) runCommand(ctx context.Context, msg *messagePayload, inv *command.Invocation, envelope *runtimeingress.IngressEnvelope) (bool, error) {
	if inv.Name == command.NameForgetMe {
		a.forgetMe(ctx, msg, inv, envelope)
		return true, nil
	}
	scope, err := a.conversationScope(ctx, envelope, msg)
	if err != nil {
		return false, err
	}
	caller := &command.Caller{
		Channel:         principal.ChannelDiscord,
		PrincipalID:     envelope.PrincipalID,
		Class:           principal.ParseClass(envelope.PrincipalClass),
		ConversationKey: scope.conversationKey,
		SessionID:       scope.sessionID,
		AgentID:         envelope.AgentID,
		Direct:          msg.GuildID == "",
	}
	if err := a.sessions.EnsureSession(ctx, scope.effectSession, envelope.PrincipalID, envelope.AgentID); err != nil {
		return false, fmt.Errorf("ensure session: %w", err)
	}
	cmdKey := envelope.Source + ":" + envelope.ExternalID
	if chatcommand.IsLongRunning(a.commands, caller, inv) {
		invCopy := *inv
		callerCopy := *caller
		replyCtx := slices.Clone(envelope.ReplyContext)
		channelID := msg.ChannelID
		effectSession := scope.effectSession
		if !a.spawnLongRunningCommand(ctx, func(runCtx context.Context) {
			a.runLongRunningCommand(runCtx, channelID, replyCtx, &invCopy, &callerCopy, effectSession, cmdKey)
		}) {
			return false, fault.New(ErrorCodeConnectionFailed, "discord adapter is shutting down")
		}
		return true, nil
	}
	outcome, err := chatcommand.Execute(ctx, &chatcommand.Run{
		Effects:        a.effects,
		Dispatcher:     a.commands,
		Logger:         a.logger,
		Caller:         caller,
		Invocation:     inv,
		IdempotencyKey: cmdKey,
		EffectSession:  scope.effectSession,
	})
	if err != nil {
		return false, err
	}
	if outcome.Receipt == nil {
		return true, nil
	}
	if outcome.Receipt.Turn || outcome.Receipt.Skill != nil || outcome.Receipt.TierHint != "" || outcome.Receipt.EffortHint != "" {
		envelope.Skill = outcome.Receipt.Skill
		envelope.TierHint = outcome.Receipt.TierHint
		envelope.EffortHint = outcome.Receipt.EffortHint
		return false, nil
	}
	if err := a.replyCommand(ctx, envelope.ReplyContext, outcome.IntentID, scope.effectSession, outcome.Receipt.Lines); err != nil {
		a.logger.WarnContext(ctx, "command reply failed", "component", "command", "session_id", scope.effectSession, "error", err)
	}
	return true, nil
}

func (a *Adapter) runLongRunningCommand(ctx context.Context, channelID string, replyContext []byte, inv *command.Invocation, caller *command.Caller, effectSession, cmdKey string) {
	releaseKey, err := a.acquireCommandKey(ctx, cmdKey)
	if err != nil {
		return
	}
	defer releaseKey()

	select {
	case a.cmdSem <- struct{}{}:
		defer func() { <-a.cmdSem }()
	case <-ctx.Done():
		return
	}

	progress := &discordCommandProgress{
		adapter:         a,
		channelID:       channelID,
		sessionID:       effectSession,
		cmdKey:          cmdKey,
		minEditInterval: time.Duration(a.cfg.MinEditInterval),
	}
	outcome, err := chatcommand.Execute(ctx, &chatcommand.Run{
		Effects:        a.effects,
		Dispatcher:     a.commands,
		Logger:         a.logger,
		Caller:         caller,
		Invocation:     inv,
		IdempotencyKey: cmdKey,
		EffectSession:  effectSession,
		OnProgress:     func(text string) { progress.report(ctx, text) },
	})
	if err != nil {
		a.logger.WarnContext(ctx, "long-running chat command failed", "component", "command", "session_id", effectSession, "error", err)
		progress.cleanup(ctx)
		return
	}
	if outcome.Receipt != nil && len(outcome.Receipt.Lines) > 0 {
		if err := a.replyCommand(ctx, replyContext, outcome.IntentID, effectSession, outcome.Receipt.Lines); err != nil {
			a.logger.WarnContext(ctx, "command reply failed", "component", "command", "session_id", effectSession, "error", err)
		}
	}
	progress.cleanup(ctx)
}

type discordCommandProgress struct {
	adapter         *Adapter
	channelID       string
	sessionID       string
	cmdKey          string
	minEditInterval time.Duration

	mu        sync.Mutex
	statusID  string
	lastText  string
	lastEdit  time.Time
	editCount int
}

func (p *discordCommandProgress) report(ctx context.Context, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil || text == p.lastText {
		return
	}
	if p.statusID == "" {
		reqBody, err := marshalOperation(SendOperation{
			ChannelID: p.channelID,
			Text:      text,
		})
		if err != nil {
			return
		}
		intent, err := p.adapter.effects.Execute(ctx, &effect.PrepareRequest{
			SessionID:      p.sessionID,
			IdempotencyKey: idempotencyKey(p.cmdKey, p.channelID, "p0", text),
			Provider:       ProviderName,
			Operation:      OpSendMessage,
			Classification: effect.ClassificationEffectful,
			Request:        reqBody,
			EventKind:      effect.EventKindChannelRequested,
		}, p.adapter)
		if err != nil {
			return
		}
		if id, rerr := receiptMessageID(intent); rerr == nil && id != "" {
			p.statusID = id
			p.lastText = text
			p.lastEdit = time.Now()
		}
		return
	}
	if p.minEditInterval > 0 && time.Since(p.lastEdit) < p.minEditInterval {
		return
	}
	p.editCount++
	reqBody, err := marshalOperation(editOperation{
		ChannelID: p.channelID,
		MessageID: p.statusID,
		Text:      text,
	})
	if err != nil {
		return
	}
	intent, err := p.adapter.effects.Execute(ctx, &effect.PrepareRequest{
		SessionID:      p.sessionID,
		IdempotencyKey: idempotencyKey(p.cmdKey, p.channelID, "pe"+strconv.Itoa(p.editCount), text),
		Provider:       ProviderName,
		Operation:      opEditMessage,
		Classification: effect.ClassificationEffectful,
		Request:        reqBody,
		EventKind:      effect.EventKindChannelRequested,
	}, p.adapter)
	if err == nil && intent != nil && intent.State == effect.StateSucceeded {
		if _, rerr := receiptMessageID(intent); rerr == nil {
			p.lastText = text
			p.lastEdit = time.Now()
		}
	}
}

func (p *discordCommandProgress) cleanup(ctx context.Context) {
	p.mu.Lock()
	statusID := p.statusID
	p.statusID = ""
	p.mu.Unlock()
	if statusID == "" {
		return
	}
	reqBody, err := marshalOperation(deleteOperation{ChannelID: p.channelID, MessageID: statusID})
	if err != nil {
		return
	}
	delCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.adapter.deleteTimeoutOrDefault())
	defer cancel()
	_, _ = p.adapter.effects.Execute(delCtx, &effect.PrepareRequest{
		SessionID:      p.sessionID,
		IdempotencyKey: p.cmdKey + ":pd:" + statusID,
		Provider:       ProviderName,
		Operation:      opDeleteMessage,
		Classification: effect.ClassificationEffectful,
		Request:        reqBody,
		EventKind:      effect.EventKindChannelRequested,
	}, p.adapter)
}

func (a *Adapter) replyCommand(ctx context.Context, replyContext []byte, intentID, sessionID string, lines []string) error {
	text := strings.Join(lines, "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}
	_, err := a.deliver(ctx, &runtimechannelhost.DeliveryRequest{
		Channel:        a.source(),
		ConversationID: sessionID,
		EffectID:       intentID,
		ReplyContext:   replyContext,
		Parts:          []runtimechannelhost.OutputPart{{Text: text}},
	}, false)
	return err
}
