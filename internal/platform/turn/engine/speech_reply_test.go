package runtimeengine

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/turn/turntest"
)

type stubSpeechSynthesizer struct {
	calls   atomic.Int32
	lastReq *SpeechReplyRequest
	audio   *runtimechannelhost.AudioAttachment
	err     error
}

func (s *stubSpeechSynthesizer) MaybeSynthesizeReply(_ context.Context, req *SpeechReplyRequest) (*runtimechannelhost.AudioAttachment, error) {
	s.calls.Add(1)
	cp := *req
	s.lastReq = &cp
	return s.audio, s.err
}

type stubDeliveryChannel struct {
	name     string
	calls    atomic.Int32
	failOnce atomic.Bool
	lastReq  *runtimechannelhost.DeliveryRequest
}

func (c *stubDeliveryChannel) ChannelName() string { return c.name }
func (c *stubDeliveryChannel) Start(context.Context, runtimeingress.IngressSink) error {
	return nil
}
func (c *stubDeliveryChannel) Health(context.Context) runtimechannelhost.ChannelHealth {
	return runtimechannelhost.ChannelHealth{Status: runtimechannelhost.ChannelHealthy}
}
func (c *stubDeliveryChannel) Deliver(_ context.Context, req *runtimechannelhost.DeliveryRequest) (runtimechannelhost.ProviderReceipt, error) {
	c.calls.Add(1)
	cp := *req
	c.lastReq = &cp
	if c.failOnce.CompareAndSwap(true, false) {
		return runtimechannelhost.ProviderReceipt{}, errors.New("transient channel failure")
	}
	return runtimechannelhost.ProviderReceipt{ProviderID: c.name, ExternalID: "msg-1"}, nil
}

func TestPlanDeliveryAttachesAudioWithoutMutatingFinal(t *testing.T) {
	ch := &stubDeliveryChannel{name: "telegram:bot"}
	eng := &Engine{adapters: []runtimechannelhost.ChannelPort{ch}}
	req := &turn.TurnRequest{
		TurnID:       "turn-1",
		SessionID:    "sess-1",
		Origin:       turn.Origin("telegram:bot"),
		ReplyContext: json.RawMessage(`{"chat_id":42}`),
	}
	audio := &runtimechannelhost.AudioAttachment{
		ArtifactID:  "art_tts_1",
		MIMEType:    "audio/ogg",
		FileName:    "reply.ogg",
		DurationMS:  2100,
		AsVoiceNote: true,
	}
	final := &finalMessage{
		Kind:  finalAnswer,
		Parts: []string{"Hello from Aura"},
		Audio: audio,
	}
	planned, err := eng.planDelivery(req, final)
	if err != nil {
		t.Fatalf("planDelivery: %v", err)
	}
	if len(planned.request.Parts) != 1 || planned.request.Parts[0].Audio == nil {
		t.Fatalf("planned parts = %+v, want audio attachment", planned.request.Parts)
	}
	if planned.request.Parts[0].Audio.ArtifactID != "art_tts_1" {
		t.Fatalf("artifact_id = %q, want art_tts_1", planned.request.Parts[0].Audio.ArtifactID)
	}
	if planned.request.Parts[0].Audio.FallbackText != "Hello from Aura" {
		t.Fatalf("fallback_text = %q, want Hello from Aura", planned.request.Parts[0].Audio.FallbackText)
	}
	if audio.FallbackText != "" {
		t.Fatal("planDelivery mutated caller AudioAttachment")
	}
}

func TestHasInboundVoiceAndRunSpeechReply(t *testing.T) {
	synth := &stubSpeechSynthesizer{
		audio: &runtimechannelhost.AudioAttachment{
			ArtifactID: "art_voice_out",
			MIMEType:   "audio/ogg",
		},
	}
	eng := &Engine{
		deps: Deps{SpeechReplySynthesizer: synth},
	}
	req := &turn.TurnRequest{
		TurnID:       "turn-voice",
		SessionID:    "sess-voice",
		Origin:       turn.Origin("telegram:bot"),
		ReplyContext: json.RawMessage(`{"chat_id":1}`),
		Parts: []runtimeingress.InputPart{{
			Text:   "spoken question",
			Audio:  json.RawMessage(`{"kind":"audio_ref.v1","artifact_id":"art_in"}`),
			Source: turn.PartSourceVoiceTranscript,
		}},
	}
	final := &finalMessage{Kind: finalAnswer, Parts: []string{"spoken answer"}}
	rec := eng.runSpeechReply(t.Context(), req, final)
	if rec.Failed || rec.Audio == nil || rec.Audio.ArtifactID != "art_voice_out" {
		t.Fatalf("runSpeechReply = %+v", rec)
	}
	if synth.lastReq == nil || !synth.lastReq.InboundVoice {
		t.Fatalf("InboundVoice = false, want true")
	}
	if synth.calls.Load() != 1 {
		t.Fatalf("synth calls = %d, want 1", synth.calls.Load())
	}
}

func TestDurableSpeechReplyJournalsOnceAndDeliversAudio(t *testing.T) {
	synth := &stubSpeechSynthesizer{
		audio: &runtimechannelhost.AudioAttachment{
			ArtifactID:  "art_tts_once",
			MIMEType:    "audio/ogg",
			FileName:    "reply.ogg",
			DurationMS:  1500,
			AsVoiceNote: true,
		},
	}
	ch := &stubDeliveryChannel{name: "discord:bot"}
	rig := newDurableHostRig(t, Deps{
		Config:                 testLimits(4, 16),
		Channels:               []runtimechannelhost.ChannelPort{ch},
		SpeechReplySynthesizer: synth,
	}, turntest.NewFakeExecutor([]turntest.FakeStep{textStep("hello voice")}))
	mustCreateSession(t, rig.db, "channel:333")
	rig.startHost()

	req := channelTurnRequest("channel:333", "turn-voice-durable")
	req.Origin = turn.Origin("discord:bot")
	req.Parts = []runtimeingress.InputPart{{
		Text:   "voice prompt",
		Audio:  json.RawMessage(`{"kind":"audio_ref.v1","artifact_id":"art_in_1"}`),
		Source: turn.PartSourceVoiceTranscript,
		Detail: "voice",
	}}
	outcome := callTurn(context.WithoutCancel(t.Context()), rig.engine, req)
	select {
	case <-outcome:
	case <-time.After(hostRigTimeout):
		t.Fatal("the turn never ended")
	}

	if synth.calls.Load() != 1 {
		t.Fatalf("synthesizer calls = %d, want 1", synth.calls.Load())
	}
	if synth.lastReq == nil || !synth.lastReq.InboundVoice {
		t.Fatal("InboundVoice was lost across durable descriptor persistence")
	}
	if ch.lastReq == nil || len(ch.lastReq.Parts) == 0 || ch.lastReq.Parts[0].Audio == nil {
		t.Fatalf("delivered request missing audio: %+v", ch.lastReq)
	}
	if ch.lastReq.Parts[0].Audio.ArtifactID != "art_tts_once" {
		t.Fatalf("delivered audio artifact = %q, want art_tts_once", ch.lastReq.Parts[0].Audio.ArtifactID)
	}
	records := actionRecordsOf(t, rig.db, req.TurnID, speechReplyAction)
	if len(records) != 1 {
		t.Fatalf("speech_reply journal records = %d, want 1", len(records))
	}
}
