package trigger

import (
	"bytes"
	"context"
	"encoding/json"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	ModeLLMTurn         = "llm_turn"
	ModeDirectBroadcast = "direct_broadcast"

	StatusNoop         = "noop"
	StatusTriggered    = "triggered"
	StatusScriptFailed = "script_failed"

	DefaultTimeout  = 10 * time.Second
	MaxTimeout      = 60 * time.Second
	MaxStdinBytes   = 256 * 1024
	MaxStdoutBytes  = 32 * 1024
	MaxSummaryBytes = 1024
	MaxPayloadBytes = 16 * 1024
)

type ErrorCode string

const (
	ErrorCodeDigestMismatch   ErrorCode = "digest_mismatch"
	ErrorCodeSkillUnavailable ErrorCode = "skill_unavailable"
	ErrorCodeInvalidSpec      ErrorCode = "invalid_spec"
)

type Spec struct {
	SkillID        string        `json:"skill_id"`
	Script         string        `json:"script"`
	ScriptSHA256   string        `json:"script_sha256"`
	Mode           string        `json:"mode"`
	Timeout        time.Duration `json:"timeout"`
	AlertOnFailure bool          `json:"alert_on_failure"`
}

type Input struct {
	Source    string          `json:"source"`
	ID        string          `json:"id"`
	JobID     string          `json:"job_id,omitempty"`
	JobName   string          `json:"job_name,omitempty"`
	KeyID     string          `json:"key_id,omitempty"`
	EventID   string          `json:"event_id,omitempty"`
	EventType string          `json:"event_type,omitempty"`
	Timestamp time.Time       `json:"timestamp"`
	Body      json.RawMessage `json:"body,omitempty"`
}

type Outcome struct {
	Status     string          `json:"status"`
	Summary    string          `json:"summary,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	ErrorCode  string          `json:"error_code,omitempty"`
	DurationMS int64           `json:"duration_ms"`
	Truncated  bool            `json:"truncated,omitempty"`
}

type ScriptSource interface {
	ResolveAndVerify(ctx context.Context, skillID, relPath, expectedSHA256 string) (content []byte, actualSHA256 string, err error)
}

type Evaluator interface {
	Evaluate(ctx context.Context, spec *Spec, input *Input) Outcome
}

func ValidMode(mode string) bool {
	return mode == ModeLLMTurn || mode == ModeDirectBroadcast
}

func ValidSHA256(digest string) bool {
	if len(digest) != 64 {
		return false
	}
	for i := range len(digest) {
		c := digest[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func ValidateScriptPath(rel string) error {
	if rel == "" || len(rel) > 256 {
		return fault.New(ErrorCodeInvalidSpec, "trigger script path must be between 1 and 256 bytes")
	}
	if strings.ContainsAny(rel, "\\\x00") || path.IsAbs(rel) {
		return fault.New(ErrorCodeInvalidSpec, "trigger script path must be a relative path under scripts/")
	}
	cleaned := path.Clean(rel)
	if cleaned != rel || !strings.HasPrefix(cleaned, "scripts/") || cleaned == "scripts/" {
		return fault.New(ErrorCodeInvalidSpec, "trigger script path must name a clean file under scripts/")
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fault.New(ErrorCodeInvalidSpec, "trigger script path contains an invalid segment")
		}
	}
	return nil
}

func FormatPromptBlock(source string, outcome *Outcome) string {
	if outcome == nil {
		return ""
	}
	safeSource := turn.NeutralizeUntrustedMarkers(strings.TrimSpace(source))
	if safeSource == "" {
		safeSource = "trigger"
	}
	var b strings.Builder
	b.WriteString(turn.TriggerPayloadStart)
	b.WriteByte(' ')
	b.WriteString(safeSource)
	b.WriteString("]\n")
	if s := strings.TrimSpace(outcome.Summary); s != "" {
		b.WriteString("summary: ")
		b.WriteString(turn.NeutralizeUntrustedMarkers(s))
		b.WriteByte('\n')
	}
	if trimmed := bytes.TrimSpace(outcome.Payload); len(trimmed) > 0 {
		b.WriteString("payload: ")
		b.WriteString(turn.NeutralizeUntrustedMarkers(string(trimmed)))
		b.WriteByte('\n')
	}
	b.WriteString(turn.TriggerPayloadEnd)
	return b.String()
}

func FormatBroadcastText(outcome *Outcome) string {
	if outcome == nil {
		return ""
	}
	summary := strings.TrimSpace(outcome.Summary)
	payload := strings.TrimSpace(string(bytes.TrimSpace(outcome.Payload)))
	switch {
	case summary != "" && payload != "":
		return summary + "\n\n" + payload
	case summary != "":
		return summary
	default:
		return payload
	}
}

func capUTF8(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.ToValidUTF8(s[:cut], ""), true
}
