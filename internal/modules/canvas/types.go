package canvas

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"
)

type PanelKind string

const (
	PanelKindStatus    PanelKind = "status"
	PanelKindPlan      PanelKind = "plan"
	PanelKindProgress  PanelKind = "progress"
	PanelKindResult    PanelKind = "result"
	PanelKindDashboard PanelKind = "dashboard"
)

type PanelStatus string

const (
	PanelStatusActive    PanelStatus = "active"
	PanelStatusRunning   PanelStatus = "running"
	PanelStatusSuccess   PanelStatus = "success"
	PanelStatusWarning   PanelStatus = "warning"
	PanelStatusError     PanelStatus = "error"
	PanelStatusDismissed PanelStatus = "dismissed"
)

type Tone string

const (
	ToneNone    Tone = ""
	ToneNeutral Tone = "neutral"
	ToneOK      Tone = "ok"
	ToneWarn    Tone = "warn"
	ToneDanger  Tone = "danger"
)

type ChecklistItemStatus string

const (
	ChecklistItemStatusNone    ChecklistItemStatus = ""
	ChecklistItemStatusTodo    ChecklistItemStatus = "todo"
	ChecklistItemStatusRunning ChecklistItemStatus = "running"
	ChecklistItemStatusDone    ChecklistItemStatus = "done"
	ChecklistItemStatusBlocked ChecklistItemStatus = "blocked"
)

type ButtonStyle string

const (
	ButtonStyleNone      ButtonStyle = ""
	ButtonStylePrimary   ButtonStyle = "primary"
	ButtonStyleSecondary ButtonStyle = "secondary"
	ButtonStyleDanger    ButtonStyle = "danger"
)

type ButtonActionType string

const (
	ButtonActionPrompt  ButtonActionType = "prompt"
	ButtonActionOpenURL ButtonActionType = "open_url"
	ButtonActionDismiss ButtonActionType = "dismiss"
)

type ComponentType string

const (
	ComponentMetricRow ComponentType = "metric_row"
	ComponentProgress  ComponentType = "progress"
	ComponentChecklist ComponentType = "checklist"
	ComponentKeyValue  ComponentType = "key_value"
	ComponentTable     ComponentType = "table"
	ComponentCallout   ComponentType = "callout"
	ComponentText      ComponentType = "text"
	ComponentDivider   ComponentType = "divider"
	ComponentActions   ComponentType = "actions"
)

type ActionType string

const (
	ActionToggleChecklist ActionType = "toggle_checklist"
	ActionPrompt          ActionType = "prompt"
	ActionDismiss         ActionType = "dismiss"
)

type SchemaVersion string

const (
	SchemaVersionLegacy SchemaVersion = "legacy"
	SchemaVersionA2UI   SchemaVersion = "a2ui.v1"
	SchemaVersionMCPApp SchemaVersion = "mcp_app.v1"
)

type Panel struct {
	ID            string            `json:"id"`
	OwnerID       string            `json:"owner_id"`
	SessionID     string            `json:"session_id"`
	AgentID       string            `json:"agent_id"`
	SchemaVersion SchemaVersion     `json:"schema_version"`
	Kind          PanelKind         `json:"kind"`
	Title         string            `json:"title"`
	Subtitle      string            `json:"subtitle"`
	Status        PanelStatus       `json:"status"`
	Pinned        bool              `json:"pinned"`
	Tainted       bool              `json:"tainted"`
	MCPServer     string            `json:"mcp_server,omitempty"`
	ResourceURI   string            `json:"resource_uri,omitempty"`
	Version       int64             `json:"version"`
	Components    []Component       `json:"components"`
	Blueprint     json.RawMessage   `json:"blueprint,omitempty"`
	MCPApp        *MCPAppDescriptor `json:"mcp_app,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

type MetricItem struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Delta string `json:"delta,omitempty"`
	Tone  Tone   `json:"tone,omitempty"`
}

type ChecklistItem struct {
	ID      string              `json:"id"`
	Label   string              `json:"label"`
	Checked bool                `json:"checked"`
	Status  ChecklistItemStatus `json:"status,omitempty"`
	Detail  string              `json:"detail,omitempty"`
}

type KeyValueRow struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Mono  bool   `json:"mono,omitempty"`
	Tone  Tone   `json:"tone,omitempty"`
}

type ActionButton struct {
	ID         string           `json:"id"`
	Label      string           `json:"label"`
	Style      ButtonStyle      `json:"style,omitempty"`
	ActionType ButtonActionType `json:"action_type"`
	Prompt     string           `json:"prompt,omitempty"`
	URL        string           `json:"url,omitempty"`
}

type Component struct {
	Type           ComponentType   `json:"type"`
	MetricItems    []MetricItem    `json:"-"`
	Label          string          `json:"-"`
	Current        *float64        `json:"-"`
	Total          *float64        `json:"-"`
	Percent        *int            `json:"-"`
	Indeterminate  bool            `json:"-"`
	Detail         string          `json:"-"`
	Tone           Tone            `json:"-"`
	ID             string          `json:"-"`
	Title          string          `json:"-"`
	Interactive    bool            `json:"-"`
	ChecklistItems []ChecklistItem `json:"-"`
	KeyValueRows   []KeyValueRow   `json:"-"`
	Caption        string          `json:"-"`
	Headers        []string        `json:"-"`
	TableRows      [][]string      `json:"-"`
	Body           string          `json:"-"`
	Markdown       string          `json:"-"`
	Buttons        []ActionButton  `json:"-"`
}

type wireMetricRow struct {
	Type  ComponentType `json:"type"`
	Items []MetricItem  `json:"items"`
}

type wireProgress struct {
	Type          ComponentType `json:"type"`
	Label         string        `json:"label"`
	Current       *float64      `json:"current,omitempty"`
	Total         *float64      `json:"total,omitempty"`
	Percent       *int          `json:"percent,omitempty"`
	Indeterminate bool          `json:"indeterminate"`
	Detail        string        `json:"detail,omitempty"`
	Tone          Tone          `json:"tone,omitempty"`
}

type wireChecklist struct {
	Type        ComponentType   `json:"type"`
	ID          string          `json:"id"`
	Title       string          `json:"title,omitempty"`
	Interactive bool            `json:"interactive"`
	Items       []ChecklistItem `json:"items"`
}

type wireKeyValue struct {
	Type ComponentType `json:"type"`
	Rows []KeyValueRow `json:"rows"`
}

type wireTable struct {
	Type    ComponentType `json:"type"`
	Caption string        `json:"caption,omitempty"`
	Headers []string      `json:"headers"`
	Rows    [][]string    `json:"rows"`
}

type wireCallout struct {
	Type  ComponentType `json:"type"`
	Title string        `json:"title,omitempty"`
	Body  string        `json:"body"`
	Tone  Tone          `json:"tone,omitempty"`
}

type wireText struct {
	Type     ComponentType `json:"type"`
	Markdown string        `json:"markdown"`
}

type wireDivider struct {
	Type ComponentType `json:"type"`
}

type wireActions struct {
	Type    ComponentType  `json:"type"`
	Buttons []ActionButton `json:"buttons"`
}

func (c *Component) MarshalJSON() ([]byte, error) {
	if c == nil {
		return []byte("null"), nil
	}
	switch c.Type {
	case ComponentMetricRow:
		items := c.MetricItems
		if items == nil {
			items = []MetricItem{}
		}
		return json.Marshal(wireMetricRow{Type: c.Type, Items: items})
	case ComponentProgress:
		return json.Marshal(wireProgress{
			Type:          c.Type,
			Label:         c.Label,
			Current:       c.Current,
			Total:         c.Total,
			Percent:       c.Percent,
			Indeterminate: c.Indeterminate,
			Detail:        c.Detail,
			Tone:          c.Tone,
		})
	case ComponentChecklist:
		items := c.ChecklistItems
		if items == nil {
			items = []ChecklistItem{}
		}
		return json.Marshal(wireChecklist{
			Type:        c.Type,
			ID:          c.ID,
			Title:       c.Title,
			Interactive: c.Interactive,
			Items:       items,
		})
	case ComponentKeyValue:
		rows := c.KeyValueRows
		if rows == nil {
			rows = []KeyValueRow{}
		}
		return json.Marshal(wireKeyValue{Type: c.Type, Rows: rows})
	case ComponentTable:
		headers := c.Headers
		if headers == nil {
			headers = []string{}
		}
		rows := c.TableRows
		if rows == nil {
			rows = [][]string{}
		}
		return json.Marshal(wireTable{
			Type:    c.Type,
			Caption: c.Caption,
			Headers: headers,
			Rows:    rows,
		})
	case ComponentCallout:
		return json.Marshal(wireCallout{
			Type:  c.Type,
			Title: c.Title,
			Body:  c.Body,
			Tone:  c.Tone,
		})
	case ComponentText:
		return json.Marshal(wireText{Type: c.Type, Markdown: c.Markdown})
	case ComponentDivider:
		return json.Marshal(wireDivider{Type: c.Type})
	case ComponentActions:
		buttons := c.Buttons
		if buttons == nil {
			buttons = []ActionButton{}
		}
		return json.Marshal(wireActions{Type: c.Type, Buttons: buttons})
	default:
		return nil, errorf(ErrorCodeInvalidSpec, "unknown component type %q", c.Type)
	}
}

func decodeComponentStrict(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return wrapError(ErrorCodeInvalidSpec, "invalid component payload", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errorf(ErrorCodeInvalidSpec, "unexpected trailing tokens in component payload")
	}
	return nil
}

func (c *Component) UnmarshalJSON(data []byte) error {
	if c == nil {
		return errorf(ErrorCodeInvalidArgument, "canvas component target must not be nil")
	}
	var head struct {
		Type ComponentType `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return wrapError(ErrorCodeInvalidSpec, "invalid component json", err)
	}
	*c = Component{Type: head.Type}
	switch head.Type {
	case ComponentMetricRow:
		var w wireMetricRow
		if err := decodeComponentStrict(data, &w); err != nil {
			return err
		}
		c.MetricItems = w.Items
	case ComponentProgress:
		var w wireProgress
		if err := decodeComponentStrict(data, &w); err != nil {
			return err
		}
		c.Label = w.Label
		c.Current = w.Current
		c.Total = w.Total
		c.Percent = w.Percent
		c.Indeterminate = w.Indeterminate
		c.Detail = w.Detail
		c.Tone = w.Tone
	case ComponentChecklist:
		var w wireChecklist
		if err := decodeComponentStrict(data, &w); err != nil {
			return err
		}
		c.ID = w.ID
		c.Title = w.Title
		c.Interactive = w.Interactive
		c.ChecklistItems = w.Items
	case ComponentKeyValue:
		var w wireKeyValue
		if err := decodeComponentStrict(data, &w); err != nil {
			return err
		}
		c.KeyValueRows = w.Rows
	case ComponentTable:
		var w wireTable
		if err := decodeComponentStrict(data, &w); err != nil {
			return err
		}
		c.Caption = w.Caption
		c.Headers = w.Headers
		c.TableRows = w.Rows
	case ComponentCallout:
		var w wireCallout
		if err := decodeComponentStrict(data, &w); err != nil {
			return err
		}
		c.Title = w.Title
		c.Body = w.Body
		c.Tone = w.Tone
	case ComponentText:
		var w wireText
		if err := decodeComponentStrict(data, &w); err != nil {
			return err
		}
		c.Markdown = w.Markdown
	case ComponentDivider:
		var w wireDivider
		if err := decodeComponentStrict(data, &w); err != nil {
			return err
		}
	case ComponentActions:
		var w wireActions
		if err := decodeComponentStrict(data, &w); err != nil {
			return err
		}
		c.Buttons = w.Buttons
	default:
		return errorf(ErrorCodeInvalidSpec, "unknown component type %q", head.Type)
	}
	return nil
}

type PresentInput struct {
	PanelID    string
	OwnerID    string
	SessionID  string
	Scope      string
	AgentID    string
	Kind       PanelKind
	Title      string
	Subtitle   string
	Status     PanelStatus
	Pinned     bool
	Components []Component
}

type ChecklistUpdate struct {
	ChecklistID string               `json:"checklist_id"`
	ItemID      string               `json:"item_id"`
	Checked     *bool                `json:"checked,omitempty"`
	Status      *ChecklistItemStatus `json:"status,omitempty"`
	Detail      *string              `json:"detail,omitempty"`
}

type UpdateInput struct {
	PanelID          string
	OwnerID          string
	Title            *string
	Subtitle         *string
	Status           *PanelStatus
	Pinned           *bool
	Components       []Component
	HasComponents    bool
	ChecklistUpdates []ChecklistUpdate
}

type ListFilter struct {
	OwnerID          string
	SessionID        string
	IncludeDismissed bool
}

type ActionRequest struct {
	ActionType  ActionType `json:"action_type"`
	ChecklistID string     `json:"checklist_id,omitempty"`
	ItemID      string     `json:"item_id,omitempty"`
	Checked     bool       `json:"checked,omitempty"`
	ButtonID    string     `json:"button_id,omitempty"`
	SessionID   string     `json:"session_id,omitempty"`
}

type ActionResult struct {
	Panel         Panel  `json:"panel"`
	SubmittedTurn bool   `json:"submitted_turn"`
	SessionID     string `json:"session_id"`
}
