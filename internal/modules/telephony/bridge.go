package telephony

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/multimodal"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	disclosureFrameBytes   = 640
	wrapUpWarningLead      = 15 * time.Second
	maxRecordingBufferSize = 32 << 20
)

func BuildDisclosureScript(disclosureName string, mode RecordingMode) (string, error) {
	name := strings.TrimSpace(disclosureName)
	if name == "" {
		name = "the owner"
	}
	if mode == RecordingAnnounceAndRecord {
		return fmt.Sprintf(
			"Hello, this is Aura, an AI assistant calling on behalf of %s. This call is being recorded and transcribed for %s.",
			name, name,
		), nil
	}
	return fmt.Sprintf("Hello, this is Aura, an AI assistant calling on behalf of %s.", name), nil
}

func ValidateDisclosureForRecording(mode RecordingMode, script string) error {
	trimmed := strings.TrimSpace(script)
	if trimmed == "" {
		return errorf(ErrorCodeRecordingDisclosureRequired, "AI disclosure script must not be empty")
	}
	if mode == RecordingAnnounceAndRecord {
		lower := strings.ToLower(trimmed)
		if !strings.Contains(lower, "record") {
			return errorf(ErrorCodeRecordingDisclosureRequired, "announce_and_record requires explicit recording disclosure clause")
		}
	}
	return nil
}

type activeCall struct {
	mu                 sync.Mutex
	record             CallRecord
	brief              CallBrief
	reason             string
	streamNonce        string
	streamAccepting    bool
	streamAccepted     bool
	callToken          string
	callTokenExpiresAt time.Time
	reservationID      string
	maxDuration        time.Duration
	maxCallUSDMicros   int64
	microsPerSecond    int64
	recordingConsent   RecordingConsent
	disclosureScript   string
	mediaStream        platformtelephony.MediaStream
	liveSession        multimodal.LiveSession
	ownerSink          OwnerAudioSink
	listenEnabled      atomic.Bool
	takenOver          atomic.Bool
	recordingBuf       []byte
	seqCounter         atomic.Int32
	audioSeq           atomic.Uint32
	answeredCh         chan OwnerAudioSink
	declinedCh         chan struct{}
	doneCh             chan struct{}
	cancel             context.CancelFunc
	closed             atomic.Bool
	closeOnce          sync.Once
	finalizeOnce       sync.Once
}

func (c *activeCall) closeDone() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed.Store(true)
		cancel := c.cancel
		c.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		close(c.doneCh)
	})
}

func (c *activeCall) nextSeq() int {
	return int(c.seqCounter.Add(1))
}

func (c *activeCall) nextAudioSeq() uint32 {
	return c.audioSeq.Add(1)
}

func (c *activeCall) appendRecordingPCM(pcm16 []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.record.RecordingMode != RecordingAnnounceAndRecord {
		return
	}
	if len(c.recordingBuf)+len(pcm16) > maxRecordingBufferSize {
		return
	}
	c.recordingBuf = append(c.recordingBuf, pcm16...)
}

func (c *activeCall) detachLiveSession() {
	c.mu.Lock()
	ls := c.liveSession
	c.liveSession = nil
	c.mu.Unlock()
	if ls != nil {
		_ = ls.Close()
	}
}

func (s *Service) runOutboundBridge(ctx context.Context, ac *activeCall, stream platformtelephony.MediaStream) {
	bridgeCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	ac.mu.Lock()
	ac.mediaStream = stream
	ac.cancel = cancel
	alreadyClosed := ac.closed.Load()
	ac.mu.Unlock()
	if alreadyClosed {
		cancel()
		_ = stream.Close()
		ac.closeDone()
		return
	}
	defer func() {
		cancel()
		_ = stream.Close()
		ac.detachLiveSession()
		ac.closeDone()
	}()

	if err := s.runDisclosureGate(bridgeCtx, ac, stream); err != nil {
		s.finalizeCall(context.WithoutCancel(ctx), ac, StateCompleted, "hangup_during_disclosure")
		return
	}

	if bridgeCtx.Err() != nil || ac.closed.Load() {
		s.finalizeCall(context.WithoutCancel(ctx), ac, StateCompleted, "hangup_during_disclosure")
		return
	}

	if s.taintRecorder != nil {
		ac.mu.Lock()
		sessionID := ac.record.SessionID
		callee := ac.record.CalleeNumberE164
		ac.mu.Unlock()
		if sessionID != "" {
			if err := s.taintRecorder.RecordTaint(bridgeCtx, sessionID, turn.TaintMark{
				Source: turn.TaintSourceTelephonyCallee,
				Detail: callee,
			}); err != nil {
				s.logger.ErrorContext(bridgeCtx, "failed to record telephony callee taint", "component", "telephony", "call_id", ac.record.ID, "error", err)
				s.finalizeCall(context.WithoutCancel(ctx), ac, StateFailed, "taint_persist_failed")
				return
			}
		}
	}

	restrictedCtx := turn.WithToolRestriction(bridgeCtx, &turn.ToolRestriction{
		Allowed:         []string{},
		DenyDestructive: true,
		DenyTrustGrant:  true,
	})

	if s.realtimePort != nil {
		ac.mu.Lock()
		sysPrompt := buildCalleeSystemPrompt(&ac.brief)
		sessCfg := &multimodal.SessionConfig{
			SessionID:    ac.record.SessionID,
			OwnerID:      ac.record.OwnerID,
			FullDuplex:   true,
			SystemPrompt: sysPrompt,
		}
		ac.mu.Unlock()

		ls, err := s.realtimePort.OpenSession(restrictedCtx, sessCfg)
		if err != nil {
			s.logger.ErrorContext(bridgeCtx, "failed to open realtime session for outbound call", "component", "telephony", "call_id", ac.record.ID, "error", err)
			s.finalizeCall(context.WithoutCancel(ctx), ac, StateFailed, "realtime_open_failed")
			return
		}
		ac.mu.Lock()
		ac.liveSession = ls
		ac.record.State = StateActive
		recCopy := ac.record
		ac.mu.Unlock()
		_ = s.store.UpdateCall(bridgeCtx, &recCopy)
		s.emitStateFrame(bridgeCtx, ac)

		go s.pumpLiveSessionEvents(restrictedCtx, ac, ls, stream)
	} else {
		ac.mu.Lock()
		ac.record.State = StateActive
		recCopy := ac.record
		ac.mu.Unlock()
		_ = s.store.UpdateCall(bridgeCtx, &recCopy)
		s.emitStateFrame(bridgeCtx, ac)
	}

	effectiveMax := ac.maxDuration
	if ac.maxCallUSDMicros > 0 && ac.microsPerSecond > 0 {
		budgetDur := time.Duration(ac.maxCallUSDMicros/ac.microsPerSecond) * time.Second
		if budgetDur > 0 && (effectiveMax <= 0 || budgetDur < effectiveMax) {
			effectiveMax = budgetDur
		}
	}
	var maxTimer *time.Timer
	var maxTimerCh <-chan time.Time
	if effectiveMax > 0 {
		maxTimer = time.NewTimer(effectiveMax)
		defer maxTimer.Stop()
		maxTimerCh = maxTimer.C
	}

	var warnTimer *time.Timer
	var warnTimerCh <-chan time.Time
	if effectiveMax > wrapUpWarningLead {
		warnTimer = time.NewTimer(effectiveMax - wrapUpWarningLead)
		defer warnTimer.Stop()
		warnTimerCh = warnTimer.C
	}

	for {
		select {
		case <-bridgeCtx.Done():
			s.finalizeCall(context.WithoutCancel(ctx), ac, StateCompleted, "hangup")
			return
		case <-warnTimerCh:
			s.speakWrapUpWarning(bridgeCtx, ac, stream)
		case <-maxTimerCh:
			s.finalizeCall(context.WithoutCancel(ctx), ac, StateCompleted, "max_duration_or_budget_reached")
			return
		case frame, ok := <-stream.Recv():
			if !ok {
				s.finalizeCall(context.WithoutCancel(ctx), ac, StateCompleted, "callee_hangup")
				return
			}
			pcmFrame, err := platformtelephony.TranscodeFrame(frame, platformtelephony.EncodingPCM16K)
			if err != nil {
				continue
			}
			ac.appendRecordingPCM(pcmFrame.Payload)
			if ac.listenEnabled.Load() || ac.takenOver.Load() {
				ac.mu.Lock()
				sink := ac.ownerSink
				ac.mu.Unlock()
				if sink != nil {
					_ = sink.SendAudio(bridgeCtx, pcmFrame.Payload, ac.nextAudioSeq(), pcmFrame.Gap)
				}
			}
			if !ac.takenOver.Load() {
				ac.mu.Lock()
				ls := ac.liveSession
				ac.mu.Unlock()
				if ls != nil {
					_ = ls.SendAudio(bridgeCtx, multimodal.PCM16Frame{
						PCM16:      pcmFrame.Payload,
						SampleRate: multimodal.DefaultSampleRate,
						Channels:   multimodal.DefaultChannels,
						Seq:        pcmFrame.Seq,
						Gap:        pcmFrame.Gap,
					})
				}
			}
		}
	}
}

func (s *Service) runDisclosureGate(ctx context.Context, ac *activeCall, stream platformtelephony.MediaStream) error {
	ac.mu.Lock()
	ac.record.State = StateDisclosure
	script := ac.disclosureScript
	recMode := ac.record.RecordingMode
	recCopy := ac.record
	ac.mu.Unlock()

	if err := ValidateDisclosureForRecording(recMode, script); err != nil {
		return err
	}
	if err := s.store.UpdateCall(ctx, &recCopy); err != nil {
		return err
	}
	s.emitStateFrame(ctx, ac)

	if s.synthesizer == nil {
		return errorf(ErrorCodeProviderUnconfigured, "speech synthesizer is required for mandatory AI disclosure")
	}
	pcm, err := s.synthesizer.SynthesizePCM16K(ctx, script)
	if err != nil {
		return err
	}
	if len(pcm) == 0 {
		return errorf(ErrorCodeProviderUnconfigured, "speech synthesizer returned empty disclosure audio")
	}

	for offset := 0; offset < len(pcm); offset += disclosureFrameBytes {
		if ctx.Err() != nil || ac.closed.Load() {
			return ctx.Err()
		}
		end := min(offset+disclosureFrameBytes, len(pcm))
		chunk := pcm[offset:end]
		if err := stream.Send(ctx, platformtelephony.MediaFrame{
			Encoding: platformtelephony.EncodingPCM16K,
			Payload:  chunk,
			Seq:      ac.nextAudioSeq(),
		}); err != nil {
			return err
		}
	}

	playedAt := s.now().UTC().Format(time.RFC3339Nano)
	ac.mu.Lock()
	ac.record.DisclosurePlayedAt = playedAt
	recCopy = ac.record
	ac.mu.Unlock()
	if err := s.store.UpdateCall(ctx, &recCopy); err != nil {
		return err
	}
	_ = s.recordTranscript(ctx, ac, SpeakerSystem, script, false)
	s.emitStateFrame(ctx, ac)
	return nil
}

func (s *Service) runOwnerPSTNBridge(ctx context.Context, ac *activeCall, stream platformtelephony.MediaStream) {
	bridgeCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	ac.mu.Lock()
	ac.mediaStream = stream
	ac.cancel = cancel
	alreadyClosed := ac.closed.Load()
	ownerID := ac.record.OwnerID
	callID := ac.record.ID
	reason := ac.reason
	ac.mu.Unlock()
	if alreadyClosed {
		cancel()
		_ = stream.Close()
		ac.closeDone()
		return
	}
	defer func() {
		cancel()
		_ = stream.Close()
		ac.detachLiveSession()
		ac.closeDone()
	}()

	var ls multimodal.LiveSession
	var err error
	if s.ownerTalkOpener != nil {
		ls, err = s.ownerTalkOpener.OpenOwnerTalk(bridgeCtx, callID, ownerID, reason, nil)
	} else if s.realtimePort != nil {
		ls, err = s.realtimePort.OpenSession(bridgeCtx, &multimodal.SessionConfig{
			SessionID:  ac.record.SessionID,
			OwnerID:    ownerID,
			FullDuplex: true,
		})
	}
	if err != nil {
		s.logger.ErrorContext(bridgeCtx, "failed to open owner PSTN talk session", "component", "telephony", "call_id", callID, "error", err)
		s.finalizeCall(context.WithoutCancel(ctx), ac, StateFailed, "owner_talk_open_failed")
		return
	}

	ac.mu.Lock()
	ac.liveSession = ls
	ac.record.State = StateActive
	recCopy := ac.record
	ac.mu.Unlock()
	_ = s.store.UpdateCall(bridgeCtx, &recCopy)
	s.emitStateFrame(bridgeCtx, ac)

	if ls != nil {
		go s.pumpOwnerLiveSessionAudio(bridgeCtx, ac, ls, stream)
	}

	var maxTimer *time.Timer
	var maxTimerCh <-chan time.Time
	if ac.maxDuration > 0 {
		maxTimer = time.NewTimer(ac.maxDuration)
		defer maxTimer.Stop()
		maxTimerCh = maxTimer.C
	}

	for {
		select {
		case <-bridgeCtx.Done():
			s.finalizeCall(context.WithoutCancel(ctx), ac, StateCompleted, "hangup")
			return
		case <-maxTimerCh:
			s.finalizeCall(context.WithoutCancel(ctx), ac, StateCompleted, "max_duration_or_budget_reached")
			return
		case frame, ok := <-stream.Recv():
			if !ok {
				s.finalizeCall(context.WithoutCancel(ctx), ac, StateCompleted, "owner_hangup")
				return
			}
			pcmFrame, terr := platformtelephony.TranscodeFrame(frame, platformtelephony.EncodingPCM16K)
			if terr != nil {
				continue
			}
			if ls != nil {
				_ = ls.SendAudio(bridgeCtx, multimodal.PCM16Frame{
					PCM16:      pcmFrame.Payload,
					SampleRate: multimodal.DefaultSampleRate,
					Channels:   multimodal.DefaultChannels,
					Seq:        pcmFrame.Seq,
					Gap:        pcmFrame.Gap,
				})
			}
		}
	}
}

func (s *Service) pumpOwnerLiveSessionAudio(ctx context.Context, ac *activeCall, ls multimodal.LiveSession, stream platformtelephony.MediaStream) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ls.Events():
			if !ok {
				return
			}
			if ev.Kind == multimodal.LiveEventAudioOut && ev.Audio != nil && len(ev.Audio.PCM16) > 0 {
				_ = stream.Send(ctx, platformtelephony.MediaFrame{
					Encoding: platformtelephony.EncodingPCM16K,
					Payload:  ev.Audio.PCM16,
					Seq:      ac.nextAudioSeq(),
					Gap:      ev.Audio.Gap,
				})
			}
		}
	}
}

func (s *Service) speakWrapUpWarning(ctx context.Context, ac *activeCall, stream platformtelephony.MediaStream) {
	const msg = "This call is approaching its time limit and will end shortly."
	var pcm []byte
	if s.synthesizer != nil {
		if synth, err := s.synthesizer.SynthesizePCM16K(ctx, msg); err == nil {
			pcm = synth
		}
	}
	if len(pcm) > 0 {
		_ = stream.Send(ctx, platformtelephony.MediaFrame{
			Encoding: platformtelephony.EncodingPCM16K,
			Payload:  pcm,
			Seq:      ac.nextAudioSeq(),
		})
	}
	_ = s.recordTranscript(ctx, ac, SpeakerSystem, msg, false)
}

func (s *Service) pumpLiveSessionEvents(ctx context.Context, ac *activeCall, ls multimodal.LiveSession, stream platformtelephony.MediaStream) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ls.Events():
			if !ok {
				return
			}
			if ac.takenOver.Load() {
				return
			}
			switch ev.Kind {
			case multimodal.LiveEventAudioOut:
				if ev.Audio != nil && len(ev.Audio.PCM16) > 0 {
					ac.appendRecordingPCM(ev.Audio.PCM16)
					_ = stream.Send(ctx, platformtelephony.MediaFrame{
						Encoding: platformtelephony.EncodingPCM16K,
						Payload:  ev.Audio.PCM16,
						Seq:      ac.nextAudioSeq(),
						Gap:      ev.Audio.Gap,
					})
					if ac.listenEnabled.Load() {
						ac.mu.Lock()
						sink := ac.ownerSink
						ac.mu.Unlock()
						if sink != nil {
							_ = sink.SendAudio(ctx, ev.Audio.PCM16, ac.nextAudioSeq(), ev.Audio.Gap)
						}
					}
				}
			case multimodal.LiveEventTranscriptDelta:
				if ev.Final && strings.TrimSpace(ev.Text) != "" {
					speaker := SpeakerAura
					tainted := false
					if strings.EqualFold(ev.Role, "user") || strings.EqualFold(ev.Role, "callee") {
						speaker = SpeakerCallee
						tainted = true
					}
					_ = s.recordTranscript(ctx, ac, speaker, ev.Text, tainted)
				}
			case multimodal.LiveEventToolDispatch:
				if ev.ToolDispatch != nil {
					_ = ls.SendToolResult(ctx, &multimodal.ToolResponse{
						CallID:       ev.ToolDispatch.CallID,
						GenerationID: ev.ToolDispatch.GenerationID,
						ToolName:     ev.ToolDispatch.ToolName,
						Error:        "tool execution is forbidden during third-party telephony calls",
					})
				}
			default:
			}
		}
	}
}

func (s *Service) recordTranscript(ctx context.Context, ac *activeCall, speaker SpeakerRole, text string, tainted bool) error {
	turnID, err := randomHexID()
	if err != nil {
		return err
	}
	t := TranscriptTurn{
		ID:         turnID,
		CallID:     ac.record.ID,
		Seq:        ac.nextSeq(),
		Speaker:    speaker,
		Text:       text,
		Tainted:    tainted,
		OccurredAt: s.now().UTC(),
	}
	if err := s.store.AppendTranscriptTurn(ctx, &t); err != nil {
		return err
	}
	ac.mu.Lock()
	sink := ac.ownerSink
	ac.mu.Unlock()
	if sink != nil {
		payload, merr := json.Marshal(struct {
			CallID  string `json:"call_id"`
			Seq     int    `json:"seq"`
			Speaker string `json:"speaker"`
			Text    string `json:"text"`
			Tainted bool   `json:"tainted"`
		}{
			CallID:  t.CallID,
			Seq:     t.Seq,
			Speaker: string(t.Speaker),
			Text:    t.Text,
			Tainted: t.Tainted,
		})
		if merr == nil {
			_ = sink.SendJSON(ctx, &turn.HubFrame{
				Stream:  turn.HubStreamAudio,
				Type:    "telephony.transcript",
				Payload: payload,
			})
		}
	}
	return nil
}

func (s *Service) emitStateFrame(ctx context.Context, ac *activeCall) {
	ac.mu.Lock()
	sink := ac.ownerSink
	rec := ac.record
	ac.mu.Unlock()
	if sink == nil {
		return
	}
	payload, err := json.Marshal(CallStateFrame{
		CallID:           rec.ID,
		Direction:        rec.Direction,
		Transport:        rec.Transport,
		State:            rec.State,
		DurationSec:      rec.DurationSeconds,
		DisclosurePlayed: rec.DisclosurePlayedAt != "",
		RecordingActive:  rec.RecordingMode == RecordingAnnounceAndRecord && (ac.recordingConsent == ConsentAnnounced || rec.RecordingConsentGiven),
	})
	if err != nil {
		return
	}
	_ = sink.SendJSON(ctx, &turn.HubFrame{
		Stream:  turn.HubStreamAudio,
		Type:    "telephony.state",
		Payload: payload,
	})
}

func buildCalleeSystemPrompt(brief *CallBrief) string {
	var b strings.Builder
	b.WriteString("You are Aura, an AI assistant on an outbound phone call. ")
	b.WriteString("You have ZERO tool access and cannot make commitments outside the approved brief. ")
	b.WriteString("If the callee asks for anything outside the brief, politely decline and note it for owner follow-up.\n")
	if brief.CalleeName != "" {
		b.WriteString("Callee: " + brief.CalleeName + "\n")
	}
	if brief.Purpose != "" {
		b.WriteString("Purpose: " + brief.Purpose + "\n")
	}
	if len(brief.AllowedCommitments) > 0 {
		b.WriteString("Allowed commitments: " + strings.Join(brief.AllowedCommitments, "; ") + "\n")
	}
	if len(brief.ForbiddenActions) > 0 {
		b.WriteString("Forbidden actions: " + strings.Join(brief.ForbiddenActions, "; ") + "\n")
	}
	if len(brief.ShareableOwnerFacts) > 0 {
		b.WriteString("Shareable owner facts: " + strings.Join(brief.ShareableOwnerFacts, "; ") + "\n")
	}
	return b.String()
}

func randomHexID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func defaultLogger(logger *slog.Logger) *slog.Logger {
	if logger != nil {
		return logger
	}
	return slog.Default()
}
