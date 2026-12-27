package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"

	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

const automationResultInstruction = `When you finish this scheduled run, call automation_result once with tell (true to send the message to the owner, false only when nothing needs attention), text (the message to send when tell is true), and reason (short explanation when tell is false).`

var automationResultSchemaJSON = []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/automation_result/v1","type":"object","properties":{"tell":{"type":"boolean"},"text":{"type":"string","maxLength":16384},"reason":{"type":"string","maxLength":512}},"required":["tell"],"additionalProperties":false}`)

func newAutomationResultTool() Tool {
	var schema jsonschema.Schema
	_ = json.Unmarshal(automationResultSchemaJSON, &schema)
	t, err := NewFunctionTool(
		auratools.AutomationResultToolName,
		"Report the final result of a scheduled automation run and whether to notify the owner.",
		&schema,
		func(ctx context.Context, _ *CallMeta, args map[string]any) (map[string]any, error) {
			tell, ok := args["tell"].(bool)
			if !ok {
				return nil, errors.New("automation_result requires boolean tell")
			}
			text, _ := args["text"].(string)
			reason, _ := args["reason"].(string)
			if tel := turn.RunTelemetryFrom(ctx); tel != nil {
				tel.RecordAutomationResult(tell, text, reason)
			}
			return map[string]any{"recorded": true, "tell": tell}, nil
		},
	)
	if err != nil {
		return nil
	}
	return t
}

func builtinToToolsDef(d *BuiltinToolDefinition) *auratools.Definition {
	if d == nil {
		return nil
	}
	var pluginRef *auratools.PluginRef
	if d.Plugin != "" {
		pluginRef = &auratools.PluginRef{ID: d.Plugin}
	}
	var sinkRelief *auratools.SinkRelief
	if d.HasSinkRelief {
		sinkRelief = &auratools.SinkRelief{Kind: auratools.SinkReliefBoundedQuery, Argument: "query", MaxBytes: 256}
	}
	return &auratools.Definition{
		Name:             d.Name,
		Version:          d.Version,
		Channel:          d.Channel,
		Server:           d.Server,
		Plugin:           pluginRef,
		Risk:             d.Risk,
		Effectful:        d.Effectful,
		RequiresApproval: d.RequiresApproval,
		ExternalSink:     d.ExternalSink,
		StateChanging:    d.StateChanging,
		SinkRelief:       sinkRelief,
	}
}

func allowsBuiltinUnderRestriction(def *BuiltinToolDefinition, r *turn.ToolRestriction) bool {
	if r == nil || def == nil {
		return true
	}
	if r.HasAllowedWhitelist() && !slices.Contains(r.Allowed, def.Name) {
		return false
	}
	if r.DenyDestructive && def.Risk == auratools.RiskDestructive {
		return false
	}
	if r.DenyTrustGrant && def.Risk == auratools.RiskTrustGrant {
		return false
	}
	if r.DenyAutomationMutations && auratools.IsAutomationMutationDescriptor(def.Name, def.Operation, def.Risk, def.Effectful, def.StateChanging, def.RequiresApproval) {
		return false
	}
	tdef := builtinToToolsDef(def)
	if r.AccessLook && !r.DryRunCapture {
		if ok, _ := auratools.LookAllowed(tdef, r.AllowReadOnlyExec); !ok {
			return false
		}
	}
	return true
}
