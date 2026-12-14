package discord

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

const (
	ProviderName = "discord"

	coalescePollInterval = 50 * time.Millisecond
	maxTrackedDeliveries = 4096
)

type editGate struct {
	mu       sync.Mutex
	entries  map[string]*gateEntry
	interval time.Duration
}

type gateEntry struct {
	lastEdit time.Time
	sequence uint64
	latest   uint64
	receipt  runtimechannelhost.ProviderReceipt
}

func newEditGate(interval time.Duration) *editGate {
	return &editGate{entries: map[string]*gateEntry{}, interval: interval}
}

func (g *editGate) claim(key string) uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.entries) >= maxTrackedDeliveries {
		for drop := range g.entries {
			delete(g.entries, drop)
			break
		}
	}
	entry := g.entries[key]
	if entry == nil {
		entry = &gateEntry{}
		g.entries[key] = entry
	}
	entry.sequence++
	entry.latest = entry.sequence
	return entry.sequence
}

func (g *editGate) awaitTurn(ctx context.Context, key string, claimed uint64) (runtimechannelhost.ProviderReceipt, bool, error) {
	for {
		g.mu.Lock()
		entry := g.entries[key]
		if entry == nil || entry.latest != claimed {
			receipt := runtimechannelhost.ProviderReceipt{}
			if entry != nil {
				receipt = entry.receipt
			}
			g.mu.Unlock()
			return receipt, true, nil
		}
		wait := g.interval - time.Since(entry.lastEdit)
		if wait <= 0 {
			entry.lastEdit = time.Now()
			g.mu.Unlock()
			return runtimechannelhost.ProviderReceipt{}, false, nil
		}
		g.mu.Unlock()
		if wait > coalescePollInterval {
			wait = coalescePollInterval
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return runtimechannelhost.ProviderReceipt{}, false, ctx.Err()
		case <-timer.C:
		}
	}
}

func (g *editGate) record(key string, receipt runtimechannelhost.ProviderReceipt) {
	g.mu.Lock()
	defer g.mu.Unlock()
	entry := g.entries[key]
	if entry == nil {
		entry = &gateEntry{}
		g.entries[key] = entry
	}
	entry.lastEdit = time.Now()
	entry.receipt = receipt
}

type deliveryCall struct {
	req      *runtimechannelhost.DeliveryRequest
	previews bool
}

func (a *Adapter) Deliver(ctx context.Context, req *runtimechannelhost.DeliveryRequest) (runtimechannelhost.ProviderReceipt, error) {
	if req == nil {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeInvalidArgument, "delivery request must not be nil")
	}
	return a.deliver(ctx, req, !req.Tainted)
}

func (a *Adapter) deliver(ctx context.Context, req *runtimechannelhost.DeliveryRequest, previews bool) (runtimechannelhost.ProviderReceipt, error) {
	if req == nil {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeInvalidArgument, "delivery request must not be nil")
	}
	if a.effects == nil {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeDeliveryUnavailable, "effect runner is not configured")
	}
	if req.Channel == "" || req.ConversationID == "" {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeInvalidArgument, "delivery request is missing channel or conversation")
	}
	select {
	case a.deliverSem <- struct{}{}:
	case <-ctx.Done():
		return runtimechannelhost.ProviderReceipt{}, ctx.Err()
	}
	defer func() { <-a.deliverSem }()
	var texts []string
	var audio *runtimechannelhost.AudioAttachment
	for _, part := range req.Parts {
		if strings.TrimSpace(part.Text) != "" {
			texts = append(texts, part.Text)
		}
		if audio == nil && part.Audio != nil {
			audio = part.Audio
		}
	}
	if len(texts) == 0 && audio == nil {
		return runtimechannelhost.ProviderReceipt{}, fault.New(ErrorCodeInvalidArgument, "delivery request carries no text")
	}
	joined := strings.Join(texts, "\n")
	if joined == "" && audio != nil {
		joined = audio.FallbackText
	}
	text := neutralizeMentions(joined)
	var chunks []string
	if strings.TrimSpace(text) != "" {
		chunks = splitMessage(text)
	}
	dest, err := parseDeliveryContext(req.ReplyContext, req.Channel)
	if err != nil {
		return runtimechannelhost.ProviderReceipt{}, err
	}
	key := req.Channel + "|" + req.EffectID
	tracked := req.EffectID != ""
	if tracked {
		a.stopPresence(req.EffectID)
		a.clearPresenceStop(ctx, req.EffectID)
	}
	if dest.liveVoiceGuildID != "" && a.liveVoice != nil && strings.TrimSpace(joined) != "" {
		if liveSess, ok := a.liveVoice.Session(dest.liveVoiceGuildID); ok {
			if speakErr := liveSess.SpeakText(ctx, joined); speakErr != nil {
				a.logger.WarnContext(ctx, "live voice reply playback failed", "component", "discord", "error", speakErr)
			}
		}
	}
	call := deliveryCall{req: req, previews: previews}
	if audio != nil {
		if tracked {
			a.deleteStatus(ctx, req)
		}
		receipt, okAudio, audioErr := a.deliverAudio(ctx, call, key, tracked, &dest, req.ReplyContext, audio, chunks)
		if audioErr != nil {
			return runtimechannelhost.ProviderReceipt{}, audioErr
		}
		if okAudio {
			return receipt, nil
		}
	}
	posted, ok := a.postedMessages(key)
	if tracked && ok {
		return a.deliverEdit(ctx, call, key, dest.target, posted, chunks)
	}
	receipt, sent, err := a.deliverPost(ctx, call, key, tracked, dest.target, req.ReplyContext, chunks)
	if err == nil {
		if tracked {
			a.deleteStatus(ctx, req)
		}
		return receipt, nil
	}
	if dest.parent == "" || ctx.Err() != nil || sent > 0 {
		return runtimechannelhost.ProviderReceipt{}, err
	}
	if !fault.HasCode(err, ErrorCodeDeliveryFailed) {
		return runtimechannelhost.ProviderReceipt{}, err
	}
	a.logger.WarnContext(ctx, "thread delivery fallback", "component", "discord", "error", err)
	fallback, _, fallbackErr := a.deliverPost(ctx, call, key, tracked, dest.parent, req.ReplyContext, chunks)
	if fallbackErr != nil {
		return runtimechannelhost.ProviderReceipt{}, fallbackErr
	}
	if tracked {
		a.deleteStatus(ctx, req)
	}
	return fallback, nil
}

func keyBase(req *runtimechannelhost.DeliveryRequest) string {
	if req.EffectID != "" {
		return req.EffectID
	}
	return "anon:" + req.IdempotencyKey
}

func (a *Adapter) deliverPost(ctx context.Context, call deliveryCall, key string, tracked bool, channelID string, replyContext []byte, chunks []string) (runtimechannelhost.ProviderReceipt, int, error) {
	texts, uploads, err := splitUploads(chunks, a.cfg.MaxAttachmentBytes)
	if err != nil {
		return runtimechannelhost.ProviderReceipt{}, 0, err
	}
	posted, err := a.postChunks(ctx, call, channelID, replyContext, texts, uploads)
	if err != nil {
		return runtimechannelhost.ProviderReceipt{}, len(posted), err
	}
	receipt := lastReceipt(posted)
	if tracked {
		a.rememberPosted(key, posted)
		a.gate.record(key, receipt)
	}
	return receipt, len(posted), nil
}

func (a *Adapter) deliverEdit(ctx context.Context, call deliveryCall, key, channelID string, posted, chunks []string) (runtimechannelhost.ProviderReceipt, error) {
	claimed := a.gate.claim(key)
	receipt, superseded, err := a.gate.awaitTurn(ctx, key, claimed)
	if err != nil {
		return runtimechannelhost.ProviderReceipt{}, err
	}
	if superseded {
		return receipt, nil
	}
	texts, uploads, err := splitUploads(chunks, a.cfg.MaxAttachmentBytes)
	if err != nil {
		return runtimechannelhost.ProviderReceipt{}, err
	}
	edited, err := a.reconcileMessages(ctx, call, channelID, posted, texts, uploads)
	if err != nil {
		return runtimechannelhost.ProviderReceipt{}, err
	}
	a.gate.record(key, lastReceipt(edited))
	a.rememberPosted(key, edited)
	return lastReceipt(edited), nil
}

func (a *Adapter) reconcileMessages(ctx context.Context, call deliveryCall, channelID string, posted, texts []string, uploads []uploadChunk) ([]string, error) {
	var ids []string
	for index, text := range texts {
		if index < len(posted) {
			if err := a.executeEdit(ctx, call, channelID, posted[index], index, text); err != nil {
				return nil, err
			}
			ids = append(ids, posted[index])
			continue
		}
		id, err := a.executePost(ctx, call, channelID, nil, index, text, nil)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if len(uploads) > 0 {
		id, err := a.executePost(ctx, call, channelID, nil, len(texts), uploads[0].text, &uploads[0])
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (a *Adapter) postChunks(ctx context.Context, call deliveryCall, channelID string, replyContext []byte, texts []string, uploads []uploadChunk) ([]string, error) {
	var ids []string
	dest, err := parseDeliveryContext(replyContext, channelID)
	if err != nil {
		return nil, err
	}
	inboundMessage := ""
	if a.shouldQuote(&dest) {
		inboundMessage = dest.messageID
	}
	for index, text := range texts {
		var replyTo *string
		if index == 0 && inboundMessage != "" {
			replyTo = &inboundMessage
		}
		id, err := a.executePost(ctx, call, channelID, replyTo, index, text, nil)
		if err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	for _, upload := range uploads {
		id, err := a.executePost(ctx, call, channelID, nil, len(ids), upload.text, &upload)
		if err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (a *Adapter) shouldQuote(dest *deliveryDestination) bool {
	if dest.messageID == "" || dest.parent != "" {
		return false
	}
	if dest.guildID != "" {
		return true
	}
	return a.latestDM.hasNewer(dest.target, dest.authorID, dest.messageID)
}

func (a *Adapter) deleteStatus(ctx context.Context, req *runtimechannelhost.DeliveryRequest) {
	channelID, statusID, ok := a.takeStatusToDelete(req.EffectID)
	if !ok {
		return
	}
	request, err := marshalOperation(deleteOperation{ChannelID: channelID, MessageID: statusID})
	if err != nil {
		a.logger.WarnContext(ctx, "status delete failed", "component", "discord", "error", err)
		return
	}
	intent, err := a.effects.Execute(ctx, &effect.PrepareRequest{
		SessionID:      req.ConversationID,
		IdempotencyKey: deleteKey(req.EffectID, statusID),
		Provider:       ProviderName,
		Operation:      opDeleteMessage,
		Classification: effect.ClassificationEffectful,
		Request:        request,
		EventKind:      effect.EventKindChannelRequested,
	}, a)
	if err != nil {
		a.logger.WarnContext(ctx, "status delete failed", "component", "discord", "error", err)
		return
	}
	if intent == nil || intent.State != effect.StateSucceeded {
		a.logger.WarnContext(ctx, "status delete failed", "component", "discord")
	}
}

func (a *Adapter) audioFallbackToText() bool {
	return a == nil || a.speech == nil || a.speech.FallbackToText
}

func (a *Adapter) deliverAudio(ctx context.Context, call deliveryCall, key string, tracked bool, dest *deliveryDestination, replyContext []byte, audio *runtimechannelhost.AudioAttachment, chunks []string) (runtimechannelhost.ProviderReceipt, bool, error) {
	firstText := ""
	rest := chunks
	if len(chunks) > 0 {
		firstText = chunks[0]
		rest = chunks[1:]
	}
	var replyTo *string
	if a.shouldQuote(dest) {
		msgID := dest.messageID
		replyTo = &msgID
	}
	id, err := a.executeAudioPost(ctx, call, dest.target, replyTo, firstText, audio)
	if err != nil {
		if a.audioFallbackToText() && !errors.Is(err, runtimechannelhost.ErrDeliveryAmbiguous) && len(chunks) > 0 && ctx.Err() == nil {
			a.logger.WarnContext(ctx, "discord audio delivery failed; falling back to text", "component", "discord", "error", err)
			return runtimechannelhost.ProviderReceipt{}, false, nil
		}
		return runtimechannelhost.ProviderReceipt{}, false, err
	}
	ids := []string{id}
	if len(rest) > 0 {
		texts, uploads, splitErr := splitUploads(rest, a.cfg.MaxAttachmentBytes)
		if splitErr != nil {
			return runtimechannelhost.ProviderReceipt{}, false, splitErr
		}
		extraIDs, postErr := a.postChunks(ctx, call, dest.target, replyContext, texts, uploads)
		if postErr != nil {
			return runtimechannelhost.ProviderReceipt{}, false, postErr
		}
		ids = append(ids, extraIDs...)
	}
	receipt := lastReceipt(ids)
	if tracked {
		a.rememberPosted(key, ids)
		a.gate.record(key, receipt)
	}
	return receipt, true, nil
}

func (a *Adapter) executeAudioPost(ctx context.Context, call deliveryCall, channelID string, replyTo *string, text string, audio *runtimechannelhost.AudioAttachment) (string, error) {
	operation := SendOperation{
		ChannelID:    channelID,
		Text:         text,
		FileName:     audio.FileName,
		ArtifactID:   audio.ArtifactID,
		FileMIMEType: audio.MIMEType,
		Previews:     call.previews,
	}
	if replyTo != nil {
		operation.ReplyTo = *replyTo
	}
	request, err := marshalOperation(operation)
	if err != nil {
		return "", err
	}
	intent, err := a.effects.Execute(ctx, &effect.PrepareRequest{
		SessionID:      call.req.ConversationID,
		IdempotencyKey: idempotencyKey(keyBase(call.req), channelID, "a0", audio.ArtifactID),
		Provider:       ProviderName,
		Operation:      OpSendMessage,
		Classification: effect.ClassificationEffectful,
		Request:        request,
		EventKind:      effect.EventKindChannelRequested,
	}, a)
	if err != nil {
		return "", deliveryError(ctx, intent, err)
	}
	return receiptMessageID(intent)
}

func (a *Adapter) executePost(ctx context.Context, call deliveryCall, channelID string, replyTo *string, index int, text string, upload *uploadChunk) (string, error) {
	operation := SendOperation{ChannelID: channelID, Text: text, Previews: call.previews}
	if replyTo != nil {
		operation.ReplyTo = *replyTo
	}
	label := "c" + strconv.Itoa(index)
	if upload != nil {
		operation.FileName = upload.name
		operation.FileBody = []byte(upload.text)
		label = "f"
	}
	request, err := marshalOperation(operation)
	if err != nil {
		return "", err
	}
	intent, err := a.effects.Execute(ctx, &effect.PrepareRequest{
		SessionID:      call.req.ConversationID,
		IdempotencyKey: idempotencyKey(keyBase(call.req), channelID, label, text),
		Provider:       ProviderName,
		Operation:      OpSendMessage,
		Classification: effect.ClassificationEffectful,
		Request:        request,
		EventKind:      effect.EventKindChannelRequested,
	}, a)
	if err != nil {
		return "", deliveryError(ctx, intent, err)
	}
	return receiptMessageID(intent)
}

func (a *Adapter) executeEdit(ctx context.Context, call deliveryCall, channelID, messageID string, index int, text string) error {
	request, err := marshalOperation(editOperation{ChannelID: channelID, MessageID: messageID, Text: text, Previews: call.previews})
	if err != nil {
		return err
	}
	intent, err := a.effects.Execute(ctx, &effect.PrepareRequest{
		SessionID:      call.req.ConversationID,
		IdempotencyKey: idempotencyKey(keyBase(call.req), channelID, "e"+strconv.Itoa(index), text),
		Provider:       ProviderName,
		Operation:      opEditMessage,
		Classification: effect.ClassificationEffectful,
		Request:        request,
		EventKind:      effect.EventKindChannelRequested,
	}, a)
	if err != nil {
		return deliveryError(ctx, intent, err)
	}
	_, err = receiptMessageID(intent)
	return err
}

func deliveryError(ctx context.Context, intent *effect.Intent, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if intent != nil {
		if _, stateErr := receiptMessageID(intent); stateErr != nil {
			return stateErr
		}
	}
	return err
}

func receiptMessageID(intent *effect.Intent) (string, error) {
	if intent == nil {
		return "", deliveryAmbiguous("delivery outcome is unknown")
	}
	switch intent.State {
	case effect.StateSucceeded:
		var receipt messageReceipt
		if err := unmarshalReceipt(intent.ProviderReceipt, &receipt); err != nil || receipt.MessageID == "" {
			return "", deliveryAmbiguous("delivery receipt is missing the message id")
		}
		return receipt.MessageID, nil
	case effect.StateUnknown, effect.StateStarted:
		return "", deliveryAmbiguous("delivery outcome is unknown")
	default:
		return "", fault.New(ErrorCodeDeliveryFailed, "delivery settled without success")
	}
}

func lastReceipt(ids []string) runtimechannelhost.ProviderReceipt {
	if len(ids) == 0 {
		return runtimechannelhost.ProviderReceipt{}
	}
	return runtimechannelhost.ProviderReceipt{ProviderID: "discord", ExternalID: ids[len(ids)-1], At: time.Now().UTC()}
}
