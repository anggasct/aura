package voice

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/speech"
)

const (
	voiceNativeStatusUnavailable = "unavailable"
	maxSpeakTextRunes            = 4096
)

type ServiceDeps struct {
	Config            speech.Config
	Store             *SQLiteStore
	Intake            *speech.Intake
	STT               speech.SpeechToTextPort
	TTS               speech.TextToSpeechPort
	LiveVoice         LiveVoiceController
	VoiceNativeStatus string
	TempDir           string
	Now               func() time.Time
	Logger            *slog.Logger
}

type Service struct {
	cfg               speech.Config
	store             *SQLiteStore
	intake            *speech.Intake
	stt               speech.SpeechToTextPort
	tts               speech.TextToSpeechPort
	liveVoice         LiveVoiceController
	voiceNativeStatus string
	tempDir           string
	now               func() time.Time
	logger            *slog.Logger
}

type StatusResult struct {
	VoiceNotesEnabled bool
	TTSEnabled        bool
	STTProvider       string
	TTSProvider       string
	ReplyMode         string
	TTSVoice          string
	STTLanguage       string
	VoiceNativeStatus string
}

type ConfigureRequest struct {
	Scope       string
	ReplyMode   string
	TTSVoice    string
	STTLanguage string
	HasMode     bool
	HasVoice    bool
	HasLanguage bool
}

type TranscribeFileRequest struct {
	Reader       io.Reader
	FileName     string
	DeclaredMIME string
	SessionID    string
	Language     string
	ProviderID   string
	Budget       speech.BudgetContext
}

type TranscribeResult struct {
	Text       string
	Language   string
	DurationMS int64
	ProviderID string
	Model      string
	ArtifactID string
	Truncated  bool
}

type SpeakRequest struct {
	Text       string
	Voice      string
	Format     string
	ProviderID string
	SessionID  string
	Budget     speech.BudgetContext
}

type SpeakResult struct {
	ArtifactID string
	MIMEType   string
	DurationMS int64
	Bytes      int64
	ProviderID string
	Model      string
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "voice service deps must not be nil")
	}
	if deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "voice store must not be nil")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := deps.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	nativeStatus := strings.TrimSpace(deps.VoiceNativeStatus)
	if nativeStatus == "" {
		nativeStatus = voiceNativeStatusUnavailable
	}
	return &Service{
		cfg:               deps.Config,
		store:             deps.Store,
		intake:            deps.Intake,
		stt:               deps.STT,
		tts:               deps.TTS,
		liveVoice:         deps.LiveVoice,
		voiceNativeStatus: nativeStatus,
		tempDir:           deps.TempDir,
		now:               now,
		logger:            logger,
	}, nil
}

func (s *Service) resolveEffectivePreference(ctx context.Context, sessionID, channel string) (replyMode, ttsVoice, sttLang string, err error) {
	replyMode = s.cfg.TTS.ReplyMode
	if replyMode == "" {
		replyMode = "off"
	}
	ttsVoice = s.cfg.TTS.Voice
	sttLang = s.cfg.VoiceNotes.DefaultLanguage

	scopes := []string{ScopeGlobal}
	if chScope := channelScopeFor(channel); chScope != "" {
		scopes = append(scopes, chScope)
	}
	if strings.TrimSpace(sessionID) != "" {
		scopes = append(scopes, ScopeSessionPrefix+strings.TrimSpace(sessionID))
	}
	for _, scope := range scopes {
		pref, found, getErr := s.store.Get(ctx, scope)
		if getErr != nil {
			return "", "", "", getErr
		}
		if !found {
			continue
		}
		if pref.ReplyMode != "" {
			replyMode = pref.ReplyMode
		}
		if pref.TTSVoice != "" {
			ttsVoice = pref.TTSVoice
		}
		if pref.STTLanguage != "" {
			sttLang = pref.STTLanguage
		}
	}
	return replyMode, ttsVoice, sttLang, nil
}

func channelScopeFor(origin string) string {
	trimmed := strings.TrimSpace(strings.ToLower(origin))
	channel, _, _ := strings.Cut(trimmed, ":")
	switch channel {
	case "telegram":
		return ScopeChannelTelegram
	case "discord":
		return ScopeChannelDiscord
	default:
		return ""
	}
}

func (s *Service) Status(ctx context.Context, sessionID, channel string) (StatusResult, error) {
	replyMode, ttsVoice, sttLang, err := s.resolveEffectivePreference(ctx, sessionID, channel)
	if err != nil {
		return StatusResult{}, err
	}
	return StatusResult{
		VoiceNotesEnabled: s.cfg.VoiceNotes.Enabled,
		TTSEnabled:        s.cfg.TTS.Enabled,
		STTProvider:       s.cfg.STTProvider,
		TTSProvider:       s.cfg.TTSProvider,
		ReplyMode:         replyMode,
		TTSVoice:          ttsVoice,
		STTLanguage:       sttLang,
		VoiceNativeStatus: s.voiceNativeStatus,
	}, nil
}

func (s *Service) JoinLiveVoice(ctx context.Context, req *LiveVoiceJoinRequest) (LiveVoiceSessionInfo, error) {
	if req == nil {
		return LiveVoiceSessionInfo{}, errorf(ErrorCodeInvalidArgument, "join request must not be nil")
	}
	guildID := strings.TrimSpace(req.GuildID)
	channelID := strings.TrimSpace(req.ChannelID)
	if guildID == "" || channelID == "" {
		return LiveVoiceSessionInfo{}, errorf(ErrorCodeInvalidArgument, "guild_id and channel_id are required")
	}
	if s.liveVoice == nil {
		return LiveVoiceSessionInfo{}, errorf(ErrorCodeCapabilityUnavailable, "voice-native Discord live voice is unavailable")
	}
	return s.liveVoice.Join(ctx, &LiveVoiceJoinRequest{
		GuildID:       guildID,
		ChannelID:     channelID,
		TextChannelID: strings.TrimSpace(req.TextChannelID),
		AgentID:       strings.TrimSpace(req.AgentID),
	})
}

func (s *Service) LeaveLiveVoice(ctx context.Context, guildID string) (LiveVoiceSessionInfo, error) {
	if s.liveVoice == nil {
		return LiveVoiceSessionInfo{}, errorf(ErrorCodeCapabilityUnavailable, "voice-native Discord live voice is unavailable")
	}
	return s.liveVoice.Leave(ctx, strings.TrimSpace(guildID))
}

func (s *Service) Configure(ctx context.Context, req *ConfigureRequest) (Preference, error) {
	if req == nil {
		return Preference{}, errorf(ErrorCodeInvalidArgument, "configure request must not be nil")
	}
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = ScopeGlobal
	}
	if err := ValidateScope(scope); err != nil {
		return Preference{}, err
	}
	existing, found, err := s.store.Get(ctx, scope)
	if err != nil {
		return Preference{}, err
	}
	next := Preference{
		Scope:       scope,
		ReplyMode:   s.cfg.TTS.ReplyMode,
		TTSVoice:    s.cfg.TTS.Voice,
		STTLanguage: s.cfg.VoiceNotes.DefaultLanguage,
	}
	if next.ReplyMode == "" {
		next.ReplyMode = "off"
	}
	if found {
		next = existing
	}
	if req.HasMode {
		next.ReplyMode = strings.TrimSpace(req.ReplyMode)
	}
	if req.HasVoice {
		next.TTSVoice = strings.TrimSpace(req.TTSVoice)
	}
	if req.HasLanguage {
		next.STTLanguage = strings.TrimSpace(req.STTLanguage)
	}
	return s.store.Upsert(ctx, &next)
}

func (s *Service) TranscribeFile(ctx context.Context, req *TranscribeFileRequest) (TranscribeResult, error) {
	if req == nil || req.Reader == nil {
		return TranscribeResult{}, errorf(ErrorCodeInvalidArgument, "audio source reader must not be nil")
	}
	if s.stt == nil || s.intake == nil {
		return TranscribeResult{}, errorf(ErrorCodeNotConfigured, "speech transcription is not configured")
	}
	maxBytes := int64(s.cfg.VoiceNotes.MaxEncodedBytes)
	if maxBytes <= 0 {
		maxBytes = int64(speech.Default().VoiceNotes.MaxEncodedBytes)
	}
	if s.tempDir != "" {
		if err := os.MkdirAll(s.tempDir, 0o700); err != nil {
			return TranscribeResult{}, wrapf(ErrorCodeTranscriptionFailed, err, "prepare voice spool directory")
		}
	}
	tmp, err := os.CreateTemp(s.tempDir, "aura-voice-op-*.bin")
	if err != nil {
		return TranscribeResult{}, wrapf(ErrorCodeTranscriptionFailed, err, "create voice spool file")
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()
	written, err := io.Copy(tmp, io.LimitReader(req.Reader, maxBytes+1))
	if err != nil {
		return TranscribeResult{}, wrapf(ErrorCodeTranscriptionFailed, err, "read audio source")
	}
	if written == 0 {
		return TranscribeResult{}, errorf(ErrorCodeInvalidArgument, "audio source is empty")
	}
	if written > maxBytes {
		return TranscribeResult{}, errorf(ErrorCodeInvalidArgument, "audio source exceeds %d bytes", maxBytes)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return TranscribeResult{}, wrapf(ErrorCodeTranscriptionFailed, err, "rewind spooled audio")
	}
	verified, err := s.intake.Ingest(ctx, &speech.IngestRequest{
		Reader:           tmp,
		SessionID:        strings.TrimSpace(req.SessionID),
		FileName:         req.FileName,
		DeclaredMIME:     req.DeclaredMIME,
		AllowGenericMIME: true,
		Persist:          strings.TrimSpace(req.SessionID) != "",
	})
	if err != nil {
		return TranscribeResult{}, translateSpeechError(err, ErrorCodeTranscriptionFailed)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return TranscribeResult{}, wrapf(ErrorCodeTranscriptionFailed, err, "rewind spooled audio")
	}
	lang := strings.TrimSpace(req.Language)
	if lang == "" {
		_, _, resolvedLang, resolveErr := s.resolveEffectivePreference(ctx, req.SessionID, "")
		if resolveErr == nil {
			lang = resolvedLang
		}
	}
	transcript, err := s.stt.Transcribe(ctx, &speech.AudioSource{
		Reader:       tmp,
		ArtifactID:   verified.ArtifactID,
		SourceDigest: verified.SourceDigest,
		MIMEType:     verified.MIMEType,
		FileName:     verified.FileName,
		SizeBytes:    verified.SizeBytes,
		DurationMS:   verified.DurationMS,
	}, &speech.TranscribeOptions{
		ProviderID: strings.TrimSpace(req.ProviderID),
		Language:   lang,
		Budget:     req.Budget,
	})
	if err != nil {
		return TranscribeResult{}, translateSpeechError(err, ErrorCodeTranscriptionFailed)
	}
	durationMS := verified.DurationMS
	if transcript.DurationMS > 0 {
		durationMS = transcript.DurationMS
	}
	return TranscribeResult{
		Text:       transcript.Text,
		Language:   transcript.Language,
		DurationMS: durationMS,
		ProviderID: transcript.ProviderID,
		Model:      transcript.Model,
		ArtifactID: verified.ArtifactID,
		Truncated:  transcript.Truncated,
	}, nil
}

func (s *Service) Speak(ctx context.Context, req *SpeakRequest) (SpeakResult, error) {
	if req == nil {
		return SpeakResult{}, errorf(ErrorCodeInvalidArgument, "speak request must not be nil")
	}
	text := strings.TrimSpace(req.Text)
	if text == "" || len([]rune(text)) > maxSpeakTextRunes {
		return SpeakResult{}, errorf(ErrorCodeInvalidArgument, "text must be between 1 and %d characters", maxSpeakTextRunes)
	}
	if s.tts == nil || s.intake == nil {
		return SpeakResult{}, errorf(ErrorCodeNotConfigured, "speech synthesis is not configured")
	}
	voiceName := strings.TrimSpace(req.Voice)
	if voiceName == "" {
		_, resolvedVoice, _, resolveErr := s.resolveEffectivePreference(ctx, req.SessionID, "")
		if resolveErr == nil && resolvedVoice != "" {
			voiceName = resolvedVoice
		} else {
			voiceName = s.cfg.TTS.Voice
		}
	}
	format := strings.TrimSpace(req.Format)
	if format == "" {
		format = s.cfg.TTS.Format
	}
	if format == "" {
		format = speech.FormatOggOpus
	}
	stream, err := s.tts.Synthesize(ctx, text, &speech.SynthesizeOptions{
		ProviderID: strings.TrimSpace(req.ProviderID),
		Voice:      voiceName,
		Format:     format,
		Speed:      s.cfg.TTS.Speed,
		Budget:     req.Budget,
	})
	if err != nil {
		return SpeakResult{}, translateSpeechError(err, ErrorCodeSynthesisFailed)
	}
	defer func() { _ = stream.Body.Close() }()
	verified, err := s.intake.Ingest(ctx, &speech.IngestRequest{
		Reader:           stream.Body,
		SessionID:        strings.TrimSpace(req.SessionID),
		FileName:         "speech" + speech.FormatExtension(format),
		DeclaredMIME:     stream.MIMEType,
		AllowGenericMIME: true,
		Persist:          strings.TrimSpace(req.SessionID) != "",
	})
	if err != nil {
		return SpeakResult{}, wrapf(ErrorCodeSynthesisFailed, err, "verify synthesized speech audio")
	}
	return SpeakResult{
		ArtifactID: verified.ArtifactID,
		MIMEType:   verified.MIMEType,
		DurationMS: verified.DurationMS,
		Bytes:      verified.SizeBytes,
		ProviderID: stream.ProviderID,
		Model:      stream.Model,
	}, nil
}
