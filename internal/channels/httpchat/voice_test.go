package httpchat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/speech"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type stubHTTPSTT struct {
	text string
	lang string
	err  error
}

func (s *stubHTTPSTT) Transcribe(_ context.Context, src *speech.AudioSource, _ *speech.TranscribeOptions) (*speech.Transcript, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &speech.Transcript{
		Text:         s.text,
		Language:     s.lang,
		DurationMS:   src.DurationMS,
		ProviderID:   "test-stt",
		Model:        "whisper-test",
		SourceDigest: src.SourceDigest,
		ArtifactID:   src.ArtifactID,
	}, nil
}

func minimalOggOpusFixture() []byte {
	var buf bytes.Buffer
	writePage := func(headerType byte, granule uint64, seq uint32, payload []byte) {
		buf.WriteString("OggS")
		buf.WriteByte(0)
		buf.WriteByte(headerType)
		_ = binary.Write(&buf, binary.LittleEndian, granule)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(1))
		_ = binary.Write(&buf, binary.LittleEndian, seq)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
		buf.WriteByte(1)
		buf.WriteByte(byte(len(payload)))
		buf.Write(payload)
	}
	opusHead := make([]byte, 19)
	copy(opusHead, "OpusHead")
	opusHead[8] = 1
	opusHead[9] = 1
	binary.LittleEndian.PutUint16(opusHead[10:12], 312)
	binary.LittleEndian.PutUint32(opusHead[12:16], 48000)
	writePage(0x02, 0, 0, opusHead)
	writePage(0x04, 48312, 1, []byte{0x01, 0x02, 0x03})
	return buf.Bytes()
}

func TestChatCompletionVoiceInputFinalUserOnly(t *testing.T) {
	intake, err := speech.NewIntake(&speech.IntakeOptions{TempDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewIntake: %v", err)
	}
	fixture := newChatFixture(t, chatFixtureOptions{
		speech: &SpeechDeps{
			Intake:     intake,
			STT:        &stubHTTPSTT{text: "hello from microphone", lang: "en"},
			VoiceNotes: true,
		},
	})
	issued := fixture.keys.add(t, principal.ClassOwner, testPersona)
	oggB64 := base64.StdEncoding.EncodeToString(minimalOggOpusFixture())

	body := `{"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"` + oggB64 + `","format":"ogg"}}]}]}`
	rec := fixture.post(t, issued.Plaintext, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	turns := fixture.runtime.requests()
	if len(turns) != 1 {
		t.Fatalf("turns = %d, want 1", len(turns))
	}
	if len(turns[0].Parts) != 1 {
		t.Fatalf("parts = %+v, want 1 voice part", turns[0].Parts)
	}
	part := turns[0].Parts[0]
	if part.Source != runtimeingress.PartSourceVoiceTranscript {
		t.Fatalf("part.Source = %q, want voice_transcript", part.Source)
	}
	if part.Text != "hello from microphone" {
		t.Fatalf("part.Text = %q", part.Text)
	}
	var ref speech.AudioRef
	if err := json.Unmarshal(part.Audio, &ref); err != nil {
		t.Fatalf("unmarshal audio_ref: %v", err)
	}
	if ref.Kind != speech.PartKindAudioRef || ref.Trust != "derived_untrusted" || ref.MIMEType != "audio/ogg" {
		t.Fatalf("audio_ref = %+v", ref)
	}
}

func TestChatCompletionRejectsAudioInHistoryAndSpoofedBytes(t *testing.T) {
	intake, err := speech.NewIntake(&speech.IntakeOptions{TempDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewIntake: %v", err)
	}
	fixture := newChatFixture(t, chatFixtureOptions{
		speech: &SpeechDeps{
			Intake:     intake,
			STT:        &stubHTTPSTT{text: "should not run"},
			VoiceNotes: true,
		},
	})
	issued := fixture.keys.add(t, principal.ClassOwner, testPersona)
	oggB64 := base64.StdEncoding.EncodeToString(minimalOggOpusFixture())

	historyAudio := `{"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"` + oggB64 + `","format":"ogg"}}]},{"role":"user","content":"follow up"}]}`
	rec := fixture.post(t, issued.Plaintext, historyAudio)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("history audio status = %d, want 400", rec.Code)
	}

	spoofB64 := base64.StdEncoding.EncodeToString([]byte("<html>not audio</html>"))
	spoofBody := `{"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"` + spoofB64 + `","format":"ogg"}}]}]}`
	rec = fixture.post(t, issued.Plaintext, spoofBody)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("spoofed audio status = %d, want 400", rec.Code)
	}
}

func TestChatCompletionVoiceFallbackOnTransientSTTError(t *testing.T) {
	intake, err := speech.NewIntake(&speech.IntakeOptions{TempDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewIntake: %v", err)
	}
	fixture := newChatFixture(t, chatFixtureOptions{
		speech: &SpeechDeps{
			Intake:     intake,
			STT:        &stubHTTPSTT{err: errors.New("upstream 503")},
			VoiceNotes: true,
		},
	})
	issued := fixture.keys.add(t, principal.ClassOwner, testPersona)
	oggB64 := base64.StdEncoding.EncodeToString(minimalOggOpusFixture())
	body := `{"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"` + oggB64 + `","format":"ogg"}}]}]}`
	rec := fixture.post(t, issued.Plaintext, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	turns := fixture.runtime.requests()
	if len(turns) != 1 || len(turns[0].Parts) != 1 || turns[0].Parts[0].Text != voiceTranscriptUnavailable {
		t.Fatalf("parts = %+v, want unavailable fallback", turns)
	}
}
