package discord

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/media"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	maxResumeDialFailures = 2
	cursorFlushTimeout    = 2 * time.Second
)

type gatewayConn struct {
	ws        *websocket.Conn
	raw       io.Closer
	closeOnce sync.Once
}

func (c *gatewayConn) closeResumable() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		if c.raw != nil {
			_ = c.raw.Close()
			return
		}
		if c.ws != nil {
			_ = c.ws.Close()
		}
	})
}

func (a *Adapter) openGateway(ctx context.Context, rawURL string) (*gatewayConn, error) {
	if a.dialConn != nil {
		return a.dialConn(ctx, rawURL)
	}
	if a.dial != nil {
		ws, err := a.dial(ctx, rawURL)
		if err != nil {
			return nil, err
		}
		return &gatewayConn{ws: ws}, nil
	}
	return a.dialGateway(ctx, rawURL)
}

func (a *Adapter) dialGateway(ctx context.Context, rawURL string) (*gatewayConn, error) {
	canonical, err := normalizeResumeGatewayURL(rawURL)
	if err != nil {
		return nil, err
	}
	wsConfig, err := websocket.NewConfig(canonical, "https://discord.com")
	if err != nil {
		return nil, err
	}
	host := wsConfig.Location.Hostname()
	tlsDialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: writeTimeout},
		Config:    &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12},
	}
	rawConn, err := tlsDialer.DialContext(ctx, "tcp", net.JoinHostPort(host, "443"))
	if err != nil {
		return nil, err
	}
	ws, err := upgradeGatewayWebSocket(ctx, wsConfig, rawConn)
	if err != nil {
		return nil, err
	}
	return &gatewayConn{ws: ws, raw: rawConn}, nil
}

func upgradeGatewayWebSocket(ctx context.Context, wsConfig *websocket.Config, rawConn net.Conn) (*websocket.Conn, error) {
	if err := rawConn.SetDeadline(time.Now().Add(writeTimeout)); err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	type handshakeResult struct {
		ws  *websocket.Conn
		err error
	}
	done := make(chan handshakeResult, 1)
	go func() {
		ws, err := websocket.NewClient(wsConfig, rawConn)
		done <- handshakeResult{ws: ws, err: err}
	}()
	select {
	case res := <-done:
		if res.err != nil {
			_ = rawConn.Close()
			return nil, res.err
		}
		if err := rawConn.SetDeadline(time.Time{}); err != nil {
			_ = rawConn.Close()
			return nil, err
		}
		return res.ws, nil
	case <-ctx.Done():
		_ = rawConn.SetDeadline(time.Now())
		<-done
		_ = rawConn.Close()
		return nil, ctx.Err()
	}
}

func (a *Adapter) connectLoop(ctx context.Context) {
	attempt := 0
	resumeDialFailures := 0
	lastResumeTarget := ""
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		token, err := a.tokenRef.Resolve()
		if err != nil {
			a.logger.WarnContext(ctx, "bot token unavailable", "component", "discord", "account", a.account.Name)
			if !sleepContext(ctx, a.retryDelay(attempt)) {
				return
			}
			attempt++
			continue
		}
		cursor, resume, err := a.loadCursor(ctx)
		if err != nil {
			a.logger.WarnContext(ctx, "resume cursor unreadable", "component", "discord", "account", a.account.Name, "error_code", cursorErrorCode(err), "error", err)
		}
		targetURL := a.gatewayURL
		usingResumeURL := false
		if !resume {
			a.resumeURL.Store("")
			resumeDialFailures = 0
			lastResumeTarget = ""
		} else if cursor.ResumeGatewayURL != "" {
			if cursor.ResumeGatewayURL != lastResumeTarget {
				lastResumeTarget = cursor.ResumeGatewayURL
				resumeDialFailures = 0
			}
			if resumeDialFailures < maxResumeDialFailures {
				targetURL = cursor.ResumeGatewayURL
				usingResumeURL = true
			} else {
				resumeDialFailures = 0
			}
		}
		host := gatewayHostOf(targetURL)
		a.logger.DebugContext(ctx, "gateway dialing", "component", "discord", "account", a.account.Name, "host", host, "resumed", resume, "using_resume_url", usingResumeURL)
		conn, err := a.openGateway(ctx, targetURL)
		if err != nil {
			if usingResumeURL {
				resumeDialFailures++
			}
			a.logger.WarnContext(ctx, "gateway dial failed", "component", "discord", "account", a.account.Name, "host", host, "resumed", resume)
			if !sleepContext(ctx, a.retryDelay(attempt)) {
				return
			}
			attempt++
			continue
		}
		resumeDialFailures = 0
		started := time.Now()
		sessionErr := a.runSession(ctx, conn, token, &cursor, resume, host)
		conn.closeResumable()
		select {
		case <-ctx.Done():
			return
		default:
		}
		if sessionErr != nil {
			a.logger.WarnContext(ctx, "gateway session ended", "component", "discord", "account", a.account.Name, "resumed", resume, "host", host, "error", sessionErr)
		}
		if time.Since(started) > stableSession {
			attempt = 0
		}
		if !sleepContext(ctx, a.retryDelay(attempt)) {
			return
		}
		attempt++
	}
}

func (a *Adapter) retryDelay(attempt int) time.Duration {
	shift := attempt
	if shift > 6 {
		shift = 6
	}
	limit := a.retryBase << shift
	if limit > a.retryCap || limit <= 0 {
		limit = a.retryCap
	}
	half := int64(limit / 2)
	return time.Duration(half + rand.Int64N(half+1))
}

func sleepContext(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (a *Adapter) currentResumeURL() string {
	if url, ok := a.resumeURL.Load().(string); ok {
		return url
	}
	return ""
}

func (a *Adapter) loadCursor(ctx context.Context) (ResumeCursor, bool, error) {
	if a.resumes == nil {
		return ResumeCursor{}, false, nil
	}
	cursor, found, err := a.resumes.Load(ctx)
	if err != nil || !found {
		return ResumeCursor{}, false, err
	}
	if cursor.ConfigDigest != "" && cursor.ConfigDigest != a.digest {
		a.resumeURL.Store("")
		if err := a.resumes.Delete(ctx); err != nil {
			return ResumeCursor{}, false, err
		}
		return ResumeCursor{}, false, nil
	}
	if cursor.SessionID == "" {
		return ResumeCursor{}, false, nil
	}
	if cursor.ResumeGatewayURL != "" {
		normalized, normErr := normalizeResumeGatewayURL(cursor.ResumeGatewayURL)
		if normErr != nil {
			return ResumeCursor{}, false, fault.New(ErrorCodeResumeInvalid, "channel resume gateway url is invalid")
		}
		cursor.ResumeGatewayURL = normalized
	}
	return cursor, true, nil
}

func (a *Adapter) runSession(ctx context.Context, conn *gatewayConn, token string, cursor *ResumeCursor, resume bool, host string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ws := conn.ws
	ws.MaxPayloadBytes = maxFrameBytes
	closeDone := make(chan struct{})
	stopClose := context.AfterFunc(ctx, func() {
		defer close(closeDone)
		conn.closeResumable()
	})
	defer func() {
		if !stopClose() {
			<-closeDone
		}
	}()
	if err := ws.SetReadDeadline(time.Now().Add(helloTimeout)); err != nil {
		return err
	}
	envelope, err := receiveEnvelope(ws)
	if err != nil {
		return err
	}
	if envelope.Op != opHello {
		return fault.New(ErrorCodeProtocolInvalid, "first gateway frame is not hello")
	}
	var hello helloPayload
	if err := json.Unmarshal(envelope.Data, &hello); err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "hello payload is not decodable")
	}
	if hello.HeartbeatIntervalMs <= 0 {
		return fault.New(ErrorCodeProtocolInvalid, "hello carries no heartbeat interval")
	}
	interval := time.Duration(hello.HeartbeatIntervalMs) * time.Millisecond
	a.setActiveWS(ws)
	defer a.clearActiveWS(ws)
	if !resume {
		a.resumeURL.Store("")
		a.sessionID = ""
		a.sequence.Store(0)
		a.hasSeq.Store(false)
		if err := a.writeGatewayPayload(ws, opIdentify, identifyPayload{
			Token:   token,
			Intents: a.gatewayIntents(),
			Properties: identifyProperties{
				OS:      "linux",
				Browser: "aura",
				Device:  "aura",
			},
		}); err != nil {
			return err
		}
	} else {
		a.sessionID = cursor.SessionID
		a.sequence.Store(cursor.Sequence)
		a.hasSeq.Store(true)
		a.resumeURL.Store(cursor.ResumeGatewayURL)
		if a.selfID == "" {
			if self, err := a.fetchSelf(ctx, token); err != nil {
				a.logger.WarnContext(ctx, "self lookup failed", "component", "discord", "account", a.account.Name)
			} else {
				a.selfID, a.selfName = self.ID, self.displayName()
				a.selfIDAtom.Store(self.ID)
			}
		}
		if err := a.writeGatewayPayload(ws, opResume, resumePayload{
			Token:     token,
			SessionID: cursor.SessionID,
			Seq:       cursor.Sequence,
		}); err != nil {
			return err
		}
	}
	a.logger.InfoContext(ctx, "gateway session running", "component", "discord", "account", a.account.Name, "resumed", resume)
	session, cancel := context.WithCancel(ctx)
	defer cancel()
	var sessionInvalidated atomic.Bool
	queue := make(chan intakeItem, intakeQueueCap)
	dispatchDone := make(chan intakeResult, 1)
	go a.dispatchIntake(session, cancel, queue, &sessionInvalidated, dispatchDone)
	err = a.pump(session, conn, interval, queue, resume, host, &sessionInvalidated)
	close(queue)
	dr := <-dispatchDone
	if sessionInvalidated.Load() {
		if a.resumes != nil {
			deleteCtx, deleteCancel := context.WithTimeout(context.WithoutCancel(ctx), cursorFlushTimeout)
			if delErr := a.resumes.Delete(deleteCtx); delErr != nil {
				a.logger.WarnContext(ctx, "resume cursor deletion failed", "component", "discord", "account", a.account.Name, "error_code", cursorErrorCode(delErr), "error", delErr)
			}
			deleteCancel()
		}
		a.sessionID = ""
		sleepContext(ctx, a.invalidDelay)
	} else if dr.err == nil && dr.hasSafeSeq && dr.sessionID != "" && dr.safeSeq > dr.lastSavedSeq {
		flushCtx, flushCancel := context.WithTimeout(context.WithoutCancel(ctx), cursorFlushTimeout)
		a.saveCursor(flushCtx, dr.sessionID, dr.safeSeq, dr.resumeURL)
		flushCancel()
	}
	if err == nil && dr.err != nil {
		err = dr.err
	}
	return err
}

type intakeItem struct {
	sessionID string
	resumeURL string
	msg       *messagePayload
	seq       *int64
}

type intakeResult struct {
	err          error
	safeSeq      int64
	lastSavedSeq int64
	hasSafeSeq   bool
	sessionID    string
	resumeURL    string
}

func (a *Adapter) dispatchIntake(ctx context.Context, cancel context.CancelFunc, queue <-chan intakeItem, sessionInvalidated *atomic.Bool, done chan<- intakeResult) {
	defer close(done)
	res := intakeResult{lastSavedSeq: -1}
	for item := range queue {
		if item.msg == nil {
			if item.seq != nil {
				res.safeSeq = *item.seq
				res.hasSafeSeq = true
				res.sessionID = item.sessionID
				res.resumeURL = item.resumeURL
			}
			continue
		}
		_, err := a.admit(ctx, item.msg)
		if err != nil {
			a.logger.WarnContext(ctx, "intake dispatch failed", "component", "discord", "account", a.account.Name, "error", err)
			cancel()
			res.err = err
			done <- res
			return
		}
		if item.seq != nil {
			res.safeSeq = *item.seq
			res.hasSafeSeq = true
			res.sessionID = item.sessionID
			res.resumeURL = item.resumeURL
			if !sessionInvalidated.Load() && item.sessionID != "" {
				if a.saveCursor(ctx, item.sessionID, *item.seq, item.resumeURL) {
					res.lastSavedSeq = *item.seq
				}
			}
		}
	}
	done <- res
}

func (a *Adapter) pump(ctx context.Context, conn *gatewayConn, interval time.Duration, queue chan<- intakeItem, wasResume bool, host string, sessionInvalidated *atomic.Bool) error {
	ws := conn.ws
	session, cancel := context.WithCancel(ctx)
	defer cancel()
	beat := make(chan struct{}, 1)
	acked := make(chan struct{}, 16)
	done := make(chan struct{})
	stopped := make(chan struct{})
	defer close(stopped)
	go func() {
		select {
		case <-session.Done():
			conn.closeResumable()
		case <-stopped:
		}
	}()
	go a.heartbeatLoop(session, conn, interval, beat, acked, done)
	defer func() {
		cancel()
		<-done
	}()
	defer a.markSessionDisconnected()
	for {
		if err := ws.SetReadDeadline(time.Now().Add(readMultiplier * interval)); err != nil {
			return err
		}
		envelope, err := receiveEnvelope(ws)
		if err != nil {
			return err
		}
		if envelope.Seq != nil {
			a.sequence.Store(*envelope.Seq)
			a.hasSeq.Store(true)
		}
		switch envelope.Op {
		case opDispatch:
			if err := a.handleDispatch(session, envelope, queue); err != nil {
				return err
			}
		case opHeartbeat:
			select {
			case beat <- struct{}{}:
			default:
			}
		case opReconnect:
			return nil
		case opInvalidSession:
			return a.handleInvalidSession(session, envelope, wasResume, host, sessionInvalidated)
		case opHeartbeatACK:
			select {
			case acked <- struct{}{}:
			default:
			}
		default:
			continue
		}
	}
}

func (a *Adapter) heartbeatLoop(ctx context.Context, conn *gatewayConn, interval time.Duration, beat, acked <-chan struct{}, done chan<- struct{}) {
	ws := conn.ws
	defer close(done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	awaiting := false
	send := func() bool {
		var seq *int64
		if a.hasSeq.Load() {
			current := a.sequence.Load()
			seq = &current
		}
		if err := a.writeGatewayPayload(ws, opHeartbeat, seq); err != nil {
			return false
		}
		awaiting = true
		return true
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat:
			if !send() {
				return
			}
		case <-acked:
			awaiting = false
			a.maybeClearGap(ctx)
		case <-ticker.C:
			if awaiting {
				conn.closeResumable()
				return
			}
			if !send() {
				return
			}
		}
	}
}

func (a *Adapter) handleInvalidSession(ctx context.Context, envelope *gatewayEnvelope, wasResume bool, host string, sessionInvalidated *atomic.Bool) error {
	var resumable bool
	if len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, &resumable); err != nil {
			return fault.New(ErrorCodeProtocolInvalid, "invalid session payload is not decodable")
		}
	}
	a.logger.WarnContext(ctx, "gateway invalid session", "component", "discord", "account", a.account.Name, "resumable", resumable, "was_resume", wasResume, "host", host)
	if resumable {
		return nil
	}
	sessionInvalidated.Store(true)
	a.markGap(ctx)
	a.resumeURL.Store("")
	return nil
}

func (a *Adapter) enqueueSeqMarker(ctx context.Context, queue chan<- intakeItem, seq *int64) {
	if seq == nil {
		return
	}
	select {
	case queue <- intakeItem{sessionID: a.sessionID, resumeURL: a.currentResumeURL(), seq: seq}:
	case <-ctx.Done():
	}
}

func (a *Adapter) handleDispatch(ctx context.Context, envelope *gatewayEnvelope, queue chan<- intakeItem) error {
	switch envelope.Type {
	case eventReady:
		var ready readyPayload
		if err := json.Unmarshal(envelope.Data, &ready); err != nil {
			return fault.New(ErrorCodeProtocolInvalid, "ready payload is not decodable")
		}
		if ready.SessionID == "" || ready.User.ID == "" {
			return fault.New(ErrorCodeProtocolInvalid, "ready payload is missing session or user")
		}
		a.sessionID = ready.SessionID
		a.selfID = ready.User.ID
		a.selfIDAtom.Store(ready.User.ID)
		a.selfName = ready.User.displayName()
		if ready.ResumeGatewayURL != "" {
			normalized, err := normalizeResumeGatewayURL(ready.ResumeGatewayURL)
			if err != nil {
				a.logger.WarnContext(ctx, "invalid resume gateway url ignored", "component", "discord", "account", a.account.Name)
				a.resumeURL.Store("")
			} else {
				a.resumeURL.Store(normalized)
			}
		} else {
			a.resumeURL.Store("")
		}
		a.saveCursor(ctx, ready.SessionID, a.sequence.Load(), a.currentResumeURL())
		a.markSessionHealthy()
		return nil
	case eventResumed:
		a.logger.InfoContext(ctx, "gateway session resumed", "component", "discord", "account", a.account.Name, "seq", a.sequence.Load())
		a.enqueueSeqMarker(ctx, queue, envelope.Seq)
		a.markSessionHealthy()
		return nil
	case eventMessageCreate:
		var msg messagePayload
		if err := json.Unmarshal(envelope.Data, &msg); err != nil {
			return fault.New(ErrorCodeProtocolInvalid, "message payload is not decodable")
		}
		select {
		case queue <- intakeItem{sessionID: a.sessionID, resumeURL: a.currentResumeURL(), msg: &msg, seq: envelope.Seq}:
			return nil
		case <-ctx.Done():
			return nil
		}
	case eventInteractionCreate:
		var interaction interactionPayload
		if err := json.Unmarshal(envelope.Data, &interaction); err != nil {
			return fault.New(ErrorCodeProtocolInvalid, "interaction payload is not decodable")
		}
		a.resolveComponentClick(ctx, &interaction)
		a.enqueueSeqMarker(ctx, queue, envelope.Seq)
		return nil
	case eventVoiceStateUpdate:
		var state voiceStateUpdatePayload
		if err := json.Unmarshal(envelope.Data, &state); err == nil {
			a.handleVoiceStateUpdate(&state)
		}
		a.enqueueSeqMarker(ctx, queue, envelope.Seq)
		return nil
	case eventVoiceServerUpdate:
		var server voiceServerUpdatePayload
		if err := json.Unmarshal(envelope.Data, &server); err == nil {
			a.handleVoiceServerUpdate(&server)
		}
		a.enqueueSeqMarker(ctx, queue, envelope.Seq)
		return nil
	default:
		a.enqueueSeqMarker(ctx, queue, envelope.Seq)
		return nil
	}
}

func (a *Adapter) admit(ctx context.Context, msg *messagePayload) (bool, error) {
	if msg == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "account and message must not be nil")
	}
	if route, ok := a.lookupThread(msg.ChannelID); ok {
		return a.admitThreadMessage(ctx, msg, msg.ChannelID, route)
	}
	envelope, reason, err := normalizeMessage(a.account, a.owners, a.selfID, a.authorAccess(ctx), msg)
	if err != nil {
		return false, err
	}
	scope := messageScope(msg)
	if reason != "" {
		if msg.Author.ID != "" && !msg.Author.Bot && msg.Author.ID != a.selfID {
			if persona, routed := a.routePersona(ctx, &auraagent.RouteScope{GuildID: msg.GuildID, ChannelID: msg.ChannelID, UserID: msg.Author.ID}); routed {
				if a.isBlockedOnBot(ctx, persona, principal.Namespaced(principal.ChannelDiscord, msg.Author.ID)) {
					return a.drop(ctx, msg, scope, dropBlocked)
				}
			}
		}
		if a.tryPairing(ctx, msg) {
			return a.drop(ctx, msg, scope, dropPairing)
		}
	}
	if a.threadClassificationNeeded(ctx, msg, reason == "") {
		probe, probeErr := a.probeChannel(ctx, msg.ChannelID)
		if probeErr != nil {
			a.logger.DebugContext(ctx, "thread classification failed", "component", "discord", "error", probeErr)
			return a.drop(ctx, msg, dropScopeThread, dropThreadProbeFailed)
		}
		if probe.isThread {
			if !probe.owned {
				return a.drop(ctx, msg, dropScopeThread, dropThreadForeign)
			}
			return a.admitThreadRoute(ctx, msg, threadRoute{parent: probe.parent})
		}
		if msg.ChannelType != nil && isThreadChannelType(*msg.ChannelType) {
			return a.drop(ctx, msg, dropScopeThread, dropThreadUnresolved)
		}
	}
	if reason != "" {
		return a.drop(ctx, msg, scope, reason)
	}
	envelope.Parts = a.inputParts(msg)
	persona, routed := a.routePersona(ctx, &auraagent.RouteScope{GuildID: msg.GuildID, ChannelID: msg.ChannelID, UserID: msg.Author.ID})
	if !routed {
		return a.drop(ctx, msg, scope, dropPersonaUnrouted)
	}
	envelope.AgentID = persona
	definition, _ := a.personaDefinition(persona)
	ownerPreview := false
	if principal.ParseClass(envelope.PrincipalClass) == principal.ClassOwner && definition.OwnerAsVisitor() {
		envelope.PrincipalID = principal.BotOwnerPreviewID(persona)
		envelope.PrincipalClass = string(access.VisitorPreviewClass(&definition))
		ownerPreview = true
	}
	class := principal.ParseClass(envelope.PrincipalClass)
	if class != principal.ClassOwner && a.isBlockedOnBot(ctx, persona, envelope.PrincipalID) {
		return a.drop(ctx, msg, scope, dropBlocked)
	}
	if !a.personaAdmits(ctx, persona, class) {
		if a.switchedOffForOwner(persona, class) {
			a.sayUnavailable(ctx, msg.ChannelID)
		}
		if !ownerPreview && a.tryPairing(ctx, msg) {
			return a.drop(ctx, msg, scope, dropPairing)
		}
		return a.drop(ctx, msg, scope, dropAudience)
	}
	if a.botDisabled(ctx, msg, persona, envelope.PrincipalID, class) {
		return a.drop(ctx, msg, scope, dropBotDisabled)
	}
	if !a.personaEvaluated(ctx, msg, persona, envelope.PrincipalID, class) {
		return a.drop(ctx, msg, scope, dropPersonaEvalMissing)
	}
	if msg.GuildID != "" {
		envelope.ConversationID = a.channelConversation(persona, msg.ChannelID, envelope.PrincipalID, class)
	} else if !ownerPreview {
		a.latestDM.record(msg.ChannelID, msg.Author.ID, msg.ID)
	}
	if ownerPreview {
		envelope.ConversationID = "preview:" + envelope.ConversationID
	}
	if inv, ok := a.commandInvocation(msg); ok {
		if !ownerPreview || inv.Name == command.NameForgetMe {
			if handled, err := a.runCommand(ctx, msg, &inv, envelope); handled || err != nil {
				return handled, err
			}
		}
	}
	if msg.GuildID != "" && !skipThreadCreate(msg.ChannelType) {
		if threadID, threadErr := a.createThreadForTrigger(ctx, msg, msg.ChannelID, persona); threadErr == nil {
			if rewriteErr := rewriteEnvelopeForThread(envelope, msg, threadID, msg.ChannelID); rewriteErr == nil {
				return a.acceptEnvelope(ctx, msg, envelope, threadID)
			}
		} else {
			a.logger.WarnContext(ctx, "thread create fallback", "component", "discord", "error", threadErr)
		}
	}
	return a.acceptEnvelope(ctx, msg, envelope, msg.ChannelID)
}

func (a *Adapter) routePersona(ctx context.Context, scope *auraagent.RouteScope) (string, bool) {
	if a.router != nil {
		scope.Channel = auraagent.BindingChannelDiscord
		scope.Account = a.account.Name
		if match, ok := a.router.Resolve(scope); ok {
			return match.Persona, true
		}
	}
	a.logger.DebugContext(ctx, "persona unresolved", "component", "discord", "account", a.account.Name)
	return "", false
}

func (a *Adapter) sessionKey(persona, conversationID string) string {
	return runtimeingress.SessionKey(persona, a.source(), conversationID)
}

func (a *Adapter) admitThreadMessage(ctx context.Context, msg *messagePayload, threadID string, route threadRoute) (bool, error) {
	if msg.GuildID == "" {
		return a.drop(ctx, msg, dropScopeThread, dropGuildNotAllowed)
	}
	if reason := authorDrop(a.account, a.owners, a.selfID, a.authorAccess(ctx), msg); reason != "" {
		return a.drop(ctx, msg, dropScopeThread, reason)
	}
	if len(a.account.AllowedGuildIDs) > 0 && !slices.Contains(a.account.AllowedGuildIDs, msg.GuildID) {
		return a.drop(ctx, msg, dropScopeThread, dropGuildNotAllowed)
	}
	if len(a.account.AllowedChannelIDs) > 0 && !slices.Contains(a.account.AllowedChannelIDs, route.parent) {
		return a.drop(ctx, msg, dropScopeThread, dropChannelNotAllowed)
	}
	persona, routed, err := a.threadPersona(ctx, msg, threadID, route)
	if err != nil {
		return false, err
	}
	if !routed {
		return a.drop(ctx, msg, dropScopeThread, dropPersonaUnrouted)
	}
	principalID, class, _ := resolveAuthor(a.account, a.owners, msg.Author.ID, a.authorAccess(ctx))
	definition, _ := a.personaDefinition(persona)
	ownerPreview := false
	if class == principal.ClassOwner && definition.OwnerAsVisitor() {
		principalID = principal.BotOwnerPreviewID(persona)
		class = access.VisitorPreviewClass(&definition)
		ownerPreview = true
	}
	if class != principal.ClassOwner && a.isBlockedOnBot(ctx, persona, principalID) {
		return a.drop(ctx, msg, dropScopeThread, dropBlocked)
	}
	if !a.personaAdmits(ctx, persona, class) {
		if a.switchedOffForOwner(persona, class) {
			a.sayUnavailable(ctx, msg.ChannelID)
		}
		return a.drop(ctx, msg, dropScopeThread, dropAudience)
	}
	if a.botDisabled(ctx, msg, persona, principalID, class) {
		return a.drop(ctx, msg, dropScopeThread, dropBotDisabled)
	}
	if !a.personaEvaluated(ctx, msg, persona, principalID, class) {
		return a.drop(ctx, msg, dropScopeThread, dropPersonaEvalMissing)
	}
	envelope, err := buildThreadEnvelope(a.account.Name, principalID, class, msg, threadID, route.parent)
	if err != nil {
		return false, err
	}
	if ownerPreview {
		envelope.ConversationID = "preview:" + envelope.ConversationID
	}
	envelope.Parts = a.inputParts(msg)
	envelope.AgentID = persona
	if inv, ok := a.commandInvocation(msg); ok {
		if !ownerPreview || inv.Name == command.NameForgetMe {
			if handled, err := a.runCommand(ctx, msg, &inv, envelope); handled || err != nil {
				return handled, err
			}
		}
	}
	return a.acceptEnvelope(ctx, msg, envelope, threadID)
}

func (a *Adapter) threadPersona(ctx context.Context, msg *messagePayload, threadID string, route threadRoute) (persona string, routed bool, err error) {
	if route.persona != "" {
		return route.persona, true, nil
	}
	persona, routed, err = a.existingThreadPersona(ctx, threadID)
	if err != nil {
		return "", false, fmt.Errorf("thread persona lookup: %w", err)
	}
	if !routed {
		persona, routed = a.routePersona(ctx, &auraagent.RouteScope{GuildID: msg.GuildID, ChannelID: route.parent, ThreadID: threadID, UserID: msg.Author.ID})
		if !routed {
			return "", false, nil
		}
	}
	a.rememberThread("", threadID, threadRoute{parent: route.parent, persona: persona})
	return persona, true, nil
}

func (a *Adapter) existingThreadPersona(ctx context.Context, threadID string) (persona string, found bool, err error) {
	if a.router == nil {
		return "", false, nil
	}
	for _, candidate := range a.router.Personas() {
		exists, lookupErr := a.sessions.SessionExists(ctx, a.sessionKey(candidate, "thread:"+threadID))
		if lookupErr != nil {
			return "", false, lookupErr
		}
		if exists {
			return candidate, true, nil
		}
	}
	return "", false, nil
}

type channelProbe struct {
	parent   string
	isThread bool
	owned    bool
}

func (a *Adapter) threadClassificationNeeded(ctx context.Context, msg *messagePayload, admitted bool) bool {
	if msg == nil || msg.GuildID == "" || authorDrop(a.account, a.owners, a.selfID, a.authorAccess(ctx), msg) != "" {
		return false
	}
	if _, class, _ := resolveAuthor(a.account, a.owners, msg.Author.ID, a.authorAccess(ctx)); class == principal.ClassPublic {
		_, found, err := a.existingThreadPersona(ctx, msg.ChannelID)
		return err == nil && found
	}
	if msg.ChannelType != nil {
		return isThreadChannelType(*msg.ChannelType)
	}
	if !admitted || len(a.account.AllowedChannelIDs) == 0 {
		return true
	}
	_, found, err := a.existingThreadPersona(ctx, msg.ChannelID)
	return err == nil && found
}

func (a *Adapter) probeChannel(ctx context.Context, channelID string) (channelProbe, error) {
	if a.selfID == "" || channelID == "" {
		return channelProbe{}, nil
	}
	token, _ := a.tokenRef.Resolve()
	if token == "" {
		return channelProbe{}, nil
	}
	info, err := a.fetchThreadParent(ctx, token, channelID)
	if err != nil {
		return channelProbe{}, err
	}
	if info.ID != channelID || !isThreadChannelType(info.Type) || info.ParentID == "" {
		return channelProbe{}, nil
	}
	return channelProbe{parent: info.ParentID, isThread: true, owned: info.OwnerID == a.selfID}, nil
}

func (a *Adapter) admitThreadRoute(ctx context.Context, msg *messagePayload, route threadRoute) (bool, error) {
	if len(a.account.AllowedChannelIDs) > 0 && !slices.Contains(a.account.AllowedChannelIDs, route.parent) {
		return a.drop(ctx, msg, dropScopeThread, dropChannelNotAllowed)
	}
	a.rememberThread("", msg.ChannelID, route)
	return a.admitThreadMessage(ctx, msg, msg.ChannelID, route)
}

func (a *Adapter) acceptEnvelope(ctx context.Context, msg *messagePayload, envelope *runtimeingress.IngressEnvelope, bindingChannel string) (bool, error) {
	scope, _, _ := strings.Cut(envelope.ConversationID, ":")
	active, err := a.activeSession(ctx, a.sessionKey(envelope.AgentID, envelope.ConversationID))
	if err != nil {
		return false, err
	}
	envelope.ConversationID = active
	held, handoffErr := a.handoffHeld(ctx, msg, envelope)
	if handoffErr != nil {
		return false, handoffErr
	}
	if held {
		return true, nil
	}
	isOwner := principal.ParseClass(envelope.PrincipalClass) == principal.ClassOwner
	if !isOwner && a.haltGate != nil {
		if halted, hErr := a.haltGate.IsHalted(ctx, principal.OwnerID); hErr != nil || halted {
			reply := auraagent.DefaultMessage(auraagent.MessageUnavailable)
			if a.router != nil {
				if def, ok := a.router.Persona(envelope.AgentID); ok {
					if custom := def.Message(auraagent.MessageUnavailable); custom != "" {
						reply = custom
					}
				}
			}
			if a.access.Bots != nil {
				reply = a.resolveBotAwayNotice(ctx, envelope.AgentID, envelope.PrincipalID, reply)
				if reply == "" {
					return true, nil
				}
			}
			if token, tErr := a.tokenRef.Resolve(); tErr == nil {
				a.postNotice(ctx, token, bindingChannel, reply)
			}
			return true, nil
		}
	}
	definition, hasDef := a.personaDefinition(envelope.AgentID)
	isBotVisitor := hasDef && definition.IsBot() && a.access.Bots != nil && !isOwner
	if isBotVisitor {
		if reason := a.admitBotTurn(ctx, msg, envelope); reason != "" {
			return a.drop(ctx, msg, scope, reason)
		}
	} else if reason := a.budgetDrop(ctx, msg, envelope); reason != "" {
		return a.drop(ctx, msg, scope, reason)
	}
	if a.clarificationHeld(ctx, msg, envelope, bindingChannel) {
		return true, nil
	}
	if a.ownerQuestionHeld(ctx, msg, envelope, bindingChannel) {
		return true, nil
	}
	a.rememberTarget(envelope.ConversationID, &approvalBinding{principal: envelope.PrincipalID, class: principal.ParseClass(envelope.PrincipalClass), persona: envelope.AgentID, actor: msg.Author.ID, guildID: msg.GuildID, channelID: bindingChannel})
	if err := a.sessions.EnsureSession(ctx, envelope.ConversationID, envelope.PrincipalID, envelope.AgentID); err != nil {
		return false, fmt.Errorf("ensure session: %w", err)
	}
	if isOwner && a.haltGate != nil {
		if halted, hErr := a.haltGate.IsHalted(ctx, principal.OwnerID); hErr != nil || halted {
			reply := halt.OwnerStoppedReply
			if a.haltedRecorder != nil {
				now := time.Now().UTC()
				turnID := "halt-" + envelope.ExternalID
				var textParts []string
				for i := range envelope.Parts {
					if t := strings.TrimSpace(envelope.Parts[i].Text); t != "" {
						textParts = append(textParts, t)
					}
				}
				if userPayload, mErr := json.Marshal(struct {
					Text string `json:"text"`
				}{Text: strings.Join(textParts, "\n")}); mErr == nil {
					_, _ = a.haltedRecorder.AppendSequenced(ctx, envelope.ConversationID, &turn.Event{
						ID:            "ev-u-" + envelope.ExternalID,
						SessionID:     envelope.ConversationID,
						TurnID:        turnID,
						Author:        envelope.PrincipalID,
						Kind:          turnstore.EventKindMessage,
						SchemaVersion: 1,
						Payload:       userPayload,
						CreatedAt:     now,
					})
				}
				if replyPayload, mErr := json.Marshal(struct {
					Text string `json:"text"`
				}{Text: reply}); mErr == nil {
					_, _ = a.haltedRecorder.AppendSequenced(ctx, envelope.ConversationID, &turn.Event{
						ID:            "ev-a-" + envelope.ExternalID,
						SessionID:     envelope.ConversationID,
						TurnID:        turnID,
						Author:        turn.AuthorSystem,
						Kind:          turn.EventKindMessageCompleted,
						SchemaVersion: 1,
						Payload:       replyPayload,
						CreatedAt:     now.Add(time.Millisecond),
					})
				}
			}
			_ = a.replyCommand(ctx, envelope.ReplyContext, "halt:"+envelope.ExternalID, envelope.ConversationID, []string{reply})
			return true, nil
		}
	}
	attachments := msg.allAttachments()
	if len(attachments) > 0 && !a.intakeAttachments(ctx, msg, attachments, envelope) {
		return a.drop(ctx, msg, scope, dropAttachmentFailed)
	}
	if _, err := a.sink.Accept(ctx, envelope); err != nil {
		return false, fmt.Errorf("accept ingress: %w", err)
	}
	if a.admitted != nil {
		a.admitted(ctx, principal.ParseClass(envelope.PrincipalClass))
	}
	channelID := msg.ChannelID
	go func() {
		call, cancel := context.WithTimeout(context.WithoutCancel(ctx), restTimeout)
		defer cancel()
		if err := a.triggerTyping(call, channelID); err != nil {
			a.logger.WarnContext(call, "typing trigger failed", "component", "discord")
		}
	}()
	return true, nil
}

func (a *Adapter) inputParts(msg *messagePayload) []runtimeingress.InputPart {
	var parts []runtimeingress.InputPart
	if text := a.modelText(msg); text != "" || (!msg.isForward() && !msg.isVoiceMessage()) {
		parts = append(parts, runtimeingress.InputPart{Text: text})
	}
	if msg.isForward() {
		for i := range msg.MessageSnapshots {
			if content := msg.MessageSnapshots[i].Message.Content; strings.TrimSpace(content) != "" {
				parts = append(parts, runtimeingress.InputPart{
					Text:   content,
					Source: runtimeingress.PartSourceRelayed,
					Detail: "discord forward",
				})
			}
		}
	}
	return parts
}

func (a *Adapter) intakeAttachments(ctx context.Context, msg *messagePayload, attachments []attachmentPayload, envelope *runtimeingress.IngressEnvelope) bool {
	summaries, images, audios, err := a.storeAttachments(ctx, attachments, envelope.ConversationID, envelope.PrincipalID, envelope.PrincipalClass, envelope.AgentID, msg.ID)
	if err != nil {
		a.logger.WarnContext(ctx, "attachment intake failed", "component", "discord")
		return false
	}
	if err := attachArtifacts(envelope, summaries); err != nil {
		a.logger.WarnContext(ctx, "attachment reference failed", "component", "discord")
		return false
	}
	for index := range attachments {
		detail := discordAttachmentDetail(attachments[index].ContentType)
		emitted := false
		if media.IsKnowledgeDocument(attachments[index].ContentType) {
			envelope.Parts = append(envelope.Parts, runtimeingress.InputPart{
				Text:   media.ReferencePart(&summaries[index], attachments[index].ContentType),
				Source: runtimeingress.PartSourceAttachment,
				Detail: detail,
			})
			emitted = true
		}
		if index < len(images) && len(images[index]) > 0 {
			envelope.Parts = append(envelope.Parts, runtimeingress.InputPart{
				Image:  images[index],
				Source: runtimeingress.PartSourceAttachment,
				Detail: "image",
			})
			emitted = true
		}
		if index < len(audios) && len(audios[index].AudioRef) > 0 {
			source := runtimeingress.PartSourceVoiceTranscript
			voiceDetail := "voice"
			if msg.isForward() && index >= len(msg.Attachments) {
				source = runtimeingress.PartSourceRelayed
				voiceDetail = "discord forward"
			}
			envelope.Parts = append(envelope.Parts, runtimeingress.InputPart{
				Text:   audios[index].TranscriptText,
				Audio:  audios[index].AudioRef,
				Source: source,
				Detail: voiceDetail,
			})
			emitted = true
		}
		if !emitted {
			envelope.Parts = append(envelope.Parts, runtimeingress.InputPart{
				Text:   "[attachment]",
				Source: runtimeingress.PartSourceAttachment,
				Detail: detail,
			})
		}
	}
	return true
}

func discordAttachmentDetail(contentType string) string {
	switch {
	case strings.HasPrefix(contentType, "image/"):
		return "image"
	case strings.HasPrefix(contentType, "audio/"):
		return "audio"
	case strings.HasPrefix(contentType, "video/"):
		return "video"
	default:
		return "document"
	}
}

func attachArtifacts(envelope *runtimeingress.IngressEnvelope, summaries []media.ArtifactSummary) error {
	var reference replyReference
	if err := json.Unmarshal(envelope.ReplyContext, &reference); err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "reply context is not decodable")
	}
	reference.Artifacts = summaries
	raw, err := json.Marshal(reference)
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "reply context is not serializable")
	}
	envelope.ReplyContext = raw
	return nil
}

func cursorErrorCode(err error) string {
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return string(code)
	}
	if code, ok := fault.CodeOf[sqlite.ErrorCode](err); ok {
		return string(code)
	}
	return "unknown"
}

func (a *Adapter) saveCursor(ctx context.Context, sessionID string, sequence int64, resumeURL string) bool {
	if a.resumes == nil || sessionID == "" {
		return false
	}
	err := a.resumes.Save(ctx, &ResumeCursor{
		SessionID:        sessionID,
		Sequence:         sequence,
		ResumeGatewayURL: resumeURL,
		ConfigDigest:     a.digest,
		UpdatedAt:        time.Now().UTC(),
	})
	if err != nil {
		a.logger.WarnContext(ctx, "resume cursor save failed", "component", "discord", "account", a.account.Name, "error_code", cursorErrorCode(err), "error", err)
		return false
	}
	return true
}

func (a *Adapter) fetchSelf(ctx context.Context, token string) (userPayload, error) {
	rest, cancel := context.WithTimeout(ctx, restTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rest, http.MethodGet, a.restBase+"/users/@me", http.NoBody)
	if err != nil {
		return userPayload{}, err
	}
	req.Header.Set("Authorization", "Bot "+token)
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return userPayload{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return userPayload{}, fault.New(ErrorCodeConnectionFailed, "self lookup did not succeed")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRestBytes))
	if err != nil {
		return userPayload{}, fault.New(ErrorCodeProtocolInvalid, "self payload is not readable")
	}
	var user userPayload
	if err := json.Unmarshal(body, &user); err != nil {
		return userPayload{}, fault.New(ErrorCodeProtocolInvalid, "self payload is not decodable")
	}
	if user.ID == "" {
		return userPayload{}, fault.New(ErrorCodeProtocolInvalid, "self payload is missing the user id")
	}
	return user, nil
}

func receiveEnvelope(ws *websocket.Conn) (*gatewayEnvelope, error) {
	var raw []byte
	if err := websocket.Message.Receive(ws, &raw); err != nil {
		return nil, err
	}
	if len(raw) > maxFrameBytes {
		return nil, fault.New(ErrorCodeProtocolInvalid, "gateway frame exceeds size bound")
	}
	var envelope gatewayEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fault.New(ErrorCodeProtocolInvalid, "gateway frame is not decodable")
	}
	return &envelope, nil
}

func (a *Adapter) setActiveWS(ws *websocket.Conn) {
	a.wsWriteMu.Lock()
	a.activeWS = ws
	a.wsWriteMu.Unlock()
}

func (a *Adapter) clearActiveWS(ws *websocket.Conn) {
	a.wsWriteMu.Lock()
	if a.activeWS == ws {
		a.activeWS = nil
	}
	a.wsWriteMu.Unlock()
}

func (a *Adapter) writeGatewayPayload(ws *websocket.Conn, op int, payload any) error {
	raw, err := json.Marshal(sendEnvelope{Op: op, Data: payload})
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "gateway payload is not serializable")
	}
	a.wsWriteMu.Lock()
	defer a.wsWriteMu.Unlock()
	if err := ws.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	return websocket.Message.Send(ws, raw)
}

func (a *Adapter) sendVoiceStateUpdate(payload voiceStateUpdateSend) error {
	raw, err := json.Marshal(sendEnvelope{Op: opVoiceStateUpdate, Data: payload})
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "gateway payload is not serializable")
	}
	a.wsWriteMu.Lock()
	defer a.wsWriteMu.Unlock()
	if a.activeWS == nil {
		return fault.New(ErrorCodeConnectionFailed, "discord gateway is not connected")
	}
	if err := a.activeWS.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	return websocket.Message.Send(a.activeWS, raw)
}

func (a *Adapter) sayUnavailable(ctx context.Context, channelID string) {
	if token, err := a.tokenRef.Resolve(); err == nil {
		a.postNotice(ctx, token, channelID, auraagent.DefaultMessage(auraagent.MessageUnavailable))
	}
}
