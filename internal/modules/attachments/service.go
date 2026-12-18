package attachments

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/document"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
)

var idBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

type ServiceDeps struct {
	Store         Store
	Artifacts     storage.ArtifactStore
	Events        EventAppender
	Broadcaster   Broadcaster
	WorkspaceRoot string
	Now           func() time.Time
	Logger        *slog.Logger
}

type Service struct {
	store         Store
	artifacts     storage.ArtifactStore
	events        EventAppender
	broadcaster   Broadcaster
	workspaceRoot string
	now           func() time.Time
	logger        *slog.Logger
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "attachments service deps must not be nil")
	}
	if deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "attachments store must not be nil")
	}
	if deps.Artifacts == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "attachments artifact store must not be nil")
	}
	if deps.Events == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "attachments event appender must not be nil")
	}
	now := deps.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		store:         deps.Store,
		artifacts:     deps.Artifacts,
		events:        deps.Events,
		broadcaster:   deps.Broadcaster,
		workspaceRoot: strings.TrimSpace(deps.WorkspaceRoot),
		now:           now,
		logger:        logger,
	}, nil
}

func (s *Service) List(ctx context.Context, ownerID, sessionID, query string, limit int) ([]ArtifactSummary, error) {
	if s == nil {
		return nil, errorf(ErrorCodeUnavailable, "attachments service is unavailable")
	}
	if len(query) > MaxQueryBytes {
		return nil, errorf(ErrorCodeInvalidArgument, "query exceeds %d bytes", MaxQueryBytes)
	}
	return s.store.ListOwnerArtifacts(ctx, ownerID, sessionID, query, limit)
}

func (s *Service) Read(ctx context.Context, ownerID, artifactID string, offset, limit int) (ReadResult, error) {
	if s == nil {
		return ReadResult{}, errorf(ErrorCodeUnavailable, "attachments service is unavailable")
	}
	if offset < 0 {
		return ReadResult{}, errorf(ErrorCodeInvalidArgument, "offset must not be negative")
	}
	if limit < 0 {
		return ReadResult{}, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = DefaultReadLimit
	}
	if limit > MaxReadLimit {
		limit = MaxReadLimit
	}

	summary, err := s.store.GetOwnerArtifact(ctx, ownerID, artifactID)
	if err != nil {
		return ReadResult{}, err
	}
	rc, _, err := s.artifacts.Open(ctx, summary.ArtifactID)
	if err != nil {
		return ReadResult{}, wrapError(ErrorCodeStorageFailed, "open attachment content", err)
	}
	defer func() { _ = rc.Close() }()

	raw, err := io.ReadAll(io.LimitReader(rc, MaxReadRawBytes+1))
	if err != nil {
		return ReadResult{}, wrapError(ErrorCodeStorageFailed, "read attachment content", err)
	}
	if int64(len(raw)) > MaxReadRawBytes {
		return ReadResult{}, errorf(ErrorCodeTooLarge, "attachment exceeds %d bytes", MaxReadRawBytes)
	}

	extracted, ok, err := document.ExtractText(ctx, summary.Filename, summary.MediaType, raw)
	if err != nil {
		if fault.HasCode(err, document.ErrorCodeTooLarge) {
			return ReadResult{}, wrapError(ErrorCodeTooLarge, "attachment content exceeds extraction limit", err)
		}
		return ReadResult{}, wrapError(ErrorCodeUnsupported, "attachment text could not be extracted", err)
	}
	if !ok {
		return ReadResult{}, errorf(ErrorCodeUnsupported, "attachment has no extractable text")
	}

	text := extracted.Text
	total := len(text)
	start := min(offset, total)
	for start < total && !utf8.RuneStart(text[start]) {
		start++
	}
	end := min(start+limit, total)
	if end < total {
		for end > start && !utf8.RuneStart(text[end]) {
			end--
		}
		if end == start {
			_, size := utf8.DecodeRuneInString(text[start:])
			end = min(start+max(size, 1), total)
		}
	}
	truncated := end < total
	nextOffset := 0
	if truncated {
		nextOffset = end
	}
	return ReadResult{
		ArtifactID: summary.ArtifactID,
		Filename:   summary.Filename,
		MediaType:  summary.MediaType,
		TotalBytes: total,
		Offset:     start,
		Content:    text[start:end],
		Truncated:  truncated,
		NextOffset: nextOffset,
	}, nil
}

func (s *Service) Send(ctx context.Context, req *SendRequest) (SendResult, error) {
	outcome, err := s.SendTx(ctx, req)
	if err != nil {
		return SendResult{}, err
	}
	s.BroadcastShared(&outcome)
	return outcome.Result, nil
}

func (s *Service) SendTx(ctx context.Context, req *SendRequest) (SendOutcome, error) {
	if s == nil {
		return SendOutcome{}, errorf(ErrorCodeUnavailable, "attachments service is unavailable")
	}
	if req == nil {
		return SendOutcome{}, errorf(ErrorCodeInvalidArgument, "send request must not be nil")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	if ownerID == "" {
		return SendOutcome{}, errorf(ErrorCodeForbidden, "owner_id is required")
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return SendOutcome{}, errorf(ErrorCodeInvalidArgument, "session_id is required")
	}
	caption := strings.TrimSpace(req.Caption)
	if utf8.RuneCountInString(caption) > MaxCaptionRunes {
		return SendOutcome{}, errorf(ErrorCodeInvalidArgument, "caption exceeds %d characters", MaxCaptionRunes)
	}

	artifactID := strings.TrimSpace(req.ArtifactID)
	relPath := strings.TrimSpace(req.Path)
	hasArtifact := artifactID != ""
	hasInline := req.Content != ""
	hasPath := relPath != ""

	sources := 0
	if hasArtifact {
		sources++
	}
	if hasInline {
		sources++
	}
	if hasPath {
		sources++
	}
	if sources != 1 {
		return SendOutcome{}, errorf(ErrorCodeInvalidArgument, "provide exactly one of artifact_id, content (with filename), or path")
	}

	if err := s.store.VerifyOwnerSession(ctx, ownerID, sessionID); err != nil {
		return SendOutcome{}, err
	}

	var summary ArtifactSummary
	var err error
	switch {
	case hasArtifact:
		summary, err = s.store.GetOwnerArtifact(ctx, ownerID, artifactID)
		if err != nil {
			return SendOutcome{}, err
		}
	case hasInline:
		summary, err = s.storeInlineArtifact(ctx, sessionID, req.Filename, req.MediaType, req.Content)
		if err != nil {
			return SendOutcome{}, err
		}
	case hasPath:
		summary, err = s.storeWorkspaceArtifact(ctx, sessionID, relPath, req.Filename, req.MediaType)
		if err != nil {
			return SendOutcome{}, err
		}
	}

	payload := FileSharedPayload{
		ArtifactID: summary.ArtifactID,
		Filename:   summary.Filename,
		MediaType:  summary.MediaType,
		SizeBytes:  summary.SizeBytes,
		Caption:    caption,
	}
	payloadRaw, err := json.Marshal(payload)
	if err != nil {
		return SendOutcome{}, wrapError(ErrorCodeStorageFailed, "marshal file.shared payload", err)
	}

	eventID, err := newPrefixedID("evt_")
	if err != nil {
		return SendOutcome{}, err
	}
	turnID := cmp.Or(strings.TrimSpace(req.TurnID), eventID)
	author := cmp.Or(strings.TrimSpace(req.AgentID), "Aura")
	now := s.now().UTC()

	ev := turn.Event{
		ID:            eventID,
		SessionID:     sessionID,
		TurnID:        turnID,
		InvocationID:  eventID,
		Author:        author,
		Kind:          EventKindFileShared,
		SchemaVersion: 1,
		Payload:       payloadRaw,
		CreatedAt:     now,
	}
	seq, err := s.events.AppendSequenced(ctx, sessionID, &ev)
	if err != nil {
		return SendOutcome{}, wrapError(ErrorCodeStorageFailed, "append file.shared event", err)
	}
	ev.Sequence = seq

	return SendOutcome{
		Result: SendResult{
			ArtifactID: summary.ArtifactID,
			SessionID:  sessionID,
			Filename:   summary.Filename,
			MediaType:  summary.MediaType,
			SizeBytes:  summary.SizeBytes,
			Caption:    caption,
			EventID:    eventID,
		},
		OwnerID: ownerID,
		Event:   ev,
	}, nil
}

func (s *Service) BroadcastShared(outcome *SendOutcome) {
	if s == nil || s.broadcaster == nil || outcome == nil {
		return
	}
	s.broadcaster.Publish(outcome.OwnerID, &turn.HubFrame{
		Stream:     turn.HubStreamChat,
		Type:       outcome.Event.Kind,
		SessionID:  outcome.Event.SessionID,
		SessionSeq: outcome.Event.Sequence,
		TurnID:     outcome.Event.TurnID,
		Payload:    outcome.Event.Payload,
	})
}

func (s *Service) storeInlineArtifact(ctx context.Context, sessionID, rawFilename, rawMediaType, content string) (ArtifactSummary, error) {
	if strings.TrimSpace(rawFilename) == "" {
		return ArtifactSummary{}, errorf(ErrorCodeInvalidArgument, "filename is required when sending inline content")
	}
	if !utf8.ValidString(content) {
		return ArtifactSummary{}, errorf(ErrorCodeInvalidArgument, "content must be valid UTF-8")
	}
	if len(content) > MaxInlineContentBytes {
		return ArtifactSummary{}, errorf(ErrorCodeTooLarge, "inline content exceeds %d bytes", MaxInlineContentBytes)
	}
	filename := sanitizeFilename(rawFilename)
	mediaType := inferMediaType(rawMediaType, filename, []byte(content))
	artID, err := newPrefixedID("att_")
	if err != nil {
		return ArtifactSummary{}, err
	}
	metaJSON, err := json.Marshal(struct {
		Source string `json:"source"`
	}{Source: "attachments_send_inline"})
	if err != nil {
		return ArtifactSummary{}, wrapError(ErrorCodeStorageFailed, "marshal artifact metadata", err)
	}
	ref, err := s.artifacts.Put(ctx, strings.NewReader(content), &storage.ArtifactMetadata{
		ID:        artID,
		SessionID: sessionID,
		Filename:  filename,
		MediaType: mediaType,
		Metadata:  metaJSON,
	})
	if err != nil {
		return ArtifactSummary{}, wrapError(ErrorCodeStorageFailed, "store inline attachment", err)
	}
	return ArtifactSummary{
		ArtifactID: ref.ID,
		SessionID:  ref.SessionID,
		Filename:   ref.Filename,
		MediaType:  ref.MediaType,
		SizeBytes:  ref.SizeBytes,
		CreatedAt:  ref.CreatedAt,
	}, nil
}

func (s *Service) storeWorkspaceArtifact(ctx context.Context, sessionID, relPath, rawFilename, rawMediaType string) (ArtifactSummary, error) {
	if s.workspaceRoot == "" {
		return ArtifactSummary{}, errorf(ErrorCodeForbidden, "workspace file sharing is not configured")
	}
	cleaned, err := normalizeWorkspaceRelPath(relPath)
	if err != nil {
		return ArtifactSummary{}, err
	}
	root, err := os.OpenRoot(s.workspaceRoot)
	if err != nil {
		return ArtifactSummary{}, errorf(ErrorCodeUnavailable, "workspace root is unavailable")
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(cleaned)
	if err != nil {
		if os.IsNotExist(err) {
			return ArtifactSummary{}, errorf(ErrorCodeNotFound, "workspace file not found")
		}
		return ArtifactSummary{}, errorf(ErrorCodeForbidden, "workspace file could not be opened")
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return ArtifactSummary{}, wrapError(ErrorCodeStorageFailed, "stat workspace file", err)
	}
	if !info.Mode().IsRegular() {
		return ArtifactSummary{}, errorf(ErrorCodeInvalidArgument, "workspace path must refer to a regular file")
	}
	if info.Size() > MaxWorkspaceFileBytes {
		return ArtifactSummary{}, errorf(ErrorCodeTooLarge, "workspace file exceeds %d bytes", MaxWorkspaceFileBytes)
	}

	raw, err := io.ReadAll(io.LimitReader(f, MaxWorkspaceFileBytes+1))
	if err != nil {
		return ArtifactSummary{}, wrapError(ErrorCodeStorageFailed, "read workspace file", err)
	}
	if int64(len(raw)) > MaxWorkspaceFileBytes {
		return ArtifactSummary{}, errorf(ErrorCodeTooLarge, "workspace file exceeds %d bytes", MaxWorkspaceFileBytes)
	}
	if len(raw) == 0 {
		return ArtifactSummary{}, errorf(ErrorCodeInvalidArgument, "workspace file must not be empty")
	}

	nameCandidate := strings.TrimSpace(rawFilename)
	if nameCandidate == "" {
		nameCandidate = path.Base(cleaned)
	}
	filename := sanitizeFilename(nameCandidate)
	mediaType := inferMediaType(rawMediaType, filename, raw)
	artID, err := newPrefixedID("att_")
	if err != nil {
		return ArtifactSummary{}, err
	}
	metaJSON, err := json.Marshal(struct {
		Source string `json:"source"`
	}{Source: "attachments_send_workspace"})
	if err != nil {
		return ArtifactSummary{}, wrapError(ErrorCodeStorageFailed, "marshal artifact metadata", err)
	}
	ref, err := s.artifacts.Put(ctx, bytes.NewReader(raw), &storage.ArtifactMetadata{
		ID:        artID,
		SessionID: sessionID,
		Filename:  filename,
		MediaType: mediaType,
		Metadata:  metaJSON,
	})
	if err != nil {
		return ArtifactSummary{}, wrapError(ErrorCodeStorageFailed, "store workspace attachment", err)
	}
	return ArtifactSummary{
		ArtifactID: ref.ID,
		SessionID:  ref.SessionID,
		Filename:   ref.Filename,
		MediaType:  ref.MediaType,
		SizeBytes:  ref.SizeBytes,
		CreatedAt:  ref.CreatedAt,
	}, nil
}

func normalizeWorkspaceRelPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errorf(ErrorCodeInvalidArgument, "workspace path must not be empty")
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", errorf(ErrorCodeInvalidArgument, "workspace path contains invalid characters")
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(slashed, "/") || filepath.IsAbs(trimmed) {
		return "", errorf(ErrorCodeForbidden, "workspace path must be relative")
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errorf(ErrorCodeForbidden, "workspace path escapes workspace root")
	}
	return cleaned, nil
}

func sanitizeFilename(raw string) string {
	cleaned := strings.TrimSpace(path.Base(strings.ReplaceAll(raw, "\\", "/")))
	if cleaned == "" || cleaned == "." || cleaned == "/" {
		return "attachment.bin"
	}
	var b strings.Builder
	for _, r := range cleaned {
		if r < 0x20 || r == 0x7f || r == '"' || r == ';' {
			continue
		}
		b.WriteRune(r)
		if b.Len() >= MaxFilenameBytes {
			break
		}
	}
	if b.Len() == 0 {
		return "attachment.bin"
	}
	return b.String()
}

func inferMediaType(declared, filename string, sample []byte) string {
	if mt, _, err := mime.ParseMediaType(strings.TrimSpace(declared)); err == nil && mt != "" && mt != "application/octet-stream" {
		return strings.ToLower(mt)
	}
	switch strings.ToLower(path.Ext(filename)) {
	case ".md", ".markdown":
		return "text/markdown"
	case ".csv":
		return "text/csv"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "application/yaml"
	case ".toml":
		return "application/toml"
	case ".pdf":
		return "application/pdf"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".txt", ".log", ".go", ".kt", ".py", ".js", ".ts", ".tsx", ".jsx", ".sql", ".sh", ".css", ".ini":
		return "text/plain"
	case ".html", ".htm":
		return "text/html"
	case ".xml":
		return "application/xml"
	}
	if ext := path.Ext(filename); ext != "" {
		if byExt := mime.TypeByExtension(ext); byExt != "" {
			if mt, _, err := mime.ParseMediaType(byExt); err == nil && mt != "" {
				return strings.ToLower(mt)
			}
		}
	}
	if len(sample) > 0 {
		detected := strings.ToLower(http.DetectContentType(sample))
		if semi := strings.IndexByte(detected, ';'); semi > 0 {
			detected = strings.TrimSpace(detected[:semi])
		}
		if detected != "" {
			return detected
		}
	}
	return "application/octet-stream"
}

func newPrefixedID(prefix string) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	return prefix + strings.ToLower(idBase32.EncodeToString(raw[:]))[:26], nil
}
