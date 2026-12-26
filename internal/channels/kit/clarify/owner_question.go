package clarify

import (
	"cmp"
	"context"
	"errors"
	"strings"
)

const (
	OwnerQuestionCallbackPrefix = "sq"
	OwnerQuestionOpAnswer       = "a"
	OwnerQuestionOpCancel       = "c"
	maxOwnerQuestionTokenLen    = 48
	maxOwnerQuestionCallbackLen = 64
)

type OwnerQuestionPrompt struct {
	TokenID          string
	ChildID          string
	ParentSessionID  string
	PersonaName      string
	Question         string
	ContextSummary   string
	ReplyContextJSON string
	State            string
}

type OwnerQuestionResolver interface {
	AnswerOwnerQuestion(ctx context.Context, tokenID, answer, answeredBy string) error
	CancelOwnerQuestion(ctx context.Context, tokenID string) error
}

type OwnerQuestionCallback struct {
	TokenID string
	Op      string
}

func IsValidOwnerQuestionTokenID(tokenID string) bool {
	if tokenID == "" || len(tokenID) > maxOwnerQuestionTokenLen {
		return false
	}
	for i := range len(tokenID) {
		c := tokenID[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func FormatOwnerQuestionCallback(tokenID, op string) (string, error) {
	if !IsValidOwnerQuestionTokenID(tokenID) {
		return "", errors.New("owner question token_id is invalid")
	}
	switch op {
	case OwnerQuestionOpAnswer, OwnerQuestionOpCancel:
		return OwnerQuestionCallbackPrefix + ":" + tokenID + ":" + op, nil
	default:
		return "", errors.New("unsupported owner question callback op")
	}
}

func ParseOwnerQuestionCallback(raw string) (OwnerQuestionCallback, bool) {
	if raw == "" || len(raw) > maxOwnerQuestionCallbackLen {
		return OwnerQuestionCallback{}, false
	}
	parts := strings.Split(raw, ":")
	if len(parts) != 3 || parts[0] != OwnerQuestionCallbackPrefix {
		return OwnerQuestionCallback{}, false
	}
	if !IsValidOwnerQuestionTokenID(parts[1]) {
		return OwnerQuestionCallback{}, false
	}
	if parts[2] != OwnerQuestionOpAnswer && parts[2] != OwnerQuestionOpCancel {
		return OwnerQuestionCallback{}, false
	}
	return OwnerQuestionCallback{TokenID: parts[1], Op: parts[2]}, true
}

func RenderOwnerQuestionText(p *OwnerQuestionPrompt) string {
	if p == nil {
		return ""
	}
	persona := cmp.Or(strings.TrimSpace(p.PersonaName), "Worker")
	var b strings.Builder
	b.WriteString(persona)
	b.WriteString(" asks:\n\n")
	b.WriteString(strings.TrimSpace(p.Question))
	if ctxSummary := strings.TrimSpace(p.ContextSummary); ctxSummary != "" {
		b.WriteString("\n\nContext: ")
		b.WriteString(ctxSummary)
	}
	b.WriteString("\n\nReply to this message to answer.")
	return b.String()
}

func RenderOwnerQuestionClosedText(p *OwnerQuestionPrompt) string {
	if p == nil {
		return "Question closed."
	}
	persona := cmp.Or(strings.TrimSpace(p.PersonaName), "Worker")
	switch strings.ToLower(strings.TrimSpace(p.State)) {
	case "answered":
		return persona + " — Question answered."
	case "expired":
		return persona + " — Question expired."
	case "cancelled":
		return persona + " — Question cancelled."
	default:
		return persona + " — Question closed."
	}
}
