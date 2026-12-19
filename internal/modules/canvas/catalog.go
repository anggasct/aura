package canvas

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "canvas"

	operationPresent       = "canvas.present"
	operationPresentA2UI   = "canvas.present-a2ui"
	operationPresentMCPApp = "canvas.present-mcp-app"
	operationInteract      = "canvas.interact"
	operationUpdate        = "canvas.update"
	operationDismiss       = "canvas.dismiss"
	operationList          = "canvas.list"
)

func a2uiBlueprintParamSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","description":"Declarative a2ui.v1 blueprint with root or nodes tree.","properties":{"schema_version":{"type":"string","enum":["a2ui.v1"]},"root":{"type":"object"},"nodes":{"type":"array","items":{"type":"object"}}}}`)
}

func interactPayloadParamSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","description":"Typed callback payload validated against the action callback_schema."}`)
}

func int64Ptr(v int64) *int64 { return &v }

func interactResultTaint(raw json.RawMessage) bool {
	var out struct {
		Tainted bool `json:"tainted"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return true
	}
	return out.Tainted
}

func componentsParamSchema() json.RawMessage {
	return json.RawMessage(`{"type":"array","minItems":1,"maxItems":40,"description":"Ordered native canvas components (metric_row, progress, checklist, key_value, table, callout, text, divider, actions).","items":{"type":"object","properties":{"type":{"type":"string","enum":["metric_row","progress","checklist","key_value","table","callout","text","divider","actions"]}},"required":["type"]}}`)
}

func checklistUpdatesParamSchema() json.RawMessage {
	return json.RawMessage(`{"type":"array","description":"Targeted checklist item updates.","items":{"type":"object","properties":{"checklist_id":{"type":"string","minLength":1},"item_id":{"type":"string","minLength":1},"checked":{"type":"boolean"},"status":{"type":"string","enum":["","todo","running","done","blocked"]},"detail":{"type":"string"}},"required":["checklist_id","item_id"],"additionalProperties":false}}`)
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Render and manage interactive native HUD panels",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationPresent,
				Summary:     "Create or replace an interactive HUD panel",
				Description: "Upserts a native HUD panel with validated components and broadcasts it to connected owner devices.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "title", Kind: operation.KindString, Summary: "panel title", Required: true, Position: 1, MinLength: 1, MaxLength: MaxTitleRunes},
					{Name: "components", Kind: operation.KindJSON, Summary: "native component blocks JSON array", Required: true, Schema: componentsParamSchema()},
					{Name: "panel_id", Kind: operation.KindString, Summary: "optional stable panel id", MinLength: 1, MaxLength: MaxPanelIDBytes},
					{Name: "subtitle", Kind: operation.KindString, Summary: "optional panel subtitle", MaxLength: MaxSubtitleRunes},
					{Name: "kind", Kind: operation.KindEnum, Summary: "panel kind", Default: json.RawMessage(`"status"`), Enum: []operation.EnumValue{
						{Value: string(PanelKindStatus)},
						{Value: string(PanelKindPlan)},
						{Value: string(PanelKindProgress)},
						{Value: string(PanelKindResult)},
						{Value: string(PanelKindDashboard)},
					}},
					{Name: "status", Kind: operation.KindEnum, Summary: "panel status", Default: json.RawMessage(`"active"`), Enum: []operation.EnumValue{
						{Value: string(PanelStatusActive)},
						{Value: string(PanelStatusRunning)},
						{Value: string(PanelStatusSuccess)},
						{Value: string(PanelStatusWarning)},
						{Value: string(PanelStatusError)},
					}},
					{Name: "pinned", Kind: operation.KindBoolean, Summary: "pin panel to top of canvas"},
					{Name: "scope", Kind: operation.KindEnum, Summary: "session or global visibility", Default: json.RawMessage(`"session"`), Enum: []operation.EnumValue{
						{Value: "session"},
						{Value: "global"},
					}},
					{Name: "session_id", Kind: operation.KindString, Summary: "optional target session id", MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "session_id"},
						{Name: "kind"},
						{Name: "title"},
						{Name: "status"},
						{Name: "pinned"},
						{Name: "version"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:          operationPresentA2UI,
				Summary:     "Create or replace an interactive A2UI panel",
				Description: "Upserts a declarative a2ui.v1 interactive panel validated against the bounded component grammar and anti-spoofing rules.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "title", Kind: operation.KindString, Summary: "panel title", Required: true, Position: 1, MinLength: 1, MaxLength: MaxTitleRunes},
					{Name: "blueprint", Kind: operation.KindJSON, Summary: "a2ui.v1 blueprint JSON object", Required: true, Schema: a2uiBlueprintParamSchema()},
					{Name: "panel_id", Kind: operation.KindString, Summary: "optional stable panel id", MinLength: 1, MaxLength: MaxPanelIDBytes},
					{Name: "subtitle", Kind: operation.KindString, Summary: "optional panel subtitle", MaxLength: MaxSubtitleRunes},
					{Name: "kind", Kind: operation.KindEnum, Summary: "panel kind", Default: json.RawMessage(`"dashboard"`), Enum: []operation.EnumValue{
						{Value: string(PanelKindStatus)},
						{Value: string(PanelKindPlan)},
						{Value: string(PanelKindProgress)},
						{Value: string(PanelKindResult)},
						{Value: string(PanelKindDashboard)},
					}},
					{Name: "status", Kind: operation.KindEnum, Summary: "panel status", Default: json.RawMessage(`"active"`), Enum: []operation.EnumValue{
						{Value: string(PanelStatusActive)},
						{Value: string(PanelStatusRunning)},
						{Value: string(PanelStatusSuccess)},
						{Value: string(PanelStatusWarning)},
						{Value: string(PanelStatusError)},
					}},
					{Name: "pinned", Kind: operation.KindBoolean, Summary: "pin panel to top of canvas"},
					{Name: "scope", Kind: operation.KindEnum, Summary: "session or global visibility", Default: json.RawMessage(`"session"`), Enum: []operation.EnumValue{
						{Value: "session"},
						{Value: "global"},
					}},
					{Name: "session_id", Kind: operation.KindString, Summary: "optional target session id", MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "session_id"},
						{Name: "schema_version"},
						{Name: "kind"},
						{Name: "title"},
						{Name: "status"},
						{Name: "pinned"},
						{Name: "tainted"},
						{Name: "version"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:              operationPresentMCPApp,
				Summary:         "Present a sandboxed MCP App UI panel",
				Description:     "Loads a ui:// resource from an allow_ui-enabled, trust-approved MCP server, sanitizes it with an ephemeral CSP nonce, and broadcasts the sandboxed panel.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskChange,
				Commit:          operation.CommitTransactional,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "title", Kind: operation.KindString, Summary: "panel title", Required: true, Position: 1, MinLength: 1, MaxLength: MaxTitleRunes},
					{Name: "mcp_server", Kind: operation.KindString, Summary: "approved MCP server name", Required: true, MinLength: 1, MaxLength: 64},
					{Name: "resource_uri", Kind: operation.KindString, Summary: "ui:// MCP resource URI", Required: true, MinLength: 5, MaxLength: 512},
					{Name: "panel_id", Kind: operation.KindString, Summary: "optional stable panel id", MinLength: 1, MaxLength: MaxPanelIDBytes},
					{Name: "subtitle", Kind: operation.KindString, Summary: "optional panel subtitle", MaxLength: MaxSubtitleRunes},
					{Name: "pinned", Kind: operation.KindBoolean, Summary: "pin panel to top of canvas"},
					{Name: "scope", Kind: operation.KindEnum, Summary: "session or global visibility", Default: json.RawMessage(`"session"`), Enum: []operation.EnumValue{
						{Value: "session"},
						{Value: "global"},
					}},
					{Name: "session_id", Kind: operation.KindString, Summary: "optional target session id", MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "session_id"},
						{Name: "schema_version"},
						{Name: "mcp_server"},
						{Name: "resource_uri"},
						{Name: "status"},
						{Name: "tainted"},
						{Name: "version"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:          operationInteract,
				Summary:     "Submit a typed interaction on an A2UI or MCP App panel",
				Description: "Validates callback payload, enforces optimistic panel_version and Idempotency-Key, and routes tainted or high-risk callbacks safely.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				ResultTaint: interactResultTaint,
				Params: []operation.Param{
					{Name: "panel_id", Kind: operation.KindString, Summary: "panel id", Required: true, Position: 1, MinLength: 1, MaxLength: MaxPanelIDBytes},
					{Name: "panel_version", Kind: operation.KindInteger, Summary: "expected panel version", Required: true, Minimum: int64Ptr(1)},
					{Name: "action_id", Kind: operation.KindString, Summary: "declared form or action_button id", Required: true, MinLength: 1, MaxLength: 128},
					{Name: "payload", Kind: operation.KindJSON, Summary: "callback payload JSON object", Schema: interactPayloadParamSchema()},
					{Name: "session_id", Kind: operation.KindString, Summary: "optional session id", MaxLength: 128},
					{Name: "idempotency_key", Kind: operation.KindString, Summary: "optional idempotency key", MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "interaction_id"},
						{Name: "panel_id"},
						{Name: "panel_version"},
						{Name: "action_id"},
						{Name: "submitted_turn"},
						{Name: "session_id"},
						{Name: "tainted"},
						{Name: "unlock_required"},
						{Name: "created_at"},
					},
				},
			},
			{
				ID:          operationUpdate,
				Summary:     "Update an existing HUD panel",
				Description: "Applies partial metadata, component, or checklist updates to a canvas panel and broadcasts the new version.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "panel_id", Kind: operation.KindString, Summary: "panel id to update", Required: true, Position: 1, MinLength: 1, MaxLength: MaxPanelIDBytes},
					{Name: "title", Kind: operation.KindString, Summary: "new panel title", MinLength: 1, MaxLength: MaxTitleRunes},
					{Name: "subtitle", Kind: operation.KindString, Summary: "new panel subtitle", MaxLength: MaxSubtitleRunes},
					{Name: "status", Kind: operation.KindEnum, Summary: "new panel status", Enum: []operation.EnumValue{
						{Value: string(PanelStatusActive)},
						{Value: string(PanelStatusRunning)},
						{Value: string(PanelStatusSuccess)},
						{Value: string(PanelStatusWarning)},
						{Value: string(PanelStatusError)},
						{Value: string(PanelStatusDismissed)},
					}},
					{Name: "pinned", Kind: operation.KindBoolean, Summary: "pin or unpin panel"},
					{Name: "components", Kind: operation.KindJSON, Summary: "replacement native component blocks JSON array", Schema: componentsParamSchema()},
					{Name: "checklist_updates", Kind: operation.KindJSON, Summary: "targeted checklist item updates JSON array", Schema: checklistUpdatesParamSchema()},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "session_id"},
						{Name: "kind"},
						{Name: "title"},
						{Name: "status"},
						{Name: "pinned"},
						{Name: "version"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:          operationDismiss,
				Summary:     "Dismiss a HUD panel",
				Description: "Marks a canvas panel dismissed and broadcasts its removal to connected owner devices.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "panel_id", Kind: operation.KindString, Summary: "panel id to dismiss", Required: true, Position: 1, MinLength: 1, MaxLength: MaxPanelIDBytes},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "session_id"},
						{Name: "status"},
						{Name: "version"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:              operationList,
				Summary:         "List active HUD panels",
				Description:     "Lists canvas panels for the owner, optionally scoped to a session or including dismissed panels.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "session_id", Kind: operation.KindString, Summary: "optional session filter", MaxLength: 128},
					{Name: "include_dismissed", Kind: operation.KindBoolean, Summary: "include dismissed panels"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "session_id"},
						{Name: "kind"},
						{Name: "title"},
						{Name: "status"},
						{Name: "pinned"},
						{Name: "version"},
						{Name: "updated_at"},
					},
				},
			},
		},
	}
}
