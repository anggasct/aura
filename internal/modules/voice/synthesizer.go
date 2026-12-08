package voice

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/anggasct/aura/internal/platform/speech"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
)

var _ runtimeengine.SpeechReplySynthesizer = (*Service)(nil)

func (s *Service) MaybeSynthesizeReply(ctx context.Context, req *runtimeengine.SpeechReplyRequest) (*runtimechannelhost.AudioAttachment, error) {
	var skipped *runtimechannelhost.AudioAttachment
	if s == nil || req == nil || !s.cfg.TTS.Enabled || s.tts == nil || s.intake == nil {
		return skipped, nil
	}
	replyMode, ttsVoice, _, err := s.resolveEffectivePreference(ctx, req.SessionID, req.Channel)
	if err != nil {
		return s.handleReplyFallback(ctx, "preference_lookup", err)
	}
	switch replyMode {
	case "always":
	case "inbound_voice":
		if !req.InboundVoice {
			return skipped, nil
		}
	default:
		return skipped, nil
	}
	normalized := speech.NormalizeForSpeech(req.Text)
	if normalized == "" {
		return skipped, nil
	}
	maxChars := s.cfg.TTS.MaxInputChars
	if maxChars <= 0 {
		maxChars = speech.Default().TTS.MaxInputChars
	}
	if len([]rune(normalized)) > maxChars {
		return s.handleReplyFallback(ctx, "max_input_chars", errorf(ErrorCodeSynthesisFailed, "reply text exceeds tts max_input_chars %d", maxChars))
	}
	format := s.cfg.TTS.Format
	if format == "" {
		format = speech.FormatOggOpus
	}
	stream, err := s.tts.Synthesize(ctx, normalized, &speech.SynthesizeOptions{
		Voice:  ttsVoice,
		Format: format,
		Speed:  s.cfg.TTS.Speed,
		Budget: speech.BudgetContext{
			InvocationBaseID: req.TurnID,
			AgentID:          req.AgentID,
			PrincipalID:      req.PrincipalID,
			PrincipalClass:   req.PrincipalClass,
		},
	})
	if err != nil {
		return s.handleReplyFallback(ctx, "synthesis_error", err)
	}
	defer func() { _ = stream.Body.Close() }()
	verified, err := s.intake.Ingest(ctx, &speech.IngestRequest{
		Reader:           stream.Body,
		SessionID:        strings.TrimSpace(req.SessionID),
		FileName:         "reply" + speech.FormatExtension(format),
		DeclaredMIME:     stream.MIMEType,
		AllowGenericMIME: true,
		Persist:          true,
	})
	if err != nil {
		return s.handleReplyFallback(ctx, "ingest_error", err)
	}
	return &runtimechannelhost.AudioAttachment{
		ArtifactID:   verified.ArtifactID,
		MIMEType:     verified.MIMEType,
		FileName:     verified.FileName,
		DurationMS:   verified.DurationMS,
		Voice:        ttsVoice,
		AsVoiceNote:  verified.MIMEType == "audio/ogg",
		FallbackText: req.Text,
	}, nil
}

func (s *Service) handleReplyFallback(ctx context.Context, reason string, err error) (*runtimechannelhost.AudioAttachment, error) {
	var skipped *runtimechannelhost.AudioAttachment
	if s.cfg.TTS.FallbackToText {
		s.logger.WarnContext(ctx, "speech reply fell back to text", "component", "voice", "reason", reason, "error", err)
		meter := otel.Meter("github.com/anggasct/aura/internal/platform/speech")
		if counter, cErr := meter.Int64Counter("aura.speech.fallback_total"); cErr == nil {
			counter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
		}
		return skipped, nil
	}
	return nil, wrapf(ErrorCodeSynthesisFailed, err, "speech reply synthesis failed (%s)", reason)
}
