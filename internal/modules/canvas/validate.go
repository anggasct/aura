package canvas

import (
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	MaxPanelIDBytes    = 64
	MaxTitleRunes      = 120
	MaxSubtitleRunes   = 160
	MaxComponents      = 40
	MaxComponentsBytes = 32768
	MaxMetricItems     = 4
	MaxChecklistItems  = 50
	MaxKeyValueRows    = 30
	MaxTableHeaders    = 12
	MaxTableRows       = 100
	MaxActionButtons   = 4
)

var panelIDPattern = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,64}$`)

func ValidatePanelID(id string) error {
	if !panelIDPattern.MatchString(id) {
		return errorf(ErrorCodeInvalidSpec, "panel_id must be 1..64 characters matching [a-zA-Z0-9._:-]")
	}
	if isReservedActionID(id) {
		return errorf(ErrorCodeInvalidSpec, "panel_id %q uses a reserved system identifier", id)
	}
	return nil
}

func ValidPanelKind(kind PanelKind) bool {
	switch kind {
	case PanelKindStatus, PanelKindPlan, PanelKindProgress, PanelKindResult, PanelKindDashboard:
		return true
	default:
		return false
	}
}

func ValidPanelStatus(status PanelStatus) bool {
	switch status {
	case PanelStatusActive, PanelStatusRunning, PanelStatusSuccess, PanelStatusWarning, PanelStatusError, PanelStatusDismissed:
		return true
	default:
		return false
	}
}

func ValidTone(tone Tone) bool {
	switch tone {
	case ToneNone, ToneNeutral, ToneOK, ToneWarn, ToneDanger:
		return true
	default:
		return false
	}
}

func ValidChecklistItemStatus(status ChecklistItemStatus) bool {
	switch status {
	case ChecklistItemStatusNone, ChecklistItemStatusTodo, ChecklistItemStatusRunning, ChecklistItemStatusDone, ChecklistItemStatusBlocked:
		return true
	default:
		return false
	}
}

func ValidButtonStyle(style ButtonStyle) bool {
	switch style {
	case ButtonStyleNone, ButtonStylePrimary, ButtonStyleSecondary, ButtonStyleDanger:
		return true
	default:
		return false
	}
}

func ValidButtonActionType(action ButtonActionType) bool {
	switch action {
	case ButtonActionPrompt, ButtonActionOpenURL, ButtonActionDismiss:
		return true
	default:
		return false
	}
}

func ValidSchemaVersion(v SchemaVersion) bool {
	switch v {
	case "", SchemaVersionLegacy, SchemaVersionA2UI, SchemaVersionMCPApp:
		return true
	default:
		return false
	}
}

func ValidatePanel(panel *Panel) ([]byte, error) {
	cfg := DefaultConfig()
	return ValidatePanelWithConfig(panel, &cfg)
}

func ValidatePanelWithConfig(panel *Panel, cfg *Config) ([]byte, error) {
	if panel == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "panel must not be nil")
	}
	if panel.ID != "" {
		if err := ValidatePanelID(panel.ID); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(panel.OwnerID) == "" {
		return nil, errorf(ErrorCodeInvalidSpec, "owner_id must not be empty")
	}
	if !ValidSchemaVersion(panel.SchemaVersion) {
		return nil, errorf(ErrorCodeInvalidSpec, "invalid schema_version %q", panel.SchemaVersion)
	}
	if panel.SchemaVersion == "" {
		panel.SchemaVersion = SchemaVersionLegacy
	}
	title := strings.TrimSpace(panel.Title)
	if title == "" {
		return nil, errorf(ErrorCodeInvalidSpec, "title must not be empty")
	}
	if utf8.RuneCountInString(title) > MaxTitleRunes {
		return nil, errorf(ErrorCodeInvalidSpec, "title exceeds %d characters", MaxTitleRunes)
	}
	panel.Title = title
	subtitle := strings.TrimSpace(panel.Subtitle)
	if utf8.RuneCountInString(subtitle) > MaxSubtitleRunes {
		return nil, errorf(ErrorCodeInvalidSpec, "subtitle exceeds %d characters", MaxSubtitleRunes)
	}
	panel.Subtitle = subtitle
	if !ValidPanelKind(panel.Kind) {
		return nil, errorf(ErrorCodeInvalidSpec, "invalid panel kind %q", panel.Kind)
	}
	if !ValidPanelStatus(panel.Status) {
		return nil, errorf(ErrorCodeInvalidSpec, "invalid panel status %q", panel.Status)
	}
	switch panel.SchemaVersion {
	case SchemaVersionLegacy:
		return ValidateComponents(panel.Components)
	case SchemaVersionA2UI:
		if err := ValidateAntiSpoofingTitle(panel.Title, panel.Subtitle); err != nil {
			return nil, err
		}
		canonical, _, err := ValidateA2UIBlueprint(panel.Blueprint, cfg)
		if err != nil {
			return nil, err
		}
		panel.Blueprint = canonical
		if panel.Components == nil {
			panel.Components = []Component{}
		}
		return []byte(`[]`), nil
	case SchemaVersionMCPApp:
		if err := ValidateAntiSpoofingTitle(panel.Title, panel.Subtitle); err != nil {
			return nil, err
		}
		if strings.TrimSpace(panel.MCPServer) == "" || strings.TrimSpace(panel.ResourceURI) == "" {
			return nil, errorf(ErrorCodeInvalidSpec, "mcp_app.v1 panel requires mcp_server and resource_uri")
		}
		panel.Tainted = true
		if panel.MCPApp == nil {
			return nil, errorf(ErrorCodeInvalidSpec, "mcp_app.v1 panel requires mcp_app descriptor")
		}
		if _, err := json.Marshal(panel.MCPApp); err != nil {
			return nil, wrapError(ErrorCodeInvalidSpec, "failed to encode mcp_app descriptor", err)
		}
		panel.Blueprint = nil
		if panel.Components == nil {
			panel.Components = []Component{}
		}
		return []byte(`[]`), nil
	default:
		return nil, errorf(ErrorCodeInvalidSpec, "invalid schema_version %q", panel.SchemaVersion)
	}
}

func ValidateComponents(components []Component) ([]byte, error) {
	if len(components) == 0 {
		return nil, errorf(ErrorCodeInvalidSpec, "components must contain at least 1 component")
	}
	if len(components) > MaxComponents {
		return nil, errorf(ErrorCodeInvalidSpec, "components count %d exceeds maximum %d", len(components), MaxComponents)
	}
	seenChecklists := make(map[string]struct{})
	seenButtons := make(map[string]struct{})
	for i := range components {
		if err := validateComponent(&components[i], seenChecklists, seenButtons); err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(components)
	if err != nil {
		return nil, wrapError(ErrorCodeInvalidSpec, "failed to encode components", err)
	}
	if len(raw) > MaxComponentsBytes {
		return nil, errorf(ErrorCodeInvalidSpec, "serialized components size %d exceeds limit %d bytes", len(raw), MaxComponentsBytes)
	}
	return raw, nil
}

func validateComponent(comp *Component, seenChecklists, seenButtons map[string]struct{}) error {
	switch comp.Type {
	case ComponentMetricRow:
		return validateMetricRow(comp)
	case ComponentProgress:
		return validateProgress(comp)
	case ComponentChecklist:
		return validateChecklist(comp, seenChecklists)
	case ComponentKeyValue:
		return validateKeyValue(comp)
	case ComponentTable:
		return validateTable(comp)
	case ComponentCallout:
		return validateCallout(comp)
	case ComponentText:
		return validateText(comp)
	case ComponentDivider:
		return nil
	case ComponentActions:
		return validateActions(comp, seenButtons)
	default:
		return errorf(ErrorCodeInvalidSpec, "unknown component type %q", comp.Type)
	}
}

func validateMetricRow(comp *Component) error {
	if len(comp.MetricItems) == 0 || len(comp.MetricItems) > MaxMetricItems {
		return errorf(ErrorCodeInvalidSpec, "metric_row must contain 1..%d items", MaxMetricItems)
	}
	for i := range comp.MetricItems {
		item := &comp.MetricItems[i]
		if strings.TrimSpace(item.Label) == "" {
			return errorf(ErrorCodeInvalidSpec, "metric_row item label must not be empty")
		}
		if strings.TrimSpace(item.Value) == "" {
			return errorf(ErrorCodeInvalidSpec, "metric_row item value must not be empty")
		}
		if !ValidTone(item.Tone) {
			return errorf(ErrorCodeInvalidSpec, "invalid metric_row tone %q", item.Tone)
		}
	}
	return nil
}

func validateProgress(comp *Component) error {
	if strings.TrimSpace(comp.Label) == "" {
		return errorf(ErrorCodeInvalidSpec, "progress label must not be empty")
	}
	if !ValidTone(comp.Tone) {
		return errorf(ErrorCodeInvalidSpec, "invalid progress tone %q", comp.Tone)
	}
	if comp.Current != nil && (math.IsNaN(*comp.Current) || math.IsInf(*comp.Current, 0) || *comp.Current < 0) {
		return errorf(ErrorCodeInvalidSpec, "progress current must be a finite non-negative number")
	}
	if comp.Total != nil && (math.IsNaN(*comp.Total) || math.IsInf(*comp.Total, 0) || *comp.Total < 0) {
		return errorf(ErrorCodeInvalidSpec, "progress total must be a finite non-negative number")
	}
	if comp.Percent != nil {
		if *comp.Percent < 0 || *comp.Percent > 100 {
			return errorf(ErrorCodeInvalidSpec, "progress percent must be between 0 and 100")
		}
		return nil
	}
	if comp.Current != nil && comp.Total != nil && *comp.Total > 0 {
		derived := int(math.Round((*comp.Current / *comp.Total) * 100))
		derived = max(0, min(100, derived))
		comp.Percent = &derived
	}
	return nil
}

func validateChecklist(comp *Component, seenChecklists map[string]struct{}) error {
	id := strings.TrimSpace(comp.ID)
	if id == "" {
		return errorf(ErrorCodeInvalidSpec, "checklist id must not be empty")
	}
	if _, dup := seenChecklists[id]; dup {
		return errorf(ErrorCodeInvalidSpec, "duplicate checklist id %q", id)
	}
	seenChecklists[id] = struct{}{}
	comp.ID = id
	if len(comp.ChecklistItems) == 0 || len(comp.ChecklistItems) > MaxChecklistItems {
		return errorf(ErrorCodeInvalidSpec, "checklist must contain 1..%d items", MaxChecklistItems)
	}
	seenItems := make(map[string]struct{}, len(comp.ChecklistItems))
	for i := range comp.ChecklistItems {
		item := &comp.ChecklistItems[i]
		itemID := strings.TrimSpace(item.ID)
		if itemID == "" {
			return errorf(ErrorCodeInvalidSpec, "checklist item id must not be empty")
		}
		if _, dup := seenItems[itemID]; dup {
			return errorf(ErrorCodeInvalidSpec, "duplicate checklist item id %q", itemID)
		}
		seenItems[itemID] = struct{}{}
		item.ID = itemID
		if strings.TrimSpace(item.Label) == "" {
			return errorf(ErrorCodeInvalidSpec, "checklist item label must not be empty")
		}
		if !ValidChecklistItemStatus(item.Status) {
			return errorf(ErrorCodeInvalidSpec, "invalid checklist item status %q", item.Status)
		}
	}
	return nil
}

func validateKeyValue(comp *Component) error {
	if len(comp.KeyValueRows) == 0 || len(comp.KeyValueRows) > MaxKeyValueRows {
		return errorf(ErrorCodeInvalidSpec, "key_value must contain 1..%d rows", MaxKeyValueRows)
	}
	for i := range comp.KeyValueRows {
		row := &comp.KeyValueRows[i]
		if strings.TrimSpace(row.Key) == "" {
			return errorf(ErrorCodeInvalidSpec, "key_value key must not be empty")
		}
		if strings.TrimSpace(row.Value) == "" {
			return errorf(ErrorCodeInvalidSpec, "key_value value must not be empty")
		}
		if !ValidTone(row.Tone) {
			return errorf(ErrorCodeInvalidSpec, "invalid key_value tone %q", row.Tone)
		}
	}
	return nil
}

func validateTable(comp *Component) error {
	if len(comp.Headers) == 0 || len(comp.Headers) > MaxTableHeaders {
		return errorf(ErrorCodeInvalidSpec, "table must contain 1..%d headers", MaxTableHeaders)
	}
	for _, h := range comp.Headers {
		if strings.TrimSpace(h) == "" {
			return errorf(ErrorCodeInvalidSpec, "table header must not be empty")
		}
	}
	if len(comp.TableRows) > MaxTableRows {
		return errorf(ErrorCodeInvalidSpec, "table rows count %d exceeds maximum %d", len(comp.TableRows), MaxTableRows)
	}
	for _, row := range comp.TableRows {
		if len(row) > len(comp.Headers) {
			return errorf(ErrorCodeInvalidSpec, "table row column count %d exceeds headers %d", len(row), len(comp.Headers))
		}
	}
	return nil
}

func validateCallout(comp *Component) error {
	if strings.TrimSpace(comp.Body) == "" {
		return errorf(ErrorCodeInvalidSpec, "callout body must not be empty")
	}
	if !ValidTone(comp.Tone) {
		return errorf(ErrorCodeInvalidSpec, "invalid callout tone %q", comp.Tone)
	}
	return nil
}

func validateText(comp *Component) error {
	if strings.TrimSpace(comp.Markdown) == "" {
		return errorf(ErrorCodeInvalidSpec, "text markdown must not be empty")
	}
	return nil
}

func validateActions(comp *Component, seenButtons map[string]struct{}) error {
	if len(comp.Buttons) == 0 || len(comp.Buttons) > MaxActionButtons {
		return errorf(ErrorCodeInvalidSpec, "actions must contain 1..%d buttons", MaxActionButtons)
	}
	for i := range comp.Buttons {
		btn := &comp.Buttons[i]
		btnID := strings.TrimSpace(btn.ID)
		if btnID == "" {
			return errorf(ErrorCodeInvalidSpec, "action button id must not be empty")
		}
		if _, dup := seenButtons[btnID]; dup {
			return errorf(ErrorCodeInvalidSpec, "duplicate action button id %q", btnID)
		}
		seenButtons[btnID] = struct{}{}
		btn.ID = btnID
		if strings.TrimSpace(btn.Label) == "" {
			return errorf(ErrorCodeInvalidSpec, "action button label must not be empty")
		}
		if !ValidButtonStyle(btn.Style) {
			return errorf(ErrorCodeInvalidSpec, "invalid action button style %q", btn.Style)
		}
		if !ValidButtonActionType(btn.ActionType) {
			return errorf(ErrorCodeInvalidSpec, "invalid action button action_type %q", btn.ActionType)
		}
		switch btn.ActionType {
		case ButtonActionPrompt:
			if strings.TrimSpace(btn.Prompt) == "" {
				return errorf(ErrorCodeInvalidSpec, "prompt action button requires non-empty prompt")
			}
			if strings.TrimSpace(btn.URL) != "" {
				return errorf(ErrorCodeInvalidSpec, "prompt action button must not specify url")
			}
		case ButtonActionOpenURL:
			if err := validateActionURL(btn.URL); err != nil {
				return err
			}
			if strings.TrimSpace(btn.Prompt) != "" {
				return errorf(ErrorCodeInvalidSpec, "open_url action button must not specify prompt")
			}
		case ButtonActionDismiss:
		}
	}
	return nil
}

func validateActionURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errorf(ErrorCodeInvalidSpec, "open_url action button requires url")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return wrapError(ErrorCodeInvalidSpec, "invalid open_url url", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return errorf(ErrorCodeInvalidSpec, "open_url scheme must be http or https")
	}
	if strings.TrimSpace(parsed.Host) == "" {
		return errorf(ErrorCodeInvalidSpec, "open_url must include a host")
	}
	return nil
}
