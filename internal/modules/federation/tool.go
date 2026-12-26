package federation

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

var delegateToolSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "aura://tools/a2a_delegate/v1",
  "type": "object",
  "properties": {
    "peer": {
      "type": "string",
      "minLength": 1,
      "maxLength": 128,
      "description": "Name of the approved external A2A peer"
    },
    "input": {
      "type": "object",
      "description": "Structured JSON task payload to delegate to the external A2A peer"
    },
    "idempotency_key": {
      "type": "string",
      "maxLength": 128,
      "description": "Optional deterministic idempotency key for crash-safe delegation"
    }
  },
  "required": ["peer", "input"],
  "additionalProperties": false
}`)

func ToolDefinition() tools.Definition {
	return tools.Definition{
		Name:             ToolNameDelegate,
		Version:          "v1",
		Schema:           delegateToolSchema,
		RequiresApproval: true,
		Effectful:        true,
		StateChanging:    true,
		ExternalSink:     true,
		ReachesNetwork:   true,
		UntrustedOutput:  true,
		OptIn:            true,
		OwnerOptIn:       true,
		ExactDisplay:     true,
		SafetyGroup:      tools.SafetyGroupAppTool,
		Description:      "Delegate a structured task to an explicitly approved external A2A peer without exposing secrets.",
		Display:          []string{"peer"},
		Validator:        validateDelegateArgs,
	}
}

func validateDelegateArgs(raw json.RawMessage) (json.RawMessage, error) {
	var args struct {
		Peer           string          `json:"peer"`
		Input          json.RawMessage `json:"input"`
		IdempotencyKey string          `json:"idempotency_key,omitempty"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, errInvalidArgument("invalid a2a_delegate arguments")
	}
	args.Peer = strings.TrimSpace(args.Peer)
	if args.Peer == "" || len(args.Peer) > maxPeerNameBytes {
		return nil, errInvalidArgument("peer must be between 1 and 128 characters")
	}
	if len(args.Input) == 0 {
		return nil, errInvalidArgument("input is required")
	}
	return json.Marshal(args)
}

type ToolProvider struct {
	executor *ToolExecutor
}

func NewToolProvider(client *Client) *ToolProvider {
	return &ToolProvider{executor: NewToolExecutor(client)}
}

func (p *ToolProvider) Tools() []toolbroker.ToolRegistration {
	return []toolbroker.ToolRegistration{
		{
			Definition: ToolDefinition(),
			Adapter: func(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
				out, err := p.executor.Execute(ctx, req)
				if err != nil {
					return toolbroker.ToolResult{}, err
				}
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: out}, nil
			},
			Rule: approval.Rule{
				ToolName:    ToolNameDelegate,
				ToolVersion: "v1",
				AllowedTrust: []approval.TrustLabel{
					approval.TrustOwnerInput,
					approval.TrustTrustedConfiguration,
				},
				Constraints: approval.Constraints{
					MaxOutputBytes: 256 * 1024,
					Timeout:        DefaultTaskTimeout,
				},
			},
		},
	}
}

type ToolExecutor struct {
	client *Client
}

func NewToolExecutor(client *Client) *ToolExecutor {
	return &ToolExecutor{client: client}
}

func (e *ToolExecutor) Execute(ctx context.Context, call *toolbroker.ToolRequest) (json.RawMessage, error) {
	if e == nil || e.client == nil {
		return nil, errInvalidArgument("federation client is not configured")
	}
	if call == nil {
		return nil, errInvalidArgument("tool request must not be nil")
	}
	var args struct {
		Peer           string          `json:"peer"`
		Input          json.RawMessage `json:"input"`
		IdempotencyKey string          `json:"idempotency_key"`
	}
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return nil, errInvalidArgument("invalid a2a_delegate arguments")
	}
	if strings.TrimSpace(args.Peer) == "" || len(args.Input) == 0 {
		return nil, errInvalidArgument("peer and input are required")
	}
	ownerID := call.PrincipalID
	if strings.TrimSpace(ownerID) == "" {
		ownerID = principal.OwnerID
	}
	idem := strings.TrimSpace(args.IdempotencyKey)
	if idem == "" {
		idem = strings.TrimSpace(call.IdempotencyKey)
	}
	res, err := e.client.Delegate(ctx, &DelegateRequest{
		OwnerID:        ownerID,
		SessionID:      call.SessionID,
		TurnID:         call.TurnID,
		ToolCallID:     call.RequestID,
		PersonaID:      call.AgentID,
		PeerName:       strings.TrimSpace(args.Peer),
		IdempotencyKey: idem,
		EventSequence:  call.EventSequence,
		TaskInput:      args.Input,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}
