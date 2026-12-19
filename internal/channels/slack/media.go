package slack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/channels/kit/media"
	"github.com/anggasct/aura/internal/platform/storage"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const maxFilesPerMessage = 5

func (a *Adapter) ingestFiles(ctx context.Context, sessionID string, files []slackFile) []runtimeingress.InputPart {
	if len(files) == 0 || a.media == nil {
		return nil
	}
	botToken, ok := a.botToken()
	if !ok {
		return nil
	}
	limit := min(len(files), maxFilesPerMessage)
	parts := make([]runtimeingress.InputPart, 0, limit)
	for i := range limit {
		part, ok := a.ingestSingleFile(ctx, botToken, sessionID, &files[i])
		if ok {
			parts = append(parts, part)
		}
	}
	return parts
}

func (a *Adapter) ingestSingleFile(ctx context.Context, botToken, sessionID string, file *slackFile) (runtimeingress.InputPart, bool) {
	if file == nil {
		return runtimeingress.InputPart{}, false
	}
	if !media.Eligible(file.MIMEType) {
		a.logger.WarnContext(ctx, "slack attachment skipped: ineligible mime type", "component", "slack", "instance", a.cfg.Instance)
		return runtimeingress.InputPart{}, false
	}
	if file.Size <= 0 || file.Size > a.cfg.MaxFileBytes {
		a.logger.WarnContext(ctx, "slack attachment skipped: size out of bounds", "component", "slack", "instance", a.cfg.Instance)
		return runtimeingress.InputPart{}, false
	}
	downloadURL := file.URLPrivateDownload
	if downloadURL == "" {
		downloadURL = file.URLPrivate
	}
	if downloadURL == "" {
		return runtimeingress.InputPart{}, false
	}
	callCtx, cancel := context.WithTimeout(ctx, fileDownloadTimeout)
	defer cancel()
	resp, err := a.client.downloadFile(callCtx, botToken, downloadURL)
	if err != nil {
		a.logger.WarnContext(ctx, "slack attachment download failed", "component", "slack", "instance", a.cfg.Instance, "error", err)
		return runtimeingress.InputPart{}, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.ContentLength > a.cfg.MaxFileBytes {
		a.logger.WarnContext(ctx, "slack attachment skipped: content length exceeds bound", "component", "slack", "instance", a.cfg.Instance)
		return runtimeingress.InputPart{}, false
	}
	spooled, err := media.Spool(resp.Body, a.cfg.MaxFileBytes)
	if err != nil {
		a.logger.WarnContext(ctx, "slack attachment spool failed", "component", "slack", "instance", a.cfg.Instance, "error", err)
		return runtimeingress.InputPart{}, false
	}
	defer media.Discard(spooled)
	sniffBuf := make([]byte, 512)
	n, _ := spooled.Read(sniffBuf)
	if _, err := spooled.Seek(0, io.SeekStart); err != nil {
		return runtimeingress.InputPart{}, false
	}
	resolvedMIME := resolveAttachmentMIME(file.MIMEType, resp.Header.Get("Content-Type"), sniffBuf[:n])
	if !media.Eligible(resolvedMIME) {
		a.logger.WarnContext(ctx, "slack attachment skipped: sniffed mime ineligible", "component", "slack", "instance", a.cfg.Instance)
		return runtimeingress.InputPart{}, false
	}
	filename := media.SanitizeFilename(file.Name)
	extra, err := json.Marshal(map[string]string{
		"source":   "slack",
		"file_id":  file.ID,
		"filename": filename,
	})
	if err != nil {
		return runtimeingress.InputPart{}, false
	}
	receipt, err := a.media.Put(callCtx, spooled, &media.Meta{
		SessionID: sessionID,
		Filename:  filename,
		MediaType: resolvedMIME,
		Extra:     extra,
	})
	if err != nil {
		a.logger.WarnContext(ctx, "slack attachment store failed", "component", "slack", "instance", a.cfg.Instance, "error", err)
		return runtimeingress.InputPart{}, false
	}
	summary := fmt.Sprintf("[attachment %s (%s, %d bytes, ref=%s)]", filename, resolvedMIME, receipt.SizeBytes, receipt.RefID)
	part := runtimeingress.InputPart{
		Text:   summary,
		Source: runtimeingress.PartSourceAttachment,
		Detail: resolvedMIME,
	}
	if media.IsVisionImage(resolvedMIME) {
		if encoded, err := json.Marshal(media.ArtifactSummary{
			RefID:     receipt.RefID,
			Digest:    receipt.Digest,
			SizeBytes: receipt.SizeBytes,
			Filename:  filename,
		}); err == nil {
			part.Image = encoded
		}
	}
	return part, true
}

func resolveAttachmentMIME(declared, headerCT string, sniffed []byte) string {
	if base := storage.BaseMediaType(declared); media.Eligible(base) {
		return base
	}
	if base := storage.BaseMediaType(headerCT); media.Eligible(base) {
		return base
	}
	if len(sniffed) > 0 {
		detected := storage.BaseMediaType(http.DetectContentType(sniffed))
		if strings.TrimSpace(detected) != "" {
			return detected
		}
	}
	return storage.BaseMediaType(declared)
}
