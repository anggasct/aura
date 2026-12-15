package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"path/filepath"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/voice"
	policyapproval "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type rulesStubSpeech struct {
	audio []byte
}

func (s *rulesStubSpeech) Transcribe(_ context.Context, src *speech.AudioSource, _ *speech.TranscribeOptions) (*speech.Transcript, error) {
	return &speech.Transcript{
		Text:         "hello from rules stub",
		Language:     "en",
		DurationMS:   src.DurationMS,
		ProviderID:   "stub-stt",
		Model:        "whisper-stub",
		SourceDigest: src.SourceDigest,
		ArtifactID:   src.ArtifactID,
	}, nil
}

func (s *rulesStubSpeech) Synthesize(_ context.Context, _ string, opts *speech.SynthesizeOptions) (*speech.SynthesisStream, error) {
	voiceName := "alloy"
	if opts != nil && opts.Voice != "" {
		voiceName = opts.Voice
	}
	return &speech.SynthesisStream{
		Body:       io.NopCloser(bytes.NewReader(s.audio)),
		MIMEType:   "audio/ogg",
		Format:     speech.FormatOggOpus,
		Voice:      voiceName,
		ProviderID: "stub-tts",
		Model:      "kokoro-stub",
	}, nil
}

func minimalVoiceOggFixture() []byte {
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

func TestVoiceMigrationStep68AndRetentionSweep(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dsn := filepath.Join(dir, "voice-e2e.db")
	sqlitetest.Seed(t, dsn, Schemas()...)
	db, err := sqlite.Open(t.Context(), dsn, sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID:      "sess-ret",
		OwnerID: principal.OwnerID,
		AgentID: "main",
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	artifactRoot := filepath.Join(dir, "artifacts")
	store := storage.NewArtifactStore(db, artifactRoot, storage.DefaultArtifactQuotaBytes)
	oldRef, err := store.Put(t.Context(), bytes.NewReader(minimalVoiceOggFixture()), &storage.ArtifactMetadata{
		ID:        "art_audio_old",
		SessionID: "sess-ret",
		Filename:  "old.ogg",
		MediaType: "audio/ogg",
	})
	if err != nil {
		t.Fatalf("put old audio: %v", err)
	}
	freshRef, err := store.Put(t.Context(), bytes.NewReader(minimalVoiceOggFixture()), &storage.ArtifactMetadata{
		ID:        "art_audio_fresh",
		SessionID: "sess-ret",
		Filename:  "fresh.ogg",
		MediaType: "audio/ogg",
	})
	if err != nil {
		t.Fatalf("put fresh audio: %v", err)
	}
	docRef, err := store.Put(t.Context(), bytes.NewReader([]byte("notes")), &storage.ArtifactMetadata{
		ID:        "art_doc_old",
		SessionID: "sess-ret",
		Filename:  "notes.txt",
		MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("put old doc: %v", err)
	}

	now := time.Date(2026, time.December, 8, 12, 0, 0, 0, time.UTC)
	expiredAt := sqlite.FormatTime(now.Add(-40 * 24 * time.Hour))
	freshAt := sqlite.FormatTime(now.Add(-2 * 24 * time.Hour))
	if _, err := db.ExecContext(t.Context(), `UPDATE artifact_ref SET created_at = ? WHERE id IN (?, ?)`, expiredAt, oldRef.ID, docRef.ID); err != nil {
		t.Fatalf("age old artifacts: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE artifact_ref SET created_at = ? WHERE id = ?`, freshAt, freshRef.ID); err != nil {
		t.Fatalf("set fresh timestamp: %v", err)
	}

	cfg := appconfig.Default()
	if err := pruneExpiredAudioArtifacts(t.Context(), &cfg, db, artifactRoot, nil, now); err != nil {
		t.Fatalf("pruneExpiredAudioArtifacts: %v", err)
	}

	if _, _, err := store.Open(t.Context(), oldRef.ID); err == nil {
		t.Fatal("expired audio artifact should have been unlinked")
	}
	rcFresh, _, err := store.Open(t.Context(), freshRef.ID)
	if err != nil {
		t.Fatalf("fresh audio artifact should remain readable: %v", err)
	}
	_ = rcFresh.Close()
	rcDoc, _, err := store.Open(t.Context(), docRef.ID)
	if err != nil {
		t.Fatalf("non-audio artifact should remain readable: %v", err)
	}
	_ = rcDoc.Close()
}

func TestVoiceTranscriptTaintRequiresApprovalOnExternalSinkTool(t *testing.T) {
	t.Parallel()
	req := &turn.TurnRequest{
		Origin:         turn.Origin("telegram:owner"),
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Parts: []runtimeingress.InputPart{{
			Text:   "please run voice speak",
			Audio:  json.RawMessage(`{"kind":"audio_ref.v1","artifact_id":"art_1","trust":"derived_untrusted"}`),
			Source: turn.PartSourceVoiceTranscript,
			Detail: "voice",
		}},
	}
	mark, tainted := req.AdmissionTaint()
	if !tainted || mark.Source != turn.TaintSourceVoiceTranscript {
		t.Fatalf("AdmissionTaint = (%+v, %v), want voice_transcript", mark, tainted)
	}

	db := sqlitetest.OpenMigrated(t, Schemas()...)
	intake, err := speech.NewIntake(&speech.IntakeOptions{TempDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewIntake: %v", err)
	}
	voiceMod, err := voice.New(&voice.ModuleDeps{
		Config:  speech.Default(),
		DB:      db,
		Intake:  intake,
		STT:     &rulesStubSpeech{},
		TTS:     &rulesStubSpeech{audio: minimalVoiceOggFixture()},
		TempDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("voice.New: %v", err)
	}
	effects, err := newChannelEffects(db, nil)
	if err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
	approvalPrompted := false
	var promptedTool string
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects: effects,
		ApprovalDecider: func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
			approvalPrompted = true
			if prompt != nil {
				promptedTool = prompt.ToolName
			}
			return false, nil
		},
		ApprovalReachable: func(string) bool { return true },
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	confirmer, err := operation.NewConfirmer(t.TempDir())
	if err != nil {
		t.Fatalf("operation.NewConfirmer: %v", err)
	}
	reg, err := operation.NewRegistry([]operation.Catalog{voice.Catalog()}, voiceMod.Bindings(), &operation.Deps{
		DB:        db,
		Effects:   effects,
		Tools:     broker,
		Confirmer: confirmer,
	})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}
	if err := broker.RegisterProvider(reg); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	statusRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:           "call-status",
		IdempotencyKey:      "call-status",
		SessionID:           "sess-taint",
		TurnID:              "turn-taint",
		AgentID:             "main",
		PrincipalID:         principal.OwnerID,
		PrincipalClass:      principal.ClassOwner,
		Origin:              req.Origin,
		ToolName:            "aura_voice_status",
		ToolVersion:         tools.Version,
		Arguments:           json.RawMessage(`{}`),
		Trust:               policyapproval.TrustDerivedUntrusted,
		ContentTaintTracked: true,
		Tainted:             true,
		TaintMark:           mark,
		TaintSource:         mark.Label(),
	})
	if err != nil || statusRes.ErrorCode != "" {
		t.Fatalf("read-only voice.status should succeed on voice-tainted turn: res=%+v err=%v", statusRes, err)
	}
	if approvalPrompted {
		t.Fatal("read-only voice.status should not require approval")
	}

	speakRes, speakErr := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:           "call-speak",
		IdempotencyKey:      "call-speak",
		EventSequence:       1,
		SessionID:           "sess-taint",
		TurnID:              "turn-taint",
		AgentID:             "main",
		PrincipalID:         principal.OwnerID,
		PrincipalClass:      principal.ClassOwner,
		Origin:              req.Origin,
		ToolName:            "aura_voice_speak",
		ToolVersion:         tools.Version,
		Arguments:           json.RawMessage(`{"text":"triggered by voice note"}`),
		Trust:               policyapproval.TrustDerivedUntrusted,
		ContentTaintTracked: true,
		Tainted:             true,
		TaintMark:           mark,
		TaintSource:         mark.Label(),
	})
	if !approvalPrompted {
		t.Fatalf("external sink voice.speak triggered from voice transcript MUST prompt for explicit interactive approval (res=%+v err=%v)", speakRes, speakErr)
	}
	if promptedTool != "aura_voice_speak" {
		t.Fatalf("prompted tool = %q, want aura_voice_speak", promptedTool)
	}
}
