package voice

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/speech"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const (
	utteranceQueueCap     = 4
	outboundFrameQueueCap = 64
	maxTTSPlaybackBytes   = 8 * 1024 * 1024
	reconnectBackoffBase  = 500 * time.Millisecond
	reconnectBackoffMax   = 10 * time.Second
	udpReadPollTimeout    = 200 * time.Millisecond
)

type SessionMetrics struct {
	PacketsReceived        uint64
	PacketsDroppedNonOwner uint64
	PacketsDecrypted       uint64
	FramesDecoded          uint64
	FramesGapped           uint64
	UtterancesSubmitted    uint64
	BargeIns               uint64
	PlaybackFramesSent     uint64
	Reconnects             uint64
}

type SessionDeps struct {
	SessionID          string
	AccountName        string
	GuildID            string
	ChannelID          string
	TextChannelID      string
	ConversationID     string
	ReplyContext       json.RawMessage
	AgentID            string
	OwnerUserID        string
	BotUserID          string
	GatewaySessionID   string
	Token              string
	Endpoint           string
	LiveConfig         speech.DiscordLiveConfig
	VoiceNotesConfig   speech.VoiceNotesConfig
	TTSConfig          speech.TTSConfig
	EnergyThresholdRMS float64
	MinSpeechFrames    int
	CodecFactory       speech.OpusCodecFactory
	STT                speech.SpeechToTextPort
	TTS                speech.TextToSpeechPort
	Ingress            runtimeingress.IngressSink
	DialWS             func(ctx context.Context, rawURL string) (*websocket.Conn, error)
	DialUDP            func(ctx context.Context, addr string) (net.Conn, error)
	OnIndicator        func(active bool, textChannelID, guildID, channelID string)
	OnTeardown         func(guildID, sessionID, reason string)
	Now                func() time.Time
	Logger             *slog.Logger
}

type Session struct {
	id             string
	accountName    string
	guildID        string
	channelID      string
	textChannelID  string
	conversationID string
	replyContext   json.RawMessage
	agentID        string
	ownerUserID    string
	botUserID      string
	creds          GatewayCredentials
	liveCfg        speech.DiscordLiveConfig
	notesCfg       speech.VoiceNotesConfig
	ttsCfg         speech.TTSConfig

	ssrcs        *SSRCTracker
	dave         *DAVESession
	jitter       *JitterBuffer
	vad          *UtteranceDetector
	codecFactory speech.OpusCodecFactory
	encoder      speech.OpusEncoder
	decoder      speech.OpusDecoder
	stt          speech.SpeechToTextPort
	tts          speech.TextToSpeechPort
	ingress      runtimeingress.IngressSink
	dialWS       func(ctx context.Context, rawURL string) (*websocket.Conn, error)
	dialUDP      func(ctx context.Context, addr string) (net.Conn, error)
	onIndicator  func(active bool, textChannelID, guildID, channelID string)
	onTeardown   func(guildID, sessionID, reason string)
	now          func() time.Time
	logger       *slog.Logger

	cancel         context.CancelFunc
	done           chan struct{}
	closeOnce      sync.Once
	closeReason    atomic.Value
	wg             sync.WaitGroup
	utteranceQueue chan []byte

	transportMu sync.RWMutex
	gateway     *VoiceGatewayClient
	udpConn     net.Conn
	cipher      *TransportCipher
	localSSRC   uint32
	outboundSeq uint16
	outboundTS  uint32

	playbackMu     sync.Mutex
	playbackCancel context.CancelFunc
	playbackID     uint64
	outboundQueue  chan []byte
	isPlaying      atomic.Bool

	activityMu       sync.Mutex
	lastActivity     time.Time
	hasCustomClock   bool
	lastGatewaySeq   atomic.Int64
	utteranceCounter atomic.Uint64

	packetsReceived        atomic.Uint64
	packetsDroppedNonOwner atomic.Uint64
	packetsDecrypted       atomic.Uint64
	framesDecoded          atomic.Uint64
	framesGapped           atomic.Uint64
	utterancesSubmitted    atomic.Uint64
	bargeIns               atomic.Uint64
	playbackFramesSent     atomic.Uint64
	reconnects             atomic.Uint64
}

func StartSession(handshakeCtx context.Context, deps *SessionDeps) (*Session, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "voice session deps must not be nil")
	}
	if strings.TrimSpace(deps.GuildID) == "" || strings.TrimSpace(deps.ChannelID) == "" ||
		strings.TrimSpace(deps.OwnerUserID) == "" || strings.TrimSpace(deps.BotUserID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "guild, channel, owner, and bot user ids are required")
	}
	factory := deps.CodecFactory
	if factory == nil {
		factory = speech.DefaultOpusFactory()
	}
	encoder, err := factory.NewEncoder(speech.OpusSampleRate, speech.OpusChannels)
	if err != nil {
		return nil, translateCodecError(err)
	}
	decoder, err := factory.NewDecoder(speech.OpusSampleRate, speech.OpusChannels)
	if err != nil {
		_ = encoder.Close()
		return nil, translateCodecError(err)
	}
	ssrcs, err := NewSSRCTracker(deps.OwnerUserID)
	if err != nil {
		_ = encoder.Close()
		_ = decoder.Close()
		return nil, err
	}
	dave, err := NewDAVESession(deps.BotUserID, deps.ChannelID)
	if err != nil {
		_ = encoder.Close()
		_ = decoder.Close()
		return nil, err
	}
	sessionID := strings.TrimSpace(deps.SessionID)
	if sessionID == "" {
		sessionID = "voice_" + rand.Text()
	}
	now := deps.Now
	hasCustomClock := now != nil
	if now == nil {
		now = time.Now
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	jitterWindow := time.Duration(deps.LiveConfig.JitterBuffer)
	if jitterWindow <= 0 {
		jitterWindow = 200 * time.Millisecond
	}
	utteranceSilence := time.Duration(deps.LiveConfig.UtteranceSilence)
	if utteranceSilence <= 0 {
		utteranceSilence = 1200 * time.Millisecond
	}
	agentID := strings.TrimSpace(deps.AgentID)
	if agentID == "" {
		agentID = "main"
	}
	source := "discord"
	if acct := strings.TrimSpace(deps.AccountName); acct != "" {
		source = "discord:" + acct
	}
	convID := strings.TrimSpace(deps.ConversationID)
	if convID == "" {
		convID = runtimeingress.SessionKey(agentID, source, "discord-voice:"+deps.GuildID+":"+deps.ChannelID)
	}

	sessionCtx, cancel := context.WithCancel(context.WithoutCancel(handshakeCtx))
	s := &Session{
		id:             sessionID,
		accountName:    strings.TrimSpace(deps.AccountName),
		guildID:        strings.TrimSpace(deps.GuildID),
		channelID:      strings.TrimSpace(deps.ChannelID),
		textChannelID:  strings.TrimSpace(deps.TextChannelID),
		conversationID: convID,
		replyContext:   slices.Clone(deps.ReplyContext),
		agentID:        agentID,
		ownerUserID:    strings.TrimSpace(deps.OwnerUserID),
		botUserID:      strings.TrimSpace(deps.BotUserID),
		creds: GatewayCredentials{
			Endpoint:  strings.TrimSpace(deps.Endpoint),
			GuildID:   strings.TrimSpace(deps.GuildID),
			ChannelID: strings.TrimSpace(deps.ChannelID),
			UserID:    strings.TrimSpace(deps.BotUserID),
			SessionID: strings.TrimSpace(deps.GatewaySessionID),
			Token:     strings.TrimSpace(deps.Token),
		},
		liveCfg:  deps.LiveConfig,
		notesCfg: deps.VoiceNotesConfig,
		ttsCfg:   deps.TTSConfig,
		ssrcs:    ssrcs,
		dave:     dave,
		jitter:   NewJitterBuffer(jitterWindow),
		vad: NewUtteranceDetector(&VADConfig{
			SampleRate:           speech.OpusSampleRate,
			Channels:             speech.OpusChannels,
			EnergyThresholdRMS:   deps.EnergyThresholdRMS,
			UtteranceSilence:     utteranceSilence,
			MaxUtteranceDuration: time.Duration(deps.VoiceNotesConfig.MaxDuration),
			MinSpeechFrames:      deps.MinSpeechFrames,
		}),
		codecFactory:   factory,
		encoder:        encoder,
		decoder:        decoder,
		stt:            deps.STT,
		tts:            deps.TTS,
		ingress:        deps.Ingress,
		dialWS:         deps.DialWS,
		dialUDP:        deps.DialUDP,
		onIndicator:    deps.OnIndicator,
		onTeardown:     deps.OnTeardown,
		now:            now,
		hasCustomClock: hasCustomClock,
		logger:         logger,
		cancel:         cancel,
		done:           make(chan struct{}),
		utteranceQueue: make(chan []byte, utteranceQueueCap),
		outboundQueue:  make(chan []byte, outboundFrameQueueCap),
	}
	s.touchActivity()

	gw, ready, hbInterval, err := s.connectOnce(handshakeCtx, false)
	if err != nil {
		cancel()
		_ = encoder.Close()
		_ = decoder.Close()
		return nil, err
	}
	s.setTransport(gw, ready)

	if s.onIndicator != nil && s.textChannelID != "" {
		s.onIndicator(true, s.textChannelID, s.guildID, s.channelID)
	}

	s.wg.Add(4)
	go s.gatewaySuperviseLoop(sessionCtx, gw, hbInterval)
	go s.udpReadLoop(sessionCtx)
	go s.utteranceWorker(sessionCtx)
	go s.watchdogLoop(sessionCtx)

	return s, nil
}

func (s *Session) ID() string {
	return s.id
}

func (s *Session) GuildID() string {
	return s.guildID
}

func (s *Session) ChannelID() string {
	return s.channelID
}

func (s *Session) Done() <-chan struct{} {
	return s.done
}

func (s *Session) CloseReason() string {
	if v, ok := s.closeReason.Load().(string); ok {
		return v
	}
	return ""
}

func (s *Session) DAVE() *DAVESession {
	return s.dave
}

func (s *Session) SSRCs() *SSRCTracker {
	return s.ssrcs
}

func (s *Session) Metrics() SessionMetrics {
	return SessionMetrics{
		PacketsReceived:        s.packetsReceived.Load(),
		PacketsDroppedNonOwner: s.packetsDroppedNonOwner.Load(),
		PacketsDecrypted:       s.packetsDecrypted.Load(),
		FramesDecoded:          s.framesDecoded.Load(),
		FramesGapped:           s.framesGapped.Load(),
		UtterancesSubmitted:    s.utterancesSubmitted.Load(),
		BargeIns:               s.bargeIns.Load(),
		PlaybackFramesSent:     s.playbackFramesSent.Load(),
		Reconnects:             s.reconnects.Load(),
	}
}

func (s *Session) Close(reason string) {
	s.closeOnce.Do(func() {
		if strings.TrimSpace(reason) == "" {
			reason = "closed"
		}
		s.closeReason.Store(reason)
		s.cancelPlayback()
		s.cancel()
		s.closeTransport()
		s.wg.Wait()
		_ = s.encoder.Close()
		_ = s.decoder.Close()
		if s.onIndicator != nil && s.textChannelID != "" {
			s.onIndicator(false, s.textChannelID, s.guildID, s.channelID)
		}
		if s.onTeardown != nil {
			s.onTeardown(s.guildID, s.id, reason)
		}
		close(s.done)
	})
}

func (s *Session) NotifyOwnerVoiceState(userID, channelID string) {
	if strings.TrimSpace(userID) != s.ownerUserID {
		return
	}
	if strings.TrimSpace(channelID) != s.channelID {
		go s.Close("owner_disconnected")
	}
}

func (s *Session) SpeakText(ctx context.Context, text string) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	if s.tts == nil {
		return errorf(ErrorCodeCapabilityUnavailable, "tts provider is not configured")
	}
	normalized := speech.NormalizeForSpeech(trimmed)
	if normalized == "" {
		return nil
	}
	playCtx, playID, cancel := s.beginPlayback(ctx)
	defer s.endPlayback(playID, cancel)

	stream, err := s.tts.Synthesize(playCtx, normalized, &speech.SynthesizeOptions{
		Voice:  s.ttsCfg.Voice,
		Format: speech.FormatWAV,
		Speed:  s.ttsCfg.Speed,
		Budget: speech.BudgetContext{
			InvocationBaseID: fmt.Sprintf("discord-live-tts:%s:%d", s.id, s.now().UTC().UnixNano()),
			AgentID:          s.agentID,
			PrincipalID:      principal.OwnerID,
			PrincipalClass:   string(principal.ClassOwner),
		},
	})
	if err != nil {
		return err
	}
	defer func() { _ = stream.Body.Close() }()
	wavBytes, err := io.ReadAll(io.LimitReader(stream.Body, maxTTSPlaybackBytes+1))
	if err != nil {
		return wrapf(ErrorCodeTransportFailed, err, "read synthesized audio")
	}
	if len(wavBytes) > maxTTSPlaybackBytes {
		return errorf(ErrorCodeTransportFailed, "synthesized audio exceeds playback limit")
	}
	pcm16, sr, ch, err := DecodeWAVToPCM16(wavBytes)
	if err != nil {
		return err
	}
	stereo48k := ResamplePCM16To48kStereo(pcm16, sr, ch)
	return s.playPCM16(playCtx, stereo48k)
}

func (s *Session) PlayPCM16(ctx context.Context, pcm48kStereo []int16) error {
	playCtx, playID, cancel := s.beginPlayback(ctx)
	defer s.endPlayback(playID, cancel)
	return s.playPCM16(playCtx, pcm48kStereo)
}

func (s *Session) playPCM16(ctx context.Context, pcm48kStereo []int16) error {
	if len(pcm48kStereo) == 0 {
		return nil
	}
	s.transportMu.RLock()
	gw := s.gateway
	s.transportMu.RUnlock()
	if gw != nil {
		_ = gw.SendSpeaking(ctx, true)
		defer func() {
			stopCtx, stopCancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			_ = gw.SendSpeaking(stopCtx, false)
			stopCancel()
		}()
	}

	frameSamplesTotal := speech.OpusFrameSamples * speech.OpusChannels
	encodedBuf := make([]byte, speech.OpusMaxPacketBytes)
	ticker := time.NewTicker(speech.OpusFrameDuration)
	defer ticker.Stop()

	for offset := 0; offset < len(pcm48kStereo); offset += frameSamplesTotal {
		select {
		case <-ctx.Done():
			s.flushOutboundQueue()
			return ctx.Err()
		case <-s.done:
			return errorf(ErrorCodeSessionClosed, "voice session closed")
		default:
		}

		end := min(offset+frameSamplesTotal, len(pcm48kStereo))
		frame := pcm48kStereo[offset:end]
		if len(frame) < frameSamplesTotal {
			padded := make([]int16, frameSamplesTotal)
			copy(padded, frame)
			frame = padded
		}
		n, err := s.encoder.Encode(frame, encodedBuf)
		if err != nil {
			return translateCodecError(err)
		}
		daveFrame, err := s.dave.EncryptFrame(encodedBuf[:n])
		if err != nil {
			return err
		}
		s.enqueueOutboundFrame(daveFrame)

		select {
		case <-ctx.Done():
			s.flushOutboundQueue()
			return ctx.Err()
		case <-s.done:
			s.flushOutboundQueue()
			return errorf(ErrorCodeSessionClosed, "voice session closed")
		case <-ticker.C:
			if err := s.sendNextOutboundFrame(); err != nil {
				return err
			}
			s.touchActivity()
		}
	}
	return nil
}

func (s *Session) enqueueOutboundFrame(frame []byte) {
	select {
	case s.outboundQueue <- frame:
	default:
		select {
		case <-s.outboundQueue:
		default:
		}
		select {
		case s.outboundQueue <- frame:
		default:
		}
	}
}

func (s *Session) flushOutboundQueue() {
	for {
		select {
		case <-s.outboundQueue:
		default:
			return
		}
	}
}

func (s *Session) sendNextOutboundFrame() error {
	select {
	case payload := <-s.outboundQueue:
		s.transportMu.Lock()
		conn := s.udpConn
		ciph := s.cipher
		ssrc := s.localSSRC
		seq := s.outboundSeq
		ts := s.outboundTS
		s.outboundSeq++
		s.outboundTS += speech.OpusFrameSamples
		s.transportMu.Unlock()
		if conn == nil || ciph == nil {
			return errorf(ErrorCodeTransportFailed, "voice udp transport unavailable")
		}
		pkt, err := ciph.EncryptRTP(seq, ts, ssrc, payload)
		if err != nil {
			return err
		}
		if _, err := conn.Write(pkt); err != nil {
			return wrapf(ErrorCodeTransportFailed, err, "write voice rtp packet")
		}
		s.playbackFramesSent.Add(1)
		return nil
	default:
		return nil
	}
}

func (s *Session) beginPlayback(parent context.Context) (context.Context, uint64, context.CancelFunc) {
	s.playbackMu.Lock()
	if s.playbackCancel != nil {
		s.playbackCancel()
	}
	s.flushOutboundQueue()
	s.playbackID++
	id := s.playbackID
	playCtx, cancel := context.WithCancel(parent)
	s.playbackCancel = cancel
	s.isPlaying.Store(true)
	s.playbackMu.Unlock()
	return playCtx, id, cancel
}

func (s *Session) endPlayback(id uint64, cancel context.CancelFunc) {
	cancel()
	s.playbackMu.Lock()
	if s.playbackID == id {
		s.playbackCancel = nil
		s.isPlaying.Store(false)
	}
	s.playbackMu.Unlock()
}

func (s *Session) cancelPlayback() {
	s.stopPlayback(false)
}

func (s *Session) bargeInPlayback() {
	s.stopPlayback(true)
}

func (s *Session) stopPlayback(bargeIn bool) {
	s.playbackMu.Lock()
	s.playbackID++
	cancel := s.playbackCancel
	s.playbackCancel = nil
	s.isPlaying.Store(false)
	s.playbackMu.Unlock()
	if cancel != nil {
		if bargeIn {
			s.bargeIns.Add(1)
		}
		cancel()
	}
	s.flushOutboundQueue()
}

func (s *Session) connectOnce(ctx context.Context, resume bool) (*VoiceGatewayClient, *VoiceTransportReady, time.Duration, error) {
	s.transportMu.RLock()
	localSSRC := s.localSSRC
	s.transportMu.RUnlock()
	gw, err := NewVoiceGatewayClient(&VoiceGatewayDeps{
		Creds:      s.creds,
		SSRCs:      s.ssrcs,
		DAVE:       s.dave,
		InitialSeq: s.lastGatewaySeq.Load(),
		LocalSSRC:  localSSRC,
		DialWS:     s.dialWS,
		DialUDP:    s.dialUDP,
		Logger:     s.logger,
	})
	if err != nil {
		return nil, nil, 0, err
	}
	ready, hbInterval, err := gw.ConnectAndHandshake(ctx, resume)
	if err != nil {
		_ = gw.Close()
		return nil, nil, 0, err
	}
	return gw, ready, hbInterval, nil
}

func (s *Session) setGatewayOnly(gw *VoiceGatewayClient) {
	s.transportMu.Lock()
	oldGW := s.gateway
	s.gateway = gw
	s.transportMu.Unlock()
	if oldGW != nil {
		_ = oldGW.Close()
	}
}

func (s *Session) setTransport(gw *VoiceGatewayClient, ready *VoiceTransportReady) {
	s.transportMu.Lock()
	oldGW := s.gateway
	oldUDP := s.udpConn
	s.gateway = gw
	s.udpConn = ready.UDPConn
	s.cipher = ready.Cipher
	s.localSSRC = ready.LocalSSRC
	s.transportMu.Unlock()
	if oldUDP != nil {
		_ = oldUDP.Close()
	}
	if oldGW != nil {
		_ = oldGW.Close()
	}
}

func (s *Session) closeTransport() {
	s.transportMu.Lock()
	gw := s.gateway
	udp := s.udpConn
	s.gateway = nil
	s.udpConn = nil
	s.cipher = nil
	s.transportMu.Unlock()
	if udp != nil {
		_ = udp.Close()
	}
	if gw != nil {
		_ = gw.Close()
	}
}

func (s *Session) gatewaySuperviseLoop(ctx context.Context, initialGW *VoiceGatewayClient, initialHB time.Duration) {
	defer s.wg.Done()
	gw := initialGW
	hb := initialHB

	maxReconnect := time.Duration(s.liveCfg.MaxReconnectTime)
	if maxReconnect <= 0 {
		maxReconnect = 2 * time.Minute
	}

	for {
		err := gw.RunLoop(ctx, hb)
		s.lastGatewaySeq.Store(gw.LastSeq())
		if ctx.Err() != nil {
			return
		}
		if fault.HasCode(err, ErrorCodePermissionLost) {
			go s.Close("permission_lost")
			return
		}
		s.ssrcs.Reset()
		s.jitter.Flush()
		s.vad.Reset()
		s.cancelPlayback()

		deadline := s.now().Add(maxReconnect)
		backoff := reconnectBackoffBase
		reconnected := false
		tryResume := true
		for s.elapsedSince(deadline) < 0 {
			select {
			case <-ctx.Done():
				return
			default:
			}
			attemptCtx, attemptCancel := context.WithDeadline(ctx, deadline)
			nextGW, ready, nextHB, connErr := s.connectOnce(attemptCtx, tryResume)
			attemptCancel()
			if connErr == nil {
				if tryResume && ready == nil {
					s.setGatewayOnly(nextGW)
				} else {
					s.setTransport(nextGW, ready)
				}
				gw = nextGW
				hb = nextHB
				s.reconnects.Add(1)
				s.touchActivity()
				reconnected = true
				break
			}
			if fault.HasCode(connErr, ErrorCodePermissionLost) {
				go s.Close("permission_lost")
				return
			}
			if tryResume {
				s.closeTransport()
				tryResume = false
			}
			remaining := max(deadline.Sub(s.now()), 0)
			if remaining <= 0 {
				break
			}
			waitDur := min(backoff, remaining)
			timer := time.NewTimer(waitDur)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff = min(backoff*2, reconnectBackoffMax)
		}
		if !reconnected {
			go s.Close("reconnect_budget_exhausted")
			return
		}
	}
}

func (s *Session) udpReadLoop(ctx context.Context) {
	defer s.wg.Done()
	packetBuf := make([]byte, rtpMaxPacketBytes)
	pcmBuf := make([]int16, speech.OpusFrameSamples*speech.OpusChannels)

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		s.transportMu.RLock()
		conn := s.udpConn
		ciph := s.cipher
		s.transportMu.RUnlock()
		if conn == nil || ciph == nil {
			timer := time.NewTimer(25 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		_ = conn.SetReadDeadline(time.Now().Add(udpReadPollTimeout))
		n, err := conn.Read(packetBuf)
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				s.drainReadyJitterFrames()
				continue
			}
			if ctx.Err() != nil {
				return
			}
			timer := time.NewTimer(20 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		s.handleInboundPacket(packetBuf[:n], ciph, pcmBuf)
	}
}

func (s *Session) handleInboundPacket(pkt []byte, ciph *TransportCipher, pcmBuf []int16) {
	s.packetsReceived.Add(1)
	hdr, err := ParseRTPHeader(pkt)
	if err != nil {
		return
	}
	if !s.ssrcs.IsOwnerSSRC(hdr.SSRC) {
		s.packetsDroppedNonOwner.Add(1)
		return
	}
	_, davePayload, err := ciph.DecryptRTP(pkt)
	if err != nil {
		return
	}
	s.packetsDecrypted.Add(1)
	opusPayload, err := s.dave.DecryptFrame(s.ownerUserID, davePayload)
	if err != nil {
		return
	}
	if bytes.Equal(opusPayload, daveOpusSilence) {
		return
	}
	samples, err := s.decoder.Decode(opusPayload, pcmBuf)
	if err != nil || samples <= 0 {
		return
	}
	s.framesDecoded.Add(1)
	pcmBytes := int16SliceToLEBytes(pcmBuf[:samples*speech.OpusChannels])
	s.jitter.Push(hdr.Sequence, speech.AudioFrame{
		PCM16:      pcmBytes,
		SampleRate: speech.OpusSampleRate,
		Channels:   speech.OpusChannels,
		Timestamp:  s.now(),
	})
	s.drainReadyJitterFrames()
}

func (s *Session) drainReadyJitterFrames() {
	now := s.now()
	for {
		frame, ok := s.jitter.PopReady(now)
		if !ok {
			break
		}
		if frame.Gap {
			s.framesGapped.Add(1)
		}
		speechActive, finalizedPCM, finalized := s.vad.ProcessFrame(frame)
		if speechActive {
			s.touchActivity()
			if s.isPlaying.Load() {
				s.bargeInPlayback()
			}
		}
		if finalized && len(finalizedPCM) > 0 {
			s.enqueueUtterance(finalizedPCM)
		}
	}
}

func (s *Session) enqueueUtterance(pcm []byte) {
	select {
	case s.utteranceQueue <- pcm:
	default:
		select {
		case <-s.utteranceQueue:
		default:
		}
		select {
		case s.utteranceQueue <- pcm:
		default:
		}
	}
}

func (s *Session) utteranceWorker(ctx context.Context) {
	defer s.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case pcm := <-s.utteranceQueue:
			s.submitUtterance(ctx, pcm)
		}
	}
}

func (s *Session) submitUtterance(ctx context.Context, pcm []byte) {
	if s.stt == nil || s.ingress == nil || len(pcm) == 0 {
		return
	}
	wavBytes, err := EncodePCM16ToWAV(pcm, speech.OpusSampleRate, speech.OpusChannels)
	if err != nil {
		return
	}
	digestBytes := sha256.Sum256(wavBytes)
	digest := "sha256:" + hex.EncodeToString(digestBytes[:])
	durationMS := int64(len(pcm)) * 1000 / int64(speech.OpusSampleRate*speech.OpusChannels*2)
	seq := s.utteranceCounter.Add(1)
	idemKey := fmt.Sprintf("discord-live:%s:%d", s.id, seq)

	transcript, err := s.stt.Transcribe(ctx, &speech.AudioSource{
		Reader:       bytes.NewReader(wavBytes),
		SourceDigest: digest,
		MIMEType:     "audio/wav",
		FileName:     fmt.Sprintf("utterance-%d.wav", seq),
		SizeBytes:    int64(len(wavBytes)),
		DurationMS:   durationMS,
	}, &speech.TranscribeOptions{
		Language: s.notesCfg.DefaultLanguage,
		Budget: speech.BudgetContext{
			InvocationBaseID: idemKey,
			AgentID:          s.agentID,
			PrincipalID:      principal.OwnerID,
			PrincipalClass:   string(principal.ClassOwner),
		},
	})
	if err != nil {
		s.logger.WarnContext(ctx, "live voice transcription failed", "component", "discord_voice", "error", err)
		return
	}
	text := strings.TrimSpace(transcript.Text)
	if text == "" {
		return
	}
	audioMeta, err := json.Marshal(speech.AudioRef{
		Kind:         speech.PartKindAudioRef,
		SourceDigest: digest,
		MIMEType:     "audio/wav",
		DurationMS:   durationMS,
		ProviderID:   transcript.ProviderID,
		Model:        transcript.Model,
		Language:     transcript.Language,
		Trust:        "derived_untrusted",
	})
	if err != nil {
		return
	}
	source := "discord"
	if s.accountName != "" {
		source = "discord:" + s.accountName
	}
	env := &runtimeingress.IngressEnvelope{
		Source:         source,
		ConversationID: s.conversationID,
		ReplyContext:   slices.Clone(s.replyContext),
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		AgentID:        s.agentID,
		ExternalID:     idemKey,
		ReceivedAt:     s.now().UTC(),
		Parts: []runtimeingress.InputPart{{
			Text:   text,
			Audio:  audioMeta,
			Source: runtimeingress.PartSourceVoiceTranscript,
			Detail: "discord_live_voice",
		}},
	}
	if _, err := s.ingress.Accept(ctx, env); err != nil {
		s.logger.WarnContext(ctx, "live voice turn submission failed", "component", "discord_voice", "error", err)
		return
	}
	s.utterancesSubmitted.Add(1)
	s.touchActivity()
}

func (s *Session) watchdogLoop(ctx context.Context) {
	defer s.wg.Done()
	silenceTimeout := time.Duration(s.liveCfg.SilenceTimeout)
	if silenceTimeout <= 0 {
		silenceTimeout = 30 * time.Second
	}
	maxDur := time.Duration(s.liveCfg.MaxSessionDuration)
	if maxDur <= 0 {
		maxDur = time.Hour
	}
	startedAt := s.now()
	tickInterval := min(silenceTimeout/4, time.Second)
	if tickInterval < 20*time.Millisecond {
		tickInterval = 20 * time.Millisecond
	}
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.elapsedSince(startedAt) >= maxDur {
				go s.Close("max_session_duration")
				return
			}
			s.activityMu.Lock()
			lastAct := s.lastActivity
			s.activityMu.Unlock()
			if s.elapsedSince(lastAct) >= silenceTimeout {
				go s.Close("silence_timeout")
				return
			}
		}
	}
}

func (s *Session) touchActivity() {
	s.activityMu.Lock()
	s.lastActivity = s.now()
	s.activityMu.Unlock()
}

func (s *Session) elapsedSince(t time.Time) time.Duration {
	if s.hasCustomClock {
		return s.now().Sub(t)
	}
	return time.Since(t)
}

func translateCodecError(err error) error {
	if fault.HasCode(err, speech.ErrorCodeCapabilityUnavailable) {
		return wrapf(ErrorCodeCapabilityUnavailable, err, "voice-native opus codec is unavailable")
	}
	return wrapf(ErrorCodeTransportFailed, err, "opus codec operation failed")
}
