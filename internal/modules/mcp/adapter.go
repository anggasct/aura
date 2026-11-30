package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func FormatToolName(serverName, toolName string) string {
	return fmt.Sprintf("%s%s_%s", tools.MCPToolPrefix, serverName, toolName)
}

func parseToolSchema(schema json.RawMessage) (*jsonschema.Resolved, error) {
	var parsed jsonschema.Schema
	if err := json.Unmarshal(schema, &parsed); err != nil {
		return nil, err
	}
	return parsed.Resolve(nil)
}

func hasToolSchema(schema json.RawMessage) bool {
	trimmed := bytes.TrimSpace(schema)
	return len(trimmed) > 0 && string(trimmed) != "null"
}

func validateToolSchema(toolName string, schema json.RawMessage) error {
	if !hasToolSchema(schema) {
		return nil
	}
	if _, err := parseToolSchema(schema); err != nil {
		return Wrap(ErrSchemaInvalid, err, fmt.Sprintf("tool %q schema is not a valid json schema", toolName))
	}
	return nil
}

func MakeValidator(schema json.RawMessage, maxMsgSize int64) func(json.RawMessage) (json.RawMessage, error) {
	var resolved *jsonschema.Resolved
	var schemaErr error
	if hasToolSchema(schema) {
		resolved, schemaErr = parseToolSchema(schema)
	}
	return func(raw json.RawMessage) (json.RawMessage, error) {
		if len(raw) == 0 {
			raw = json.RawMessage("{}")
		}
		if !json.Valid(raw) {
			return nil, errors.New("invalid JSON arguments")
		}
		if maxMsgSize > 0 && int64(len(raw)) > maxMsgSize {
			return nil, fmt.Errorf("arguments size %d exceeds max message size %d", len(raw), maxMsgSize)
		}
		if schemaErr != nil {
			return nil, fmt.Errorf("invalid tool schema: %w", schemaErr)
		}
		if resolved != nil {
			var instance any
			if err := json.Unmarshal(raw, &instance); err != nil {
				return nil, errors.New("invalid JSON arguments")
			}
			if err := resolved.Validate(instance); err != nil {
				return nil, fmt.Errorf("arguments violate tool schema: %w", err)
			}
		}
		return raw, nil
	}
}

func NewAdapter(client *Client, toolName string, maxMessageSize int64) toolbroker.Adapter {
	return NewAdapterWithTracker(client, toolName, maxMessageSize, nil)
}

func NewAdapterWithTracker(client *Client, toolName string, maxMessageSize int64, tracker *workspace.Tracker) toolbroker.Adapter {
	return func(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
		if client == nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "client is not available")
		}
		if request == nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil")
		}

		callCtx := ctx
		if constraints.Timeout > 0 {
			var cancel context.CancelFunc
			callCtx, cancel = context.WithTimeout(ctx, constraints.Timeout)
			defer cancel()
		}

		effectScope := tracker.BeginEffect(ctx, request.Tainted, request.TaintSource, request.SessionID)
		res, err := client.CallTool(callCtx, toolName, request.Arguments)
		tracker.EndEffect(context.WithoutCancel(ctx), &effectScope)
		if err != nil {
			if fault.HasCode(err, ErrCircuitOpen) || fault.HasCode(err, resilience.ErrCircuitOpen) || fault.HasCode(err, resilience.ErrQuarantined) {
				code := string(resilience.ErrCircuitOpen)
				if fault.HasCode(err, resilience.ErrQuarantined) {
					code = string(resilience.ErrQuarantined)
				}
				return toolbroker.ToolResult{}, toolbroker.NotPerformed(code, fault.Wrap(toolbroker.ResultExecutionFailed, err.Error(), err))
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return toolbroker.ToolResult{}, fault.Wrap(toolbroker.ResultDeadlineExceeded, "tool call timed out", err)
			}
			return toolbroker.ToolResult{}, fault.Wrap(toolbroker.ResultExecutionFailed, "tool call failed", err)
		}

		maxBytes := constraints.MaxOutputBytes
		if maxBytes <= 0 || (maxMessageSize > 0 && maxMessageSize < maxBytes) {
			maxBytes = maxMessageSize
		}

		outputBytes, err := json.Marshal(res)
		if err != nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "failed to marshal tool result: %v", err)
		}

		if maxBytes > 0 && int64(len(outputBytes)) > maxBytes {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "tool result size %d exceeds limit %d", len(outputBytes), maxBytes)
		}

		resultClass := toolbroker.ResultOK
		if res.IsError {
			resultClass = toolbroker.ResultExecutionFailed
		}

		return toolbroker.ToolResult{
			ToolName:    request.ToolName,
			ToolVersion: request.ToolVersion,
			Class:       resultClass,
			Untrusted:   true,
			Output:      outputBytes,
		}, nil
	}
}
