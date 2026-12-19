package talk

import (
	"context"
	"encoding/json"
	"math"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	FrameTypeAvatarViseme = "avatar.viseme"
	FrameTypeAvatarState  = "avatar.state"

	AvatarStateIdle                = "idle"
	AvatarStateListening           = "listening"
	AvatarStateThinking            = "thinking"
	AvatarStateSpeaking            = "speaking"
	AvatarStateWorkingInBackground = "working_in_background"
	AvatarStateAwaitingApproval    = "awaiting_approval"
	AvatarStateError               = "error"

	visemeMinInterval    = 50 * time.Millisecond
	visemeSampleRateHz   = 16000
	visemeDefaultProsody = "neutral"
)

type ActivityPublisher interface {
	PublishActivity(ownerID string, frame *turn.HubFrame)
}

type AvatarVisemePayload struct {
	TalkID        string  `json:"talk_id"`
	AgentID       string  `json:"agent_id"`
	GenerationID  uint64  `json:"generation_id"`
	AudioOffsetMS int64   `json:"audio_offset_ms"`
	RMS           float64 `json:"rms"`
	Viseme        string  `json:"viseme"`
	Prosody       string  `json:"prosody"`
}

type AvatarStatePayload struct {
	AgentID      string `json:"agent_id"`
	SessionID    string `json:"session_id,omitempty"`
	State        string `json:"state"`
	GenerationID uint64 `json:"generation_id,omitempty"`
	Detail       string `json:"detail,omitempty"`
}

type avatarVisemeTracker struct {
	mu          sync.Mutex
	minInterval time.Duration
	lastEmit    time.Time
	lastGen     uint64
	audioBytes  int64
}

func newAvatarVisemeTracker() *avatarVisemeTracker {
	return &avatarVisemeTracker{minInterval: visemeMinInterval}
}

func (t *avatarVisemeTracker) reset(gen uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastGen = gen
	t.lastEmit = time.Time{}
	t.audioBytes = 0
}

func (t *avatarVisemeTracker) next(now time.Time, talkID, agentID string, gen uint64, pcm16 []byte) (AvatarVisemePayload, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if gen < t.lastGen {
		return AvatarVisemePayload{}, false
	}
	if gen > t.lastGen {
		t.lastGen = gen
		t.lastEmit = time.Time{}
		t.audioBytes = 0
	}
	offsetMS := (t.audioBytes / 2 * 1000) / visemeSampleRateHz
	t.audioBytes += int64(len(pcm16))

	if !t.lastEmit.IsZero() && now.Sub(t.lastEmit) < t.minInterval {
		return AvatarVisemePayload{}, false
	}
	t.lastEmit = now

	rms, vis := classifyPCM16Viseme(pcm16)
	return AvatarVisemePayload{
		TalkID:        talkID,
		AgentID:       agentID,
		GenerationID:  gen,
		AudioOffsetMS: offsetMS,
		RMS:           rms,
		Viseme:        vis,
		Prosody:       visemeDefaultProsody,
	}, true
}

func classifyPCM16Viseme(pcm16 []byte) (rms float64, viseme string) {
	sampleCount := len(pcm16) / 2
	if sampleCount == 0 {
		return 0, "sil"
	}

	var sumSq, lowLP, midLP, lowE, midE, highE float64
	const (
		alphaLow = 0.14
		alphaMid = 0.45
	)
	for i := range sampleCount {
		rawSample := int(pcm16[2*i]) | (int(pcm16[2*i+1]) << 8)
		if rawSample >= 32768 {
			rawSample -= 65536
		}
		s := float64(rawSample) / 32768.0
		sumSq += s * s
		lowLP += alphaLow * (s - lowLP)
		midLP += alphaMid * (s - midLP)
		midBand := midLP - lowLP
		highBand := s - midLP
		lowE += lowLP * lowLP
		midE += midBand * midBand
		highE += highBand * highBand
	}
	rms = math.Sqrt(sumSq / float64(sampleCount))
	if rms > 1.0 {
		rms = 1.0
	}
	rounded := math.Round(rms*1000) / 1000
	if rms < 0.012 {
		return rounded, "sil"
	}
	total := lowE + midE + highE
	if total <= 0 {
		return rounded, "AA"
	}
	lowR := lowE / total
	midR := midE / total
	highR := highE / total
	switch {
	case highR >= 0.42:
		return rounded, "FF"
	case highR >= 0.28 && midR >= 0.25:
		return rounded, "TH"
	case lowR >= 0.58:
		return rounded, "OO"
	case midR >= 0.42:
		return rounded, "EE"
	default:
		return rounded, "AA"
	}
}

func mapTalkStateToAvatarState(state State, workRunning bool) string {
	switch state {
	case StateSpeaking:
		return AvatarStateSpeaking
	case StateListening:
		return AvatarStateListening
	case StateThinking:
		return AvatarStateThinking
	case StateWorking:
		return AvatarStateWorkingInBackground
	default:
		if workRunning {
			return AvatarStateWorkingInBackground
		}
		return AvatarStateIdle
	}
}

func (s *TalkSession) emitAvatarVisemeFromPCM(ctx context.Context, gen uint64, pcm16 []byte) {
	if s == nil || s.viseme == nil || len(pcm16) == 0 {
		return
	}
	payload, ok := s.viseme.next(s.clock(), s.id, s.agentID, gen, pcm16)
	if !ok {
		return
	}
	s.emitJSON(ctx, FrameTypeAvatarViseme, payload)
}

func (s *TalkSession) emitAvatarVisemeSilence(ctx context.Context, gen uint64) {
	if s == nil {
		return
	}
	if s.viseme != nil {
		s.viseme.reset(gen)
	}
	s.emitJSON(ctx, FrameTypeAvatarViseme, AvatarVisemePayload{
		TalkID:        s.id,
		AgentID:       s.agentID,
		GenerationID:  gen,
		AudioOffsetMS: 0,
		RMS:           0,
		Viseme:        "sil",
		Prosody:       visemeDefaultProsody,
	})
}

func (s *TalkSession) emitAvatarState(ctx context.Context, cognitiveState string, gen uint64, detail string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	sessID := s.sessionID
	s.mu.Unlock()
	payload := AvatarStatePayload{
		AgentID:      s.agentID,
		SessionID:    sessID,
		State:        cognitiveState,
		GenerationID: gen,
		Detail:       detail,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	epoch := ""
	if s.hub != nil {
		epoch = s.hub.Epoch()
	}
	frame := turn.HubFrame{
		HubEpoch:  epoch,
		Stream:    turn.HubStreamActivity,
		Type:      FrameTypeAvatarState,
		SessionID: sessID,
		Payload:   raw,
	}
	if s.activityPub != nil {
		s.activityPub.PublishActivity(s.ownerID, &frame)
		return
	}
	if s.sink != nil {
		_ = s.sink.SendJSON(ctx, &frame)
	}
}
