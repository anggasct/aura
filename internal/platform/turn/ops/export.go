package turnops

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	ExportFormatJSONL = "jsonl"
	ExportFormatText  = "text"
)

type ExportRequest struct {
	SessionID          string
	CallerOwnerID      string
	OutPath            string
	Format             string
	FromSequence       uint64
	ToSequence         uint64
	Overwrite          bool
	MaxEvents          int
	MaxTranscriptBytes int64
}

type ExportResult struct {
	SessionID    string `json:"session_id"`
	Format       string `json:"format"`
	Path         string `json:"path"`
	EventCount   int    `json:"event_count"`
	BytesWritten int64  `json:"bytes_written"`
	SourceDigest string `json:"source_digest"`
}

type redactedExportLine struct {
	Sequence      uint64 `json:"sequence"`
	TurnID        string `json:"turn_id"`
	InvocationID  string `json:"invocation_id"`
	Branch        string `json:"branch"`
	Author        string `json:"author"`
	Kind          string `json:"kind"`
	SchemaVersion uint16 `json:"schema_version"`
	CreatedAt     string `json:"created_at"`
	Payload       any    `json:"payload"`
}

func ExportTranscript(ctx context.Context, db *sql.DB, vault *secret.Vault, req *ExportRequest) (*ExportResult, error) {
	if req == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "export request must not be nil")
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = ExportFormatJSONL
	}
	if format != ExportFormatJSONL && format != ExportFormatText {
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported export format %q", format)
	}
	parentDir, baseName, cleanPath, err := validateExportPath(req.OutPath)
	if err != nil {
		return nil, err
	}

	_, events, err := loadAuthorizedRangeEvents(ctx, db, req.SessionID, req.CallerOwnerID, req.FromSequence, req.ToSequence, req.MaxEvents)
	if err != nil {
		return nil, err
	}
	sourceDigest, err := turnstore.ComputeEventRangeDigest(events)
	if err != nil {
		return nil, err
	}
	maxBytes := req.MaxTranscriptBytes
	if maxBytes <= 0 {
		maxBytes = int64(DefaultMaxTranscriptBytes)
	}

	data, err := renderExportBytes(events, format, vault, maxBytes)
	if err != nil {
		return nil, err
	}
	if err := writeExportFileHardened(parentDir, baseName, data, req.Overwrite); err != nil {
		return nil, err
	}

	return &ExportResult{
		SessionID:    req.SessionID,
		Format:       format,
		Path:         cleanPath,
		EventCount:   len(events),
		BytesWritten: int64(len(data)),
		SourceDigest: sourceDigest,
	}, nil
}

func validateExportPath(raw string) (parentDir, baseName, cleanPath string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", "", errorf(ErrorCodeInvalidArgument, "export output path must not be empty")
	}
	if strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, string(os.PathSeparator)) {
		return "", "", "", errorf(ErrorCodeInvalidArgument, "export output path must name a file, not a directory")
	}
	cleanPath = filepath.Clean(trimmed)
	baseName = filepath.Base(cleanPath)
	if baseName == "" || baseName == "." || baseName == ".." || baseName == string(os.PathSeparator) {
		return "", "", "", errorf(ErrorCodeInvalidArgument, "export output path must name a regular file")
	}
	parentDir = filepath.Dir(cleanPath)
	return parentDir, baseName, cleanPath, nil
}

func renderExportBytes(events []turn.Event, format string, vault *secret.Vault, maxBytes int64) ([]byte, error) {
	var buf bytes.Buffer
	for i := range events {
		ev := &events[i]
		var line []byte
		switch format {
		case ExportFormatJSONL:
			var payloadVal any
			if isKnownReplayKind(ev.Kind) {
				decoded, err := decodeJSONWithNumbers(ev.Payload)
				if err != nil {
					payloadVal = RedactText(string(ev.Payload), vault)
				} else {
					payloadVal = redactJSONValue(decoded, vault)
				}
			} else {
				payloadVal = map[string]string{"status": "unrecognized"}
			}
			encoded, err := json.Marshal(redactedExportLine{
				Sequence:      ev.Sequence,
				TurnID:        RedactText(ev.TurnID, vault),
				InvocationID:  RedactText(ev.InvocationID, vault),
				Branch:        RedactText(ev.Branch, vault),
				Author:        RedactText(ev.Author, vault),
				Kind:          RedactText(ev.Kind, vault),
				SchemaVersion: ev.SchemaVersion,
				CreatedAt:     ev.CreatedAt.UTC().Format(time.RFC3339Nano),
				Payload:       payloadVal,
			})
			if err != nil {
				return nil, fmt.Errorf("encode jsonl line: %w", err)
			}
			encoded = append(encoded, '\n')
			line = encoded
		case ExportFormatText:
			summary := summarizeEvent(ev, vault)
			textLine := fmt.Sprintf("[%d] %s %s %s: %s\n",
				ev.Sequence,
				ev.CreatedAt.UTC().Format(time.RFC3339Nano),
				RedactText(ev.Author, vault),
				RedactText(ev.Kind, vault),
				summary,
			)
			line = []byte(textLine)
		}
		if int64(buf.Len()+len(line)) > maxBytes {
			return nil, errorf(ErrorCodeTranscriptTooLarge, "transcript export exceeds max_transcript_bytes")
		}
		buf.Write(line)
	}
	return buf.Bytes(), nil
}

func decodeJSONWithNumbers(raw json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		return nil, err
	}
	return decoded, nil
}

func redactJSONValue(v any, vault *secret.Vault) any {
	switch typed := v.(type) {
	case string:
		return RedactText(typed, vault)
	case []any:
		out := make([]any, len(typed))
		for i := range typed {
			out[i] = redactJSONValue(typed[i], vault)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, val := range typed {
			out[RedactText(k, vault)] = redactJSONValue(val, vault)
		}
		return out
	default:
		return v
	}
}

func writeExportFileHardened(parentDir, baseName string, data []byte, overwrite bool) error {
	root, err := os.OpenRoot(parentDir)
	if err != nil {
		return errorf(ErrorCodeInvalidArgument, "cannot open export parent directory")
	}
	defer func() { _ = root.Close() }()

	if err := inspectExportTarget(root, baseName, overwrite); err != nil {
		return err
	}

	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Errorf("generate export temp name: %w", err)
	}
	tmpName := ".aura-export-" + hex.EncodeToString(suffix[:]) + ".tmp"

	tmpFile, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("create export temp file: %w", err)
	}
	cleaned := false
	cleanup := func() {
		if !cleaned {
			cleaned = true
			_ = root.Remove(tmpName)
		}
	}
	defer cleanup()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write export temp file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("sync export temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close export temp file: %w", err)
	}

	if !overwrite {
		if err := root.Link(tmpName, baseName); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return errorf(ErrorCodeTranscriptExportExists, "export destination already exists")
			}
			return fmt.Errorf("link export file: %w", err)
		}
		cleanup()
	} else {
		if err := inspectExportTarget(root, baseName, true); err != nil {
			return err
		}
		if err := root.Rename(tmpName, baseName); err != nil {
			return fmt.Errorf("rename export file: %w", err)
		}
		cleaned = true
	}

	syncParentDir(root)
	return nil
}

func inspectExportTarget(root *os.Root, baseName string, overwrite bool) error {
	info, err := root.Lstat(baseName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errorf(ErrorCodeInvalidArgument, "cannot inspect export destination")
	}
	if !info.Mode().IsRegular() {
		return errorf(ErrorCodeInvalidArgument, "export destination must be a regular file")
	}
	if !overwrite {
		return errorf(ErrorCodeTranscriptExportExists, "export destination already exists")
	}
	return nil
}

func syncParentDir(root *os.Root) {
	dir, err := root.Open(".")
	if err != nil {
		return
	}
	_ = dir.Sync()
	_ = dir.Close()
}
