package clarify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	ToolName               = "ask_question"
	MaxQuestionsPerCall    = 4
	MinOptionsPerQuestion  = 2
	MaxOptionsPerQuestion  = 5
	MaxQuestionIDRunes     = 32
	MaxQuestionPromptRunes = 300
	MaxOptionLabelRunes    = 60
	MaxOptionDescRunes     = 120
	MaxPayloadBytes        = 8192
	MaxFreeTextRunes       = 2000

	ErrorCodeUnavailableUnattended = "clarification_unavailable_unattended"
	ErrorCodeUnavailable           = "clarification_unavailable"
	ErrorCodeAlreadyPending        = "clarification_already_pending"
)

var questionIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

const askQuestionSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "aura://tools/ask_question/v1",
  "type": "object",
  "properties": {
    "questions": {
      "type": "array",
      "minItems": 1,
      "maxItems": 4,
      "items": {
        "type": "object",
        "properties": {
          "id": { "type": "string", "minLength": 1, "maxLength": 32, "pattern": "^[a-z0-9][a-z0-9_-]{0,31}$" },
          "prompt": { "type": "string", "minLength": 1, "maxLength": 300 },
          "multi_select": { "type": "boolean" },
          "options": {
            "type": "array",
            "minItems": 2,
            "maxItems": 5,
            "items": {
              "type": "object",
              "properties": {
                "label": { "type": "string", "minLength": 1, "maxLength": 60 },
                "description": { "type": "string", "maxLength": 120 },
                "recommended": { "type": "boolean" }
              },
              "required": ["label"],
              "additionalProperties": false
            }
          }
        },
        "required": ["prompt", "options"],
        "additionalProperties": false
      }
    }
  },
  "required": ["questions"],
  "additionalProperties": false
}`

type askQuestionArgs struct {
	Questions []durable.ClarificationQuestion `json:"questions"`
}

func ToolDefinition() tools.Definition {
	return tools.Definition{
		Name:               ToolName,
		Version:            tools.Version,
		Description:        "Ask the owner 1 to 4 structured multiple-choice clarifying questions with a recommended option and free-text Other fallback. Never use this to request permission for risky tool calls.",
		Schema:             json.RawMessage(askQuestionSchema),
		RequiresApproval:   false,
		Effectful:          false,
		ExternalSink:       false,
		StateChanging:      false,
		Orchestration:      true,
		DurableWait:        true,
		RepliesToRequester: false,
		UntrustedOutput:    false,
		OptIn:              false,
		OwnerOptIn:         false,
		Validator:          validateArguments,
	}
}

func ToolRule() approval.Rule {
	return approval.Rule{
		ToolName:         ToolName,
		ToolVersion:      tools.Version,
		RequiresApproval: false,
		AllowedTrust: []approval.TrustLabel{
			approval.TrustOwnerInput,
			approval.TrustTrustedConfiguration,
			approval.TrustDerivedUntrusted,
		},
		Constraints: approval.Constraints{
			MaxOutputBytes: 64 * 1024,
			Timeout:        30 * time.Second,
		},
	}
}

func ToolRegistration(adapter *Adapter) toolbroker.ToolRegistration {
	reg := toolbroker.ToolRegistration{
		Definition: ToolDefinition(),
		Rule:       ToolRule(),
	}
	if adapter != nil {
		reg.Adapter = adapter.Execute
		if adapter.store != nil {
			reg.DurableWait = adapter
		}
	} else {
		fallback := NewAdapter(nil)
		reg.Adapter = fallback.Execute
	}
	return reg
}

type toolProvider struct {
	adapter *Adapter
}

func NewToolProvider(adapter *Adapter) toolbroker.ToolProvider {
	return &toolProvider{adapter: adapter}
}

func (p *toolProvider) Tools() []toolbroker.ToolRegistration {
	return []toolbroker.ToolRegistration{ToolRegistration(p.adapter)}
}

func validateArguments(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) > MaxPayloadBytes {
		return nil, fmt.Errorf("arguments exceed maximum size of %d bytes", MaxPayloadBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var args askQuestionArgs
	if err := decoder.Decode(&args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("arguments must be a single JSON object")
	}
	if len(args.Questions) < 1 || len(args.Questions) > MaxQuestionsPerCall {
		return nil, fmt.Errorf("questions must contain between 1 and %d items", MaxQuestionsPerCall)
	}

	seenIDs := make(map[string]bool, len(args.Questions))
	normalized := make([]durable.ClarificationQuestion, 0, len(args.Questions))
	for i, q := range args.Questions {
		id := strings.TrimSpace(q.ID)
		if id == "" {
			id = fmt.Sprintf("q%d", i+1)
		}
		if utf8.RuneCountInString(id) > MaxQuestionIDRunes || !questionIDPattern.MatchString(id) {
			return nil, fmt.Errorf("question %d id %q is invalid", i+1, id)
		}
		if seenIDs[id] {
			return nil, fmt.Errorf("duplicate question id %q", id)
		}
		seenIDs[id] = true

		prompt := strings.TrimSpace(q.Prompt)
		if prompt == "" || utf8.RuneCountInString(prompt) > MaxQuestionPromptRunes {
			return nil, fmt.Errorf("question %q prompt must be between 1 and %d runes", id, MaxQuestionPromptRunes)
		}
		if hasDisallowedControlOrBidi(prompt) {
			return nil, fmt.Errorf("question %q prompt contains disallowed control or formatting characters", id)
		}
		if _, matched := secret.MatchCredentialPattern(prompt); matched {
			return nil, fmt.Errorf("question %q prompt contains a sensitive credential pattern", id)
		}

		if len(q.Options) < MinOptionsPerQuestion || len(q.Options) > MaxOptionsPerQuestion {
			return nil, fmt.Errorf("question %q must have between %d and %d options", id, MinOptionsPerQuestion, MaxOptionsPerQuestion)
		}
		seenLabels := make(map[string]bool, len(q.Options))
		recommendedCount := 0
		opts := make([]durable.ClarificationOption, 0, len(q.Options))
		for j, opt := range q.Options {
			label := strings.TrimSpace(opt.Label)
			if label == "" || utf8.RuneCountInString(label) > MaxOptionLabelRunes {
				return nil, fmt.Errorf("question %q option %d label must be between 1 and %d runes", id, j+1, MaxOptionLabelRunes)
			}
			if hasDisallowedControlOrBidi(label) {
				return nil, fmt.Errorf("question %q option %d label contains disallowed control or formatting characters", id, j+1)
			}
			if _, matched := secret.MatchCredentialPattern(label); matched {
				return nil, fmt.Errorf("question %q option %d label contains a sensitive credential pattern", id, j+1)
			}
			folded := strings.ToLower(label)
			if seenLabels[folded] {
				return nil, fmt.Errorf("question %q contains duplicate option label %q", id, label)
			}
			seenLabels[folded] = true

			desc := strings.TrimSpace(opt.Description)
			if utf8.RuneCountInString(desc) > MaxOptionDescRunes {
				return nil, fmt.Errorf("question %q option %d description exceeds %d runes", id, j+1, MaxOptionDescRunes)
			}
			if hasDisallowedControlOrBidi(desc) {
				return nil, fmt.Errorf("question %q option %d description contains disallowed control or formatting characters", id, j+1)
			}
			if _, matched := secret.MatchCredentialPattern(desc); matched {
				return nil, fmt.Errorf("question %q option %d description contains a sensitive credential pattern", id, j+1)
			}

			if opt.Recommended {
				recommendedCount++
				if recommendedCount > 1 {
					return nil, fmt.Errorf("question %q may mark at most one recommended option", id)
				}
				if j != 0 {
					return nil, fmt.Errorf("question %q recommended option must be listed first", id)
				}
			}
			opts = append(opts, durable.ClarificationOption{
				Label:       label,
				Description: desc,
				Recommended: opt.Recommended,
			})
		}

		normalized = append(normalized, durable.ClarificationQuestion{
			ID:          id,
			Prompt:      prompt,
			MultiSelect: q.MultiSelect,
			Options:     opts,
		})
	}

	encoded, err := json.Marshal(askQuestionArgs{Questions: normalized})
	if err != nil {
		return nil, fmt.Errorf("encode normalized arguments: %w", err)
	}
	if len(encoded) > MaxPayloadBytes {
		return nil, fmt.Errorf("normalized arguments exceed maximum size of %d bytes", MaxPayloadBytes)
	}
	return encoded, nil
}

func hasDisallowedControlOrBidi(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Cf, r) {
			return true
		}
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return true
		}
	}
	return false
}
