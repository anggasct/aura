package speech

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/storage"
)

type IntakeOptions struct {
	Config    VoiceNotesConfig
	Artifacts storage.ArtifactStore
	TempDir   string
}

type Intake struct {
	maxEncodedBytes int64
	maxDurationMS   int64
	timeout         time.Duration
	sem             chan struct{}
	artifacts       storage.ArtifactStore
	tempDir         string
}

type IngestRequest struct {
	Reader             io.Reader
	SessionID          string
	EventID            string
	FileName           string
	DeclaredMIME       string
	DeclaredDurationMS int64
	AllowGenericMIME   bool
	Persist            bool
}

type VerifiedAudio struct {
	ArtifactID   string
	SourceDigest string
	MIMEType     string
	Codec        string
	FileName     string
	SizeBytes    int64
	SampleRate   int
	Channels     int
	DurationMS   int64
}

func NewIntake(opts *IntakeOptions) (*Intake, error) {
	cfg := Default().VoiceNotes
	var artifacts storage.ArtifactStore
	var tempDir string
	if opts != nil {
		if opts.Config.MaxEncodedBytes > 0 {
			cfg = opts.Config
		}
		artifacts = opts.Artifacts
		tempDir = opts.TempDir
	}
	if err := cfg.validate(); err != nil {
		return nil, wrapf(ErrorCodeInvalidArgument, err, "invalid voice intake configuration")
	}
	return &Intake{
		maxEncodedBytes: int64(cfg.MaxEncodedBytes),
		maxDurationMS:   time.Duration(cfg.MaxDuration).Milliseconds(),
		timeout:         time.Duration(cfg.IntakeTimeout),
		sem:             make(chan struct{}, cfg.MaxConcurrency),
		artifacts:       artifacts,
		tempDir:         tempDir,
	}, nil
}

func (in *Intake) Ingest(ctx context.Context, req *IngestRequest) (*VerifiedAudio, error) {
	if in == nil || req == nil || req.Reader == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "audio ingest request requires a reader")
	}
	if req.DeclaredDurationMS > 0 && req.DeclaredDurationMS > in.maxDurationMS {
		return nil, errorf(ErrorCodeDurationExceeded, "audio duration %dms exceeds limit %dms", req.DeclaredDurationMS, in.maxDurationMS)
	}
	if !req.AllowGenericMIME && req.DeclaredMIME != "" && !IsSupportedAudioMIME(req.DeclaredMIME) {
		return nil, errorf(ErrorCodeUnsupportedMedia, "unsupported declared audio media type")
	}

	ingestCtx, cancel := context.WithTimeout(ctx, in.timeout)
	defer cancel()

	select {
	case in.sem <- struct{}{}:
		defer func() { <-in.sem }()
	case <-ingestCtx.Done():
		return nil, wrapf(ErrorCodeTimeout, ingestCtx.Err(), "audio intake concurrency slot timeout")
	}

	tmpDir := in.tempDir
	if tmpDir != "" {
		if err := os.MkdirAll(tmpDir, 0o700); err != nil {
			return nil, wrapf(ErrorCodeInvalidAudio, err, "prepare audio spool directory")
		}
	}
	tmp, err := os.CreateTemp(tmpDir, "aura-audio-*.bin")
	if err != nil {
		return nil, wrapf(ErrorCodeInvalidAudio, err, "create audio spool file")
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()

	hasher := sha256.New()
	limited := io.LimitReader(req.Reader, in.maxEncodedBytes+1)
	written, err := io.Copy(io.MultiWriter(tmp, hasher), limited)
	if err != nil {
		return nil, wrapf(ErrorCodeInvalidAudio, err, "spool audio stream")
	}
	if ingestCtx.Err() != nil {
		return nil, wrapf(ErrorCodeTimeout, ingestCtx.Err(), "audio intake timed out")
	}
	if written == 0 {
		return nil, errorf(ErrorCodeInvalidAudio, "audio payload is empty")
	}
	if written > in.maxEncodedBytes {
		return nil, errorf(ErrorCodeAudioTooLarge, "audio payload exceeds %d bytes", in.maxEncodedBytes)
	}

	probe, err := SniffAudio(tmp, written)
	if err != nil {
		return nil, err
	}
	durationMS := probe.DurationMS
	if durationMS == 0 && req.DeclaredDurationMS > 0 {
		durationMS = req.DeclaredDurationMS
	}
	if durationMS > in.maxDurationMS {
		return nil, errorf(ErrorCodeDurationExceeded, "audio duration %dms exceeds limit %dms", durationMS, in.maxDurationMS)
	}

	digest := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	fileName := sanitizeAudioFileName(req.FileName, probe.MIMEType)
	result := &VerifiedAudio{
		SourceDigest: digest,
		MIMEType:     probe.MIMEType,
		Codec:        probe.Codec,
		FileName:     fileName,
		SizeBytes:    written,
		SampleRate:   probe.SampleRate,
		Channels:     probe.Channels,
		DurationMS:   durationMS,
	}

	if req.Persist && in.artifacts != nil {
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return nil, wrapf(ErrorCodeInvalidAudio, err, "rewind spooled audio")
		}
		metaBytes, err := json.Marshal(struct {
			Codec      string `json:"codec"`
			SampleRate int    `json:"sample_rate,omitempty"`
			Channels   int    `json:"channels,omitempty"`
			DurationMS int64  `json:"duration_ms,omitempty"`
		}{
			Codec:      probe.Codec,
			SampleRate: probe.SampleRate,
			Channels:   probe.Channels,
			DurationMS: durationMS,
		})
		if err != nil {
			return nil, wrapf(ErrorCodeInvalidAudio, err, "encode audio metadata")
		}
		ref, err := in.artifacts.Put(ingestCtx, tmp, &storage.ArtifactMetadata{
			ID:        "art_" + randomSuffix() + randomSuffix(),
			SessionID: req.SessionID,
			EventID:   req.EventID,
			Filename:  fileName,
			MediaType: probe.MIMEType,
			Metadata:  metaBytes,
		})
		if err != nil {
			return nil, wrapf(ErrorCodeInvalidAudio, err, "persist audio artifact")
		}
		if ingestCtx.Err() != nil {
			_ = in.artifacts.Unlink(context.WithoutCancel(ctx), ref.ID)
			return nil, wrapf(ErrorCodeTimeout, ingestCtx.Err(), "audio intake timed out after persist")
		}
		result.ArtifactID = ref.ID
	}

	return result, nil
}

func sanitizeAudioFileName(raw, mime string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	if base == "" || base == "." || base == "/" || strings.ContainsAny(base, "\r\n\x00/\\") {
		return "audio" + extForMIME(mime)
	}
	return base
}

func extForMIME(mime string) string {
	switch mime {
	case "audio/ogg":
		return ".ogg"
	case "audio/mpeg":
		return ".mp3"
	case "audio/wav":
		return ".wav"
	case "audio/mp4":
		return ".m4a"
	case "audio/webm":
		return ".webm"
	case "audio/flac":
		return ".flac"
	default:
		return ".bin"
	}
}
