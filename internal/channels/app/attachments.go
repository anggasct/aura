package appchannel

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/document"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/vision"
)

var idBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

type storedInputPart struct {
	Text   string                    `json:"text,omitempty"`
	Image  json.RawMessage           `json:"image,omitempty"`
	Audio  json.RawMessage           `json:"audio,omitempty"`
	Source runtimeingress.PartSource `json:"source,omitempty"`
	Detail string                    `json:"detail,omitempty"`
}

func encodeInputPart(p *runtimeingress.InputPart) (json.RawMessage, error) {
	return json.Marshal(storedInputPart{
		Text:   p.Text,
		Image:  p.Image,
		Audio:  p.Audio,
		Source: p.Source,
		Detail: p.Detail,
	})
}

func decodeInputPart(raw json.RawMessage) (runtimeingress.InputPart, error) {
	var dto storedInputPart
	if err := json.Unmarshal(raw, &dto); err != nil {
		return runtimeingress.InputPart{}, err
	}
	return runtimeingress.InputPart{
		Text:   dto.Text,
		Image:  dto.Image,
		Audio:  dto.Audio,
		Source: dto.Source,
		Detail: dto.Detail,
	}, nil
}

type uploadKeyEntry struct {
	mu   sync.Mutex
	refs int
}

type uploadKeyLocker struct {
	mu      sync.Mutex
	entries map[string]*uploadKeyEntry
}

func newUploadKeyLocker() *uploadKeyLocker {
	return &uploadKeyLocker{entries: map[string]*uploadKeyEntry{}}
}

func (l *uploadKeyLocker) Lock(key string) func() {
	if l == nil {
		return func() {}
	}
	l.mu.Lock()
	entry := l.entries[key]
	if entry == nil {
		entry = &uploadKeyEntry{}
		l.entries[key] = entry
	}
	entry.refs++
	l.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		l.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(l.entries, key)
		}
		l.mu.Unlock()
	}
}

type AttachmentDeps struct {
	Store     *appdevice.Store
	Artifacts storage.ArtifactStore
	Vision    *vision.Service
	SpeechIn  *speech.Intake
	STT       speech.SpeechToTextPort
	MaxBytes  int64
}

func newArtifactID(prefix string) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate artifact id: %w", err)
	}
	return prefix + strings.ToLower(idBase32.EncodeToString(raw[:]))[:26], nil
}

func IsValidNativeAppSessionID(id string) (agentID string, ok bool) {
	parts := strings.Split(id, "/")
	if len(parts) != 3 || parts[1] != "app" {
		return "", false
	}
	agentID = strings.TrimSpace(parts[0])
	token := parts[2]
	if agentID == "" || len(agentID) > 64 || len(token) != 26 {
		return "", false
	}
	for i := range len(agentID) {
		c := agentID[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return "", false
		}
	}
	for i := range len(token) {
		c := token[i]
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return "", false
		}
	}
	return agentID, true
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
		if b.Len() >= 120 {
			break
		}
	}
	if b.Len() == 0 {
		return "attachment.bin"
	}
	return b.String()
}

func normalizeContentType(header string, sample []byte) string {
	mt, _, err := mime.ParseMediaType(strings.TrimSpace(header))
	if err == nil && mt != "" && mt != "application/octet-stream" {
		return strings.ToLower(mt)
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

func (h *Handler) ensureOwnerAppSession(ctx context.Context, sessionID, ownerID string) (turn.Session, error) {
	sess, _, err := h.ensureOwnerAppSessionWithProject(ctx, sessionID, ownerID, "")
	return sess, err
}

func (h *Handler) ensureOwnerAppSessionWithProject(ctx context.Context, sessionID, ownerID, projectID string) (turn.Session, bool, error) {
	if turn.IsReservedSessionID(sessionID) {
		return turn.Session{}, false, fault.New(ErrorCodeForbidden, "cannot send messages to an internal session")
	}
	if h.sessions == nil {
		return turn.Session{}, false, fault.New(ErrorCodeUnavailable, "session store is unavailable")
	}
	cleanProjectID := strings.TrimSpace(projectID)
	sess, err := h.sessions.Get(ctx, sessionID)
	if err == nil {
		if sess.OwnerID != ownerID {
			return turn.Session{}, false, fault.New(ErrorCodeForbidden, "session does not belong to owner")
		}
		if strings.TrimSpace(sess.ProjectID) == "" && cleanProjectID != "" {
			if setErr := h.sessions.SetSessionProject(ctx, ownerID, sess.ID, cleanProjectID); setErr != nil {
				return turn.Session{}, false, setErr
			}
			sess.ProjectID = cleanProjectID
			return sess, true, nil
		}
		return sess, false, nil
	}
	agentID, validNative := IsValidNativeAppSessionID(sessionID)
	if !validNative {
		return turn.Session{}, false, fault.New(ErrorCodeNotFound, "session not found")
	}
	if h.personas != nil && !h.personas.HasAgent(agentID) {
		return turn.Session{}, false, fault.New(ErrorCodeInvalidArgument, "unknown agent id in app session")
	}
	now := h.clock().UTC()
	newSess := turn.Session{
		ID:        sessionID,
		OwnerID:   ownerID,
		AgentID:   agentID,
		Origin:    string(turn.OriginApp),
		ProjectID: cleanProjectID,
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if createErr := h.sessions.Create(ctx, &newSess); createErr != nil {
		existing, getErr := h.sessions.Get(ctx, sessionID)
		if getErr == nil && existing.OwnerID == ownerID {
			if strings.TrimSpace(existing.ProjectID) == "" && cleanProjectID != "" {
				if setErr := h.sessions.SetSessionProject(ctx, ownerID, existing.ID, cleanProjectID); setErr != nil {
					return turn.Session{}, false, setErr
				}
				existing.ProjectID = cleanProjectID
				return existing, true, nil
			}
			return existing, false, nil
		}
		return turn.Session{}, false, createErr
	}
	return newSess, cleanProjectID != "", nil
}

func (h *Handler) handleAttachmentUpload(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.attachments == nil || h.attachments.Store == nil || h.attachments.Artifacts == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "attachments are unavailable")
		return
	}
	sessionID := strings.TrimSpace(r.Header.Get("X-Aura-Session"))
	uploadKey := strings.TrimSpace(r.Header.Get("X-Aura-Upload-Key"))
	if sessionID == "" || uploadKey == "" || len(uploadKey) > 128 {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "X-Aura-Session and X-Aura-Upload-Key headers are required")
		return
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Aura-Content-SHA256")))
	if expectedSHA != "" && len(expectedSHA) != 64 {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "X-Aura-Content-SHA256 must be 64 lowercase hex characters")
		return
	}

	sess, err := h.ensureOwnerAppSession(r.Context(), sessionID, dev.OwnerID)
	if err != nil {
		writeFaultError(w, err)
		return
	}

	maxBytes := h.attachments.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxUploadBytes
	}
	limited := io.LimitReader(r.Body, maxBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read attachment body")
		return
	}
	if int64(len(raw)) > maxBytes {
		writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "attachment exceeds max_upload_bytes")
		return
	}
	if len(raw) == 0 {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "attachment body must not be empty")
		return
	}
	sum := sha256.Sum256(raw)
	actualSHA := hex.EncodeToString(sum[:])
	if expectedSHA != "" && expectedSHA != actualSHA {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "content sha256 mismatch")
		return
	}

	unlockUpload := h.uploadLocks.Lock(sess.ID + "\x00" + uploadKey)
	defer unlockUpload()

	if existing, found, err := h.attachments.Store.GetAttachmentUpload(r.Context(), sess.ID, uploadKey); err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to check attachment upload dedupe")
		return
	} else if found {
		if existing.SHA256 != actualSHA {
			writeAppError(w, http.StatusConflict, ErrorCode(appdevice.ErrorCodeUploadKeyConflict), "upload_key already bound to different content")
			return
		}
		writeJSON(w, http.StatusOK, existing)
		return
	}

	filename := sanitizeFilename(r.Header.Get("X-Aura-Filename"))
	mediaType := normalizeContentType(r.Header.Get("Content-Type"), raw)
	rec, err := h.ingestAttachment(r.Context(), dev, &sess, uploadKey, actualSHA, filename, mediaType, raw)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if err := h.attachments.Store.SaveAttachmentUpload(r.Context(), rec); err != nil {
		if fault.HasCode(err, appdevice.ErrorCodeUploadKeyConflict) {
			writeAppError(w, http.StatusConflict, ErrorCode(appdevice.ErrorCodeUploadKeyConflict), "upload_key already bound to different content")
			return
		}
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to record attachment upload")
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

func (h *Handler) ingestAttachment(
	ctx context.Context,
	dev *appdevice.Device,
	sess *turn.Session,
	uploadKey, actualSHA, filename, mediaType string,
	raw []byte,
) (*appdevice.AttachmentUpload, error) {
	now := h.clock().UTC()

	if strings.HasPrefix(mediaType, "image/") && h.attachments.Vision != nil {
		imgPart, err := h.attachments.Vision.Ingest(ctx, &vision.IngestRequest{
			Content:      bytes.NewReader(raw),
			SessionID:    sess.ID,
			Filename:     filename,
			DeclaredMIME: mediaType,
			Provenance: vision.Provenance{
				Source:     "app",
				ExternalID: uploadKey,
				SessionID:  sess.ID,
				TurnID:     "app-att-" + uploadKey,
			},
		})
		if err != nil {
			return nil, err
		}
		imgRaw, err := vision.MarshalPart(&imgPart)
		if err != nil {
			return nil, err
		}
		part := runtimeingress.InputPart{
			Image:  imgRaw,
			Source: runtimeingress.PartSourceAttachment,
			Detail: imgPart.ArtifactID,
		}
		partRaw, err := encodeInputPart(&part)
		if err != nil {
			return nil, err
		}
		return &appdevice.AttachmentUpload{
			SessionID:         sess.ID,
			UploadKey:         uploadKey,
			SHA256:            actualSHA,
			Kind:              appdevice.AttachmentKindImage,
			PrimaryArtifactID: imgPart.ArtifactID,
			PartJSON:          partRaw,
			CreatedAt:         now,
		}, nil
	}

	if (strings.HasPrefix(mediaType, "audio/") || speech.IsSupportedAudioMIME(mediaType)) && h.attachments.SpeechIn != nil {
		verified, err := h.attachments.SpeechIn.Ingest(ctx, &speech.IngestRequest{
			Reader:           bytes.NewReader(raw),
			SessionID:        sess.ID,
			FileName:         filename,
			DeclaredMIME:     mediaType,
			AllowGenericMIME: true,
			Persist:          true,
		})
		if err != nil {
			return nil, err
		}
		transcriptText := ""
		audioMeta := speech.AudioRef{
			Kind:         speech.PartKindAudioRef,
			ArtifactID:   verified.ArtifactID,
			SourceDigest: verified.SourceDigest,
			MIMEType:     verified.MIMEType,
			DurationMS:   verified.DurationMS,
			Trust:        "untrusted_external",
		}
		if h.attachments.STT != nil {
			tr, sttErr := h.attachments.STT.Transcribe(ctx, &speech.AudioSource{
				Reader:       bytes.NewReader(raw),
				ArtifactID:   verified.ArtifactID,
				SourceDigest: verified.SourceDigest,
				MIMEType:     verified.MIMEType,
				FileName:     verified.FileName,
				SizeBytes:    verified.SizeBytes,
				DurationMS:   verified.DurationMS,
			}, &speech.TranscribeOptions{
				Budget: speech.BudgetContext{
					InvocationBaseID: "app-att-" + uploadKey,
					AgentID:          sess.AgentID,
					PrincipalID:      dev.OwnerID,
					PrincipalClass:   dev.PrincipalClass,
				},
			})
			if sttErr == nil && tr != nil {
				transcriptText = tr.Text
				audioMeta.ProviderID = tr.ProviderID
				audioMeta.Model = tr.Model
				audioMeta.Language = tr.Language
				if tr.DurationMS > 0 {
					audioMeta.DurationMS = tr.DurationMS
				}
			}
		}
		metaRaw, err := json.Marshal(audioMeta)
		if err != nil {
			return nil, err
		}
		part := runtimeingress.InputPart{
			Text:   transcriptText,
			Audio:  metaRaw,
			Source: runtimeingress.PartSourceVoiceTranscript,
			Detail: verified.ArtifactID,
		}
		partRaw, err := encodeInputPart(&part)
		if err != nil {
			return nil, err
		}
		return &appdevice.AttachmentUpload{
			SessionID:         sess.ID,
			UploadKey:         uploadKey,
			SHA256:            actualSHA,
			Kind:              appdevice.AttachmentKindAudio,
			PrimaryArtifactID: verified.ArtifactID,
			PartJSON:          partRaw,
			CreatedAt:         now,
		}, nil
	}

	artID, err := newArtifactID("att_")
	if err != nil {
		return nil, err
	}
	metaJSON, err := json.Marshal(struct {
		Source   string `json:"source"`
		DeviceID string `json:"device_id"`
		SHA256   string `json:"sha256"`
	}{
		Source:   "app",
		DeviceID: dev.ID,
		SHA256:   actualSHA,
	})
	if err != nil {
		return nil, err
	}
	ref, err := h.attachments.Artifacts.Put(ctx, bytes.NewReader(raw), &storage.ArtifactMetadata{
		ID:        artID,
		SessionID: sess.ID,
		Filename:  filename,
		MediaType: mediaType,
		Metadata:  metaJSON,
	})
	if err != nil {
		return nil, err
	}
	var extractedText string
	if extracted, ok, extractErr := document.ExtractText(ctx, filename, mediaType, raw); extractErr == nil && ok {
		extractedText = extracted.Text
	}
	part := runtimeingress.InputPart{
		Text:   formatFileAttachmentPartText(filename, mediaType, len(raw), ref.ID, extractedText),
		Source: runtimeingress.PartSourceAttachment,
		Detail: ref.ID,
	}
	partRaw, err := encodeInputPart(&part)
	if err != nil {
		return nil, err
	}
	return &appdevice.AttachmentUpload{
		SessionID:         sess.ID,
		UploadKey:         uploadKey,
		SHA256:            actualSHA,
		Kind:              appdevice.AttachmentKindFile,
		PrimaryArtifactID: ref.ID,
		PartJSON:          partRaw,
		CreatedAt:         now,
	}, nil
}

func (h *Handler) handleAttachmentDownload(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, artifactID string) {
	if h.attachments == nil || h.attachments.Artifacts == nil || h.sessions == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "attachments are unavailable")
		return
	}
	reader, meta, err := h.attachments.Artifacts.Open(r.Context(), artifactID)
	if err != nil {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "attachment not found")
		return
	}
	defer func() { _ = reader.Close() }()
	if strings.TrimSpace(meta.SessionID) == "" {
		if h.images == nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "attachment access denied")
			return
		}
		if _, imgErr := h.images.GetByArtifactID(r.Context(), dev.OwnerID, artifactID); imgErr != nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "attachment access denied")
			return
		}
	} else {
		sess, err := h.sessions.Get(r.Context(), meta.SessionID)
		if err != nil || sess.OwnerID != dev.OwnerID {
			writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "attachment access denied")
			return
		}
	}
	ct := strings.TrimSpace(meta.MediaType)
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", `attachment; filename="`+sanitizeFilename(meta.Filename)+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if len(meta.Metadata) > 0 {
		var metaObj struct {
			OutputSHA256 string `json:"output_sha256"`
		}
		if err := json.Unmarshal(meta.Metadata, &metaObj); err == nil && metaObj.OutputSHA256 != "" {
			w.Header().Set("ETag", `"`+metaObj.OutputSHA256+`"`)
			w.Header().Set("Cache-Control", "private, max-age=3600, immutable")
		}
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, reader)
}

const maxAttachmentInlineExtractBytes = 20000

func formatFileAttachmentPartText(filename, mediaType string, rawLen int, artifactID, extracted string) string {
	header := fmt.Sprintf("[attached file: %s (%s, %d bytes) artifact_id=%s]", filename, mediaType, rawLen, artifactID)
	trimmed := strings.TrimSpace(extracted)
	if trimmed == "" {
		return header
	}
	total := len(trimmed)
	preview := trimmed
	truncated := false
	if total > maxAttachmentInlineExtractBytes {
		cut := maxAttachmentInlineExtractBytes
		for cut > 0 && !utf8.RuneStart(trimmed[cut]) {
			cut--
		}
		preview = trimmed[:cut]
		truncated = true
	}
	var b strings.Builder
	b.WriteString(header)
	b.WriteString("\n\n--- extracted_content ---\n")
	b.WriteString(preview)
	if truncated {
		fmt.Fprintf(&b, "\n[truncated: showing %d of %d bytes; use aura_attachments_read with artifact_id=%s to read more]", len(preview), total, artifactID)
	}
	b.WriteString("\n--- end_extracted_content ---")
	return b.String()
}
