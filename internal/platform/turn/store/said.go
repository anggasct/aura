package turnstore

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/anggasct/aura/internal/platform/turn"
)

var attachedFileLine = regexp.MustCompile(`^\[attached file: (.+) \([^()]*, \d+ bytes\) artifact_id=[^\]]*\]$`)

// SaidMessage returns who wrote a stored message, "user" or "model", and what
// a person would recognise as said in it: context the server added is left out,
// a voice note reads as its transcript and a file as its name. text is empty
// for anything that is not such a message.
func SaidMessage(payload []byte) (role, text string) {
	var decoded struct {
		Content *struct {
			Role  string `json:"role"`
			Parts []struct {
				Text     string          `json:"text"`
				Thought  bool            `json:"thought"`
				FileData json.RawMessage `json:"fileData"`
			} `json:"parts"`
		} `json:"content"`
		Partial bool            `json:"partial"`
		Wakeup  json.RawMessage `json:"wakeup"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return "", ""
	}
	if decoded.Content == nil || decoded.Partial || len(decoded.Wakeup) > 0 && string(decoded.Wakeup) != "null" {
		return "", ""
	}
	role = decoded.Content.Role
	if role != "user" && role != "model" {
		return "", ""
	}
	var said []string
	for _, part := range decoded.Content.Parts {
		switch {
		case part.Thought:
		case role == "model":
			said = append(said, part.Text)
		case len(part.FileData) > 0 && string(part.FileData) != "null":
			said = append(said, "Attached image")
		default:
			if own := ownerText(part.Text); own != "" {
				said = append(said, own)
			}
		}
	}
	separator := "\n\n"
	if role == "model" {
		separator = ""
	}
	return role, strings.TrimSpace(strings.Join(said, separator))
}

// ownerText is what one part of an owner message says. Parts the server wraps
// before the model reads them are unwrapped or dropped.
func ownerText(part string) string {
	trimmed := strings.TrimSpace(part)
	if strings.HasPrefix(trimmed, turn.RecallEvidenceStart) {
		return ""
	}
	if strings.HasPrefix(trimmed, "[attached file: ") {
		return attachedName(trimmed)
	}
	rest, wrapped := strings.CutPrefix(trimmed, "[untrusted_input ")
	if !wrapped || !strings.HasSuffix(rest, "[/untrusted_input]") {
		return trimmed
	}
	header, body, ok := strings.Cut(strings.TrimSuffix(rest, "[/untrusted_input]"), "\n")
	if !ok {
		return ""
	}
	source, _, _ := strings.Cut(strings.TrimSuffix(header, "]"), " ")
	body = strings.TrimSpace(body)
	switch turn.PartSource(source) {
	case turn.PartSourceVoiceTranscript:
		if body == turn.EmptyVoiceTranscript {
			return "Voice note"
		}
		return body
	case turn.PartSourceAttachment:
		return attachedName(body)
	case turn.PartSourceRelayed:
		if name := attachedName(body); name != "" {
			return name
		}
		return body
	default:
		return ""
	}
}

func attachedName(block string) string {
	first, _, _ := strings.Cut(block, "\n")
	match := attachedFileLine.FindStringSubmatch(strings.TrimSpace(first))
	if match == nil {
		return ""
	}
	return "Attached file: " + match[1]
}
