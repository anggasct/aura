package discord

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/media"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/vision"
)

const (
	maxAttachmentsPerMessage   = 10
	mediaDownloadTimeout       = 60 * time.Second
	voiceTranscriptUnavailable = "[voice note attached; transcription unavailable]"
)

type attachmentPayload struct {
	URL          string  `json:"url"`
	Filename     string  `json:"filename"`
	Size         int64   `json:"size"`
	ContentType  string  `json:"content_type"`
	DurationSecs float64 `json:"duration_secs,omitempty"`
}

type audioAttachmentResult struct {
	TranscriptText string
	AudioRef       json.RawMessage
}

type MediaStore interface {
	Put(ctx context.Context, content io.Reader, meta *media.Meta) (media.Receipt, error)
}

type SessionEnsurer interface {
	EnsureSession(ctx context.Context, sessionID, ownerID, agentID string) error
	SessionExists(ctx context.Context, sessionID string) (bool, error)
}

type SessionResolver interface {
	ActiveSession(ctx context.Context, conversationKey string) (string, error)
}

func isLoopbackHost(host string) bool {
	trimmed := strings.TrimSuffix(host, ".")
	if trimmed == "localhost" {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

func (a *Adapter) mediaClient() *http.Client {
	if a != nil && a.mediaHTTP != nil {
		return a.mediaHTTP
	}
	if a != nil && a.defaultMediaHTTP != nil {
		return a.defaultMediaHTTP
	}
	return egress.NewAPIClient(nil)
}

func (a *Adapter) voiceNotesEnabled() bool {
	return a != nil && a.speech != nil && a.speech.VoiceNotes && a.speech.Intake != nil && a.speech.STT != nil
}

func (a *Adapter) downloadAttachment(ctx context.Context, attachment *attachmentPayload, limit int64) (*os.File, error) {
	endpoint, err := url.Parse(attachment.URL)
	if err != nil || endpoint.Hostname() == "" {
		return nil, fault.New(ErrorCodeAttachmentRejected, "attachment url is not a valid endpoint")
	}
	allowLoopback := a != nil && a.mediaHTTP != nil
	if endpoint.Scheme != "https" && (!allowLoopback || endpoint.Scheme != "http" || !isLoopbackHost(endpoint.Hostname())) {
		return nil, fault.New(ErrorCodeAttachmentRejected, "attachment url is not a valid https endpoint")
	}
	if attachment.Size <= 0 || attachment.Size > limit {
		return nil, fault.New(ErrorCodeAttachmentRejected, "attachment size is outside the allowed bound")
	}
	intake, ok := media.NewIntake(attachment.Filename, attachment.ContentType)
	if !ok {
		return nil, fault.New(ErrorCodeAttachmentRejected, "attachment media type is not eligible")
	}
	call, cancel := context.WithTimeout(ctx, mediaDownloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(call, http.MethodGet, endpoint.String(), http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := a.mediaClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fault.New(ErrorCodeAttachmentRejected, "attachment download did not succeed")
	}
	if !intake.Served(resp.Header.Get("Content-Type"), false) {
		return nil, fault.New(ErrorCodeAttachmentRejected, "attachment media type is not eligible")
	}
	tmp, err := media.Spool(resp.Body, limit)
	if err != nil {
		if fault.HasCode(err, media.ErrorCodeSizeExceeded) {
			return nil, fault.New(ErrorCodeAttachmentRejected, "attachment size is outside the allowed bound")
		}
		return nil, fault.New(ErrorCodeAttachmentRejected, "attachment download did not complete")
	}
	if err := intake.Verify(tmp); err != nil {
		media.Discard(tmp)
		return nil, fault.Wrap(ErrorCodeAttachmentRejected, "attachment failed content verification", err)
	}
	attachment.ContentType = intake.MediaType
	return tmp, nil
}

func (a *Adapter) storeAttachments(ctx context.Context, attachments []attachmentPayload, sessionID, principalID, principalClass, agentID, messageID string) ([]media.ArtifactSummary, []json.RawMessage, []audioAttachmentResult, error) {
	if len(attachments) == 0 {
		return nil, nil, nil, nil
	}
	if len(attachments) > maxAttachmentsPerMessage {
		return nil, nil, nil, fault.New(ErrorCodeAttachmentRejected, "message carries more attachments than supported")
	}
	stash := a.cfg.MaxAttachmentBytes
	staged := make([]*os.File, 0, len(attachments))
	defer func() {
		for _, tmp := range staged {
			media.Discard(tmp)
		}
	}()
	for index := range attachments {
		tmp, err := a.downloadAttachment(ctx, &attachments[index], stash)
		if err != nil {
			return nil, nil, nil, err
		}
		staged = append(staged, tmp)
	}
	if err := a.sessions.EnsureSession(ctx, sessionID, principalID, agentID); err != nil {
		return nil, nil, nil, err
	}
	summaries := make([]media.ArtifactSummary, 0, len(attachments))
	images := make([]json.RawMessage, len(attachments))
	audios := make([]audioAttachmentResult, len(attachments))
	visionSvc := a.visionService()
	voiceEnabled := a.voiceNotesEnabled()
	for index := range attachments {
		if visionSvc != nil && media.IsVisionImage(attachments[index].ContentType) {
			summary, raw, err := a.putVisionImage(ctx, &attachments[index], staged[index], sessionID, messageID)
			if err != nil {
				return nil, nil, nil, err
			}
			summaries = append(summaries, summary)
			images[index] = raw
			continue
		}
		if voiceEnabled && strings.HasPrefix(attachments[index].ContentType, "audio/") {
			summary, audioRes, err := a.putVoiceAudio(ctx, &attachments[index], staged[index], sessionID, principalID, principalClass, agentID, messageID)
			if err != nil {
				return nil, nil, nil, err
			}
			summaries = append(summaries, summary)
			audios[index] = audioRes
			continue
		}
		receipt, err := a.putAttachment(ctx, &attachments[index], staged[index], sessionID, messageID)
		if err != nil {
			return nil, nil, nil, err
		}
		summaries = append(summaries, media.ArtifactSummary{
			RefID:     receipt.RefID,
			Digest:    receipt.Digest,
			SizeBytes: receipt.SizeBytes,
			Filename:  attachments[index].Filename,
		})
	}
	return summaries, images, audios, nil
}

func (a *Adapter) putVoiceAudio(ctx context.Context, att *attachmentPayload, content *os.File, sessionID, principalID, principalClass, agentID, messageID string) (media.ArtifactSummary, audioAttachmentResult, error) {
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return media.ArtifactSummary{}, audioAttachmentResult{}, fault.New(ErrorCodeAttachmentRejected, "attachment download did not complete")
	}
	verified, err := a.speech.Intake.Ingest(ctx, &speech.IngestRequest{
		Reader:             content,
		SessionID:          sessionID,
		FileName:           media.SanitizeFilename(att.Filename),
		DeclaredMIME:       att.ContentType,
		DeclaredDurationMS: int64(att.DurationSecs * 1000),
		Persist:            true,
	})
	if err != nil {
		return media.ArtifactSummary{}, audioAttachmentResult{}, fault.Wrap(ErrorCodeAttachmentRejected, "audio attachment failed content verification", err)
	}
	if verified.ArtifactID == "" && a.media != nil {
		if _, err := content.Seek(0, io.SeekStart); err != nil {
			return media.ArtifactSummary{}, audioAttachmentResult{}, fault.New(ErrorCodeAttachmentRejected, "attachment download did not complete")
		}
		receipt, err := a.putAttachment(ctx, att, content, sessionID, messageID)
		if err != nil {
			return media.ArtifactSummary{}, audioAttachmentResult{}, err
		}
		verified.ArtifactID = receipt.RefID
	}
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return media.ArtifactSummary{}, audioAttachmentResult{}, fault.New(ErrorCodeAttachmentRejected, "attachment download did not complete")
	}
	transcript, transcribeErr := a.speech.STT.Transcribe(ctx, &speech.AudioSource{
		Reader:       content,
		ArtifactID:   verified.ArtifactID,
		SourceDigest: verified.SourceDigest,
		MIMEType:     verified.MIMEType,
		FileName:     verified.FileName,
		SizeBytes:    verified.SizeBytes,
		DurationMS:   verified.DurationMS,
	}, &speech.TranscribeOptions{
		Language: a.speech.DefaultLanguage,
		Budget: speech.BudgetContext{
			InvocationBaseID: "discord:" + messageID,
			AgentID:          agentID,
			PrincipalID:      principalID,
			PrincipalClass:   principalClass,
		},
	})
	audioRef := speech.AudioRef{
		Kind:         speech.PartKindAudioRef,
		ArtifactID:   verified.ArtifactID,
		SourceDigest: verified.SourceDigest,
		MIMEType:     verified.MIMEType,
		DurationMS:   verified.DurationMS,
		Trust:        "derived_untrusted",
	}
	transcriptText := voiceTranscriptUnavailable
	if transcribeErr != nil {
		a.logger.WarnContext(ctx, "discord voice transcription failed", "component", "discord", "account", a.account.Name, "error", transcribeErr)
	} else if transcript != nil {
		transcriptText = transcript.Text
		audioRef.ProviderID = transcript.ProviderID
		audioRef.Model = transcript.Model
		audioRef.Language = transcript.Language
		if transcript.DurationMS > 0 {
			audioRef.DurationMS = transcript.DurationMS
		}
	}
	rawRef, err := json.Marshal(audioRef)
	if err != nil {
		return media.ArtifactSummary{}, audioAttachmentResult{}, fault.New(ErrorCodeProtocolInvalid, "audio reference is not serializable")
	}
	return media.ArtifactSummary{
		RefID:     verified.ArtifactID,
		Digest:    verified.SourceDigest,
		SizeBytes: verified.SizeBytes,
		Filename:  verified.FileName,
	}, audioAttachmentResult{TranscriptText: transcriptText, AudioRef: rawRef}, nil
}

func (a *Adapter) putVisionImage(ctx context.Context, attachment *attachmentPayload, content *os.File, sessionID, messageID string) (media.ArtifactSummary, json.RawMessage, error) {
	visionSvc := a.visionService()
	if visionSvc == nil {
		return media.ArtifactSummary{}, nil, fault.New(ErrorCodeAttachmentRejected, "image intake is not configured")
	}
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return media.ArtifactSummary{}, nil, fault.New(ErrorCodeAttachmentRejected, "attachment download did not complete")
	}
	source := a.source()
	part, err := visionSvc.Ingest(ctx, &vision.IngestRequest{
		Content:      content,
		DeclaredMIME: attachment.ContentType,
		Filename:     media.SanitizeFilename(attachment.Filename),
		SessionID:    sessionID,
		Provenance: vision.Provenance{
			Source:     source,
			ExternalID: "message:" + messageID,
			TurnID:     messageID,
		},
	})
	if err != nil {
		return media.ArtifactSummary{}, nil, err
	}
	raw, err := vision.MarshalPart(&part)
	if err != nil {
		return media.ArtifactSummary{}, nil, err
	}
	return media.ArtifactSummary{
		RefID:     part.ArtifactID,
		Digest:    part.DerivedDigest,
		SizeBytes: part.EncodedBytes,
		Filename:  media.SanitizeFilename(attachment.Filename),
	}, raw, nil
}

func (a *Adapter) putAttachment(ctx context.Context, attachment *attachmentPayload, content io.Reader, sessionID, messageID string) (media.Receipt, error) {
	extra, err := json.Marshal(map[string]string{"message_id": messageID})
	if err != nil {
		return media.Receipt{}, fault.New(ErrorCodeProtocolInvalid, "artifact metadata is not serializable")
	}
	return a.media.Put(ctx, content, &media.Meta{
		SessionID: sessionID,
		Filename:  media.SanitizeFilename(attachment.Filename),
		MediaType: attachment.ContentType,
		Extra:     extra,
	})
}
