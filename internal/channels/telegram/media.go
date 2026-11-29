package telegram

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/media"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/storage"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/vision"
)

const defaultMediaTimeout = 60 * time.Second

const (
	kindPhoto     = "photo"
	kindDocument  = "document"
	kindAudio     = "audio"
	kindVoice     = "voice"
	kindVideo     = "video"
	kindVideoNote = "video_note"
	kindAnimation = "animation"
)

const photoMediaType = "image/jpeg"

var mediaExtensions = map[string]string{
	"image/jpeg":      ".jpg",
	"image/png":       ".png",
	"image/webp":      ".webp",
	"image/gif":       ".gif",
	"audio/ogg":       ".ogg",
	"audio/mpeg":      ".mp3",
	"audio/mp4":       ".m4a",
	"video/mp4":       ".mp4",
	"application/pdf": ".pdf",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": ".docx",
	"text/markdown": ".md",
	"text/plain":    ".txt",
	"text/html":     ".html",
	"text/csv":      ".csv",
}

type MediaStore interface {
	Put(ctx context.Context, content io.Reader, meta *media.Meta) (media.Receipt, error)
}

type UpdateLedger interface {
	Claimed(ctx context.Context, source, externalID string) (bool, error)
}

type attachment struct {
	kind      string
	fileID    string
	declared  int64
	mediaType string
	filename  string
}

func (m *message) hasMedia() bool {
	return len(m.Photo) > 0 || m.Document != nil || m.Audio != nil || m.Voice != nil || m.Video != nil || m.VideoNote != nil || m.Animation != nil
}

func (m *message) body() string {
	if m.Text != "" {
		return m.Text
	}
	return m.Caption
}

func (m *message) bodyEntities() []messageEntity {
	if m.Text != "" {
		return m.Entities
	}
	return m.CaptionEntities
}

func (m *message) hasContent() bool {
	return strings.TrimSpace(m.body()) != "" || m.hasMedia()
}

func (m *message) attachment(limit int64) (attachment, bool) {
	candidates := []struct {
		kind     string
		file     *mediaFile
		fallback string
	}{
		{kindAnimation, m.Animation, "video/mp4"},
		{kindVideoNote, m.VideoNote, "video/mp4"},
		{kindVideo, m.Video, "video/mp4"},
		{kindVoice, m.Voice, "audio/ogg"},
		{kindAudio, m.Audio, "audio/mpeg"},
		{kindDocument, m.Document, ""},
	}
	for _, candidate := range candidates {
		if candidate.file == nil {
			continue
		}
		mediaType := candidate.file.MimeType
		if strings.TrimSpace(mediaType) == "" {
			mediaType = candidate.fallback
		}
		return newAttachment(candidate.kind, candidate.file, storage.BaseMediaType(mediaType)), true
	}
	if photo, ok := largestPhoto(m.Photo, limit); ok {
		return newAttachment(kindPhoto, &photo, photoMediaType), true
	}
	return attachment{}, false
}

func newAttachment(kind string, file *mediaFile, mediaType string) attachment {
	name := file.FileName
	if strings.TrimSpace(name) == "" {
		name = kind + mediaExtensions[mediaType]
	}
	return attachment{
		kind:      kind,
		fileID:    file.FileID,
		declared:  file.FileSize,
		mediaType: mediaType,
		filename:  media.SanitizeFilename(name),
	}
}

func largestPhoto(sizes []mediaFile, limit int64) (mediaFile, bool) {
	var best mediaFile
	found := false
	for _, size := range sizes {
		if size.FileSize > limit {
			continue
		}
		if !found || size.Width*size.Height > best.Width*best.Height || size.Width*size.Height == best.Width*best.Height && size.FileSize > best.FileSize {
			best, found = size, true
		}
	}
	return best, found
}

func (a *Adapter) visionService() *vision.Service {
	if a == nil {
		return nil
	}
	return a.images
}

func (a *Adapter) stageMedia(ctx context.Context, msg *message, envelope *runtimeingress.IngressEnvelope) (bool, error) {
	if a.ledger != nil {
		claimed, err := a.ledger.Claimed(ctx, envelope.Source, envelope.ExternalID)
		if err != nil {
			return false, fault.Wrap(ErrorCodeIntakeFailed, "update ledger is not readable", err)
		}
		if claimed {
			return false, nil
		}
	}
	if err := a.intakeMedia(ctx, msg, envelope); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		a.logger.WarnContext(ctx, "telegram attachment intake failed", "component", "telegram", "account", a.account.Name, "error", err)
		a.drop(ctx, messageScope(msg), dropAttachmentFailed, true)
		return false, nil
	}
	return true, nil
}

func (a *Adapter) intakeMedia(ctx context.Context, msg *message, envelope *runtimeingress.IngressEnvelope) error {
	limit := a.cfg.MaxAttachmentBytes
	item, ok := msg.attachment(limit)
	if !ok || item.fileID == "" || item.declared > limit {
		return fault.New(ErrorCodeAttachmentRejected, "attachment is not eligible")
	}
	intake, ok := media.NewIntake(item.filename, item.mediaType)
	if !ok {
		return fault.New(ErrorCodeAttachmentRejected, "attachment is not eligible")
	}
	item.mediaType = intake.MediaType
	if a.artifacts == nil {
		return fault.New(ErrorCodeAttachmentRejected, "media storage is not configured")
	}
	token, ok := a.botToken()
	if !ok {
		return errTokenUnavailable
	}
	call, cancel := context.WithTimeout(ctx, a.mediaTimeout)
	defer cancel()
	info, err := a.bot.getFile(call, token, item.fileID)
	if err != nil {
		return err
	}
	if info.FileSize > limit {
		return fault.New(ErrorCodeAttachmentRejected, "attachment exceeds the size bound")
	}
	file, err := a.bot.download(call, token, info.FilePath, limit, intake)
	if err != nil {
		return err
	}
	defer media.Discard(file)
	if err := intake.Verify(file); err != nil {
		return fault.Wrap(ErrorCodeAttachmentRejected, "attachment failed content verification", err)
	}
	summary, image, err := a.storeAttachment(call, &item, file, envelope, msg)
	if err != nil {
		return err
	}
	if err := attachArtifacts(envelope, []media.ArtifactSummary{summary}); err != nil {
		return err
	}
	source := runtimeingress.PartSourceAttachment
	detail := attachmentDetail(item.mediaType, item.kind)
	if msg.relayed() {
		source = runtimeingress.PartSourceRelayed
		detail = msg.relayedDetail()
	}
	emitted := false
	if media.IsKnowledgeDocument(item.mediaType) {
		envelope.Parts = append(envelope.Parts, runtimeingress.InputPart{
			Text:   media.ReferencePart(&summary, item.mediaType),
			Source: source,
			Detail: detail,
		})
		emitted = true
	}
	if len(image) > 0 {
		envelope.Parts = append(envelope.Parts, runtimeingress.InputPart{
			Image:  image,
			Source: source,
			Detail: detail,
		})
		emitted = true
	}
	if !emitted {
		if strings.TrimSpace(envelope.Parts[0].Text) == "" {
			envelope.Parts[0].Text = "[" + item.kind + " attachment]"
			envelope.Parts[0].Source = source
			envelope.Parts[0].Detail = detail
		} else {
			envelope.Parts = append(envelope.Parts, runtimeingress.InputPart{
				Text:   "[" + item.kind + " attachment]",
				Source: source,
				Detail: detail,
			})
		}
	}
	return nil
}

func attachmentDetail(mediaType, kind string) string {
	switch {
	case strings.HasPrefix(mediaType, "image/"), kind == kindPhoto:
		return "image"
	case strings.HasPrefix(mediaType, "audio/"), kind == kindAudio, kind == kindVoice:
		return "audio"
	case strings.HasPrefix(mediaType, "video/"), kind == kindVideo, kind == kindVideoNote, kind == kindAnimation:
		return "video"
	default:
		return "document"
	}
}

func (a *Adapter) storeAttachment(ctx context.Context, item *attachment, content *os.File, envelope *runtimeingress.IngressEnvelope, msg *message) (media.ArtifactSummary, json.RawMessage, error) {
	origin := strconv.FormatInt(msg.Chat.ID, 10) + ":" + strconv.FormatInt(msg.MessageID, 10)
	if svc := a.visionService(); svc != nil && media.IsVisionImage(item.mediaType) {
		part, err := svc.Ingest(ctx, &vision.IngestRequest{
			Content:      content,
			DeclaredMIME: item.mediaType,
			Filename:     item.filename,
			SessionID:    envelope.ConversationID,
			Provenance: vision.Provenance{
				Source:     a.source(),
				ExternalID: "message:" + origin,
				TurnID:     strconv.FormatInt(msg.MessageID, 10),
			},
		})
		if err != nil {
			return media.ArtifactSummary{}, nil, fault.Wrap(ErrorCodeAttachmentRejected, "image intake failed", err)
		}
		raw, err := vision.MarshalPart(&part)
		if err != nil {
			return media.ArtifactSummary{}, nil, fault.Wrap(ErrorCodeAttachmentRejected, "image reference is not serializable", err)
		}
		return media.ArtifactSummary{RefID: part.ArtifactID, Digest: part.DerivedDigest, SizeBytes: part.EncodedBytes, Filename: item.filename}, raw, nil
	}
	extra, err := json.Marshal(map[string]string{"message_id": origin, "kind": item.kind})
	if err != nil {
		return media.ArtifactSummary{}, nil, fault.New(ErrorCodeProtocolInvalid, "artifact metadata is not serializable")
	}
	receipt, err := a.artifacts.Put(ctx, content, &media.Meta{
		SessionID: envelope.ConversationID,
		Filename:  item.filename,
		MediaType: item.mediaType,
		Extra:     extra,
	})
	if err != nil {
		return media.ArtifactSummary{}, nil, fault.Wrap(ErrorCodeAttachmentRejected, "artifact storage failed", err)
	}
	return media.ArtifactSummary{RefID: receipt.RefID, Digest: receipt.Digest, SizeBytes: receipt.SizeBytes, Filename: item.filename}, nil, nil
}

func attachArtifacts(envelope *runtimeingress.IngressEnvelope, summaries []media.ArtifactSummary) error {
	var reference replyReference
	if err := json.Unmarshal(envelope.ReplyContext, &reference); err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "reply context is not decodable")
	}
	reference.Artifacts = summaries
	raw, err := json.Marshal(reference)
	if err != nil {
		return fault.New(ErrorCodeProtocolInvalid, "reply context is not serializable")
	}
	envelope.ReplyContext = raw
	return nil
}
