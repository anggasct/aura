package clarify

import (
	"errors"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/durable"
)

const (
	CallbackPrefix   = "aq"
	CallbackTokenLen = 26
	MaxCallbackBytes = 34
	maxQuestionIndex = 3
	maxOptionIndex   = 4
)

type CallbackData struct {
	TokenID       string
	Op            string
	QuestionIndex int
	OptionIndex   int
}

func IsValidTokenID(tokenID string) bool {
	if len(tokenID) != CallbackTokenLen {
		return false
	}
	for i := range len(tokenID) {
		c := tokenID[i]
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

func FormatCallback(tokenID, op string, questionIndex, optionIndex int) (string, error) {
	if !IsValidTokenID(tokenID) {
		return "", errors.New("clarification token_id must be 26 lowercase base32 characters")
	}
	switch op {
	case durable.ClarificationOpCancel:
		return CallbackPrefix + ":" + tokenID + ":x", nil
	case durable.ClarificationOpSelect:
		if questionIndex < 0 || questionIndex > maxQuestionIndex || optionIndex < 0 || optionIndex > maxOptionIndex {
			return "", errors.New("question or option index out of range")
		}
		return fmt.Sprintf("%s:%s:o%d.%d", CallbackPrefix, tokenID, questionIndex, optionIndex), nil
	case durable.ClarificationOpToggle:
		if questionIndex < 0 || questionIndex > maxQuestionIndex || optionIndex < 0 || optionIndex > maxOptionIndex {
			return "", errors.New("question or option index out of range")
		}
		return fmt.Sprintf("%s:%s:t%d.%d", CallbackPrefix, tokenID, questionIndex, optionIndex), nil
	case durable.ClarificationOpDone:
		if questionIndex < 0 || questionIndex > maxQuestionIndex {
			return "", errors.New("question index out of range")
		}
		return fmt.Sprintf("%s:%s:d%d", CallbackPrefix, tokenID, questionIndex), nil
	case durable.ClarificationOpOther:
		if questionIndex < 0 || questionIndex > maxQuestionIndex {
			return "", errors.New("question index out of range")
		}
		return fmt.Sprintf("%s:%s:f%d", CallbackPrefix, tokenID, questionIndex), nil
	default:
		return "", errors.New("unsupported clarification callback op")
	}
}

func ParseCallback(raw string) (CallbackData, bool) {
	if raw == "" || len(raw) > MaxCallbackBytes {
		return CallbackData{}, false
	}
	parts := strings.Split(raw, ":")
	if len(parts) != 3 || parts[0] != CallbackPrefix {
		return CallbackData{}, false
	}
	tokenID := parts[1]
	if !IsValidTokenID(tokenID) {
		return CallbackData{}, false
	}
	opPart := parts[2]
	if opPart == "" {
		return CallbackData{}, false
	}
	if opPart == "x" {
		return CallbackData{TokenID: tokenID, Op: durable.ClarificationOpCancel}, true
	}
	switch opPart[0] {
	case 'o', 't':
		if len(opPart) != 4 || opPart[2] != '.' {
			return CallbackData{}, false
		}
		qIdx, qOK := parseSingleDigit(opPart[1], maxQuestionIndex)
		optIdx, optOK := parseSingleDigit(opPart[3], maxOptionIndex)
		if !qOK || !optOK {
			return CallbackData{}, false
		}
		op := durable.ClarificationOpSelect
		if opPart[0] == 't' {
			op = durable.ClarificationOpToggle
		}
		return CallbackData{
			TokenID:       tokenID,
			Op:            op,
			QuestionIndex: qIdx,
			OptionIndex:   optIdx,
		}, true
	case 'd', 'f':
		if len(opPart) != 2 {
			return CallbackData{}, false
		}
		qIdx, ok := parseSingleDigit(opPart[1], maxQuestionIndex)
		if !ok {
			return CallbackData{}, false
		}
		op := durable.ClarificationOpDone
		if opPart[0] == 'f' {
			op = durable.ClarificationOpOther
		}
		return CallbackData{
			TokenID:       tokenID,
			Op:            op,
			QuestionIndex: qIdx,
		}, true
	default:
		return CallbackData{}, false
	}
}

func parseSingleDigit(b byte, maxVal int) (int, bool) {
	if b < '0' || b > '9' {
		return 0, false
	}
	v := int(b - '0')
	if v > maxVal {
		return 0, false
	}
	return v, true
}
