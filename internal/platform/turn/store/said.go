package turnstore

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/turn"
)

// The lines channels write for a file: the app, documents kept as artifacts,
// and Slack.
var (
	attachedFileLine   = regexp.MustCompile(`^\[attached file: (.+) \([^()]*, \d+ bytes\) artifact_id=[^\]]*\]$`)
	referencedFileLine = regexp.MustCompile(`^\[attachment ("(?:[^"\\]|\\.)*") \S+ \d+ bytes artifact:[^\]]*\]$`)
	describedFileLine  = regexp.MustCompile(`^\[attachment (.+) \([^()]*, \d+ bytes, ref=[^)]*\)\]$`)
)

const unnamedAttachmentLine = "Attached file"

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
		Partial   bool            `json:"partial"`
		Wakeup    json.RawMessage `json:"wakeup"`
		Automatic bool            `json:"automatic"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return "", ""
	}
	if decoded.Content == nil || decoded.Partial || decoded.Automatic || len(decoded.Wakeup) > 0 && string(decoded.Wakeup) != "null" {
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
	} else {
		said = withoutRepeatedAttachments(said)
	}
	return role, strings.TrimSpace(strings.Join(said, separator))
}

// withoutRepeatedAttachments drops unnamed attachment lines that add nothing: a
// file can reach the model as several parts.
func withoutRepeatedAttachments(said []string) []string {
	named := slices.ContainsFunc(said, func(line string) bool {
		return strings.HasPrefix(line, unnamedAttachmentLine+": ")
	})
	if named {
		return slices.DeleteFunc(said, func(line string) bool { return line == unnamedAttachmentLine })
	}
	return slices.CompactFunc(said, func(a, b string) bool {
		return a == unnamedAttachmentLine && b == unnamedAttachmentLine
	})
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
		if name := attachedName(body); name != "" {
			return name
		}
		return unnamedAttachmentLine
	case turn.PartSourceRelayed:
		if name := attachedName(body); name != "" {
			return name
		}
		return body
	default:
		return ""
	}
}

// attachedName returns how an attachment block names its file, or "".
func attachedName(block string) string {
	first, _, _ := strings.Cut(block, "\n")
	first = strings.TrimSpace(first)
	for _, line := range []*regexp.Regexp{attachedFileLine, describedFileLine} {
		if match := line.FindStringSubmatch(first); match != nil {
			return unnamedAttachmentLine + ": " + match[1]
		}
	}
	if match := referencedFileLine.FindStringSubmatch(first); match != nil {
		if name, err := strconv.Unquote(match[1]); err == nil {
			return unnamedAttachmentLine + ": " + name
		}
	}
	return ""
}
