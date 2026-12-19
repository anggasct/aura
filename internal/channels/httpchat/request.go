package httpchat

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	roleSystem    = "system"
	roleUser      = "user"
	roleAssistant = "assistant"

	contentPartText       = "text"
	contentPartInputAudio = "input_audio"
	partSeparator         = "\n"

	historyQuery = "client-supplied prior transcript, unverified"
)

type wireRequest struct {
	Model    *string       `json:"model"`
	Messages []wireMessage `json:"messages"`
	Stream   *bool         `json:"stream"`
	N        *int          `json:"n"`

	StreamOptions *wireStreamOptions `json:"stream_options"`
	EffortHint    string             `json:"effort_hint,omitempty"`
}

type wireStreamOptions struct {
	IncludeUsage *bool `json:"include_usage"`
}

type wireMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type wireInputAudio struct {
	Data   string `json:"data"`
	Format string `json:"format"`
}

type wirePart struct {
	Type       string          `json:"type"`
	Text       *string         `json:"text"`
	InputAudio *wireInputAudio `json:"input_audio"`
}

type audioPart struct {
	data     []byte
	format   string
	mimeType string
}

type message struct {
	role       string
	text       string
	audioParts []audioPart
}

type chatRequest struct {
	model        *string
	messages     []message
	stream       bool
	includeUsage bool
	effortHint   string
}

func (r *chatRequest) final() *message {
	return &r.messages[len(r.messages)-1]
}

func (r *chatRequest) preceding() []message {
	return r.messages[:len(r.messages)-1]
}

func parseRequestWithOptions(body []byte, allowAudio bool) (*chatRequest, *errorSpec) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	var wire wireRequest
	if err := decoder.Decode(&wire); err != nil {
		return nil, &errBodyNotJSON
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, &errBodyNotJSON
	}
	if wire.N != nil && *wire.N != 1 {
		return nil, &errChoiceCount
	}
	if len(wire.Messages) == 0 {
		return nil, &errMessagesRequired
	}
	parsed := &chatRequest{model: wire.Model, messages: make([]message, 0, len(wire.Messages)), effortHint: wire.EffortHint}
	if wire.Stream != nil && *wire.Stream {
		parsed.stream = true
		parsed.includeUsage = wire.StreamOptions != nil && wire.StreamOptions.IncludeUsage != nil && *wire.StreamOptions.IncludeUsage
	}
	lastIndex := len(wire.Messages) - 1
	for i := range wire.Messages {
		entry, spec := parseMessage(&wire.Messages[i], allowAudio, i == lastIndex)
		if spec != nil {
			return nil, spec
		}
		parsed.messages = append(parsed.messages, entry)
	}
	if last := parsed.final(); last.role != roleUser || (strings.TrimSpace(last.text) == "" && len(last.audioParts) == 0) {
		return nil, &errLastMessageNotUser
	}
	return parsed, nil
}

func parseMessage(wire *wireMessage, allowAudio, isFinal bool) (message, *errorSpec) {
	switch wire.Role {
	case roleSystem, roleUser, roleAssistant:
	default:
		return message{}, &errMessageShape
	}
	text, audios, spec := parseContent(wire.Content, allowAudio, isFinal && wire.Role == roleUser)
	if spec != nil {
		return message{}, spec
	}
	return message{role: wire.Role, text: text, audioParts: audios}, nil
}

func parseContent(raw json.RawMessage, allowAudio, allowAudioHere bool) (string, []audioPart, *errorSpec) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", nil, &errMessageShape
	}
	switch trimmed[0] {
	case '"':
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return "", nil, &errMessageShape
		}
		return text, nil, nil
	case '[':
		var parts []wirePart
		if err := json.Unmarshal(trimmed, &parts); err != nil {
			return "", nil, &errMessageShape
		}
		texts := make([]string, 0, len(parts))
		var audios []audioPart
		for i := range parts {
			switch parts[i].Type {
			case contentPartText:
				if parts[i].Text == nil {
					return "", nil, &errMessageShape
				}
				texts = append(texts, *parts[i].Text)
			case contentPartInputAudio:
				if !allowAudio {
					return "", nil, &errUnsupportedContent
				}
				if !allowAudioHere {
					return "", nil, &errAudioHistoryNotAllowed
				}
				audio, spec := parseInputAudio(parts[i].InputAudio)
				if spec != nil {
					return "", nil, spec
				}
				audios = append(audios, audio)
			default:
				return "", nil, &errUnsupportedContent
			}
		}
		return strings.Join(texts, partSeparator), audios, nil
	default:
		return "", nil, &errMessageShape
	}
}

func parseInputAudio(wire *wireInputAudio) (audioPart, *errorSpec) {
	if wire == nil {
		return audioPart{}, &errInvalidAudio
	}
	format := strings.ToLower(strings.TrimSpace(wire.Format))
	mimeType := httpAudioMIME(format)
	if mimeType == "" {
		return audioPart{}, &errInvalidAudio
	}
	rawData := strings.TrimSpace(wire.Data)
	if rawData == "" {
		return audioPart{}, &errInvalidAudio
	}
	decoded, err := base64.StdEncoding.DecodeString(rawData)
	if err != nil || len(decoded) == 0 {
		return audioPart{}, &errInvalidAudio
	}
	return audioPart{
		data:     decoded,
		format:   format,
		mimeType: mimeType,
	}, nil
}

func httpAudioMIME(format string) string {
	switch format {
	case "ogg", "oga", "opus":
		return "audio/ogg"
	case "mp3":
		return "audio/mpeg"
	case "wav":
		return "audio/wav"
	case "m4a", "mp4":
		return "audio/mp4"
	case "flac":
		return "audio/flac"
	case "webm":
		return "audio/webm"
	default:
		return ""
	}
}

func boundedHistory(preceding []message, maxMessages, maxBytes int) *turn.UntrustedRecall {
	if maxMessages <= 0 || maxBytes <= 0 || len(preceding) == 0 {
		return nil
	}
	start := len(preceding)
	used := 0
	for start > 0 && len(preceding)-start < maxMessages {
		size := len(preceding[start-1].text)
		if used+size > maxBytes {
			break
		}
		used += size
		start--
	}
	if start == len(preceding) {
		return nil
	}
	documents := make([]turn.UntrustedDocument, 0, len(preceding)-start)
	var position uint64
	for index := range preceding {
		position++
		if index < start {
			continue
		}
		documents = append(documents, turn.UntrustedDocument{
			ID:           "client-message-" + strconv.FormatUint(position, 10),
			FromSequence: position,
			ToSequence:   position,
			Trust:        approval.TrustUntrustedExternal,
			Content:      "role=" + preceding[index].role + " text=" + strconv.Quote(preceding[index].text),
		})
	}
	return &turn.UntrustedRecall{Query: historyQuery, Trust: approval.TrustUntrustedExternal, Documents: documents}
}
