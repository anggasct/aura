package speech

import (
	"context"
	"io"
	"regexp"
	"strings"
	"time"
)

const (
	MaxTranscriptRunes   = 8192
	MaxPromptHintRunes   = 256
	MaxAudioEnvelopeSize = 4096

	PartKindAudioRef = "audio_ref.v1"

	FormatOggOpus = "ogg_opus"
	FormatMP3     = "mp3"
	FormatWAV     = "wav"
	FormatPCM16K  = "pcm_16k"
)

type AudioSource struct {
	Reader       io.Reader
	ArtifactID   string
	SourceDigest string
	MIMEType     string
	FileName     string
	SizeBytes    int64
	DurationMS   int64
}

type BudgetContext struct {
	InvocationBaseID string
	AgentID          string
	PrincipalID      string
	PrincipalClass   string
	BudgetPool       string
	ScopeKey         string
	SessionID        string
}

type TranscribeOptions struct {
	ProviderID string
	Language   string
	PromptHint string
	Budget     BudgetContext
}

type TranscriptSegment struct {
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
	Text    string `json:"text"`
}

type SpeechUsage struct {
	AudioSeconds  int64 `json:"audio_seconds,omitempty"`
	TTSCharacters int64 `json:"tts_characters,omitempty"`
	CostMicros    int64 `json:"cost_micros,omitempty"`
}

type Transcript struct {
	Text         string              `json:"text"`
	Language     string              `json:"language,omitempty"`
	DurationMS   int64               `json:"duration_ms,omitempty"`
	Confidence   *float64            `json:"confidence,omitempty"`
	Segments     []TranscriptSegment `json:"segments,omitempty"`
	ProviderID   string              `json:"provider_id"`
	Model        string              `json:"model"`
	SourceDigest string              `json:"source_digest"`
	ArtifactID   string              `json:"artifact_id,omitempty"`
	Truncated    bool                `json:"truncated,omitempty"`
	Usage        SpeechUsage         `json:"usage"`
}

type AudioRef struct {
	Kind         string `json:"kind"`
	ArtifactID   string `json:"artifact_id,omitempty"`
	SourceDigest string `json:"source_digest"`
	MIMEType     string `json:"mime_type"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
	ProviderID   string `json:"provider_id,omitempty"`
	Model        string `json:"model,omitempty"`
	Language     string `json:"language,omitempty"`
	Trust        string `json:"trust"`
}

type SynthesizeOptions struct {
	ProviderID string
	Voice      string
	Format     string
	Speed      float64
	Budget     BudgetContext
}

type SynthesisStream struct {
	Body       io.ReadCloser
	MIMEType   string
	Format     string
	Voice      string
	ProviderID string
	Model      string
	Usage      SpeechUsage
}

type SpeechToTextPort interface {
	Transcribe(ctx context.Context, src *AudioSource, opts *TranscribeOptions) (*Transcript, error)
}

type TextToSpeechPort interface {
	Synthesize(ctx context.Context, text string, opts *SynthesizeOptions) (*SynthesisStream, error)
}

type AudioFrame struct {
	PCM16      []byte
	SampleRate int
	Channels   int
	Timestamp  time.Time
	Seq        uint32
	Gap        bool
}

type StreamOptions struct {
	SampleRate int
	Channels   int
	Language   string
	Voice      string
	Budget     BudgetContext
}

type SpeechStream interface {
	SendAudio(ctx context.Context, frame AudioFrame) error
	RecvTranscript(ctx context.Context) (*Transcript, error)
	RecvAudio(ctx context.Context) (AudioFrame, error)
	Close() error
}

type RealtimeSpeechPort interface {
	OpenStream(ctx context.Context, opts *StreamOptions) (SpeechStream, error)
}

var (
	codeBlockPattern   = regexp.MustCompile("(?s)```.*?```")
	inlineCodePattern  = regexp.MustCompile("`([^`]+)`")
	markdownLinkPat    = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^)]+)\)`)
	markdownHeadingPat = regexp.MustCompile(`(?m)^#{1,6}\s+`)
)

func SanitizeTranscript(raw string) (text string, truncated bool) {
	var b strings.Builder
	b.Grow(min(len(raw), MaxTranscriptRunes*4))
	count := 0
	for _, r := range raw {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f {
			continue
		}
		if count >= MaxTranscriptRunes {
			truncated = true
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String()), truncated
}

func SanitizePromptHint(raw string) string {
	var b strings.Builder
	count := 0
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if count >= MaxPromptHintRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

func NormalizeForSpeech(raw string) string {
	s := codeBlockPattern.ReplaceAllString(raw, " ")
	s = markdownLinkPat.ReplaceAllString(s, "$1")
	s = inlineCodePattern.ReplaceAllString(s, "$1")
	s = markdownHeadingPat.ReplaceAllString(s, "")
	s = strings.NewReplacer("**", "", "__", "", "*", "", "_", "").Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		switch {
		case r == '\r' || r == '\n' || r == '\t' || r == ' ':
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
		case r < 0x20 || r == 0x7f:
			continue
		default:
			b.WriteRune(r)
			lastSpace = false
		}
	}
	return strings.TrimSpace(b.String())
}

func FormatMIME(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", FormatOggOpus, "opus", "ogg":
		return "audio/ogg"
	case FormatMP3:
		return "audio/mpeg"
	case FormatWAV:
		return "audio/wav"
	case FormatPCM16K:
		return "audio/pcm"
	default:
		return ""
	}
}

func FormatExtension(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", FormatOggOpus, "opus", "ogg":
		return ".ogg"
	case FormatMP3:
		return ".mp3"
	case FormatWAV:
		return ".wav"
	case FormatPCM16K:
		return ".pcm"
	default:
		return ".bin"
	}
}
