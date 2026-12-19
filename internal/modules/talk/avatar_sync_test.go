package talk

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type recordingActivityPub struct {
	mu     sync.Mutex
	frames []turn.HubFrame
}

func (p *recordingActivityPub) PublishActivity(_ string, frame *turn.HubFrame) {
	if frame == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.frames = append(p.frames, *frame)
}

func (p *recordingActivityPub) states() []AvatarStatePayload {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]AvatarStatePayload, 0, len(p.frames))
	for _, f := range p.frames {
		if f.Type != FrameTypeAvatarState || f.Stream != turn.HubStreamActivity {
			continue
		}
		var payload AvatarStatePayload
		if err := json.Unmarshal(f.Payload, &payload); err == nil {
			out = append(out, payload)
		}
	}
	return out
}

type recordingAvatarSink struct {
	mu     sync.Mutex
	frames []*turn.HubFrame
	audio  []AudioChunk
}

func (s *recordingAvatarSink) SendJSON(_ context.Context, frame *turn.HubFrame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := *frame
	s.frames = append(s.frames, &copied)
	return nil
}

func (s *recordingAvatarSink) SendAudio(_ context.Context, chunk AudioChunk) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audio = append(s.audio, chunk)
	return nil
}

func (s *recordingAvatarSink) visemes() []AvatarVisemePayload {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []AvatarVisemePayload{}
	for _, f := range s.frames {
		if f.Type != FrameTypeAvatarViseme || f.Stream != turn.HubStreamAudio {
			continue
		}
		var payload AvatarVisemePayload
		if err := json.Unmarshal(f.Payload, &payload); err == nil {
			out = append(out, payload)
		}
	}
	return out
}

func makeSinePCM16(freqHz float64, sampleCount int, amp float64) []byte {
	out := make([]byte, sampleCount*2)
	for i := range sampleCount {
		s := int16(amp * 32767.0 * math.Sin(2*math.Pi*freqHz*float64(i)/16000.0))
		binary.LittleEndian.PutUint16(out[2*i:2*i+2], uint16(s))
	}
	return out
}

func TestTalkAvatarVisemeAndCognitiveStateWS(t *testing.T) {
	ctx := t.Context()
	nowMu := sync.Mutex{}
	currentTime := time.Date(2026, 12, 19, 20, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return currentTime
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		currentTime = currentTime.Add(d)
		nowMu.Unlock()
	}

	sink := &recordingAvatarSink{}
	actPub := &recordingActivityPub{}

	sess := newTalkSession(&sessionConfig{
		id:           "tlk_avatar_1",
		ownerID:      "owner",
		deviceID:     "dev-1",
		sessionID:    "app/main/sess-1",
		agentID:      "main",
		mode:         ModeTwoWay,
		effectiveSTT: EffectiveServer,
		effectiveTTS: EffectiveServer,
		sink:         sink,
		activityPub:  actPub,
		clock:        clock,
	})

	lowTone := makeSinePCM16(220, 320, 0.7)
	highTone := makeSinePCM16(4200, 320, 0.7)

	for i := range 10 {
		sess.handleLiveEvent(ctx, &multimodal.LiveEvent{
			Kind:         multimodal.LiveEventAudioOut,
			GenerationID: 1,
			Audio: &multimodal.PCM16Frame{
				PCM16: lowTone,
				Seq:   uint32(i + 1),
			},
		})
		advance(10 * time.Millisecond)
	}

	visemes := sink.visemes()
	if len(visemes) != 2 {
		t.Fatalf("expected <=20Hz rate limit to emit 2 viseme frames over 100ms, got %d", len(visemes))
	}
	for _, v := range visemes {
		if v.GenerationID != 1 || v.TalkID != "tlk_avatar_1" || v.AgentID != "main" {
			t.Fatalf("unexpected viseme metadata: %+v", v)
		}
		if v.Viseme == "sil" || v.RMS <= 0 {
			t.Fatalf("expected active speech viseme for 220Hz tone, got %+v", v)
		}
	}

	advance(60 * time.Millisecond)
	sess.handleLiveEvent(ctx, &multimodal.LiveEvent{
		Kind:         multimodal.LiveEventAudioOut,
		GenerationID: 1,
		Audio: &multimodal.PCM16Frame{
			PCM16: highTone,
			Seq:   11,
		},
	})
	visemes = sink.visemes()
	if len(visemes) != 3 || visemes[2].Viseme != "FF" {
		t.Fatalf("expected high-frequency fricative viseme FF, got %+v", visemes)
	}

	if err := sess.HandleBargeIn(ctx, &BargeInPayload{
		TalkID:       "tlk_avatar_1",
		GenerationID: 1,
		Action:       BargeInInterruptSpeech,
	}); err != nil {
		t.Fatalf("HandleBargeIn: %v", err)
	}
	visemes = sink.visemes()
	last := visemes[len(visemes)-1]
	if last.Viseme != "sil" || last.RMS != 0 || last.GenerationID != 2 {
		t.Fatalf("expected immediate silence viseme with bumped generation_id=2 after barge-in, got %+v", last)
	}

	sess.emitState(ctx, StateStandby, 2, "", false)
	sess.emitState(ctx, StateListening, 2, "", false)
	sess.emitState(ctx, StateThinking, 2, "", false)
	sess.emitState(ctx, StateSpeaking, 2, "", false)
	sess.emitState(ctx, StateWorking, 2, "code_execute", true)
	sess.emitWorkerStatus(ctx, "call_1", 2, "shell_exec", WorkerStateAwaitingApproval, "approval needed")
	sess.emitError(ctx, "provider_timeout", "timed out", FallbackTextOnly)

	seen := map[string]bool{}
	for _, st := range actPub.states() {
		seen[st.State] = true
	}
	wantStates := []string{
		AvatarStateIdle,
		AvatarStateListening,
		AvatarStateThinking,
		AvatarStateSpeaking,
		AvatarStateWorkingInBackground,
		AvatarStateAwaitingApproval,
		AvatarStateError,
	}
	for _, want := range wantStates {
		if !seen[want] {
			t.Fatalf("expected avatar.state %q on HubStreamActivity, got %+v", want, seen)
		}
	}
}
