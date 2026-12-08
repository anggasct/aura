package speech

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestIntakePersistsVerifiedAndEnforcesBounds(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), storage.Schema())
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := turnstore.NewSessionService(db).Create(ctx, &turn.Session{
		ID:        "sess-1",
		OwnerID:   "owner",
		CreatedAt: now,
		UpdatedAt: now,
		Metadata:  json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	blobsDir := filepath.Join(t.TempDir(), "blobs")
	artifacts := storage.NewArtifactStore(db, blobsDir, 1024*1024)
	tmpDir := filepath.Join(t.TempDir(), "tmp")

	cfg := Default().VoiceNotes
	cfg.MaxEncodedBytes = configkit.ByteSize(128 * 1024)
	cfg.MaxDuration = configkit.Duration(10 * time.Second)
	intake, err := NewIntake(&IntakeOptions{
		Config:    cfg,
		Artifacts: artifacts,
		TempDir:   tmpDir,
	})
	if err != nil {
		t.Fatalf("NewIntake: %v", err)
	}

	ogg := buildValidOggOpus(t, 1, 48000*3+312)
	verified, err := intake.Ingest(ctx, &IngestRequest{
		Reader:           bytes.NewReader(ogg),
		SessionID:        "sess-1",
		FileName:         "voice.oga",
		DeclaredMIME:     "application/octet-stream",
		AllowGenericMIME: true,
		Persist:          true,
	})
	if err != nil {
		t.Fatalf("Ingest valid oga: %v", err)
	}
	if verified.MIMEType != "audio/ogg" || verified.ArtifactID == "" || verified.DurationMS < 2900 {
		t.Fatalf("verified = %+v", verified)
	}

	if _, err := intake.Ingest(ctx, &IngestRequest{
		Reader:           bytes.NewReader(ogg),
		FileName:         "voice.oga",
		DeclaredMIME:     "application/octet-stream",
		AllowGenericMIME: false,
	}); !fault.HasCode(err, ErrorCodeUnsupportedMedia) {
		t.Fatalf("strict octet-stream err = %v, want %s", err, ErrorCodeUnsupportedMedia)
	}

	tooLong := buildValidOggOpus(t, 1, 48000*25+312)
	if _, err := intake.Ingest(ctx, &IngestRequest{
		Reader:           bytes.NewReader(tooLong),
		FileName:         "long.ogg",
		DeclaredMIME:     "audio/ogg",
		AllowGenericMIME: true,
	}); !fault.HasCode(err, ErrorCodeDurationExceeded) {
		t.Fatalf("over-duration err = %v, want %s", err, ErrorCodeDurationExceeded)
	}

	tooBig := buildValidWAV(16000, 1, 16, 150*1024)
	if _, err := intake.Ingest(ctx, &IngestRequest{
		Reader:       bytes.NewReader(tooBig),
		FileName:     "big.wav",
		DeclaredMIME: "audio/wav",
	}); !fault.HasCode(err, ErrorCodeAudioTooLarge) {
		t.Fatalf("over-size err = %v, want %s", err, ErrorCodeAudioTooLarge)
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("ReadDir tmp: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("leaked temp spool files: %d", len(entries))
	}
}
