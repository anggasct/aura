package canvas

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "canvas"

	operationPresent = "canvas.present"
	operationUpdate  = "canvas.update"
	operationDismiss = "canvas.dismiss"
	operationList    = "canvas.list"
)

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
