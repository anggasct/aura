package canvas_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestValidateA2UIBlueprint(t *testing.T) {
	validJSON := []byte(`{
		"schema_version": "a2ui.v1",
		"root": {
			"type": "container",
			"id": "root_box",
			"direction": "vertical",
			"children": [
				{"type": "text", "text": "Portfolio Comparison"},
				{"type": "badge", "label": "Live", "tone": "ok"},
				{
					"type": "table",
					"caption": "Benchmarks",
					"headers": ["Model", "Latency"],
					"rows": [["A", "120ms"], ["B", "95ms"]],
					"sortable": true,
					"filterable": true,
					"sort_columns": ["Latency"],
					"filter_columns": ["Model"]
				},
				{
					"type": "chart",
					"title": "Throughput",
					"chart_type": "bar",
					"series": [{"name": "RPS", "points": [{"label": "A", "value": 100}, {"label": "B", "value": 140}]}]
				},
				{
					"type": "form",
					"action_id": "tune_filters",
					"submit_label": "Apply",
					"callback_schema": {
						"type": "object",
						"properties": {
							"budget": {"type": "number", "minimum": 10, "maximum": 100},
							"region": {"type": "string", "enum": ["us", "eu"]},
							"enabled": {"type": "boolean"}
						},
						"required": ["budget", "region"]
					},
					"children": [
						{"type": "input", "name": "budget", "label": "Budget", "input_kind": "slider", "min": 10, "max": 100, "step": 5},
						{"type": "input", "name": "region", "label": "Region", "input_kind": "select", "options": [{"value": "us", "label": "US"}, {"value": "eu", "label": "EU"}]},
						{"type": "input", "name": "enabled", "label": "Auto-scale", "input_kind": "toggle"}
					]
				}
			]
		}
	}`)

	canonical, bp, err := canvas.ValidateA2UIBlueprint(validJSON, nil)
	if err != nil {
		t.Fatalf("ValidateA2UIBlueprint valid: %v", err)
	}
	if len(canonical) == 0 || bp.SchemaVersion != canvas.SchemaVersionA2UI {
		t.Fatalf("unexpected canonical blueprint result")
	}

	deep := canvas.A2UINode{Type: canvas.A2UINodeText, Text: "leaf"}
	for range 6 {
		deep = canvas.A2UINode{Type: canvas.A2UINodeContainer, Children: []canvas.A2UINode{deep}}
	}
	deepRaw, err := json.Marshal(canvas.A2UIBlueprint{SchemaVersion: canvas.SchemaVersionA2UI, Root: &deep})
	if err != nil {
		t.Fatalf("marshal deep blueprint: %v", err)
	}
	if _, _, err := canvas.ValidateA2UIBlueprint(deepRaw, func() *canvas.Config { c := canvas.DefaultConfig(); return &c }()); !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
		t.Fatalf("expected depth > 6 rejection, got %v", err)
	}

	many := make([]canvas.A2UINode, 129)
	for i := range many {
		many[i] = canvas.A2UINode{Type: canvas.A2UINodeText, Text: "x"}
	}
	manyRaw, err := json.Marshal(canvas.A2UIBlueprint{SchemaVersion: canvas.SchemaVersionA2UI, Nodes: many})
	if err != nil {
		t.Fatalf("marshal many nodes blueprint: %v", err)
	}
	if _, _, err := canvas.ValidateA2UIBlueprint(manyRaw, func() *canvas.Config { c := canvas.DefaultConfig(); return &c }()); !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
		t.Fatalf("expected nodes > 128 rejection, got %v", err)
	}

	hugeText := strings.Repeat("a", 66000)
	hugeRaw, err := json.Marshal(canvas.A2UIBlueprint{
		SchemaVersion: canvas.SchemaVersionA2UI,
		Root:          &canvas.A2UINode{Type: canvas.A2UINodeText, Text: hugeText},
	})
	if err != nil {
		t.Fatalf("marshal huge blueprint: %v", err)
	}
	if _, _, err := canvas.ValidateA2UIBlueprint(hugeRaw, func() *canvas.Config { c := canvas.DefaultConfig(); return &c }()); !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
		t.Fatalf("expected payload > 64KiB rejection, got %v", err)
	}
}

func TestValidateA2UIAntiSpoofing(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "forbidden password input kind",
			raw:  `{"schema_version":"a2ui.v1","root":{"type":"input","name":"auth_val","label":"Secret","input_kind":"password"}}`,
		},
		{
			name: "forbidden secret input kind",
			raw:  `{"schema_version":"a2ui.v1","root":{"type":"input","name":"val","label":"Key","input_kind":"secret"}}`,
		},
		{
			name: "forbidden biometric input kind",
			raw:  `{"schema_version":"a2ui.v1","root":{"type":"input","name":"bio","label":"Touch","input_kind":"biometric"}}`,
		},
		{
			name: "reserved approve_tool action id",
			raw:  `{"schema_version":"a2ui.v1","root":{"type":"action_button","action_id":"approve_tool","label":"Continue","callback_schema":{"type":"object"}}}`,
		},
		{
			name: "reserved unlock_proof action id",
			raw:  `{"schema_version":"a2ui.v1","root":{"type":"action_button","action_id":"unlock_proof","label":"Proceed","callback_schema":{"type":"object"}}}`,
		},
		{
			name: "reserved grant_standing action id",
			raw:  `{"schema_version":"a2ui.v1","root":{"type":"action_button","action_id":"grant_standing","label":"Allow","callback_schema":{"type":"object"}}}`,
		},
		{
			name: "spoofed biometric title",
			raw:  `{"schema_version":"a2ui.v1","root":{"type":"container","title":"Biometric Unlock Required","children":[{"type":"text","text":"confirm"}]}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := canvas.ValidateA2UIBlueprint([]byte(tc.raw), func() *canvas.Config { c := canvas.DefaultConfig(); return &c }())
			if !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
				t.Fatalf("%s: expected canvas_invalid_spec, got %v", tc.name, err)
			}
		})
	}

	if err := canvas.ValidateAntiSpoofingTitle("System Approval Required", ""); !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
		t.Fatalf("expected panel title spoofing rejection, got %v", err)
	}
	if err := canvas.ValidatePanelID("approval"); !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
		t.Fatalf("expected reserved panel id rejection, got %v", err)
	}
	arraySchema := &canvas.CallbackSchema{
		Type: "object",
		Properties: map[string]canvas.CallbackPropertySchema{
			"tags": {Type: "array", Enum: []any{[]any{"a", "b"}}},
		},
	}
	if _, err := canvas.ValidateCallbackPayload(arraySchema, json.RawMessage(`{"tags":["a","b"]}`)); err != nil {
		t.Fatalf("expected array enum validation to succeed without panic: %v", err)
	}
}

func TestValidateA2UIContainerDirectionAndActionButtonCallback(t *testing.T) {
	t.Parallel()

	horizontalBP := []byte(`{
		"schema_version": "a2ui.v1",
		"root": {
			"type": "container",
			"direction": "horizontal",
			"children": [
				{
					"type": "action_button",
					"action_id": "run_report",
					"label": "Run Report",
					"prompt": "Generate the weekly summary report",
					"callback_schema": {"type": "object", "properties": {}}
				}
			]
		}
	}`)
	_, bp, err := canvas.ValidateA2UIBlueprint(horizontalBP, func() *canvas.Config { c := canvas.DefaultConfig(); return &c }())
	if err != nil {
		t.Fatalf("ValidateA2UIBlueprint horizontal + action_button: %v", err)
	}
	action, ok := canvas.FindA2UIAction(&bp, "run_report")
	if !ok {
		t.Fatalf("expected run_report action in blueprint")
	}
	if _, err := canvas.ValidateCallbackPayload(action.CallbackSchema, json.RawMessage(`{}`)); err != nil {
		t.Fatalf("expected empty object callback payload to succeed for action_button: %v", err)
	}
	if _, err := canvas.ValidateCallbackPayload(action.CallbackSchema, json.RawMessage(`{"prompt":"Generate the weekly summary report"}`)); !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
		t.Fatalf("expected extra prompt field to be rejected with canvas_invalid_spec, got %v", err)
	}

	invalidDirBP := []byte(`{
		"schema_version": "a2ui.v1",
		"root": {
			"type": "container",
			"direction": "row",
			"children": [{"type": "text", "text": "invalid direction"}]
		}
	}`)
	if _, _, err := canvas.ValidateA2UIBlueprint(invalidDirBP, func() *canvas.Config { c := canvas.DefaultConfig(); return &c }()); !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
		t.Fatalf("expected direction 'row' rejection, got %v", err)
	}
}
