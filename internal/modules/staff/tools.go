package staff

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	AskCoordinatorToolName = "ask_coordinator"

	askCoordinatorMaxPayloadBytes = 8 * 1024
	askCoordinatorMaxOutputBytes  = 32 * 1024
	askCoordinatorRuleTimeout     = 30 * time.Second
)

const askCoordinatorSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "aura://tools/ask_coordinator/v1",
  "type": "object",
  "properties": {
    "question": { "type": "string", "minLength": 1, "maxLength": 1200 },
    "context_summary": { "type": "string", "maxLength": 800 }
  },
  "required": ["question"],
  "additionalProperties": false
}`

type askCoordinatorArgs struct {
	Question       string `json:"question"`
	ContextSummary string `json:"context_summary,omitempty"`
}

func AskCoordinatorToolDefinition() tools.Definition {
	return tools.Definition{
		Name:               AskCoordinatorToolName,
		Version:            tools.Version,
		Description:        "Pause a delegated specialist task to ask the coordinator a focused clarification question and wait for an answer.",
		Schema:             json.RawMessage(askCoordinatorSchema),
		RequiresApproval:   false,
		Effectful:          false,
		ExternalSink:       false,
		StateChanging:      false,
		Orchestration:      false,
		DurableWait:        true,
		RepliesToRequester: false,
		UntrustedOutput:    false,
		OutputTaint:        askCoordinatorOutputTaints,
		OptIn:              true,
		OwnerOptIn:         false,
		Validator:          validateAskCoordinatorArgs,
	}
}

func AskCoordinatorToolRule() approval.Rule {
	return approval.Rule{
		ToolName:         AskCoordinatorToolName,
		ToolVersion:      tools.Version,
		RequiresApproval: false,
		AllowedTrust: []approval.TrustLabel{
			approval.TrustOwnerInput,
			approval.TrustTrustedConfiguration,
			approval.TrustDerivedUntrusted,
		},
		Constraints: approval.Constraints{
			MaxOutputBytes: askCoordinatorMaxOutputBytes,
			Timeout:        askCoordinatorRuleTimeout,
		},
	}
}

func ToolDefinitions() []tools.Definition {
	return []tools.Definition{AskCoordinatorToolDefinition()}
}

func AskCoordinatorToolRegistration(svc *ClarificationService) toolbroker.ToolRegistration {
	reg := toolbroker.ToolRegistration{
		Definition: AskCoordinatorToolDefinition(),
		Rule:       AskCoordinatorToolRule(),
	}
	if svc != nil {
		reg.Adapter = svc.Execute
		reg.DurableWait = svc
	} else {
		fallback := &ClarificationService{}
		reg.Adapter = fallback.Execute
	}
	return reg
}

type toolProvider struct {
	svc *ClarificationService
}

func NewToolProvider(svc *ClarificationService) toolbroker.ToolProvider {
	return &toolProvider{svc: svc}
}

func (p *toolProvider) Tools() []toolbroker.ToolRegistration {
	return []toolbroker.ToolRegistration{AskCoordinatorToolRegistration(p.svc)}
}

func askCoordinatorOutputTaints(raw json.RawMessage) bool {
	var payload struct {
		Tainted *bool `json:"tainted"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Tainted == nil {
		return true
	}
	return *payload.Tainted
}

func decodeAskCoordinatorArgs(raw json.RawMessage) (askCoordinatorArgs, error) {
	if len(raw) > askCoordinatorMaxPayloadBytes {
		return askCoordinatorArgs{}, fmt.Errorf("arguments exceed maximum size of %d bytes", askCoordinatorMaxPayloadBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var args askCoordinatorArgs
	if err := decoder.Decode(&args); err != nil {
		return askCoordinatorArgs{}, fmt.Errorf("invalid arguments: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return askCoordinatorArgs{}, errors.New("arguments must be a single JSON object")
	}
	args.Question = strings.TrimSpace(args.Question)
	if args.Question == "" || utf8.RuneCountInString(args.Question) > maxQuestionRunes {
		return askCoordinatorArgs{}, fmt.Errorf("question must be between 1 and %d runes", maxQuestionRunes)
	}
	if hasDisallowedControlOrBidi(args.Question) {
		return askCoordinatorArgs{}, errors.New("question contains disallowed control or formatting characters")
	}
	if _, matched := secret.MatchCredentialPattern(args.Question); matched {
		return askCoordinatorArgs{}, errors.New("question contains a sensitive credential pattern")
	}
	args.ContextSummary = strings.TrimSpace(args.ContextSummary)
	if utf8.RuneCountInString(args.ContextSummary) > maxContextSummaryRunes {
		return askCoordinatorArgs{}, fmt.Errorf("context_summary exceeds %d runes", maxContextSummaryRunes)
	}
	if hasDisallowedControlOrBidi(args.ContextSummary) {
		return askCoordinatorArgs{}, errors.New("context_summary contains disallowed control or formatting characters")
	}
	if args.ContextSummary != "" {
		if _, matched := secret.MatchCredentialPattern(args.ContextSummary); matched {
			return askCoordinatorArgs{}, errors.New("context_summary contains a sensitive credential pattern")
		}
	}
	return args, nil
}

func validateAskCoordinatorArgs(raw json.RawMessage) (json.RawMessage, error) {
	args, err := decodeAskCoordinatorArgs(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(args)
}
