package canvas

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"reflect"
	"regexp"
	"strings"
)

type A2UINodeType string

const (
	A2UINodeContainer    A2UINodeType = "container"
	A2UINodeText         A2UINodeType = "text"
	A2UINodeBadge        A2UINodeType = "badge"
	A2UINodeTable        A2UINodeType = "table"
	A2UINodeChart        A2UINodeType = "chart"
	A2UINodeForm         A2UINodeType = "form"
	A2UINodeInput        A2UINodeType = "input"
	A2UINodeActionButton A2UINodeType = "action_button"
	A2UINodeMetricRow    A2UINodeType = "metric_row"
	A2UINodeProgress     A2UINodeType = "progress"
	A2UINodeChecklist    A2UINodeType = "checklist"
	A2UINodeDivider      A2UINodeType = "divider"
)

type A2UINodeItem struct {
	ID      string              `json:"id,omitempty"`
	Label   string              `json:"label"`
	Value   string              `json:"value,omitempty"`
	Delta   string              `json:"delta,omitempty"`
	Checked bool                `json:"checked,omitempty"`
	Status  ChecklistItemStatus `json:"status,omitempty"`
	Detail  string              `json:"detail,omitempty"`
	Tone    Tone                `json:"tone,omitempty"`
}

type A2UIInputKind string

const (
	A2UIInputText   A2UIInputKind = "text"
	A2UIInputNumber A2UIInputKind = "number"
	A2UIInputDate   A2UIInputKind = "date"
	A2UIInputToggle A2UIInputKind = "toggle"
	A2UIInputSelect A2UIInputKind = "select"
	A2UIInputSlider A2UIInputKind = "slider"
)

type A2UIChartType string

const (
	A2UIChartBar  A2UIChartType = "bar"
	A2UIChartLine A2UIChartType = "line"
	A2UIChartPie  A2UIChartType = "pie"
)

type A2UISelectOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type A2UIChartPoint struct {
	Label string  `json:"label"`
	Value float64 `json:"value"`
}

type A2UIChartSeries struct {
	Name   string           `json:"name"`
	Points []A2UIChartPoint `json:"points"`
}

type CallbackPropertySchema struct {
	Type      string   `json:"type"`
	Enum      []any    `json:"enum,omitempty"`
	Minimum   *float64 `json:"minimum,omitempty"`
	Maximum   *float64 `json:"maximum,omitempty"`
	MinLength *int     `json:"minLength,omitempty"`
	MaxLength *int     `json:"maxLength,omitempty"`
	Pattern   string   `json:"pattern,omitempty"`
}

type CallbackSchema struct {
	Type                 string                            `json:"type"`
	Properties           map[string]CallbackPropertySchema `json:"properties,omitempty"`
	Required             []string                          `json:"required,omitempty"`
	AdditionalProperties *bool                             `json:"additionalProperties,omitempty"`
}

type A2UINode struct {
	Type               A2UINodeType       `json:"type"`
	ID                 string             `json:"id,omitempty"`
	Title              string             `json:"title,omitempty"`
	Direction          string             `json:"direction,omitempty"`
	Text               string             `json:"text,omitempty"`
	Markdown           string             `json:"markdown,omitempty"`
	Label              string             `json:"label,omitempty"`
	Tone               Tone               `json:"tone,omitempty"`
	Caption            string             `json:"caption,omitempty"`
	Headers            []string           `json:"headers,omitempty"`
	Rows               [][]string         `json:"rows,omitempty"`
	TruncatedTotalRows int                `json:"truncated_total_rows,omitempty"`
	Sortable           bool               `json:"sortable,omitempty"`
	Filterable         bool               `json:"filterable,omitempty"`
	SortColumns        []string           `json:"sort_columns,omitempty"`
	FilterColumns      []string           `json:"filter_columns,omitempty"`
	ChartType          A2UIChartType      `json:"chart_type,omitempty"`
	Series             []A2UIChartSeries  `json:"series,omitempty"`
	Items              []A2UINodeItem     `json:"items,omitempty"`
	Current            *float64           `json:"current,omitempty"`
	Total              *float64           `json:"total,omitempty"`
	Percent            *int               `json:"percent,omitempty"`
	Indeterminate      bool               `json:"indeterminate,omitempty"`
	Detail             string             `json:"detail,omitempty"`
	Interactive        bool               `json:"interactive,omitempty"`
	ActionID           string             `json:"action_id,omitempty"`
	SubmitLabel        string             `json:"submit_label,omitempty"`
	CallbackSchema     *CallbackSchema    `json:"callback_schema,omitempty"`
	OperationID        string             `json:"operation_id,omitempty"`
	Name               string             `json:"name,omitempty"`
	InputKind          A2UIInputKind      `json:"input_kind,omitempty"`
	Placeholder        string             `json:"placeholder,omitempty"`
	DefaultValue       any                `json:"default_value,omitempty"`
	Required           bool               `json:"required,omitempty"`
	Min                *float64           `json:"min,omitempty"`
	Max                *float64           `json:"max,omitempty"`
	Step               *float64           `json:"step,omitempty"`
	Options            []A2UISelectOption `json:"options,omitempty"`
	Style              ButtonStyle        `json:"style,omitempty"`
	Prompt             string             `json:"prompt,omitempty"`
	Children           []A2UINode         `json:"children,omitempty"`
}

type A2UIBlueprint struct {
	SchemaVersion SchemaVersion `json:"schema_version"`
	Root          *A2UINode     `json:"root,omitempty"`
	Nodes         []A2UINode    `json:"nodes,omitempty"`
}

type A2UIActionSpec struct {
	NodeType       A2UINodeType
	ActionID       string
	Label          string
	CallbackSchema *CallbackSchema
	OperationID    string
	Prompt         string
}

var reservedActionIDs = map[string]struct{}{
	"approve_tool":    {},
	"unlock_proof":    {},
	"grant_standing":  {},
	"approval":        {},
	"biometric":       {},
	"unlock":          {},
	"constitution":    {},
	"approve":         {},
	"deny_approval":   {},
	"system_unlock":   {},
	"grant_trust":     {},
	"override_policy": {},
}

var reservedSystemPhrases = []string{
	"approve tool",
	"approve_tool",
	"unlock proof",
	"unlock_proof",
	"grant standing",
	"grant_standing",
	"biometric",
	"hardware unlock",
	"system approval",
	"approval required",
	"constitution override",
	"enter password",
	"enter pin",
	"passcode",
}

var forbiddenInputKinds = map[string]struct{}{
	"password":   {},
	"secret":     {},
	"biometric":  {},
	"pin":        {},
	"passcode":   {},
	"credential": {},
	"token":      {},
}

var forbiddenInputNames = []string{
	"password",
	"secret",
	"biometric",
	"unlock_proof",
	"passcode",
	"private_key",
	"api_key",
}

func normalizeToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "-", "_")
	return s
}

func isReservedActionID(actionID string) bool {
	norm := normalizeToken(actionID)
	if norm == "" {
		return false
	}
	if _, ok := reservedActionIDs[norm]; ok {
		return true
	}
	for key := range reservedActionIDs {
		if strings.HasPrefix(norm, key+".") || strings.HasPrefix(norm, key+"_") {
			return true
		}
	}
	return false
}

func containsSpoofingPhrase(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	for _, phrase := range reservedSystemPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func ValidateAntiSpoofingTitle(title, subtitle string) error {
	if containsSpoofingPhrase(title) {
		return errorf(ErrorCodeInvalidSpec, "panel title contains reserved security-surface phrase")
	}
	if containsSpoofingPhrase(subtitle) {
		return errorf(ErrorCodeInvalidSpec, "panel subtitle contains reserved security-surface phrase")
	}
	return nil
}

func ParseA2UIBlueprint(raw []byte) (A2UIBlueprint, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return A2UIBlueprint{}, errorf(ErrorCodeInvalidSpec, "a2ui blueprint must not be empty")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var bp A2UIBlueprint
	if err := dec.Decode(&bp); err != nil {
		return A2UIBlueprint{}, wrapError(ErrorCodeInvalidSpec, "invalid a2ui blueprint json", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return A2UIBlueprint{}, errorf(ErrorCodeInvalidSpec, "unexpected trailing tokens in a2ui blueprint")
	}
	return bp, nil
}

func ValidateA2UIBlueprint(raw []byte, cfg *Config) ([]byte, A2UIBlueprint, error) {
	var effective Config
	if cfg != nil {
		effective = cfg.WithDefaults()
	} else {
		effective = DefaultConfig()
	}
	if len(raw) > effective.MaxBlueprintBytes {
		return nil, A2UIBlueprint{}, errorf(ErrorCodeInvalidSpec, "a2ui blueprint size %d exceeds limit %d bytes", len(raw), effective.MaxBlueprintBytes)
	}
	bp, err := ParseA2UIBlueprint(raw)
	if err != nil {
		return nil, A2UIBlueprint{}, err
	}
	if bp.SchemaVersion != "" && bp.SchemaVersion != SchemaVersionA2UI {
		return nil, A2UIBlueprint{}, errorf(ErrorCodeInvalidSpec, "unsupported a2ui schema_version %q", bp.SchemaVersion)
	}
	bp.SchemaVersion = SchemaVersionA2UI

	roots := bp.effectiveRoots()
	if len(roots) == 0 {
		return nil, A2UIBlueprint{}, errorf(ErrorCodeInvalidSpec, "a2ui blueprint requires root or non-empty nodes")
	}
	if bp.Root != nil && len(bp.Nodes) > 0 {
		return nil, A2UIBlueprint{}, errorf(ErrorCodeInvalidSpec, "a2ui blueprint must specify either root or nodes, not both")
	}

	state := &a2uiWalkState{
		maxDepth:     effective.MaxTreeDepth,
		maxNodes:     effective.MaxNodes,
		maxTableRows: MaxTableRows,
		errCode:      ErrorCodeInvalidSpec,
		seenActions:  make(map[string]struct{}),
		seenNodeIDs:  make(map[string]struct{}),
	}
	for i := range roots {
		if err := validateA2UINode(roots[i], 1, state); err != nil {
			return nil, A2UIBlueprint{}, err
		}
	}
	canonical, err := json.Marshal(bp)
	if err != nil {
		return nil, A2UIBlueprint{}, wrapError(ErrorCodeInvalidSpec, "failed to encode a2ui blueprint", err)
	}
	if len(canonical) > effective.MaxBlueprintBytes {
		return nil, A2UIBlueprint{}, errorf(ErrorCodeInvalidSpec, "serialized a2ui blueprint size %d exceeds limit %d bytes", len(canonical), effective.MaxBlueprintBytes)
	}
	return canonical, bp, nil
}

func (bp *A2UIBlueprint) effectiveRoots() []*A2UINode {
	if bp == nil {
		return nil
	}
	if bp.Root != nil {
		return []*A2UINode{bp.Root}
	}
	out := make([]*A2UINode, 0, len(bp.Nodes))
	for i := range bp.Nodes {
		out = append(out, &bp.Nodes[i])
	}
	return out
}

type a2uiWalkState struct {
	maxDepth          int
	maxNodes          int
	maxTableRows      int
	truncateTableRows bool
	forbidOperationID bool
	errCode           ErrorCode
	nodeCount         int
	seenActions       map[string]struct{}
	seenNodeIDs       map[string]struct{}
}

func (st *a2uiWalkState) code() ErrorCode {
	if st != nil && st.errCode != "" {
		return st.errCode
	}
	return ErrorCodeInvalidSpec
}

func validateA2UINode(node *A2UINode, depth int, st *a2uiWalkState) error {
	ec := st.code()
	if node == nil {
		return errorf(ec, "a2ui node must not be nil")
	}
	if depth > st.maxDepth {
		return errorf(ec, "a2ui tree depth %d exceeds maximum %d", depth, st.maxDepth)
	}
	st.nodeCount++
	if st.nodeCount > st.maxNodes {
		return errorf(ec, "a2ui node count exceeds maximum %d", st.maxNodes)
	}
	if len(node.Children) > 0 && node.Type != A2UINodeContainer && node.Type != A2UINodeForm {
		return errorf(ec, "a2ui %s nodes cannot have children", node.Type)
	}
	if st.forbidOperationID && strings.TrimSpace(node.OperationID) != "" {
		return errorf(ec, "operation_id is forbidden in saved views")
	}
	if id := strings.TrimSpace(node.ID); id != "" {
		if isReservedActionID(id) {
			return errorf(ec, "a2ui node id %q uses a reserved system identifier", id)
		}
		if _, dup := st.seenNodeIDs[id]; dup {
			return errorf(ec, "duplicate a2ui node id %q", id)
		}
		st.seenNodeIDs[id] = struct{}{}
		node.ID = id
	}
	if containsSpoofingPhrase(node.Title) ||
		containsSpoofingPhrase(node.Label) ||
		containsSpoofingPhrase(node.SubmitLabel) ||
		containsSpoofingPhrase(node.Text) ||
		containsSpoofingPhrase(node.Markdown) ||
		containsSpoofingPhrase(node.Placeholder) ||
		containsSpoofingPhrase(node.Detail) {
		return errorf(ec, "a2ui node contains reserved security-surface phrase")
	}

	switch node.Type {
	case A2UINodeContainer:
		if node.Direction != "" && node.Direction != "vertical" && node.Direction != "horizontal" {
			return errorf(ec, "invalid container direction %q", node.Direction)
		}
		if len(node.Children) == 0 {
			return errorf(ec, "container node must have at least 1 child")
		}
		for i := range node.Children {
			if err := validateA2UINode(&node.Children[i], depth+1, st); err != nil {
				return err
			}
		}
		return nil

	case A2UINodeText:
		if strings.TrimSpace(node.Text) == "" && strings.TrimSpace(node.Markdown) == "" {
			return errorf(ec, "text node requires text or markdown")
		}
		if !ValidTone(node.Tone) {
			return errorf(ec, "invalid text tone %q", node.Tone)
		}
		return nil

	case A2UINodeBadge:
		if strings.TrimSpace(node.Label) == "" {
			return errorf(ec, "badge node requires label")
		}
		if !ValidTone(node.Tone) {
			return errorf(ec, "invalid badge tone %q", node.Tone)
		}
		return nil

	case A2UINodeDivider:
		return nil

	case A2UINodeMetricRow:
		if len(node.Items) == 0 || len(node.Items) > MaxMetricItems {
			return errorf(ec, "metric_row must contain 1..%d items", MaxMetricItems)
		}
		for i := range node.Items {
			item := &node.Items[i]
			if strings.TrimSpace(item.Label) == "" {
				return errorf(ec, "metric_row item label must not be empty")
			}
			if strings.TrimSpace(item.Value) == "" {
				return errorf(ec, "metric_row item value must not be empty")
			}
			if !ValidTone(item.Tone) {
				return errorf(ec, "invalid metric_row tone %q", item.Tone)
			}
			if containsSpoofingPhrase(item.Label) || containsSpoofingPhrase(item.Value) {
				return errorf(ec, "metric_row item contains reserved security-surface phrase")
			}
		}
		return nil

	case A2UINodeProgress:
		if strings.TrimSpace(node.Label) == "" {
			return errorf(ec, "progress label must not be empty")
		}
		if !ValidTone(node.Tone) {
			return errorf(ec, "invalid progress tone %q", node.Tone)
		}
		if node.Current != nil && (math.IsNaN(*node.Current) || math.IsInf(*node.Current, 0) || *node.Current < 0) {
			return errorf(ec, "progress current must be a finite non-negative number")
		}
		if node.Total != nil && (math.IsNaN(*node.Total) || math.IsInf(*node.Total, 0) || *node.Total < 0) {
			return errorf(ec, "progress total must be a finite non-negative number")
		}
		if node.Percent != nil {
			if *node.Percent < 0 || *node.Percent > 100 {
				return errorf(ec, "progress percent must be between 0 and 100")
			}
			return nil
		}
		if node.Current != nil && node.Total != nil && *node.Total > 0 {
			derived := int(math.Round((*node.Current / *node.Total) * 100))
			derived = max(0, min(100, derived))
			node.Percent = &derived
		}
		return nil

	case A2UINodeChecklist:
		if strings.TrimSpace(node.ID) == "" {
			return errorf(ec, "checklist node requires id")
		}
		if len(node.Items) == 0 || len(node.Items) > MaxChecklistItems {
			return errorf(ec, "checklist must contain 1..%d items", MaxChecklistItems)
		}
		seenItems := make(map[string]struct{}, len(node.Items))
		for i := range node.Items {
			item := &node.Items[i]
			itemID := strings.TrimSpace(item.ID)
			if itemID == "" {
				return errorf(ec, "checklist item id must not be empty")
			}
			if _, dup := seenItems[itemID]; dup {
				return errorf(ec, "duplicate checklist item id %q", itemID)
			}
			seenItems[itemID] = struct{}{}
			item.ID = itemID
			if strings.TrimSpace(item.Label) == "" {
				return errorf(ec, "checklist item label must not be empty")
			}
			if !ValidChecklistItemStatus(item.Status) {
				return errorf(ec, "invalid checklist item status %q", item.Status)
			}
			if containsSpoofingPhrase(item.Label) || containsSpoofingPhrase(item.Detail) {
				return errorf(ec, "checklist item contains reserved security-surface phrase")
			}
		}
		return nil

	case A2UINodeTable:
		if len(node.Headers) == 0 || len(node.Headers) > MaxTableHeaders {
			return errorf(ec, "table must contain 1..%d headers", MaxTableHeaders)
		}
		headerSet := make(map[string]struct{}, len(node.Headers))
		for _, h := range node.Headers {
			trimmed := strings.TrimSpace(h)
			if trimmed == "" {
				return errorf(ec, "table header must not be empty")
			}
			headerSet[trimmed] = struct{}{}
		}
		maxRows := st.maxTableRows
		if maxRows <= 0 {
			maxRows = MaxTableRows
		}
		if len(node.Rows) > maxRows {
			if st.truncateTableRows {
				totalRows := len(node.Rows)
				if node.TruncatedTotalRows > totalRows {
					totalRows = node.TruncatedTotalRows
				}
				node.Rows = node.Rows[:maxRows]
				node.TruncatedTotalRows = totalRows
			} else {
				return errorf(ec, "table rows count %d exceeds maximum %d", len(node.Rows), maxRows)
			}
		}
		for _, row := range node.Rows {
			if len(row) > len(node.Headers) {
				return errorf(ec, "table row column count %d exceeds headers %d", len(row), len(node.Headers))
			}
		}
		for _, col := range node.SortColumns {
			if _, ok := headerSet[strings.TrimSpace(col)]; !ok {
				return errorf(ec, "table sort_columns references unknown header %q", col)
			}
		}
		for _, col := range node.FilterColumns {
			if _, ok := headerSet[strings.TrimSpace(col)]; !ok {
				return errorf(ec, "table filter_columns references unknown header %q", col)
			}
		}
		return nil

	case A2UINodeChart:
		switch node.ChartType {
		case A2UIChartBar, A2UIChartLine, A2UIChartPie:
		default:
			return errorf(ec, "invalid chart_type %q", node.ChartType)
		}
		if len(node.Series) == 0 {
			return errorf(ec, "chart must contain at least 1 series")
		}
		for i := range node.Series {
			s := &node.Series[i]
			if len(s.Points) == 0 {
				return errorf(ec, "chart series must contain at least 1 point")
			}
			for _, pt := range s.Points {
				if strings.TrimSpace(pt.Label) == "" {
					return errorf(ec, "chart point label must not be empty")
				}
				if math.IsNaN(pt.Value) || math.IsInf(pt.Value, 0) {
					return errorf(ec, "chart point value must be finite")
				}
			}
		}
		return nil

	case A2UINodeForm:
		actionID := strings.TrimSpace(node.ActionID)
		if actionID == "" {
			return errorf(ec, "form node requires action_id")
		}
		if isReservedActionID(actionID) {
			return errorf(ec, "form action_id %q is reserved for system chrome", actionID)
		}
		if _, dup := st.seenActions[actionID]; dup {
			return errorf(ec, "duplicate a2ui action_id %q", actionID)
		}
		st.seenActions[actionID] = struct{}{}
		node.ActionID = actionID
		if node.CallbackSchema == nil {
			return errorf(ec, "form %q requires callback_schema", actionID)
		}
		if err := validateCallbackSchemaWithCode(node.CallbackSchema, ec); err != nil {
			return err
		}
		if len(node.Children) == 0 {
			return errorf(ec, "form %q must contain at least 1 child", actionID)
		}
		for i := range node.Children {
			if err := validateA2UINode(&node.Children[i], depth+1, st); err != nil {
				return err
			}
		}
		return nil

	case A2UINodeInput:
		name := strings.TrimSpace(node.Name)
		if name == "" {
			return errorf(ec, "input node requires name")
		}
		normName := normalizeToken(name)
		for _, forbidden := range forbiddenInputNames {
			if strings.Contains(normName, forbidden) {
				return errorf(ec, "input name %q is forbidden for anti-spoofing isolation", name)
			}
		}
		kindNorm := normalizeToken(string(node.InputKind))
		if _, forbidden := forbiddenInputKinds[kindNorm]; forbidden {
			return errorf(ec, "input kind %q is forbidden", node.InputKind)
		}
		switch node.InputKind {
		case A2UIInputText, A2UIInputNumber, A2UIInputDate, A2UIInputToggle:
		case A2UIInputSelect:
			if len(node.Options) == 0 {
				return errorf(ec, "select input %q requires non-empty options", name)
			}
			for _, opt := range node.Options {
				if strings.TrimSpace(opt.Value) == "" || strings.TrimSpace(opt.Label) == "" {
					return errorf(ec, "select option requires non-empty value and label")
				}
			}
		case A2UIInputSlider:
			if node.Min == nil || node.Max == nil || *node.Min >= *node.Max {
				return errorf(ec, "slider input %q requires min < max", name)
			}
			if node.Step != nil && (*node.Step <= 0 || math.IsNaN(*node.Step) || math.IsInf(*node.Step, 0)) {
				return errorf(ec, "slider input %q step must be positive", name)
			}
		default:
			return errorf(ec, "unsupported input_kind %q", node.InputKind)
		}
		if strings.TrimSpace(node.Label) == "" {
			return errorf(ec, "input %q requires label", name)
		}
		node.Name = name
		return nil

	case A2UINodeActionButton:
		actionID := strings.TrimSpace(node.ActionID)
		if actionID == "" {
			return errorf(ec, "action_button requires action_id")
		}
		if isReservedActionID(actionID) {
			return errorf(ec, "action_button action_id %q is reserved for system chrome", actionID)
		}
		if _, dup := st.seenActions[actionID]; dup {
			return errorf(ec, "duplicate a2ui action_id %q", actionID)
		}
		st.seenActions[actionID] = struct{}{}
		node.ActionID = actionID
		if strings.TrimSpace(node.Label) == "" {
			return errorf(ec, "action_button %q requires label", actionID)
		}
		if !ValidButtonStyle(node.Style) {
			return errorf(ec, "invalid action_button style %q", node.Style)
		}
		if node.CallbackSchema == nil {
			return errorf(ec, "action_button %q requires callback_schema", actionID)
		}
		return validateCallbackSchemaWithCode(node.CallbackSchema, ec)

	default:
		return errorf(ec, "unknown a2ui node type %q", node.Type)
	}
}

func validateCallbackSchemaWithCode(schema *CallbackSchema, ec ErrorCode) error {
	if schema == nil {
		return errorf(ec, "callback_schema is required")
	}
	if schema.Type != "" && schema.Type != "object" {
		return errorf(ec, "callback_schema.type must be \"object\"")
	}
	for name, prop := range schema.Properties {
		if strings.TrimSpace(name) == "" {
			return errorf(ec, "callback_schema property name must not be empty")
		}
		switch prop.Type {
		case "string", "number", "integer", "boolean", "array":
		default:
			return errorf(ec, "unsupported callback_schema property type %q for %q", prop.Type, name)
		}
		if prop.Pattern != "" {
			if _, err := regexp.Compile(prop.Pattern); err != nil {
				return wrapError(ec, "invalid callback_schema regex pattern", err)
			}
		}
	}
	for _, req := range schema.Required {
		if _, ok := schema.Properties[req]; !ok {
			return errorf(ec, "callback_schema required field %q is not defined in properties", req)
		}
	}
	return nil
}

func FindA2UIAction(bp *A2UIBlueprint, actionID string) (A2UIActionSpec, bool) {
	if bp == nil {
		return A2UIActionSpec{}, false
	}
	target := strings.TrimSpace(actionID)
	if target == "" {
		return A2UIActionSpec{}, false
	}
	for _, root := range bp.effectiveRoots() {
		if spec, ok := findA2UIActionNode(root, target); ok {
			return spec, true
		}
	}
	return A2UIActionSpec{}, false
}

func findA2UIActionNode(node *A2UINode, target string) (A2UIActionSpec, bool) {
	if node == nil {
		return A2UIActionSpec{}, false
	}
	if (node.Type == A2UINodeForm || node.Type == A2UINodeActionButton) && node.ActionID == target {
		return A2UIActionSpec{
			NodeType:       node.Type,
			ActionID:       node.ActionID,
			Label:          node.Label,
			CallbackSchema: node.CallbackSchema,
			OperationID:    strings.TrimSpace(node.OperationID),
			Prompt:         strings.TrimSpace(node.Prompt),
		}, true
	}
	for i := range node.Children {
		if spec, ok := findA2UIActionNode(&node.Children[i], target); ok {
			return spec, true
		}
	}
	return A2UIActionSpec{}, false
}

func ValidateCallbackPayload(schema *CallbackSchema, raw json.RawMessage) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte(`{}`)
	}
	var payload map[string]any
	if err := json.Unmarshal(trimmed, &payload); err != nil || payload == nil {
		return nil, errorf(ErrorCodeInvalidSpec, "callback payload must be a JSON object")
	}
	if schema == nil {
		return payload, nil
	}
	allowExtra := false
	if schema.AdditionalProperties != nil {
		allowExtra = *schema.AdditionalProperties
	}
	for _, req := range schema.Required {
		if _, ok := payload[req]; !ok {
			return nil, errorf(ErrorCodeInvalidSpec, "missing required callback field %q", req)
		}
	}
	for k, v := range payload {
		prop, defined := schema.Properties[k]
		if !defined {
			if !allowExtra {
				return nil, errorf(ErrorCodeInvalidSpec, "unexpected callback field %q", k)
			}
			continue
		}
		if err := validateCallbackValue(k, v, &prop); err != nil {
			return nil, err
		}
	}
	return payload, nil
}

func validateCallbackValue(field string, val any, prop *CallbackPropertySchema) error {
	switch prop.Type {
	case "string":
		s, ok := val.(string)
		if !ok {
			return errorf(ErrorCodeInvalidSpec, "callback field %q must be a string", field)
		}
		if prop.MinLength != nil && len(s) < *prop.MinLength {
			return errorf(ErrorCodeInvalidSpec, "callback field %q length below minLength %d", field, *prop.MinLength)
		}
		if prop.MaxLength != nil && len(s) > *prop.MaxLength {
			return errorf(ErrorCodeInvalidSpec, "callback field %q length exceeds maxLength %d", field, *prop.MaxLength)
		}
		if prop.Pattern != "" {
			re, err := regexp.Compile(prop.Pattern)
			if err != nil {
				return wrapError(ErrorCodeInvalidSpec, "invalid callback_schema pattern", err)
			}
			if !re.MatchString(s) {
				return errorf(ErrorCodeInvalidSpec, "callback field %q does not match pattern", field)
			}
		}
	case "number":
		n, ok := val.(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
			return errorf(ErrorCodeInvalidSpec, "callback field %q must be a number", field)
		}
		if prop.Minimum != nil && n < *prop.Minimum {
			return errorf(ErrorCodeInvalidSpec, "callback field %q below minimum %v", field, *prop.Minimum)
		}
		if prop.Maximum != nil && n > *prop.Maximum {
			return errorf(ErrorCodeInvalidSpec, "callback field %q exceeds maximum %v", field, *prop.Maximum)
		}
	case "integer":
		n, ok := val.(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return errorf(ErrorCodeInvalidSpec, "callback field %q must be an integer", field)
		}
		if prop.Minimum != nil && n < *prop.Minimum {
			return errorf(ErrorCodeInvalidSpec, "callback field %q below minimum %v", field, *prop.Minimum)
		}
		if prop.Maximum != nil && n > *prop.Maximum {
			return errorf(ErrorCodeInvalidSpec, "callback field %q exceeds maximum %v", field, *prop.Maximum)
		}
	case "boolean":
		if _, ok := val.(bool); !ok {
			return errorf(ErrorCodeInvalidSpec, "callback field %q must be a boolean", field)
		}
	case "array":
		if _, ok := val.([]any); !ok {
			return errorf(ErrorCodeInvalidSpec, "callback field %q must be an array", field)
		}
	}
	if len(prop.Enum) > 0 {
		matched := false
		for _, allowed := range prop.Enum {
			if reflect.DeepEqual(allowed, val) {
				matched = true
				break
			}
		}
		if !matched {
			return errorf(ErrorCodeInvalidSpec, "callback field %q value is not in allowed enum", field)
		}
	}
	return nil
}
