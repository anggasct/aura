package slack

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	maxFallbackTextRunes = 3000
	maxSectionTextRunes  = 3000
	maxBlocksPerMessage  = 50
	maxTotalBlockRunes   = 12000
	maxButtonTextRunes   = 75
	maxActionValueRunes  = 2000
	maxInboundTextRunes  = 32768
)

type FormattedMessage struct {
	FallbackText string  `json:"text"`
	Blocks       []Block `json:"blocks"`
}

func FormatMessages(raw string) ([]FormattedMessage, error) {
	cleaned := sanitizeOutboundText(raw)
	if strings.TrimSpace(cleaned) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "outbound message text must not be empty")
	}
	chunks := SplitText(cleaned, maxSectionTextRunes)
	messages := make([]FormattedMessage, 0, len(chunks))
	for _, chunk := range chunks {
		msg := FormattedMessage{
			FallbackText: truncateRunes(chunk, maxFallbackTextRunes),
			Blocks: []Block{
				{
					Type: "section",
					Text: &TextObject{
						Type: "mrkdwn",
						Text: chunk,
					},
				},
			},
		}
		if err := ValidateFormattedMessage(&msg); err != nil {
			return nil, err
		}
		messages = append(messages, msg)
	}
	return messages, nil
}

func SplitText(text string, limit int) []string {
	if limit <= 0 {
		limit = maxSectionTextRunes
	}
	if text == "" {
		return nil
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return []string{text}
	}
	var chunks []string
	for len(runes) > 0 {
		if len(runes) <= limit {
			chunks = append(chunks, string(runes))
			break
		}
		cut := findSplitPoint(runes, limit)
		part := strings.TrimRightFunc(string(runes[:cut]), unicode.IsSpace)
		if part == "" {
			part = string(runes[:limit])
			cut = limit
		}
		chunks = append(chunks, part)
		runes = trimLeftNewlinesAndSpaces(runes[cut:])
	}
	return chunks
}

func findSplitPoint(runes []rune, limit int) int {
	minPrefer := limit / 2
	for i := limit; i > minPrefer; i-- {
		if i >= 2 && runes[i-1] == '\n' && runes[i-2] == '\n' {
			return i - 1
		}
	}
	for i := limit; i > minPrefer; i-- {
		if runes[i-1] == '\n' {
			return i
		}
	}
	for i := limit; i > minPrefer; i-- {
		if unicode.IsSpace(runes[i-1]) {
			return i
		}
	}
	return limit
}

func trimLeftNewlinesAndSpaces(runes []rune) []rune {
	i := 0
	for i < len(runes) && unicode.IsSpace(runes[i]) {
		i++
	}
	return runes[i:]
}

func ValidateFormattedMessage(msg *FormattedMessage) error {
	if msg == nil {
		return fault.New(ErrorCodeInvalidArgument, "formatted message must not be nil")
	}
	if strings.TrimSpace(msg.FallbackText) == "" {
		return fault.New(ErrorCodeProtocolInvalid, "slack message requires accessible fallback text")
	}
	if utf8.RuneCountInString(msg.FallbackText) > maxFallbackTextRunes {
		return fault.New(ErrorCodeMessageTooLarge, "slack fallback text exceeds rune limit")
	}
	if len(msg.Blocks) > maxBlocksPerMessage {
		return fault.New(ErrorCodeMessageTooLarge, "slack block count exceeds limit")
	}
	totalRunes := 0
	for i := range msg.Blocks {
		block := &msg.Blocks[i]
		switch block.Type {
		case "section":
			if block.Text == nil || (block.Text.Type != "mrkdwn" && block.Text.Type != "plain_text") {
				return fault.New(ErrorCodeProtocolInvalid, "section block requires valid text object")
			}
			n := utf8.RuneCountInString(block.Text.Text)
			if n == 0 || n > maxSectionTextRunes {
				return fault.New(ErrorCodeMessageTooLarge, "section block text out of bounds")
			}
			totalRunes += n
		case "context":
			if len(block.Elements) == 0 || len(block.Elements) > 10 {
				return fault.New(ErrorCodeProtocolInvalid, "context block requires 1 to 10 elements")
			}
			for _, elem := range block.Elements {
				obj, ok := elem.(TextObject)
				if !ok {
					if ptr, okPtr := elem.(*TextObject); okPtr && ptr != nil {
						obj = *ptr
					} else {
						return fault.New(ErrorCodeProtocolInvalid, "context block element must be a text object")
					}
				}
				n := utf8.RuneCountInString(obj.Text)
				if n == 0 || n > maxSectionTextRunes {
					return fault.New(ErrorCodeMessageTooLarge, "context block text out of bounds")
				}
				totalRunes += n
			}
		case "actions":
			if len(block.Elements) == 0 || len(block.Elements) > 25 {
				return fault.New(ErrorCodeProtocolInvalid, "actions block requires 1 to 25 elements")
			}
			for _, elem := range block.Elements {
				btn, ok := elem.(ButtonElement)
				if !ok {
					if ptr, okPtr := elem.(*ButtonElement); okPtr && ptr != nil {
						btn = *ptr
					} else {
						return fault.New(ErrorCodeProtocolInvalid, "actions block element must be a button")
					}
				}
				if btn.Type != "button" || btn.ActionID == "" || btn.Text == nil || btn.Text.Type != "plain_text" {
					return fault.New(ErrorCodeProtocolInvalid, "button element is invalid")
				}
				n := utf8.RuneCountInString(btn.Text.Text)
				if n == 0 || n > maxButtonTextRunes {
					return fault.New(ErrorCodeMessageTooLarge, "button text out of bounds")
				}
				if utf8.RuneCountInString(btn.Value) > maxActionValueRunes {
					return fault.New(ErrorCodeMessageTooLarge, "button value exceeds limit")
				}
				totalRunes += n
			}
		default:
			return fault.New(ErrorCodeProtocolInvalid, "unsupported block type")
		}
		if totalRunes > maxTotalBlockRunes {
			return fault.New(ErrorCodeMessageTooLarge, "total block text exceeds limit")
		}
	}
	return nil
}

func sanitizeInboundText(raw string) string {
	cleaned := stripUnsafeRunes(raw)
	return truncateRunes(strings.TrimSpace(cleaned), maxInboundTextRunes)
}

func sanitizeOutboundText(raw string) string {
	return stripUnsafeRunes(raw)
}

func stripUnsafeRunes(raw string) string {
	if !utf8.ValidString(raw) {
		raw = strings.ToValidUTF8(raw, "\uFFFD")
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r == '\x00' || isBidiControl(r) {
			continue
		}
		if unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' {
			continue
		}
		b.WriteRune(r)
	}
	return strings.ReplaceAll(b.String(), "\r\n", "\n")
}

func isBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F
}

func truncateRunes(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	runes := []rune(s)
	return string(runes[:limit])
}
