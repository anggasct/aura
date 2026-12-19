package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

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
		Channel: principal.ChannelTelegram,
		Style:   command.StyleMessenger,
		Names:   command.MessengerNames(),
	}
}

func (a *Adapter) commandInvocation(text string) (command.Invocation, bool) {
	if self, known := a.selfIdentity(); known {
		text = stripCommandSuffix(text, self.Username)
	}
	text = restoreCommandName(text)
	inv, ok := command.Parse(text)
	if !ok {
		return command.Invocation{}, false
	}
	if inv.Name == command.NameForgetMe {
		return inv, a.access.Erasure != nil
	}
	if a.commands == nil || !a.commands.Registry().Recognized(principal.ChannelTelegram, inv.Name) {
		return command.Invocation{}, false
	}
	return inv, true
}

func stripCommandSuffix(text, username string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 || username == "" || !strings.HasPrefix(fields[0], "/") {
		return text
	}
	head, target, found := strings.Cut(fields[0], "@")
	if !found || !strings.EqualFold(target, username) {
		return text
	}
	start := strings.Index(text, fields[0])
	return text[:start] + head + text[start+len(fields[0]):]
}

func commandIdempotencyKey(source string, msg *message) (string, bool) {
	if source == "" || msg == nil || msg.Chat.ID == 0 || msg.MessageID <= 0 {
		return "", false
	}
	return source + ":message:" + strconv.FormatInt(msg.Chat.ID, 10) + ":" + strconv.FormatInt(msg.MessageID, 10), true
}

func (a *Adapter) runCommand(ctx context.Context, msg *message, inv *command.Invocation, envelope *runtimeingress.IngressEnvelope) (bool, error) {
	idempotencyKey, ok := commandIdempotencyKey(envelope.Source, msg)
	if !ok {
		a.logger.WarnContext(ctx, "chat command rejected", "component", "command", "account", a.account.Name, "code", string(ErrorCodeProtocolInvalid))
		return true, nil
	}
	if inv.Name == command.NameForgetMe {
		a.forgetMe(ctx, msg.destination(), inv, envelope)
		return true, nil
	}
	conversation := envelope.ConversationID
	active, err := a.activeSession(ctx, conversation)
	if err != nil {
		return false, fault.Wrap(ErrorCodeIntakeFailed, "conversation session is not resolvable", err)
	}
	caller := &command.Caller{
		Channel:         principal.ChannelTelegram,
		PrincipalID:     envelope.PrincipalID,
		Class:           principal.ParseClass(envelope.PrincipalClass),
		ConversationKey: conversation,
		SessionID:       active,
		AgentID:         envelope.AgentID,
		Direct:          msg.Chat.Type == chatTypePrivate,
	}
	if err := a.sessions.EnsureSession(ctx, active, envelope.PrincipalID, envelope.AgentID); err != nil {
		return false, fault.Wrap(ErrorCodeIntakeFailed, "session is not ensurable", err)
	}
	if chatcommand.IsLongRunning(a.commands, caller, inv) {
		msgCopy := *msg
		if msg.From != nil {
			fromCopy := *msg.From
			msgCopy.From = &fromCopy
		}
		invCopy := *inv
		callerCopy := *caller
		if !a.spawnLongRunningCommand(ctx, func(runCtx context.Context) {
			a.runLongRunningCommand(runCtx, &msgCopy, &invCopy, &callerCopy, active, idempotencyKey)
		}) {
			return false, fault.New(ErrorCodeIntakeFailed, "telegram adapter is shutting down")
		}
		return true, nil
	}
	outcome, err := chatcommand.Execute(ctx, &chatcommand.Run{
		Effects:        a.effects,
		Dispatcher:     a.commands,
		Logger:         a.logger,
		Caller:         caller,
		Invocation:     inv,
		IdempotencyKey: idempotencyKey,
		EffectSession:  active,
	})
	if err != nil {
		if code, ok := fault.CodeOf[chatcommand.ErrorCode](err); ok {
			a.logger.WarnContext(ctx, "chat command rejected", "component", "command", "account", a.account.Name, "code", string(code))
			return true, nil
		}
		return false, fault.Wrap(ErrorCodeIntakeFailed, "command could not run", err)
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
	if err := a.replyCommand(ctx, msg, outcome.IntentID, active, outcome.Receipt.Lines); err != nil {
		a.logger.WarnContext(ctx, "command reply failed", "component", "command", "account", a.account.Name, "session_id", active, "error", err)
	}
	return true, nil
}

func (a *Adapter) runLongRunningCommand(ctx context.Context, msg *message, inv *command.Invocation, caller *command.Caller, sessionID, idempotencyKey string) {
	releaseKey, err := a.acquireCommandKey(ctx, idempotencyKey)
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

	progress := &telegramCommandProgress{
		adapter:         a,
		chatID:          msg.Chat.ID,
		threadID:        msg.topicID(),
		sessionID:       sessionID,
		idempotencyKey:  idempotencyKey,
		minEditInterval: a.editInterval(),
	}
	outcome, err := chatcommand.Execute(ctx, &chatcommand.Run{
		Effects:        a.effects,
		Dispatcher:     a.commands,
		Logger:         a.logger,
		Caller:         caller,
		Invocation:     inv,
		IdempotencyKey: idempotencyKey,
		EffectSession:  sessionID,
		OnProgress:     func(text string) { progress.report(ctx, text) },
	})
	if err != nil {
		if code, ok := fault.CodeOf[chatcommand.ErrorCode](err); ok {
			a.logger.WarnContext(ctx, "chat command rejected", "component", "command", "account", a.account.Name, "code", string(code))
		} else {
			a.logger.WarnContext(ctx, "long-running chat command failed", "component", "command", "account", a.account.Name, "session_id", sessionID, "error", err)
		}
		progress.cleanup(ctx)
		return
	}
	if outcome.Receipt != nil && len(outcome.Receipt.Lines) > 0 {
		if err := a.replyCommand(ctx, msg, outcome.IntentID, sessionID, outcome.Receipt.Lines); err != nil {
			a.logger.WarnContext(ctx, "command reply failed", "component", "command", "account", a.account.Name, "session_id", sessionID, "error", err)
		}
	}
	progress.cleanup(ctx)
}

type telegramCommandProgress struct {
	adapter         *Adapter
	chatID          int64
	threadID        int64
	sessionID       string
	idempotencyKey  string
	minEditInterval time.Duration

	mu        sync.Mutex
	statusID  int64
	lastText  string
	lastEdit  time.Time
	editCount int
}

func (p *telegramCommandProgress) report(ctx context.Context, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil || text == p.lastText {
		return
	}
	if p.statusID == 0 {
		reqBody, err := json.Marshal(SendOperation{
			ChatID:   p.chatID,
			ThreadID: p.threadID,
			Text:     text,
			Status:   true,
		})
		if err != nil {
			return
		}
		intent, err := p.adapter.effects.Execute(ctx, &effect.PrepareRequest{
			SessionID:      p.sessionID,
			IdempotencyKey: statusKey(p.idempotencyKey, p.chatID, "p0", text),
			Provider:       ProviderName,
			Operation:      OpSendMessage,
			Classification: effect.ClassificationEffectful,
			Request:        reqBody,
			EventKind:      effect.EventKindChannelRequested,
		}, p.adapter)
		if err != nil {
			return
		}
		if id, rerr := receiptMessageID(intent); rerr == nil && id > 0 {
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
	reqBody, err := json.Marshal(editOperation{
		ChatID:    p.chatID,
		MessageID: p.statusID,
		Text:      text,
	})
	if err != nil {
		return
	}
	intent, err := p.adapter.effects.Execute(ctx, &effect.PrepareRequest{
		SessionID:      p.sessionID,
		IdempotencyKey: statusKey(p.idempotencyKey, p.chatID, "pe"+strconv.Itoa(p.editCount), text),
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

func (p *telegramCommandProgress) cleanup(ctx context.Context) {
	p.mu.Lock()
	statusID := p.statusID
	p.statusID = 0
	p.mu.Unlock()
	if statusID == 0 {
		return
	}
	reqBody, err := json.Marshal(deleteOperation{ChatID: p.chatID, MessageID: statusID})
	if err != nil {
		return
	}
	delCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.adapter.deleteTimeoutOrDefault())
	defer cancel()
	_, _ = p.adapter.effects.Execute(delCtx, &effect.PrepareRequest{
		SessionID:      p.sessionID,
		IdempotencyKey: p.idempotencyKey + ":pd:" + strconv.FormatInt(statusID, 10),
		Provider:       ProviderName,
		Operation:      opDeleteMessage,
		Classification: effect.ClassificationEffectful,
		Request:        reqBody,
		EventKind:      effect.EventKindChannelRequested,
	}, p.adapter)
}

func (a *Adapter) replyCommand(ctx context.Context, msg *message, intentID, sessionID string, lines []string) error {
	var fromID int64
	if msg.From != nil {
		fromID = msg.From.ID
	}
	reference, err := json.Marshal(replyReference{ChatID: msg.Chat.ID, MessageID: msg.MessageID, ChatType: msg.Chat.Type, ThreadID: msg.topicID(), FromID: fromID})
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "reply reference is not serializable")
	}
	_, err = a.deliver(ctx, &runtimechannelhost.DeliveryRequest{
		Channel:        a.source(),
		ConversationID: sessionID,
		EffectID:       intentID,
		ReplyContext:   reference,
		Parts:          []runtimechannelhost.OutputPart{{Text: strings.Join(lines, "\n")}},
	}, false)
	if err != nil {
		return fmt.Errorf("command reply: %w", err)
	}
	return nil
}
