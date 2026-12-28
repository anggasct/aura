package canvas

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
)

func ValidateSavedViewBlueprint(raw []byte, cfg *Config) ([]byte, A2UIBlueprint, error) {
	var effective Config
	if cfg != nil {
		effective = cfg.WithDefaults()
	} else {
		effective = DefaultConfig()
	}
	if len(raw) > effective.MaxViewBytes {
		return nil, A2UIBlueprint{}, errorf(ErrorCodeViewInvalidSpec, "saved view blueprint size %d exceeds limit %d bytes", len(raw), effective.MaxViewBytes)
	}
	bp, err := ParseA2UIBlueprint(raw)
	if err != nil {
		return nil, A2UIBlueprint{}, wrapError(ErrorCodeViewInvalidSpec, "invalid saved view blueprint", err)
	}
	if bp.SchemaVersion != "" && bp.SchemaVersion != SchemaVersionA2UI {
		return nil, A2UIBlueprint{}, errorf(ErrorCodeViewInvalidSpec, "unsupported saved view schema_version %q", bp.SchemaVersion)
	}
	bp.SchemaVersion = SchemaVersionA2UI

	roots := bp.effectiveRoots()
	if len(roots) == 0 {
		return nil, A2UIBlueprint{}, errorf(ErrorCodeViewInvalidSpec, "saved view blueprint requires root or non-empty nodes")
	}
	if bp.Root != nil && len(bp.Nodes) > 0 {
		return nil, A2UIBlueprint{}, errorf(ErrorCodeViewInvalidSpec, "saved view blueprint must specify either root or nodes, not both")
	}

	state := &a2uiWalkState{
		maxDepth:          effective.MaxViewTreeDepth,
		maxNodes:          effective.MaxViewNodes,
		maxTableRows:      effective.MaxTableRows,
		truncateTableRows: true,
		forbidOperationID: true,
		errCode:           ErrorCodeViewInvalidSpec,
		seenActions:       make(map[string]struct{}),
		seenNodeIDs:       make(map[string]struct{}),
	}
	for i := range roots {
		if err := validateA2UINode(roots[i], 1, state); err != nil {
			return nil, A2UIBlueprint{}, err
		}
	}
	canonical, err := json.Marshal(bp)
	if err != nil {
		return nil, A2UIBlueprint{}, wrapError(ErrorCodeViewInvalidSpec, "failed to encode saved view blueprint", err)
	}
	if len(canonical) > effective.MaxViewBytes {
		return nil, A2UIBlueprint{}, errorf(ErrorCodeViewInvalidSpec, "serialized saved view blueprint size %d exceeds limit %d bytes", len(canonical), effective.MaxViewBytes)
	}
	return canonical, bp, nil
}

func StripOperationIDs(bp *A2UIBlueprint) {
	if bp == nil {
		return
	}
	for _, root := range bp.effectiveRoots() {
		stripOperationIDNode(root)
	}
}

func stripOperationIDNode(node *A2UINode) {
	if node == nil {
		return
	}
	node.OperationID = ""
	for i := range node.Children {
		stripOperationIDNode(&node.Children[i])
	}
}

func ConvertLegacyComponentsToA2UI(components []Component) A2UIBlueprint {
	children := make([]A2UINode, 0, len(components))
	for i := range components {
		comp := &components[i]
		switch comp.Type {
		case ComponentMetricRow:
			items := make([]A2UINodeItem, 0, len(comp.MetricItems))
			for _, m := range comp.MetricItems {
				items = append(items, A2UINodeItem{
					Label: m.Label,
					Value: m.Value,
					Delta: m.Delta,
					Tone:  m.Tone,
				})
			}
			children = append(children, A2UINode{
				Type:  A2UINodeMetricRow,
				Items: items,
			})
		case ComponentProgress:
			children = append(children, A2UINode{
				Type:          A2UINodeProgress,
				Label:         comp.Label,
				Current:       comp.Current,
				Total:         comp.Total,
				Percent:       comp.Percent,
				Indeterminate: comp.Indeterminate,
				Detail:        comp.Detail,
				Tone:          comp.Tone,
			})
		case ComponentChecklist:
			items := make([]A2UINodeItem, 0, len(comp.ChecklistItems))
			for _, it := range comp.ChecklistItems {
				items = append(items, A2UINodeItem{
					ID:      it.ID,
					Label:   it.Label,
					Checked: it.Checked,
					Status:  it.Status,
					Detail:  it.Detail,
				})
			}
			children = append(children, A2UINode{
				Type:        A2UINodeChecklist,
				ID:          comp.ID,
				Title:       comp.Title,
				Interactive: comp.Interactive,
				Items:       items,
			})
		case ComponentKeyValue:
			rows := make([][]string, 0, len(comp.KeyValueRows))
			for _, kv := range comp.KeyValueRows {
				rows = append(rows, []string{kv.Key, kv.Value})
			}
			children = append(children, A2UINode{
				Type:    A2UINodeTable,
				Caption: comp.Caption,
				Headers: []string{"Key", "Value"},
				Rows:    rows,
			})
		case ComponentTable:
			children = append(children, A2UINode{
				Type:    A2UINodeTable,
				Caption: comp.Caption,
				Headers: slices.Clone(comp.Headers),
				Rows:    cloneRows(comp.TableRows),
			})
		case ComponentCallout:
			calloutChildren := make([]A2UINode, 0, 2)
			badgeLabel := strings.TrimSpace(comp.Title)
			if badgeLabel == "" && comp.Tone != ToneNone {
				badgeLabel = string(comp.Tone)
			}
			if badgeLabel != "" {
				calloutChildren = append(calloutChildren, A2UINode{
					Type:  A2UINodeBadge,
					Label: badgeLabel,
					Tone:  comp.Tone,
				})
			}
			calloutChildren = append(calloutChildren, A2UINode{
				Type: A2UINodeText,
				Text: comp.Body,
				Tone: comp.Tone,
			})
			children = append(children, A2UINode{
				Type:      A2UINodeContainer,
				Direction: "vertical",
				Children:  calloutChildren,
			})
		case ComponentText:
			children = append(children, A2UINode{
				Type:     A2UINodeText,
				Markdown: comp.Markdown,
			})
		case ComponentDivider:
			children = append(children, A2UINode{
				Type: A2UINodeDivider,
			})
		case ComponentActions:
			btns := make([]A2UINode, 0, len(comp.Buttons))
			for _, b := range comp.Buttons {
				if b.ActionType == ButtonActionDismiss {
					continue
				}
				if url := strings.TrimSpace(b.URL); url != "" && b.ActionType == ButtonActionOpenURL {
					children = append(children, A2UINode{Type: A2UINodeText, Text: b.Label + ": " + url})
					continue
				}
				prompt := strings.TrimSpace(b.Prompt)
				btns = append(btns, A2UINode{
					Type:           A2UINodeActionButton,
					ActionID:       b.ID,
					Label:          b.Label,
					Style:          b.Style,
					Prompt:         prompt,
					CallbackSchema: &CallbackSchema{Type: "object"},
				})
			}
			if len(btns) > 0 {
				children = append(children, A2UINode{
					Type:      A2UINodeContainer,
					Direction: "horizontal",
					Children:  btns,
				})
			}
		}
	}
	if len(children) == 0 {
		children = append(children, A2UINode{
			Type: A2UINodeText,
			Text: "Saved view",
		})
	}
	if len(children) == 1 {
		return A2UIBlueprint{
			SchemaVersion: SchemaVersionA2UI,
			Root:          &children[0],
		}
	}
	return A2UIBlueprint{
		SchemaVersion: SchemaVersionA2UI,
		Root: &A2UINode{
			Type:      A2UINodeContainer,
			Direction: "vertical",
			Children:  children,
		},
	}
}

func cloneRows(src [][]string) [][]string {
	out := make([][]string, len(src))
	for i := range src {
		out[i] = slices.Clone(src[i])
	}
	return out
}

func ParseMarkdownToA2UI(markdown string) (A2UIBlueprint, error) {
	trimmed := strings.TrimSpace(markdown)
	if trimmed == "" {
		return A2UIBlueprint{}, errorf(ErrorCodeViewInvalidSpec, "markdown content must not be empty")
	}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	var nodes []A2UINode
	var paraLines []string
	var listItems []string
	var checkItems []A2UINodeItem
	checklistCounter := 0

	flushPara := func() {
		if len(paraLines) == 0 {
			return
		}
		text := strings.TrimSpace(strings.Join(paraLines, "\n"))
		if text != "" {
			nodes = append(nodes, A2UINode{
				Type:     A2UINodeText,
				Markdown: text,
			})
		}
		paraLines = nil
	}
	flushList := func() {
		if len(listItems) == 0 {
			return
		}
		children := make([]A2UINode, 0, len(listItems))
		for _, item := range listItems {
			children = append(children, A2UINode{
				Type:     A2UINodeText,
				Markdown: item,
			})
		}
		nodes = append(nodes, A2UINode{
			Type:      A2UINodeContainer,
			Direction: "vertical",
			Children:  children,
		})
		listItems = nil
	}
	flushChecklist := func() {
		if len(checkItems) == 0 {
			return
		}
		checklistCounter++
		nodes = append(nodes, A2UINode{
			Type:  A2UINodeChecklist,
			ID:    fmt.Sprintf("list_%d", checklistCounter),
			Items: checkItems,
		})
		checkItems = nil
	}

	for i := 0; i < len(lines); {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			flushPara()
			flushList()
			flushChecklist()
			i++
			continue
		}
		if i+1 < len(lines) && isMarkdownTableRow(line) && isMarkdownSeparatorRow(strings.TrimSpace(lines[i+1])) {
			flushPara()
			flushList()
			flushChecklist()
			headers := parseMarkdownTableCells(line)
			i += 2
			var rows [][]string
			for i < len(lines) && isMarkdownTableRow(strings.TrimSpace(lines[i])) {
				cells := parseMarkdownTableCells(strings.TrimSpace(lines[i]))
				if len(cells) > len(headers) {
					cells = cells[:len(headers)]
				}
				rows = append(rows, cells)
				i++
			}
			if len(headers) > 0 {
				if len(headers) > MaxTableHeaders {
					headers = headers[:MaxTableHeaders]
					for r := range rows {
						if len(rows[r]) > MaxTableHeaders {
							rows[r] = rows[r][:MaxTableHeaders]
						}
					}
				}
				nodes = append(nodes, A2UINode{
					Type:    A2UINodeTable,
					Headers: headers,
					Rows:    rows,
				})
			}
			continue
		}
		if checked, label, ok := parseMarkdownChecklistItem(line); ok {
			flushPara()
			flushList()
			status := ChecklistItemStatusTodo
			if checked {
				status = ChecklistItemStatusDone
			}
			checkItems = append(checkItems, A2UINodeItem{
				ID:      fmt.Sprintf("item_%d", len(checkItems)+1),
				Label:   label,
				Checked: checked,
				Status:  status,
			})
			i++
			continue
		}
		if item, ok := parseMarkdownListItem(line); ok {
			flushPara()
			flushChecklist()
			listItems = append(listItems, item)
			i++
			continue
		}
		flushList()
		flushChecklist()
		paraLines = append(paraLines, lines[i])
		i++
	}
	flushPara()
	flushList()
	flushChecklist()

	if len(nodes) == 0 {
		return A2UIBlueprint{}, errorf(ErrorCodeViewInvalidSpec, "no renderable content parsed from markdown")
	}
	if len(nodes) == 1 {
		return A2UIBlueprint{
			SchemaVersion: SchemaVersionA2UI,
			Root:          &nodes[0],
		}, nil
	}
	return A2UIBlueprint{
		SchemaVersion: SchemaVersionA2UI,
		Root: &A2UINode{
			Type:      A2UINodeContainer,
			Direction: "vertical",
			Children:  nodes,
		},
	}, nil
}

func isMarkdownTableRow(line string) bool {
	return strings.Contains(line, "|")
}

func isMarkdownSeparatorRow(line string) bool {
	if !strings.Contains(line, "|") || !strings.Contains(line, "-") {
		return false
	}
	cells := parseMarkdownTableCells(line)
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		c := strings.Trim(strings.TrimSpace(cell), ":")
		if c == "" || strings.Trim(c, "-") != "" {
			return false
		}
	}
	return true
}

func parseMarkdownTableCells(line string) []string {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	parts := strings.Split(s, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

func parseMarkdownChecklistItem(line string) (checked bool, label string, ok bool) {
	for _, prefix := range []string{"- [ ] ", "* [ ] ", "- [x] ", "- [X] ", "* [x] ", "* [X] "} {
		if strings.HasPrefix(line, prefix) {
			checked := strings.Contains(strings.ToLower(prefix), "x")
			label := strings.TrimSpace(strings.TrimPrefix(line, prefix))
			if label != "" {
				return checked, label, true
			}
		}
	}
	return false, "", false
}

func parseMarkdownListItem(line string) (string, bool) {
	if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
		item := strings.TrimSpace(line[2:])
		if item != "" {
			return item, true
		}
	}
	dotIdx := strings.Index(line, ". ")
	if dotIdx > 0 && dotIdx <= 4 {
		allDigits := true
		for i := range dotIdx {
			if line[i] < '0' || line[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			item := strings.TrimSpace(line[dotIdx+2:])
			if item != "" {
				return item, true
			}
		}
	}
	return "", false
}

type skeletonInput struct {
	Name      string        `json:"name"`
	InputKind A2UIInputKind `json:"input_kind"`
}

type skeletonNode struct {
	Type            A2UINodeType    `json:"type"`
	ID              string          `json:"id,omitempty"`
	Direction       string          `json:"direction,omitempty"`
	Headers         []string        `json:"headers,omitempty"`
	ChartType       A2UIChartType   `json:"chart_type,omitempty"`
	SeriesNames     []string        `json:"series_names,omitempty"`
	FormActionID    string          `json:"form_action_id,omitempty"`
	Inputs          []skeletonInput `json:"inputs,omitempty"`
	ButtonActionIDs []string        `json:"button_action_ids,omitempty"`
	// Shape is the node with its data blanked, so that anything that changes what the owner can do
	// (prompts, labels of controls, schemas, options, bounds, checklist items) counts as a change.
	Shape    json.RawMessage `json:"shape,omitempty"`
	Children []skeletonNode  `json:"children,omitempty"`
}

type structuralSkeleton struct {
	Version int            `json:"version"`
	Nodes   []skeletonNode `json:"nodes"`
}

func ComputeStructuralSkeleton(bp *A2UIBlueprint) ([]byte, error) {
	if bp == nil {
		return nil, errorf(ErrorCodeViewInvalidSpec, "blueprint must not be nil")
	}
	roots := bp.effectiveRoots()
	nodes := make([]skeletonNode, 0, len(roots))
	for _, r := range roots {
		nodes = append(nodes, buildSkeletonNode(r))
	}
	raw, err := json.Marshal(structuralSkeleton{
		Version: 1,
		Nodes:   nodes,
	})
	if err != nil {
		return nil, wrapError(ErrorCodeViewInvalidSpec, "marshal structural skeleton", err)
	}
	return raw, nil
}

// nodeShape keeps everything of a node except the data a renewal is allowed to change.
func nodeShape(node *A2UINode) json.RawMessage {
	shape := *node
	shape.Children = nil
	shape.Text, shape.Markdown, shape.Caption, shape.Detail = "", "", "", ""
	shape.Rows, shape.TruncatedTotalRows = nil, 0
	shape.Current, shape.Total, shape.Percent, shape.Indeterminate = nil, nil, nil, false
	shape.Tone = ""
	switch node.Type {
	case A2UINodeForm, A2UINodeInput, A2UINodeActionButton:
	case A2UINodeContainer, A2UINodeText, A2UINodeBadge, A2UINodeTable, A2UINodeChart, A2UINodeMetricRow, A2UINodeProgress, A2UINodeChecklist, A2UINodeDivider:
		shape.Title, shape.Label = "", ""
	}
	if len(node.Series) > 0 {
		shape.Series = make([]A2UIChartSeries, len(node.Series))
		for i := range node.Series {
			shape.Series[i] = A2UIChartSeries{Name: node.Series[i].Name}
		}
	}
	// Metric values are data; a checklist's item ids are what a tick submits.
	shape.Items = nil
	if node.Type == A2UINodeChecklist {
		for i := range node.Items {
			shape.Items = append(shape.Items, A2UINodeItem{ID: node.Items[i].ID})
		}
	}
	raw, err := json.Marshal(shape)
	if err != nil {
		return nil
	}
	return raw
}

func buildSkeletonNode(node *A2UINode) skeletonNode {
	if node == nil {
		return skeletonNode{}
	}
	sn := skeletonNode{
		Type:      node.Type,
		ID:        node.ID,
		Direction: node.Direction,
		Shape:     nodeShape(node),
	}
	switch node.Type {
	case A2UINodeTable:
		sn.Headers = slices.Clone(node.Headers)
	case A2UINodeChart:
		sn.ChartType = node.ChartType
		names := make([]string, 0, len(node.Series))
		for _, s := range node.Series {
			names = append(names, s.Name)
		}
		sn.SeriesNames = names
	case A2UINodeForm:
		sn.FormActionID = node.ActionID
		var inputs []skeletonInput
		var buttons []string
		collectFormControls(node.Children, &inputs, &buttons)
		sn.Inputs = inputs
		sn.ButtonActionIDs = buttons
		children := make([]skeletonNode, 0, len(node.Children))
		for i := range node.Children {
			children = append(children, buildSkeletonNode(&node.Children[i]))
		}
		sn.Children = children
	case A2UINodeInput:
		sn.Inputs = []skeletonInput{{Name: node.Name, InputKind: node.InputKind}}
	case A2UINodeActionButton:
		sn.ButtonActionIDs = []string{node.ActionID}
	case A2UINodeContainer:
		children := make([]skeletonNode, 0, len(node.Children))
		for i := range node.Children {
			children = append(children, buildSkeletonNode(&node.Children[i]))
		}
		sn.Children = children
	case A2UINodeText, A2UINodeBadge, A2UINodeMetricRow, A2UINodeProgress, A2UINodeChecklist, A2UINodeDivider:
	}
	return sn
}

func collectFormControls(nodes []A2UINode, inputs *[]skeletonInput, buttons *[]string) {
	for i := range nodes {
		n := &nodes[i]
		switch n.Type {
		case A2UINodeInput:
			*inputs = append(*inputs, skeletonInput{Name: n.Name, InputKind: n.InputKind})
		case A2UINodeActionButton:
			*buttons = append(*buttons, n.ActionID)
		case A2UINodeContainer, A2UINodeText, A2UINodeBadge, A2UINodeTable, A2UINodeChart, A2UINodeForm, A2UINodeMetricRow, A2UINodeProgress, A2UINodeChecklist, A2UINodeDivider:
		}
		if len(n.Children) > 0 {
			collectFormControls(n.Children, inputs, buttons)
		}
	}
}

func DiffStructuralSkeleton(oldSkeleton, newSkeleton []byte) (identical bool, summary string) {
	if bytes.Equal(bytes.TrimSpace(oldSkeleton), bytes.TrimSpace(newSkeleton)) {
		return true, ""
	}
	var oldS, newS structuralSkeleton
	_ = json.Unmarshal(oldSkeleton, &oldS)
	_ = json.Unmarshal(newSkeleton, &newS)

	oldFlat := flattenSkeletonNodes(oldS.Nodes)
	newFlat := flattenSkeletonNodes(newS.Nodes)

	var changes []string
	for i := range min(len(oldFlat), len(newFlat)) {
		a, b := oldFlat[i], newFlat[i]
		if a.Type != b.Type {
			changes = append(changes, fmt.Sprintf("change %s to %s", a.Type, b.Type))
			continue
		}
		if a.Type == A2UINodeTable && !slices.Equal(a.Headers, b.Headers) {
			changes = append(changes, "change table columns")
		}
		if a.Type == A2UINodeChart && (a.ChartType != b.ChartType || !slices.Equal(a.SeriesNames, b.SeriesNames)) {
			changes = append(changes, "change chart layout or series")
		}
		if a.Type == A2UINodeForm && (a.FormActionID != b.FormActionID || !slices.Equal(a.Inputs, b.Inputs) || !slices.Equal(a.ButtonActionIDs, b.ButtonActionIDs)) {
			changes = append(changes, "change form fields or actions")
		}
		if a.Type == A2UINodeActionButton && !slices.Equal(a.ButtonActionIDs, b.ButtonActionIDs) {
			changes = append(changes, "change action buttons")
		}
	}
	if len(newFlat) > len(oldFlat) {
		changes = append(changes, fmt.Sprintf("add %d section(s)", len(newFlat)-len(oldFlat)))
	} else if len(newFlat) < len(oldFlat) {
		changes = append(changes, fmt.Sprintf("remove %d section(s)", len(oldFlat)-len(newFlat)))
	}
	for i := range min(len(oldFlat), len(newFlat)) {
		if oldFlat[i].Type == newFlat[i].Type && !bytes.Equal(oldFlat[i].Shape, newFlat[i].Shape) && len(changes) == 0 {
			changes = append(changes, "change what a button or field does")
		}
	}
	if len(changes) == 0 {
		return false, "Aura would like to change the layout of this view"
	}
	return false, "Aura would like to " + strings.Join(changes, ", ")
}

func flattenSkeletonNodes(nodes []skeletonNode) []skeletonNode {
	var out []skeletonNode
	for i := range nodes {
		out = append(out, nodes[i])
		if len(nodes[i].Children) > 0 {
			out = append(out, flattenSkeletonNodes(nodes[i].Children)...)
		}
	}
	return out
}

func ReconcileFormDraft(oldBP, newBP *A2UIBlueprint, formActionID string, draftValues map[string]any) (map[string]any, []DroppedDraftField) {
	reconciled := make(map[string]any)
	dropped := make([]DroppedDraftField, 0)
	if len(draftValues) == 0 {
		return reconciled, dropped
	}
	oldInputs := collectFormInputMap(oldBP, formActionID)
	newInputs := collectFormInputMap(newBP, formActionID)

	keys := make([]string, 0, len(draftValues))
	for k := range draftValues {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, name := range keys {
		val := draftValues[name]
		oldNode, hadOld := oldInputs[name]
		newNode, hasNew := newInputs[name]
		label := name
		if hadOld && strings.TrimSpace(oldNode.Label) != "" {
			label = oldNode.Label
		} else if hasNew && strings.TrimSpace(newNode.Label) != "" {
			label = newNode.Label
		}
		if !hasNew {
			dropped = append(dropped, DroppedDraftField{Name: name, Label: label, Reason: "field_removed"})
			continue
		}
		if hadOld && oldNode.InputKind != newNode.InputKind {
			dropped = append(dropped, DroppedDraftField{Name: name, Label: label, Reason: "input_kind_changed"})
			continue
		}
		if reason := validateDraftValueForInput(&newNode, val); reason != "" {
			dropped = append(dropped, DroppedDraftField{Name: name, Label: label, Reason: reason})
			continue
		}
		reconciled[name] = val
	}
	return reconciled, dropped
}

func collectFormInputMap(bp *A2UIBlueprint, formActionID string) map[string]A2UINode {
	out := make(map[string]A2UINode)
	if bp == nil {
		return out
	}
	for _, root := range bp.effectiveRoots() {
		if form := findFormNode(root, formActionID); form != nil {
			indexInputNodes(form.Children, out)
			return out
		}
	}
	return out
}

func findFormNode(node *A2UINode, formActionID string) *A2UINode {
	if node == nil {
		return nil
	}
	if node.Type == A2UINodeForm && node.ActionID == formActionID {
		return node
	}
	for i := range node.Children {
		if found := findFormNode(&node.Children[i], formActionID); found != nil {
			return found
		}
	}
	return nil
}

func indexInputNodes(nodes []A2UINode, dst map[string]A2UINode) {
	for i := range nodes {
		n := &nodes[i]
		if n.Type == A2UINodeInput && strings.TrimSpace(n.Name) != "" {
			dst[n.Name] = *n
		}
		if len(n.Children) > 0 {
			indexInputNodes(n.Children, dst)
		}
	}
}

func validateDraftValueForInput(node *A2UINode, val any) string {
	switch node.InputKind {
	case A2UIInputText, A2UIInputDate:
		if _, ok := val.(string); !ok {
			return "type_mismatch"
		}
	case A2UIInputToggle:
		if _, ok := val.(bool); !ok {
			return "type_mismatch"
		}
	case A2UIInputSelect:
		s, ok := val.(string)
		if !ok {
			return "type_mismatch"
		}
		matched := false
		for _, opt := range node.Options {
			if opt.Value == s {
				matched = true
				break
			}
		}
		if !matched {
			return "option_removed"
		}
	case A2UIInputNumber, A2UIInputSlider:
		n, ok := toFiniteFloat64(val)
		if !ok {
			return "type_mismatch"
		}
		if node.Min != nil && n < *node.Min {
			return "out_of_bounds"
		}
		if node.Max != nil && n > *node.Max {
			return "out_of_bounds"
		}
	}
	return ""
}

func toFiniteFloat64(val any) (float64, bool) {
	switch v := val.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}
