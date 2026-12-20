package discord

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	discordvoice "github.com/anggasct/aura/internal/channels/discord/voice"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const voiceGatewayJoinTimeout = 15 * time.Second

type LiveVoiceJoinRequest struct {
	GuildID       string
	ChannelID     string
	TextChannelID string
	AgentID       string
}

type voiceHandshakeWaiter struct {
	mu        sync.Mutex
	sessionID string
	token     string
	endpoint  string
	ready     chan struct{}
	once      sync.Once
}

func newVoiceHandshakeWaiter() *voiceHandshakeWaiter {
	return &voiceHandshakeWaiter{ready: make(chan struct{})}
}

func (w *voiceHandshakeWaiter) setState(sessionID string) {
	w.mu.Lock()
	w.sessionID = sessionID
	done := w.sessionID != "" && w.token != "" && w.endpoint != ""
	w.mu.Unlock()
	if done {
		w.once.Do(func() { close(w.ready) })
	}
}

func (w *voiceHandshakeWaiter) setServer(token, endpoint string) {
	w.mu.Lock()
	w.token = token
	w.endpoint = endpoint
	done := w.sessionID != "" && w.token != "" && w.endpoint != ""
	w.mu.Unlock()
	if done {
		w.once.Do(func() { close(w.ready) })
	}
}

func (w *voiceHandshakeWaiter) snapshot() (sessionID, token, endpoint string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sessionID, w.token, w.endpoint
}

type voiceIndicatorRef struct {
	channelID string
	messageID string
}

func (a *Adapter) gatewayIntents() int {
	if a != nil && a.liveVoice != nil {
		return requiredIntents | intentGuildVoiceStates
	}
	return requiredIntents
}

func (a *Adapter) LiveVoiceEnabled() bool {
	return a != nil && a.liveVoice != nil
}

func (a *Adapter) AllowsGuild(guildID string) bool {
	if a == nil || a.account == nil {
		return false
	}
	if len(a.account.AllowedGuildIDs) == 0 {
		return true
	}
	return slices.Contains(a.account.AllowedGuildIDs, strings.TrimSpace(guildID))
}

func (a *Adapter) LiveVoiceActiveCount() int {
	if a == nil || a.liveVoice == nil {
		return 0
	}
	return a.liveVoice.ActiveCount()
}

func (a *Adapter) closeLiveVoice(reason string) {
	if a == nil || a.liveVoice == nil {
		return
	}
	a.liveVoice.CloseAll(reason)
}

func (a *Adapter) selfUserID() string {
	if a == nil {
		return ""
	}
	if v, ok := a.selfIDAtom.Load().(string); ok {
		return v
	}
	return ""
}

func (a *Adapter) handleVoiceStateUpdate(state *voiceStateUpdatePayload) {
	if a == nil || state == nil || state.GuildID == "" {
		return
	}
	if state.UserID != "" && state.UserID == a.selfUserID() && state.SessionID != "" {
		a.voiceWaitersMu.Lock()
		waiter := a.voiceWaiters[state.GuildID]
		a.voiceWaitersMu.Unlock()
		if waiter != nil {
			waiter.setState(state.SessionID)
		}
	}
	if a.liveVoice != nil {
		a.liveVoice.NotifyVoiceStateUpdate(state.GuildID, state.UserID, state.ChannelID)
	}
}

func (a *Adapter) handleVoiceServerUpdate(server *voiceServerUpdatePayload) {
	if a == nil || server == nil || server.GuildID == "" {
		return
	}
	a.voiceWaitersMu.Lock()
	waiter := a.voiceWaiters[server.GuildID]
	a.voiceWaitersMu.Unlock()
	if waiter != nil && server.Token != "" && server.Endpoint != "" {
		waiter.setServer(server.Token, server.Endpoint)
	}
}

func (a *Adapter) resolveOwnerDiscordUserID() (string, error) {
	if a.owners != nil {
		ownerIDs := a.owners.OwnerExternalIDs(principal.ChannelDiscord)
		for _, id := range ownerIDs {
			if len(a.account.AllowedUserIDs) == 0 || slices.Contains(a.account.AllowedUserIDs, id) {
				return id, nil
			}
		}
	}
	return "", fault.New(discordvoice.ErrorCodeNotAllowed, "no allowlisted owner discord identity is mapped for live voice")
}

func (a *Adapter) JoinLiveVoice(ctx context.Context, req *LiveVoiceJoinRequest) (discordvoice.SessionInfo, error) {
	if a == nil || a.liveVoice == nil || a.liveVoiceDeps == nil {
		return discordvoice.SessionInfo{}, fault.New(discordvoice.ErrorCodeCapabilityUnavailable, "discord live voice is not active")
	}
	if req == nil {
		return discordvoice.SessionInfo{}, fault.New(discordvoice.ErrorCodeInvalidArgument, "join request must not be nil")
	}
	guildID := strings.TrimSpace(req.GuildID)
	channelID := strings.TrimSpace(req.ChannelID)
	if err := a.liveVoice.ValidateTarget(guildID, channelID); err != nil {
		return discordvoice.SessionInfo{}, err
	}
	ownerUserID, err := a.resolveOwnerDiscordUserID()
	if err != nil {
		return discordvoice.SessionInfo{}, err
	}
	botUserID := a.selfUserID()
	if botUserID == "" {
		return discordvoice.SessionInfo{}, fault.New(discordvoice.ErrorCodeGatewayFailed, "discord bot identity is not ready")
	}
	sink := a.ingressSink()
	if sink == nil {
		return discordvoice.SessionInfo{}, fault.New(discordvoice.ErrorCodeGatewayFailed, "discord ingress sink is not ready")
	}
	if a.liveVoice.IsActiveOrJoining(guildID) {
		return discordvoice.SessionInfo{}, fault.New(discordvoice.ErrorCodeAlreadyJoined, "a live voice session is already active for this guild")
	}

	waiter := newVoiceHandshakeWaiter()
	a.voiceWaitersMu.Lock()
	if _, exists := a.voiceWaiters[guildID]; exists {
		a.voiceWaitersMu.Unlock()
		return discordvoice.SessionInfo{}, fault.New(discordvoice.ErrorCodeAlreadyJoined, "a live voice join is already in progress for this guild")
	}
	a.voiceWaiters[guildID] = waiter
	a.voiceWaitersMu.Unlock()
	defer func() {
		a.voiceWaitersMu.Lock()
		if a.voiceWaiters[guildID] == waiter {
			delete(a.voiceWaiters, guildID)
		}
		a.voiceWaitersMu.Unlock()
	}()

	if err := a.sendVoiceStateUpdate(voiceStateUpdateSend{
		GuildID:   guildID,
		ChannelID: &channelID,
		SelfMute:  false,
		SelfDeaf:  false,
	}); err != nil {
		return discordvoice.SessionInfo{}, fault.Wrap(discordvoice.ErrorCodeGatewayFailed, "send discord voice state update", err)
	}

	waitCtx, waitCancel := context.WithTimeout(ctx, voiceGatewayJoinTimeout)
	defer waitCancel()
	select {
	case <-waiter.ready:
	case <-waitCtx.Done():
		_ = a.sendVoiceStateUpdate(voiceStateUpdateSend{GuildID: guildID})
		return discordvoice.SessionInfo{}, fault.Wrap(discordvoice.ErrorCodeGatewayFailed, "timed out waiting for discord voice server details", waitCtx.Err())
	}
	voiceSessionID, voiceToken, voiceEndpoint := waiter.snapshot()

	textChannelID := strings.TrimSpace(req.TextChannelID)
	if textChannelID == "" {
		textChannelID = channelID
	}
	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		agentID = auraagent.DefaultID
	}
	conversationID := "discord-voice:" + guildID + ":" + channelID
	sessionKey := runtimeingress.SessionKey(agentID, a.source(), conversationID)
	if a.sessions != nil {
		if err := a.sessions.EnsureSession(ctx, sessionKey, principal.OwnerID, agentID); err != nil {
			_ = a.sendVoiceStateUpdate(voiceStateUpdateSend{GuildID: guildID})
			return discordvoice.SessionInfo{}, fault.Wrap(discordvoice.ErrorCodeGatewayFailed, "ensure live voice session", err)
		}
	}
	a.rememberTarget(sessionKey, &approvalBinding{
		principal: principal.OwnerID,
		class:     principal.ClassOwner,
		persona:   agentID,
		actor:     ownerUserID,
		guildID:   guildID,
		channelID: textChannelID,
		standing:  true,
	})
	replyCtx, err := json.Marshal(replyReference{
		ChannelID:        textChannelID,
		GuildID:          guildID,
		AuthorID:         ownerUserID,
		LiveVoiceGuildID: guildID,
	})
	if err != nil {
		_ = a.sendVoiceStateUpdate(voiceStateUpdateSend{GuildID: guildID})
		return discordvoice.SessionInfo{}, fault.Wrap(discordvoice.ErrorCodeGatewayFailed, "encode live voice reply context", err)
	}

	baseIndCtx := context.WithoutCancel(ctx)
	info, err := a.liveVoice.Join(ctx, &discordvoice.SessionDeps{
		AccountName:      a.account.Name,
		GuildID:          guildID,
		ChannelID:        channelID,
		TextChannelID:    textChannelID,
		ConversationID:   sessionKey,
		ReplyContext:     replyCtx,
		AgentID:          agentID,
		OwnerUserID:      ownerUserID,
		BotUserID:        botUserID,
		GatewaySessionID: voiceSessionID,
		Token:            voiceToken,
		Endpoint:         voiceEndpoint,
		VoiceNotesConfig: a.liveVoiceDeps.VoiceNotes,
		TTSConfig:        a.liveVoiceDeps.TTS,
		CodecFactory:     a.liveVoiceDeps.CodecFactory,
		STT:              a.liveVoiceDeps.STT,
		TTS:              a.liveVoiceDeps.TTSPort,
		Ingress:          sink,
		DialWS:           a.liveVoiceDeps.DialWS,
		DialUDP:          a.liveVoiceDeps.DialUDP,
		OnIndicator: func(active bool, indicatorChannel, gID, cID string) {
			a.updateVoiceIndicator(baseIndCtx, active, indicatorChannel, gID, cID)
		},
		OnTeardown: func(gID, sID, reason string) {
			_ = sID
			_ = reason
			_ = a.sendVoiceStateUpdate(voiceStateUpdateSend{GuildID: gID})
		},
		Logger: a.logger,
	})
	if err != nil {
		if !fault.HasCode(err, discordvoice.ErrorCodeAlreadyJoined) {
			_ = a.sendVoiceStateUpdate(voiceStateUpdateSend{GuildID: guildID})
		}
		return discordvoice.SessionInfo{}, err
	}
	return info, nil
}

func (a *Adapter) LeaveLiveVoice(guildID string) (discordvoice.SessionInfo, error) {
	if a == nil {
		return discordvoice.SessionInfo{}, fault.New(ErrorCodeInvalidArgument, "discord adapter is not initialized")
	}
	if a.liveVoice == nil {
		return discordvoice.SessionInfo{GuildID: strings.TrimSpace(guildID), Status: "not_joined"}, nil
	}
	return a.liveVoice.Leave(guildID)
}

func (a *Adapter) updateVoiceIndicator(parentCtx context.Context, active bool, textChannelID, guildID, channelID string) {
	if a == nil || strings.TrimSpace(textChannelID) == "" {
		return
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return
	}
	restCtx, cancel := context.WithTimeout(parentCtx, restTimeout)
	defer cancel()

	key := guildID + ":" + channelID
	if active {
		msgID, outcome, postErr := a.postMessage(restCtx, token, &SendOperation{
			ChannelID: textChannelID,
			Text:      "Live voice session active. Use /voice leave to disconnect.",
		})
		if postErr == nil && outcome.Succeeded && msgID != "" {
			a.voiceIndMu.Lock()
			a.voiceIndicators[key] = voiceIndicatorRef{channelID: textChannelID, messageID: msgID}
			a.voiceIndMu.Unlock()
		}
		return
	}
	a.voiceIndMu.Lock()
	ref, ok := a.voiceIndicators[key]
	if ok {
		delete(a.voiceIndicators, key)
	}
	a.voiceIndMu.Unlock()
	if ok && ref.messageID != "" {
		_, _ = a.deleteMessage(restCtx, token, &deleteOperation{
			ChannelID: ref.channelID,
			MessageID: ref.messageID,
		})
	}
}
