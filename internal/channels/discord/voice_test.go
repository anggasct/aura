package discord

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
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/storage"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type stubDiscordSTT struct {
	text string
	lang string
	err  error
}

func (s *stubDiscordSTT) Transcribe(_ context.Context, src *speech.AudioSource, _ *speech.TranscribeOptions) (*speech.Transcript, error) {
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

type memDiscordArtifactStore struct {
	mu    sync.Mutex
	items map[string][]byte
}

func newMemDiscordArtifactStore() *memDiscordArtifactStore {
	return &memDiscordArtifactStore{items: map[string][]byte{}}
}

func (m *memDiscordArtifactStore) Put(_ context.Context, r io.Reader, meta *storage.ArtifactMetadata) (storage.ArtifactRef, error) {
	body, err := io.ReadAll(r)
	if err != nil {
		return storage.ArtifactRef{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id := meta.ID
	if id == "" {
		id = "art_disc_1"
	}
	m.items[id] = body
	return storage.ArtifactRef{ID: id, Filename: meta.Filename, MediaType: meta.MediaType, SizeBytes: int64(len(body))}, nil
}

func (m *memDiscordArtifactStore) Open(_ context.Context, refID string) (io.ReadCloser, storage.ArtifactMetadata, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	body, ok := m.items[refID]
	if !ok {
		return nil, storage.ArtifactMetadata{}, errors.New("artifact not found")
	}
	return io.NopCloser(bytes.NewReader(body)), storage.ArtifactMetadata{ID: refID}, nil
}

func (m *memDiscordArtifactStore) Link(context.Context, *storage.ArtifactLink) error { return nil }
func (m *memDiscordArtifactStore) Unlink(_ context.Context, refID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, refID)
	return nil
}

func testDiscordOggOpus() []byte {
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

func TestDiscordDefaultMediaClientRejectsLoopbackSSRF(t *testing.T) {
	srv := newMediaStub(t, string(testDiscordOggOpus()), "audio/ogg", http.StatusOK)
	t.Setenv("AURA_DISCORD_BOT_TOKEN", testToken)
	cfg := testAdapterConfig()
	adapter, err := newRoutedTestAdapter(t, &cfg, &memoryResumeStore{}, newFakeEffectRunner(), &fakeMediaStore{}, &fakeSessionEnsurer{}, nil)
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	_, dlErr := adapter.downloadAttachment(t.Context(), &attachmentPayload{
		URL:         srv.URL + "/voice.ogg",
		Filename:    "voice.ogg",
		Size:        int64(len(testDiscordOggOpus())),
		ContentType: "audio/ogg",
	}, 1<<20)
	if dlErr == nil {
		t.Fatal("default adapter without MediaClient must reject http loopback attachment URL")
	}
}

func TestDiscordVoiceMessageInboundAndForwardTaint(t *testing.T) {
	ogg := testDiscordOggOpus()
	srv := newMediaStub(t, string(ogg), "audio/ogg", http.StatusOK)
	store := newMemDiscordArtifactStore()
	intake, err := speech.NewIntake(&speech.IntakeOptions{Artifacts: store, TempDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewIntake: %v", err)
	}
	sessions := &fakeSessionEnsurer{}
	sink := newMemorySink()
	adapter := newAdmitAdapter(t, sink, sessions)
	adapter.speech = &SpeechDeps{
		Intake:     intake,
		STT:        &stubDiscordSTT{text: "check deployment logs", lang: "en"},
		Artifacts:  store,
		VoiceNotes: true,
	}

	voiceMsg := &messagePayload{
		ID:        "7001",
		ChannelID: "333",
		GuildID:   "222",
		Author:    userPayload{ID: "111"},
		Mentions:  []userPayload{{ID: "999"}},
		Flags:     messageFlagVoiceMessage,
		Attachments: []attachmentPayload{{
			URL:          srv.URL + "/voice-message.ogg",
			Filename:     "voice-message.ogg",
			Size:         int64(len(ogg)),
			ContentType:  "audio/ogg",
			DurationSecs: 1.5,
		}},
	}
	admitted, err := adapter.admit(t.Context(), voiceMsg)
	if err != nil || !admitted {
		t.Fatalf("admit voice = (%v, %v), want true", admitted, err)
	}
	env := admittedEnvelope(t, sink, "7001")
	var foundVoice bool
	for _, p := range env.Parts {
		if p.Source == runtimeingress.PartSourceVoiceTranscript && p.Text == "check deployment logs" && len(p.Audio) > 0 {
			foundVoice = true
		}
	}
	if !foundVoice {
		t.Fatalf("voice transcript part missing from envelope: %+v", env.Parts)
	}

	fwdMsg := &messagePayload{
		ID:        "7002",
		ChannelID: "333",
		GuildID:   "222",
		Author:    userPayload{ID: "111"},
		Mentions:  []userPayload{{ID: "999"}},
		MessageReference: &messageReferencePayload{
			Type:      referenceTypeForward,
			MessageID: "6999",
		},
		MessageSnapshots: []messageSnapshotPayload{{
			Message: snapshotMessagePayload{
				Attachments: []attachmentPayload{{
					URL:          srv.URL + "/fwd-voice.ogg",
					Filename:     "fwd-voice.ogg",
					Size:         int64(len(ogg)),
					ContentType:  "audio/ogg",
					DurationSecs: 1.5,
				}},
			},
		}},
	}
	admitted, err = adapter.admit(t.Context(), fwdMsg)
	if err != nil || !admitted {
		t.Fatalf("admit forwarded voice = (%v, %v), want true", admitted, err)
	}
	fwdEnv := admittedEnvelope(t, sink, "7002")
	var foundRelayed bool
	for _, p := range fwdEnv.Parts {
		if p.Source == runtimeingress.PartSourceRelayed && len(p.Audio) > 0 {
			foundRelayed = true
		}
	}
	if !foundRelayed {
		t.Fatalf("forwarded voice should carry PartSourceRelayed: %+v", fwdEnv.Parts)
	}
}

func TestDiscordOutboundAudioStreamsFromArtifactAndNeverEmbedsBytesInIntent(t *testing.T) {
	ogg := testDiscordOggOpus()
	store := newMemDiscordArtifactStore()
	store.items["art_disc_tts"] = ogg

	var mu sync.Mutex
	var uploadedFile []byte
	var uploadedName string
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages") {
			_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err == nil {
				mr := multipart.NewReader(r.Body, params["boundary"])
				for {
					p, err := mr.NextPart()
					if err != nil {
						break
					}
					if p.FormName() == "files[0]" {
						data, _ := io.ReadAll(p)
						mu.Lock()
						uploadedFile = data
						uploadedName = p.FileName()
						mu.Unlock()
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg-audio-1"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer rest.Close()

	t.Setenv("AURA_DISCORD_BOT_TOKEN", testToken)
	effects := newFakeEffectRunner()
	cfg := testAdapterConfig()
	adapter, err := newRoutedTestAdapter(t, &cfg, &memoryResumeStore{}, effects, &fakeMediaStore{}, &fakeSessionEnsurer{}, nil)
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	adapter.restBase = rest.URL
	adapter.speech = &SpeechDeps{
		Artifacts:      store,
		FallbackToText: true,
	}

	replyCtx, err := json.Marshal(replyReference{ChannelID: "333", GuildID: "222", MessageID: "100"})
	if err != nil {
		t.Fatalf("marshal reply context: %v", err)
	}
	receipt, err := adapter.Deliver(t.Context(), &runtimechannelhost.DeliveryRequest{
		EffectID:       "turn-disc-audio",
		Channel:        "discord:owner",
		ConversationID: "sess-disc",
		ReplyContext:   replyCtx,
		Parts: []runtimechannelhost.OutputPart{{
			Text: "spoken reply",
			Audio: &runtimechannelhost.AudioAttachment{
				ArtifactID:  "art_disc_tts",
				MIMEType:    "audio/ogg",
				FileName:    "reply.ogg",
				DurationMS:  1200,
				AsVoiceNote: true,
			},
		}},
	})
	if err != nil {
		t.Fatalf("Deliver audio: %v", err)
	}
	if receipt.ExternalID != "msg-audio-1" {
		t.Fatalf("receipt = %+v, want msg-audio-1", receipt)
	}
	mu.Lock()
	if !bytes.Equal(uploadedFile, ogg) || uploadedName != "reply.ogg" {
		t.Fatalf("uploaded = (%q, %d bytes), want reply.ogg (%d bytes)", uploadedName, len(uploadedFile), len(ogg))
	}
	mu.Unlock()

	effects.mu.Lock()
	defer effects.mu.Unlock()
	if len(effects.requests) == 0 {
		t.Fatal("expected at least one recorded effect request")
	}
	for _, req := range effects.requests {
		if bytes.Contains(req.Request, []byte("OpusHead")) {
			t.Fatal("effect intent request JSON embedded raw audio bytes instead of ArtifactID")
		}
		if !bytes.Contains(req.Request, []byte("art_disc_tts")) {
			t.Fatalf("effect intent missing ArtifactID: %s", string(req.Request))
		}
	}
}
