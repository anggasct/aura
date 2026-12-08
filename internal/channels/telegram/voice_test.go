package telegram

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/storage"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type stubTelegramSTT struct {
	text string
	lang string
	err  error
}

func (s *stubTelegramSTT) Transcribe(_ context.Context, src *speech.AudioSource, _ *speech.TranscribeOptions) (*speech.Transcript, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &speech.Transcript{
		Text:         s.text,
		Language:     s.lang,
		DurationMS:   src.DurationMS,
		ProviderID:   "groq-whisper",
		Model:        "whisper-large-v3-turbo",
		SourceDigest: src.SourceDigest,
		ArtifactID:   src.ArtifactID,
	}, nil
}

type memArtifactStore struct {
	mu    sync.Mutex
	items map[string][]byte
}

func newMemArtifactStore() *memArtifactStore {
	return &memArtifactStore{items: map[string][]byte{}}
}

func (m *memArtifactStore) Put(_ context.Context, r io.Reader, meta *storage.ArtifactMetadata) (storage.ArtifactRef, error) {
	body, err := io.ReadAll(r)
	if err != nil {
		return storage.ArtifactRef{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id := meta.ID
	if id == "" {
		id = "art_mem_1"
	}
	m.items[id] = body
	return storage.ArtifactRef{ID: id, Filename: meta.Filename, MediaType: meta.MediaType, SizeBytes: int64(len(body))}, nil
}

func (m *memArtifactStore) Open(_ context.Context, refID string) (io.ReadCloser, storage.ArtifactMetadata, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	body, ok := m.items[refID]
	if !ok {
		return nil, storage.ArtifactMetadata{}, errors.New("artifact not found")
	}
	return io.NopCloser(bytes.NewReader(body)), storage.ArtifactMetadata{ID: refID}, nil
}

func (m *memArtifactStore) Link(context.Context, *storage.ArtifactLink) error { return nil }
func (m *memArtifactStore) Unlink(_ context.Context, refID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, refID)
	return nil
}

func testTelegramOggOpus() []byte {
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
	writePage(0x04, 96312, 1, []byte{0x01, 0x02, 0x03})
	return buf.Bytes()
}

func TestTelegramVoiceNoteInboundTaintCaptionAndForward(t *testing.T) {
	ogg := testTelegramOggOpus()
	store := newMemArtifactStore()
	intake, err := speech.NewIntake(&speech.IntakeOptions{Artifacts: store, TempDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewIntake: %v", err)
	}
	rig := newMediaRig(t, accessOpts{})
	rig.adapter.speech = &SpeechDeps{
		Intake:     intake,
		STT:        &stubTelegramSTT{text: "remind me at 9", lang: "en"},
		Artifacts:  store,
		VoiceNotes: true,
	}
	f1 := fakeFile{
		id:          "voice-1",
		path:        "voice/note.oga",
		declared:    int64(len(ogg)),
		contentType: "application/octet-stream",
		body:        ogg,
	}
	f2 := fakeFile{
		id:          "voice-fwd",
		path:        "voice/fwd.oga",
		declared:    int64(len(ogg)),
		contentType: "audio/ogg",
		body:        ogg,
	}
	f3 := fakeFile{
		id:          "voice-bad",
		path:        "voice/spoof.oga",
		declared:    24,
		contentType: "audio/ogg",
		body:        []byte("<html>not real audio</html>"),
	}
	rig.h.api.addFile(&f1)
	rig.h.api.addFile(&f2)
	rig.h.api.addFile(&f3)

	direct := privateMedia(101, ownerUserID, "please check this", func(m *message) {
		m.Voice = &mediaFile{FileID: "voice-1", FileSize: int64(len(ogg)), MimeType: "audio/ogg", Duration: 2}
	})
	forwarded := privateMedia(102, ownerUserID, "", func(m *message) {
		m.ForwardDate = 1700000000
		m.Voice = &mediaFile{FileID: "voice-fwd", FileSize: int64(len(ogg)), MimeType: "audio/ogg", Duration: 2}
	})
	spoofed := privateMedia(103, ownerUserID, "", func(m *message) {
		m.Voice = &mediaFile{FileID: "voice-bad", FileSize: 24, MimeType: "audio/ogg", Duration: 1}
	})

	rig.run(t, direct, forwarded, spoofed)

	accepted := rig.sink.accepted()
	if len(accepted) != 2 {
		t.Fatalf("accepted %d envelopes, want 2 (spoofed must be dropped)", len(accepted))
	}
	directEnv := accepted[0]
	if len(directEnv.Parts) != 2 {
		t.Fatalf("direct voice envelope parts = %+v, want caption + voice transcript", directEnv)
	}
	if directEnv.Parts[0].Text != "please check this" {
		t.Fatalf("caption part = %+v", directEnv.Parts[0])
	}
	if directEnv.Parts[1].Source != runtimeingress.PartSourceVoiceTranscript || directEnv.Parts[1].Text != "remind me at 9" || len(directEnv.Parts[1].Audio) == 0 {
		t.Fatalf("voice part = %+v", directEnv.Parts[1])
	}

	fwdEnv := accepted[1]
	if len(fwdEnv.Parts) != 1 {
		t.Fatalf("forwarded voice envelope = %+v", fwdEnv)
	}
	if fwdEnv.Parts[0].Source != runtimeingress.PartSourceRelayed {
		t.Fatalf("forwarded voice source = %q, want relayed", fwdEnv.Parts[0].Source)
	}
}

func TestTelegramOutboundSendVoiceAndFallback(t *testing.T) {
	ogg := testTelegramOggOpus()
	store := newMemArtifactStore()
	store.items["art_voice_out"] = ogg

	var mu sync.Mutex
	var methods []string
	var gotVoiceBytes []byte
	var gotReplyParams string
	failVoice := false

	rig := newMediaRig(t, accessOpts{})
	rig.adapter.speech = &SpeechDeps{
		Artifacts:      store,
		FallbackToText: true,
	}
	rig.adapter.bot.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		parts := strings.Split(req.URL.Path, "/")
		method := parts[len(parts)-1]
		mu.Lock()
		methods = append(methods, method)
		shouldFail := failVoice && method == "sendVoice"
		mu.Unlock()
		if method == "sendVoice" {
			_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
			if err == nil {
				mr := multipart.NewReader(req.Body, params["boundary"])
				for {
					p, err := mr.NextPart()
					if err != nil {
						break
					}
					data, _ := io.ReadAll(p)
					switch p.FormName() {
					case "voice":
						mu.Lock()
						gotVoiceBytes = data
						mu.Unlock()
					case "reply_parameters":
						mu.Lock()
						gotReplyParams = string(data)
						mu.Unlock()
					}
				}
			}
			if shouldFail {
				return jsonResponse(http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"voice disabled"}`), nil
			}
			return jsonResponse(http.StatusOK, `{"ok":true,"result":{"message_id":901}}`), nil
		}
		return jsonResponse(http.StatusOK, `{"ok":true,"result":{"message_id":902}}`), nil
	})

	if err := rig.adapter.sessions.EnsureSession(t.Context(), "sess-1", "owner", "main"); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}
	replyCtx, err := json.Marshal(replyReference{ChatID: 55, ChatType: "group", MessageID: 77})
	if err != nil {
		t.Fatalf("marshal reply context: %v", err)
	}
	receipt, err := rig.adapter.Deliver(t.Context(), &runtimechannelhost.DeliveryRequest{
		EffectID:       "turn-tts-1",
		Channel:        "telegram:owner",
		ConversationID: "sess-1",
		ReplyContext:   replyCtx,
		Parts: []runtimechannelhost.OutputPart{{
			Text: "short spoken answer",
			Audio: &runtimechannelhost.AudioAttachment{
				ArtifactID:  "art_voice_out",
				MIMEType:    "audio/ogg",
				FileName:    "reply.ogg",
				DurationMS:  2000,
				AsVoiceNote: true,
			},
		}},
	})
	if err != nil {
		t.Fatalf("Deliver voice: %v", err)
	}
	if receipt.ExternalID != "901" {
		t.Fatalf("receipt = %+v, want 901", receipt)
	}
	mu.Lock()
	if !bytes.Equal(gotVoiceBytes, ogg) {
		t.Fatalf("uploaded voice bytes mismatch (%d vs %d)", len(gotVoiceBytes), len(ogg))
	}
	if !strings.Contains(gotReplyParams, `"message_id":77`) {
		t.Fatalf("reply_parameters = %q, want message_id 77", gotReplyParams)
	}
	failVoice = true
	mu.Unlock()

	receipt, err = rig.adapter.Deliver(t.Context(), &runtimechannelhost.DeliveryRequest{
		EffectID:       "turn-tts-fallback",
		Channel:        "telegram:owner",
		ConversationID: "sess-1",
		ReplyContext:   replyCtx,
		Parts: []runtimechannelhost.OutputPart{{
			Text: "fallback text body",
			Audio: &runtimechannelhost.AudioAttachment{
				ArtifactID:  "art_voice_out",
				MIMEType:    "audio/ogg",
				FileName:    "reply.ogg",
				AsVoiceNote: true,
			},
		}},
	})
	if err != nil {
		t.Fatalf("Deliver fallback: %v", err)
	}
	if receipt.ExternalID != "902" {
		t.Fatalf("fallback receipt = %+v, want 902 (sendMessage)", receipt)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}
