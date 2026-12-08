package speech

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/secret"
)

type ProviderProtocol string

const (
	ProtocolOpenAIAudioCompat ProviderProtocol = "openai_audio_compat"
	ProtocolElevenLabs        ProviderProtocol = "elevenlabs"
	ProtocolGeminiAudio       ProviderProtocol = "gemini_audio"
)

type ProviderAuth string

const (
	AuthBearer     ProviderAuth = "bearer"
	AuthXIAPIKey   ProviderAuth = "xi_api_key"
	AuthGoogHeader ProviderAuth = "goog_api_key"
	AuthNone       ProviderAuth = "none"
)

const (
	ReplyModeOff          = "off"
	ReplyModeInboundVoice = "inbound_voice"
	ReplyModeAlways       = "always"

	minEncodedBytes     = 64 * 1024
	defaultEncodedBytes = 20 * 1024 * 1024
	maxEncodedBytes     = 25 * 1024 * 1024

	minAudioDuration     = 5 * time.Second
	defaultAudioDuration = 10 * time.Minute
	maxAudioDuration     = 30 * time.Minute

	minIntakeTimeout     = 5 * time.Second
	defaultIntakeTimeout = 60 * time.Second
	maxIntakeTimeout     = 5 * time.Minute

	minProviderTimeout     = 5 * time.Second
	defaultProviderTimeout = 60 * time.Second
	maxProviderTimeout     = 5 * time.Minute

	minConcurrency     = 1
	defaultConcurrency = 4
	maxConcurrency     = 16

	minTTSChars     = 64
	defaultTTSChars = 2000
	maxTTSChars     = 4096

	minTTSSpeed     = 0.5
	defaultTTSSpeed = 1.0
	maxTTSSpeed     = 2.0

	defaultRetention = 30 * 24 * time.Hour

	minJitterBuffer     = 40 * time.Millisecond
	defaultJitterBuffer = 200 * time.Millisecond
	maxJitterBuffer     = time.Second

	minSilenceTimeout     = 5 * time.Second
	defaultSilenceTimeout = 30 * time.Second
	maxSilenceTimeout     = 5 * time.Minute

	minUtteranceSilence     = 300 * time.Millisecond
	defaultUtteranceSilence = 1200 * time.Millisecond
	maxUtteranceSilence     = 5 * time.Second

	minLiveDuration     = time.Minute
	defaultLiveDuration = time.Hour
	maxLiveDuration     = 4 * time.Hour

	minReconnectTime     = 10 * time.Second
	defaultReconnectTime = 2 * time.Minute
	maxReconnectTime     = 10 * time.Minute
)

var (
	providerIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	voiceIDPattern    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	languagePattern   = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
)

type Config struct {
	STTProvider string                    `json:"stt_provider"`
	STTFallback []string                  `json:"stt_fallback,omitempty"`
	TTSProvider string                    `json:"tts_provider"`
	TTSFallback []string                  `json:"tts_fallback,omitempty"`
	Providers   map[string]ProviderConfig `json:"providers"`
	VoiceNotes  VoiceNotesConfig          `json:"voice_notes"`
	TTS         TTSConfig                 `json:"tts"`
	DiscordLive DiscordLiveConfig         `json:"discord_live"`
}

type ProviderConfig struct {
	Protocol                  ProviderProtocol   `json:"protocol"`
	BaseURL                   string             `json:"base_url"`
	STTModel                  string             `json:"stt_model,omitempty"`
	TTSModel                  string             `json:"tts_model,omitempty"`
	Auth                      ProviderAuth       `json:"auth"`
	CredentialRef             secret.Ref         `json:"credential_ref,omitempty"`
	AllowPrivateEndpoint      bool               `json:"allow_private_endpoint"`
	DataRegion                string             `json:"data_region,omitempty"`
	RetentionPolicy           string             `json:"retention_policy,omitempty"`
	Timeout                   configkit.Duration `json:"timeout"`
	PriceMicrosPerAudioSecond int64              `json:"price_micros_per_audio_second"`
	PriceMicrosPerTTSChar     int64              `json:"price_micros_per_tts_char"`
}

type VoiceNotesConfig struct {
	Enabled         bool               `json:"enabled"`
	MaxEncodedBytes configkit.ByteSize `json:"max_encoded_bytes"`
	MaxDuration     configkit.Duration `json:"max_duration"`
	MaxConcurrency  int                `json:"max_concurrency"`
	IntakeTimeout   configkit.Duration `json:"intake_timeout"`
	Retention       configkit.Duration `json:"retention"`
	DefaultLanguage string             `json:"default_language,omitempty"`
}

type TTSConfig struct {
	Enabled        bool    `json:"enabled"`
	ReplyMode      string  `json:"reply_mode"`
	Voice          string  `json:"voice"`
	Format         string  `json:"format"`
	Speed          float64 `json:"speed"`
	MaxInputChars  int     `json:"max_input_chars"`
	FallbackToText bool    `json:"fallback_to_text"`
}

type DiscordLiveConfig struct {
	Enabled            bool               `json:"enabled"`
	AllowedGuildIDs    []string           `json:"allowed_guild_ids,omitempty"`
	AllowedChannelIDs  []string           `json:"allowed_channel_ids,omitempty"`
	JitterBuffer       configkit.Duration `json:"jitter_buffer"`
	SilenceTimeout     configkit.Duration `json:"silence_timeout"`
	UtteranceSilence   configkit.Duration `json:"utterance_silence"`
	MaxSessionDuration configkit.Duration `json:"max_session_duration"`
	MaxReconnectTime   configkit.Duration `json:"max_reconnect_time"`
}

func Default() Config {
	return Config{
		Providers: map[string]ProviderConfig{},
		VoiceNotes: VoiceNotesConfig{
			Enabled:         false,
			MaxEncodedBytes: configkit.ByteSize(defaultEncodedBytes),
			MaxDuration:     configkit.Duration(defaultAudioDuration),
			MaxConcurrency:  defaultConcurrency,
			IntakeTimeout:   configkit.Duration(defaultIntakeTimeout),
			Retention:       configkit.Duration(defaultRetention),
		},
		TTS: TTSConfig{
			Enabled:        false,
			ReplyMode:      ReplyModeOff,
			Voice:          "alloy",
			Format:         FormatOggOpus,
			Speed:          defaultTTSSpeed,
			MaxInputChars:  defaultTTSChars,
			FallbackToText: true,
		},
		DiscordLive: DiscordLiveConfig{
			Enabled:            false,
			JitterBuffer:       configkit.Duration(defaultJitterBuffer),
			SilenceTimeout:     configkit.Duration(defaultSilenceTimeout),
			UtteranceSilence:   configkit.Duration(defaultUtteranceSilence),
			MaxSessionDuration: configkit.Duration(defaultLiveDuration),
			MaxReconnectTime:   configkit.Duration(defaultReconnectTime),
		},
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("speech", "must not be nil")
	}
	var errs []error
	for id := range c.Providers {
		if !providerIDPattern.MatchString(id) {
			errs = append(errs, configkit.Invalid("providers."+id, "provider id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
			continue
		}
		provider := c.Providers[id]
		if err := provider.validate("providers." + id); err != nil {
			errs = append(errs, err)
		}
	}

	if err := c.VoiceNotes.validate(); err != nil {
		errs = append(errs, err)
	}
	if err := c.TTS.validate(); err != nil {
		errs = append(errs, err)
	}
	if err := c.DiscordLive.validate(); err != nil {
		errs = append(errs, err)
	}

	if c.STTProvider != "" {
		p, ok := c.Providers[c.STTProvider]
		if !ok {
			errs = append(errs, configkit.Invalid("stt_provider", "must reference a defined speech provider"))
		} else if strings.TrimSpace(p.STTModel) == "" {
			errs = append(errs, configkit.Invalid("stt_provider", "referenced provider must define stt_model"))
		}
	} else if c.VoiceNotes.Enabled {
		errs = append(errs, configkit.Invalid("stt_provider", "must be set when voice_notes.enabled is true"))
	}
	for i, id := range c.STTFallback {
		p, ok := c.Providers[id]
		if !ok || strings.TrimSpace(p.STTModel) == "" {
			errs = append(errs, configkit.Invalid("stt_fallback", "every fallback must reference a provider with stt_model"))
			break
		}
		if id == c.STTProvider || slices.Contains(c.STTFallback[:i], id) {
			errs = append(errs, configkit.Invalid("stt_fallback", "must not duplicate primary or earlier fallback"))
			break
		}
	}

	if c.TTSProvider != "" {
		p, ok := c.Providers[c.TTSProvider]
		switch {
		case !ok:
			errs = append(errs, configkit.Invalid("tts_provider", "must reference a defined speech provider"))
		case strings.TrimSpace(p.TTSModel) == "":
			errs = append(errs, configkit.Invalid("tts_provider", "referenced provider must define tts_model"))
		case p.Protocol == ProtocolGeminiAudio:
			errs = append(errs, configkit.Invalid("tts_provider", "gemini_audio protocol supports STT only"))
		}
	} else if c.TTS.Enabled {
		errs = append(errs, configkit.Invalid("tts_provider", "must be set when tts.enabled is true"))
	}
	for i, id := range c.TTSFallback {
		p, ok := c.Providers[id]
		if !ok || strings.TrimSpace(p.TTSModel) == "" || p.Protocol == ProtocolGeminiAudio {
			errs = append(errs, configkit.Invalid("tts_fallback", "every fallback must reference a TTS-capable provider with tts_model"))
			break
		}
		if id == c.TTSProvider || slices.Contains(c.TTSFallback[:i], id) {
			errs = append(errs, configkit.Invalid("tts_fallback", "must not duplicate primary or earlier fallback"))
			break
		}
	}

	return errors.Join(errs...)
}

func (p *ProviderConfig) effectiveTimeout() time.Duration {
	if time.Duration(p.Timeout) <= 0 {
		return defaultProviderTimeout
	}
	return time.Duration(p.Timeout)
}

func (p *ProviderConfig) validate(prefix string) error {
	var errs []error
	switch p.Protocol {
	case ProtocolOpenAIAudioCompat, ProtocolElevenLabs, ProtocolGeminiAudio:
	default:
		errs = append(errs, configkit.Invalid(prefix+".protocol", "must be openai_audio_compat, elevenlabs, or gemini_audio"))
	}
	if strings.TrimSpace(p.STTModel) == "" && strings.TrimSpace(p.TTSModel) == "" {
		errs = append(errs, configkit.Invalid(prefix, "must declare at least stt_model or tts_model"))
	}
	if p.Protocol == ProtocolGeminiAudio && strings.TrimSpace(p.TTSModel) != "" {
		errs = append(errs, configkit.Invalid(prefix+".tts_model", "gemini_audio protocol does not support tts_model"))
	}
	switch {
	case strings.TrimSpace(p.BaseURL) == "":
		errs = append(errs, configkit.Invalid(prefix+".base_url", "must not be empty"))
	case p.AllowPrivateEndpoint:
		if _, err := egress.ParsePrivateServiceEndpoint(p.BaseURL); err != nil {
			errs = append(errs, configkit.Invalid(prefix+".base_url", err.Error()))
		}
	default:
		if _, err := egress.ParseServiceEndpoint(p.BaseURL); err != nil {
			errs = append(errs, configkit.Invalid(prefix+".base_url", err.Error()))
		}
	}
	switch p.Auth {
	case AuthBearer, AuthXIAPIKey, AuthGoogHeader:
		if p.CredentialRef.IsZero() {
			errs = append(errs, configkit.Invalid(prefix+".credential_ref", "must be a secret reference (env:// or file://)"))
		} else if _, err := secret.ParseRef(p.CredentialRef.String()); err != nil {
			errs = append(errs, configkit.Invalid(prefix+".credential_ref", err.Error()))
		}
	case AuthNone:
		if !p.AllowPrivateEndpoint {
			errs = append(errs, configkit.Invalid(prefix+".auth", "auth=none requires allow_private_endpoint=true"))
		}
		if !p.CredentialRef.IsZero() {
			errs = append(errs, configkit.Invalid(prefix+".credential_ref", "must be empty when auth=none"))
		}
	default:
		errs = append(errs, configkit.Invalid(prefix+".auth", "must be bearer, xi_api_key, goog_api_key, or none"))
	}
	if timeout := time.Duration(p.Timeout); timeout != 0 && (timeout < minProviderTimeout || timeout > maxProviderTimeout) {
		errs = append(errs, configkit.Invalid(prefix+".timeout", "must be between 5s and 5m"))
	}
	if p.PriceMicrosPerAudioSecond < 0 {
		errs = append(errs, configkit.Invalid(prefix+".price_micros_per_audio_second", "must not be negative"))
	}
	if p.PriceMicrosPerTTSChar < 0 {
		errs = append(errs, configkit.Invalid(prefix+".price_micros_per_tts_char", "must not be negative"))
	}
	return errors.Join(errs...)
}

func (v *VoiceNotesConfig) validate() error {
	var errs []error
	if int64(v.MaxEncodedBytes) < minEncodedBytes || int64(v.MaxEncodedBytes) > maxEncodedBytes {
		errs = append(errs, configkit.Invalid("voice_notes.max_encoded_bytes", "must be between 64KiB and 25MiB"))
	}
	if d := time.Duration(v.MaxDuration); d < minAudioDuration || d > maxAudioDuration {
		errs = append(errs, configkit.Invalid("voice_notes.max_duration", "must be between 5s and 30m"))
	}
	if v.MaxConcurrency < minConcurrency || v.MaxConcurrency > maxConcurrency {
		errs = append(errs, configkit.Invalid("voice_notes.max_concurrency", "must be between 1 and 16"))
	}
	if t := time.Duration(v.IntakeTimeout); t < minIntakeTimeout || t > maxIntakeTimeout {
		errs = append(errs, configkit.Invalid("voice_notes.intake_timeout", "must be between 5s and 5m"))
	}
	if time.Duration(v.Retention) <= 0 {
		errs = append(errs, configkit.Invalid("voice_notes.retention", "must be positive"))
	}
	if lang := strings.TrimSpace(v.DefaultLanguage); lang != "" && !languagePattern.MatchString(lang) {
		errs = append(errs, configkit.Invalid("voice_notes.default_language", "must be a valid BCP-47 language tag"))
	}
	return errors.Join(errs...)
}

func (t *TTSConfig) validate() error {
	var errs []error
	switch t.ReplyMode {
	case ReplyModeOff, ReplyModeInboundVoice, ReplyModeAlways:
	default:
		errs = append(errs, configkit.Invalid("tts.reply_mode", "must be off, inbound_voice, or always"))
	}
	if !voiceIDPattern.MatchString(strings.TrimSpace(t.Voice)) {
		errs = append(errs, configkit.Invalid("tts.voice", "must be 1..64 safe voice identifier characters"))
	}
	switch t.Format {
	case FormatOggOpus, FormatMP3, FormatWAV:
	default:
		errs = append(errs, configkit.Invalid("tts.format", "must be ogg_opus, mp3, or wav"))
	}
	if t.Speed < minTTSSpeed || t.Speed > maxTTSSpeed {
		errs = append(errs, configkit.Invalid("tts.speed", "must be between 0.5 and 2.0"))
	}
	if t.MaxInputChars < minTTSChars || t.MaxInputChars > maxTTSChars {
		errs = append(errs, configkit.Invalid("tts.max_input_chars", "must be between 64 and 4096"))
	}
	return errors.Join(errs...)
}

func (d *DiscordLiveConfig) validate() error {
	var errs []error
	if jb := time.Duration(d.JitterBuffer); jb < minJitterBuffer || jb > maxJitterBuffer {
		errs = append(errs, configkit.Invalid("discord_live.jitter_buffer", "must be between 40ms and 1s"))
	}
	if st := time.Duration(d.SilenceTimeout); st < minSilenceTimeout || st > maxSilenceTimeout {
		errs = append(errs, configkit.Invalid("discord_live.silence_timeout", "must be between 5s and 5m"))
	}
	if us := time.Duration(d.UtteranceSilence); us < minUtteranceSilence || us > maxUtteranceSilence {
		errs = append(errs, configkit.Invalid("discord_live.utterance_silence", "must be between 300ms and 5s"))
	}
	if md := time.Duration(d.MaxSessionDuration); md < minLiveDuration || md > maxLiveDuration {
		errs = append(errs, configkit.Invalid("discord_live.max_session_duration", "must be between 1m and 4h"))
	}
	if mr := time.Duration(d.MaxReconnectTime); mr < minReconnectTime || mr > maxReconnectTime {
		errs = append(errs, configkit.Invalid("discord_live.max_reconnect_time", "must be between 10s and 10m"))
	}
	if d.Enabled {
		if len(d.AllowedGuildIDs) == 0 {
			errs = append(errs, configkit.Invalid("discord_live.allowed_guild_ids", "must specify at least one guild when discord_live.enabled is true"))
		}
		if len(d.AllowedChannelIDs) == 0 {
			errs = append(errs, configkit.Invalid("discord_live.allowed_channel_ids", "must specify at least one channel when discord_live.enabled is true"))
		}
	}
	return errors.Join(errs...)
}

func IsValidVoiceID(v string) bool {
	return voiceIDPattern.MatchString(strings.TrimSpace(v))
}

func IsValidLanguageTag(lang string) bool {
	trimmed := strings.TrimSpace(lang)
	return trimmed == "" || languagePattern.MatchString(trimmed)
}
