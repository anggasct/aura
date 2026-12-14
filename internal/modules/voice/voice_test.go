package voice

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"io"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubSTT struct {
	text string
	lang string
	err  error
}

func (s *stubSTT) Transcribe(_ context.Context, src *speech.AudioSource, _ *speech.TranscribeOptions) (*speech.Transcript, error) {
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

type stubTTS struct {
	body []byte
	mime string
	err  error
}

func (s *stubTTS) Synthesize(_ context.Context, _ string, opts *speech.SynthesizeOptions) (*speech.SynthesisStream, error) {
	if s.err != nil {
		return nil, s.err
	}
	voiceName := "alloy"
	if opts != nil && opts.Voice != "" {
		voiceName = opts.Voice
	}
	return &speech.SynthesisStream{
		Body:       io.NopCloser(bytes.NewReader(s.body)),
		MIMEType:   s.mime,
		Format:     speech.FormatOggOpus,
		Voice:      voiceName,
		ProviderID: "local-kokoro",
		Model:      "kokoro",
	}, nil
}

func minimalOggOpus() []byte {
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

func openVoiceTestDB(t *testing.T) (*sql.DB, storage.ArtifactStore) {
	t.Helper()
	dir := t.TempDir()
	dsn := filepath.Join(dir, "voice.db")
	sqlitetest.Seed(t, dsn, turnstore.Schema(), storage.Schema(), Schema())
	db, err := sqlite.Open(t.Context(), dsn, sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{ID: "sess-voice", OwnerID: "owner", AgentID: "main"}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	return db, storage.NewArtifactStore(db, filepath.Join(dir, "artifacts"), storage.DefaultArtifactQuotaBytes)
}

func TestVoiceCatalogValidatesAndSchemaHasEmptyBaseline(t *testing.T) {
	if Schema().SchemaSQL() != "" {
		t.Fatalf("Schema().SchemaSQL() must be empty for incremental step 68")
	}
	if err := operation.ValidateCatalogs([]operation.Catalog{Catalog()}); err != nil {
		t.Fatalf("ValidateCatalogs: %v", err)
	}
	if len(Behaviors()) != 1 || Behaviors()[0].ID != GroupName {
		t.Fatalf("Behaviors() = %+v", Behaviors())
	}
}

func TestVoiceStorePrecedenceAndMaybeSynthesizeReply(t *testing.T) {
	db, artifacts := openVoiceTestDB(t)
	intake, err := speech.NewIntake(&speech.IntakeOptions{Artifacts: artifacts, TempDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewIntake: %v", err)
	}
	cfg := speech.Default()
	cfg.VoiceNotes.Enabled = true
	cfg.TTS.Enabled = true
	cfg.TTS.ReplyMode = "off"
	cfg.TTS.Voice = "alloy"
	cfg.TTS.FallbackToText = true
	cfg.STTProvider = "groq-whisper"
	cfg.TTSProvider = "local-kokoro"

	tts := &stubTTS{body: minimalOggOpus(), mime: "audio/ogg"}
	mod, err := New(&ModuleDeps{
		Config:  cfg,
		DB:      db,
		Intake:  intake,
		STT:     &stubSTT{text: "hello world", lang: "en"},
		TTS:     tts,
		TempDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc := mod.Service()

	if _, err := svc.Configure(t.Context(), &ConfigureRequest{
		Scope: ScopeGlobal, ReplyMode: "inbound_voice", TTSVoice: "nova", STTLanguage: "id",
		HasMode: true, HasVoice: true, HasLanguage: true,
	}); err != nil {
		t.Fatalf("Configure global: %v", err)
	}
	if _, err := svc.Configure(t.Context(), &ConfigureRequest{
		Scope: ScopeChannelTelegram, ReplyMode: "always", TTSVoice: "echo",
		HasMode: true, HasVoice: true,
	}); err != nil {
		t.Fatalf("Configure telegram: %v", err)
	}

	st, err := svc.Status(t.Context(), "sess-voice", "telegram:bot")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.ReplyMode != "always" || st.TTSVoice != "echo" || st.STTLanguage != "id" || st.VoiceNativeStatus != "unavailable" {
		t.Fatalf("Status = %+v", st)
	}

	att, err := svc.MaybeSynthesizeReply(t.Context(), &runtimeengine.SpeechReplyRequest{
		SessionID:    "sess-voice",
		Channel:      "discord:bot",
		TurnID:       "turn-1",
		InboundVoice: false,
		Text:         "text reply",
	})
	if err != nil || att != nil {
		t.Fatalf("discord text-only under inbound_voice = (%+v, %v), want (nil, nil)", att, err)
	}

	att, err = svc.MaybeSynthesizeReply(t.Context(), &runtimeengine.SpeechReplyRequest{
		SessionID:    "sess-voice",
		Channel:      "telegram:bot",
		TurnID:       "turn-2",
		InboundVoice: false,
		Text:         "Hello **world** `code`",
	})
	if err != nil || att == nil || att.ArtifactID == "" || !att.AsVoiceNote || att.Voice != "echo" {
		t.Fatalf("telegram always reply = (%+v, %v)", att, err)
	}

	tts.err = errors.New("provider 503")
	att, err = svc.MaybeSynthesizeReply(t.Context(), &runtimeengine.SpeechReplyRequest{
		SessionID:    "sess-voice",
		Channel:      "telegram:bot",
		TurnID:       "turn-3",
		InboundVoice: true,
		Text:         "fallback reply",
	})
	if err != nil || att != nil {
		t.Fatalf("fallback_to_text=true should return (nil, nil), got (%+v, %v)", att, err)
	}

	svc.cfg.TTS.FallbackToText = false
	if _, err := svc.MaybeSynthesizeReply(t.Context(), &runtimeengine.SpeechReplyRequest{
		SessionID:    "sess-voice",
		Channel:      "telegram:bot",
		TurnID:       "turn-4",
		InboundVoice: true,
		Text:         "strict reply",
	}); err == nil {
		t.Fatal("fallback_to_text=false must return coded error on synthesis failure")
	}
}

func TestVoiceTranscribeAndSpeakOperations(t *testing.T) {
	db, artifacts := openVoiceTestDB(t)
	intake, err := speech.NewIntake(&speech.IntakeOptions{Artifacts: artifacts, TempDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewIntake: %v", err)
	}
	ogg := minimalOggOpus()
	cfg := speech.Default()
	mod, err := New(&ModuleDeps{
		Config:  cfg,
		DB:      db,
		Intake:  intake,
		STT:     &stubSTT{text: "transcribed audio", lang: "en"},
		TTS:     &stubTTS{body: ogg, mime: "audio/ogg"},
		TempDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	res, err := mod.Service().TranscribeFile(t.Context(), &TranscribeFileRequest{
		Reader:       bytes.NewReader(ogg),
		FileName:     "clip.ogg",
		DeclaredMIME: "audio/ogg",
		SessionID:    "sess-voice",
	})
	if err != nil {
		t.Fatalf("TranscribeFile: %v", err)
	}
	if res.Text != "transcribed audio" || res.ArtifactID == "" || res.ProviderID != "groq-whisper" {
		t.Fatalf("TranscribeFile = %+v", res)
	}

	spoken, err := mod.Service().Speak(t.Context(), &SpeakRequest{
		Text:      "Speak this aloud",
		SessionID: "sess-voice",
	})
	if err != nil {
		t.Fatalf("Speak: %v", err)
	}
	if spoken.ArtifactID == "" || spoken.MIMEType != "audio/ogg" || spoken.Bytes != int64(len(ogg)) {
		t.Fatalf("Speak = %+v", spoken)
	}
}

type recordingLiveVoice struct {
	joined    bool
	sessionID string
	guildID   string
	channelID string
}

func (r *recordingLiveVoice) Join(ctx context.Context, req *LiveVoiceJoinRequest) (LiveVoiceSessionInfo, error) {
	_ = ctx
	r.joined = true
	r.sessionID = "live-sess-1"
	r.guildID = req.GuildID
	r.channelID = req.ChannelID
	return LiveVoiceSessionInfo{
		SessionID: r.sessionID,
		GuildID:   req.GuildID,
		ChannelID: req.ChannelID,
		Status:    "joined",
	}, nil
}

func (r *recordingLiveVoice) Leave(ctx context.Context, guildID string) (LiveVoiceSessionInfo, error) {
	_ = ctx
	if !r.joined {
		return LiveVoiceSessionInfo{GuildID: guildID, Status: "not_joined"}, nil
	}
	r.joined = false
	return LiveVoiceSessionInfo{SessionID: r.sessionID, GuildID: r.guildID, Status: "left"}, nil
}

func (r *recordingLiveVoice) ActiveCount() int {
	if r.joined {
		return 1
	}
	return 0
}

func TestVoiceJoinAndLeaveOperations(t *testing.T) {
	db, artifacts := openVoiceTestDB(t)
	intake, err := speech.NewIntake(&speech.IntakeOptions{Artifacts: artifacts, TempDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewIntake: %v", err)
	}

	unavailMod, err := New(&ModuleDeps{
		Config:  speech.Default(),
		DB:      db,
		Intake:  intake,
		TempDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New unavailable: %v", err)
	}
	if _, err := unavailMod.Service().JoinLiveVoice(t.Context(), &LiveVoiceJoinRequest{GuildID: "g1", ChannelID: "c1"}); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("JoinLiveVoice without controller err = %v, want %s", err, ErrorCodeCapabilityUnavailable)
	}
	if _, err := unavailMod.Service().LeaveLiveVoice(t.Context(), "g1"); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("LeaveLiveVoice without controller err = %v, want %s", err, ErrorCodeCapabilityUnavailable)
	}

	ctrl := &recordingLiveVoice{}
	mod, err := New(&ModuleDeps{
		Config:            speech.Default(),
		DB:                db,
		Intake:            intake,
		LiveVoice:         ctrl,
		VoiceNativeStatus: "enabled",
		TempDir:           t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New enabled: %v", err)
	}
	st, err := mod.Service().Status(t.Context(), "", "")
	if err != nil || st.VoiceNativeStatus != "enabled" {
		t.Fatalf("Status = (%+v, %v), want voice_native_status=enabled", st, err)
	}
	joined, err := mod.Service().JoinLiveVoice(t.Context(), &LiveVoiceJoinRequest{GuildID: "g1", ChannelID: "c1"})
	if err != nil || joined.Status != "joined" || joined.SessionID != "live-sess-1" {
		t.Fatalf("JoinLiveVoice = (%+v, %v)", joined, err)
	}
	left, err := mod.Service().LeaveLiveVoice(t.Context(), "g1")
	if err != nil || left.Status != "left" {
		t.Fatalf("LeaveLiveVoice = (%+v, %v)", left, err)
	}
	repeat, err := mod.Service().LeaveLiveVoice(t.Context(), "g1")
	if err != nil || repeat.Status != "not_joined" {
		t.Fatalf("repeat LeaveLiveVoice = (%+v, %v), want idempotent not_joined", repeat, err)
	}
}
