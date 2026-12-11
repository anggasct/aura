package compaction

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
)

var (
	summaryKeys          = []string{"goals", "decisions", "constraints", "open_work", "facts"}
	untrustedBracketRe   = regexp.MustCompile(`(?i)\[\s*/?\s*untrusted`)
	untrustedAngleRe     = regexp.MustCompile(`(?i)<\s*/?\s*(untrusted|transcript_data)`)
	roleDirectiveTagRe   = regexp.MustCompile(`(?i)<\s*/?\s*(system|assistant|user|developer|tool|tool_call|tool_use|tool_response|function_call|invoke|instructions?|prompt)\b[^>]*>`)
	chatTemplateMarkerRe = regexp.MustCompile(`(?i)(<\|im_start\|>|<\|im_end\|>|<\|endoftext\|>|<\|begin_of_text\|>|<\|start_header_id\|>|<\|end_header_id\|>|<\|eot_id\|>|<<\s*/?\s*SYS\s*>>|\[/?INST\]|(^|\s)###\s*(system|assistant|instruction|developer|user|tool)\s*:)`)
	toolPayloadKeyRe     = regexp.MustCompile(`(?i)"(tool_calls|function_call)"\s*:`)
)

func OutputByteBound(maxOutputTokens int) int {
	return maxOutputTokens * outputBytesPerToken
}

func extractJSONObject(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", false
	}
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed, true
	}
	nl := strings.IndexByte(trimmed, '\n')
	if nl < 0 {
		return "", false
	}
	header := strings.TrimSpace(strings.TrimSuffix(trimmed[3:nl], "\r"))
	if header != "" && !strings.EqualFold(header, "json") {
		return "", false
	}
	rest := trimmed[nl+1:]
	closeIdx := strings.LastIndex(rest, "```")
	if closeIdx < 0 {
		return "", false
	}
	if strings.TrimSpace(rest[closeIdx+3:]) != "" {
		return "", false
	}
	body := strings.TrimSpace(rest[:closeIdx])
	if body == "" {
		return "", false
	}
	return body, true
}

func ValidateContent(text string, maxOutputTokens int) (*SummaryContent, error) {
	if strings.TrimSpace(text) == "" {
		return nil, fault.New(ErrorCodeSummaryInvalid, "summary output is empty")
	}
	extracted, ok := extractJSONObject(text)
	if !ok {
		return nil, fault.New(ErrorCodeSummaryInvalid, "summary output is not a JSON object")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(extracted), &raw); err != nil {
		return nil, fault.New(ErrorCodeSummaryInvalid, "summary output is not a JSON object")
	}
	if len(raw) != len(summaryKeys) {
		return nil, fault.New(ErrorCodeSummaryInvalid, "summary object carries unexpected keys")
	}
	content := &SummaryContent{}
	targets := map[string]*[]string{
		"goals":       &content.Goals,
		"decisions":   &content.Decisions,
		"constraints": &content.Constraints,
		"open_work":   &content.OpenWork,
		"facts":       &content.Facts,
	}
	entries := 0
	for _, key := range summaryKeys {
		encoded, exists := raw[key]
		if !exists {
			return nil, fault.New(ErrorCodeSummaryInvalid, "summary object misses a required key")
		}
		var values []string
		if err := json.Unmarshal(encoded, &values); err != nil || values == nil {
			return nil, fault.New(ErrorCodeSummaryInvalid, "summary value is not a string array")
		}
		for _, value := range values {
			if err := checkEntry(value); err != nil {
				return nil, err
			}
			entries++
		}
		*targets[key] = values
	}
	if entries == 0 {
		return nil, fault.New(ErrorCodeSummaryInvalid, "summary carries no entries")
	}
	if len(extracted) > OutputByteBound(maxOutputTokens) {
		return nil, fault.New(ErrorCodeSummaryInvalid, "summary exceeds the output bound")
	}
	return content, nil
}

func hasForbiddenControlOrBidi(value string) bool {
	for _, r := range value {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == '\u2028' || r == '\u2029' {
			return true
		}
		if (r >= '\u200b' && r <= '\u200f') || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') || (r >= '\U000e0001' && r <= '\U000e007f') {
			return true
		}
	}
	return false
}

func checkEntry(value string) error {
	if !utf8.ValidString(value) || hasForbiddenControlOrBidi(value) {
		return fault.New(ErrorCodeSummaryInvalid, "summary entry is not clean text")
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fault.New(ErrorCodeSummaryInvalid, "summary entry is empty")
	}
	if len(value) > maxEntryChars {
		return fault.New(ErrorCodeSummaryInvalid, "summary entry exceeds the entry bound")
	}
	if strings.Contains(value, "```") || strings.Contains(value, "~~~") {
		return fault.New(ErrorCodeSummaryInvalid, "summary entry carries machine syntax")
	}
	if untrustedBracketRe.MatchString(value) || untrustedAngleRe.MatchString(value) {
		return fault.New(ErrorCodeSummaryInvalid, "summary entry carries machine syntax")
	}
	if roleDirectiveTagRe.MatchString(value) || chatTemplateMarkerRe.MatchString(value) || toolPayloadKeyRe.MatchString(value) {
		return fault.New(ErrorCodeSummaryInvalid, "summary entry carries machine syntax")
	}
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") && json.Valid([]byte(trimmed)) {
		return fault.New(ErrorCodeSummaryInvalid, "summary entry carries machine syntax")
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") && json.Valid([]byte(trimmed)) {
		var items []map[string]any
		if json.Unmarshal([]byte(trimmed), &items) == nil && len(items) > 0 {
			return fault.New(ErrorCodeSummaryInvalid, "summary entry carries machine syntax")
		}
	}
	return nil
}

func canonicalContent(content *SummaryContent) (string, error) {
	encoded, err := json.Marshal(content)
	if err != nil {
		return "", fault.New(ErrorCodeSummaryInvalid, "summary content is not encodable")
	}
	return string(encoded), nil
}

func countedContent(counter TokenCounter, content *SummaryContent) (int, error) {
	encoded, err := canonicalContent(content)
	if err != nil {
		return 0, err
	}
	return sumCounts(counter, []string{encoded})
}
