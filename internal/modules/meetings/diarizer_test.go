package meetings

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func synthSinePCM16(freqHz float64, durationMS int) []byte {
	samples := pcm16SampleRate * durationMS / 1000
	buf := make([]byte, samples*2)
	for i := range samples {
		v := int16(12000 * math.Sin(2*math.Pi*freqHz*float64(i)/float64(pcm16SampleRate)))
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(v))
	}
	return buf
}

func TestNonBiometricDiarizationAndUnclearMarking(t *testing.T) {
	diarizer := NewAcousticDiarizer()

	ownerLabel, isOwner := diarizer.AssignSpeaker(t.Context(), "mtg-1", &DiarizedAudioFrame{
		Frame:   speech.AudioFrame{PCM16: synthSinePCM16(300, 100), SampleRate: 16000, Channels: 2},
		Channel: 0,
	})
	if ownerLabel != "Owner" || !isOwner {
		t.Fatalf("expected channel 0 to be Owner, got label=%q isOwner=%v", ownerLabel, isOwner)
	}

	remote1, isOwner1 := diarizer.AssignSpeaker(t.Context(), "mtg-1", &DiarizedAudioFrame{
		Frame:   speech.AudioFrame{PCM16: synthSinePCM16(250, 100), SampleRate: 16000, Channels: 2},
		Channel: 1,
	})
	if remote1 != "Remote 1" || isOwner1 {
		t.Fatalf("expected channel 1 first remote to be Remote 1, got label=%q isOwner=%v", remote1, isOwner1)
	}

	remote2, _ := diarizer.AssignSpeaker(t.Context(), "mtg-1", &DiarizedAudioFrame{
		Frame:   speech.AudioFrame{PCM16: synthSinePCM16(2800, 100), SampleRate: 16000, Channels: 2},
		Channel: 1,
	})
	if remote2 != "Remote 2" {
		t.Fatalf("expected distinct acoustic cluster Remote 2, got %q", remote2)
	}

	diarizer.ResetSession("mtg-1")
	diarizer.mu.Lock()
	_, stillPresent := diarizer.sessions["mtg-1"]
	diarizer.mu.Unlock()
	if stillPresent {
		t.Fatalf("expected ephemeral diarization state to be discarded on ResetSession")
	}

	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	lowConfSTT := &stubSTTPort{providerID: "whisper-local", text: "mumbled budget", confidence: 0.25}
	router := NewSTTRouter(&STTRouterOptions{
		LocalSTT:             lowConfSTT,
		LocalProviderID:      "whisper-local",
		MinSegmentConfidence: 0.45,
	})
	capture := &recordingCaptureProvider{mode: CaptureModeLocalDevice}
	wireLLM := &wireCapturingLLM{
		name:      "local-llm",
		replyText: `{"executive_summary":"Reviewed budget","decisions":[],"open_questions":[],"action_items":[],"followup_drafts":[]}`,
	}
	synth, err := NewLLMSynthesizer(&LLMSynthesizerOptions{LocalLLM: wireLLM})
	if err != nil {
		t.Fatalf("NewLLMSynthesizer: %v", err)
	}
	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceOptions{
		Config:       cfg,
		Store:        store,
		LocalCapture: capture,
		STTRouter:    router,
		Diarizer:     diarizer,
		Synthesizer:  synth,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	m, err := svc.StartMeeting(t.Context(), &StartMeetingRequest{
		OwnerID:     "owner-1",
		Title:       "Budget Sync",
		CaptureMode: CaptureModeLocalDevice,
		DeviceID:    "dev-1",
		Consent: ConsentAttestation{
			JurisdictionMode:     JurisdictionAllParty,
			ParticipantsNotified: true,
			AllPartyConfirmed:    true,
			DisclosureMethod:     DisclosureVerbalRoom,
		},
	})
	if err != nil {
		t.Fatalf("StartMeeting: %v", err)
	}

	seg, ok, err := svc.IngestAudioFrame(t.Context(), "owner-1", m.ID, &DiarizedAudioFrame{
		Frame:   speech.AudioFrame{PCM16: synthSinePCM16(300, 100), SampleRate: 16000, Channels: 2},
		Channel: 1,
	}, true)
	if err != nil || !ok {
		t.Fatalf("IngestAudioFrame: ok=%v err=%v", ok, err)
	}
	if !seg.Unclear || !strings.HasPrefix(seg.Text, "[unclear") {
		t.Fatalf("expected low-confidence segment to be marked unclear, got unclear=%v text=%q", seg.Unclear, seg.Text)
	}

	renamed, err := svc.RenameSpeaker(t.Context(), "owner-1", m.ID, "Remote 1", "Sarah Chen")
	if err != nil || renamed.DisplayName != "Sarah Chen" {
		t.Fatalf("RenameSpeaker: sp=%+v err=%v", renamed, err)
	}

	stopRes, err := svc.StopMeeting(t.Context(), "owner-1", m.ID, StopReasonNormal)
	if err != nil {
		t.Fatalf("StopMeeting: %v", err)
	}
	if stopRes.Note == nil || len(stopRes.Note.UnclearPassages) != 1 {
		t.Fatalf("expected 1 unclear passage in post-meeting synthesis, got %+v", stopRes.Note)
	}
}
