package canvas

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "canvas service must not be nil")
	}
	return &Operations{service: service}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationPresent, Handle: o.present},
		{ID: operationPresentA2UI, Handle: o.presentA2UI},
		{ID: operationPresentMCPApp, Handle: o.presentMCPApp},
		{ID: operationInteract, Handle: o.interact},
		{ID: operationUpdate, Handle: o.update},
		{ID: operationDismiss, Handle: o.dismiss},
		{ID: operationList, Handle: o.list},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func callerOwnerID(call *operation.Call) (string, error) {
	if call == nil {
		return "", errorf(ErrorCodeForbidden, "canvas caller is required")
	}
	if call.Caller.Surface != operation.SurfaceCLI && call.Caller.Class != principal.ClassOwner {
		return "", errorf(ErrorCodeForbidden, "canvas operations are owner-only")
	}
	return cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), principal.OwnerID), nil
}

func panelSummaryRecord(p *Panel) map[string]any {
	return map[string]any{
		"id":         p.ID,
		"session_id": p.SessionID,
		"kind":       p.Kind,
		"title":      p.Title,
		"status":     p.Status,
		"pinned":     p.Pinned,
		"version":    p.Version,
		"updated_at": formatTime(p.UpdatedAt),
	}
}

func (o *Operations) ready(call *operation.Call, into any) (string, error) {
	if o == nil || o.service == nil {
		return "", moduleFailure(errorf(ErrorCodeUnavailable, "canvas module is unavailable"))
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return "", moduleFailure(err)
	}
	if err := call.Decode(into); err != nil {
		return "", err
	}
	return ownerID, nil
}

func (o *Operations) present(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		PanelID    string          `json:"panel_id"`
		Title      string          `json:"title"`
		Subtitle   string          `json:"subtitle"`
		Kind       PanelKind       `json:"kind"`
		Status     PanelStatus     `json:"status"`
		Pinned     bool            `json:"pinned"`
		Scope      string          `json:"scope"`
		SessionID  string          `json:"session_id"`
		Components json.RawMessage `json:"components"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	var components []Component
	if err := json.Unmarshal(in.Components, &components); err != nil {
		return operation.Result{}, moduleFailure(wrapError(ErrorCodeInvalidSpec, "invalid components payload", err))
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if sessionID == "" && !strings.EqualFold(strings.TrimSpace(in.Scope), "global") {
		sessionID = strings.TrimSpace(call.Caller.SessionID)
	}
	presentInput := &PresentInput{
		PanelID:    in.PanelID,
		OwnerID:    ownerID,
		SessionID:  sessionID,
		Scope:      in.Scope,
		AgentID:    cmp.Or(strings.TrimSpace(call.Caller.AgentID), "main"),
		Kind:       in.Kind,
		Title:      in.Title,
		Subtitle:   in.Subtitle,
		Status:     in.Status,
		Pinned:     in.Pinned,
		Components: components,
	}
	var saved Panel
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		p, txErr := o.service.PresentTx(txCtx, presentInput)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		saved = p
		return operation.JSONResult(panelSummaryRecord(&p))
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	o.service.BroadcastPanel(ctx, &saved)
	return result, nil
}

func (o *Operations) presentA2UI(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		PanelID   string          `json:"panel_id"`
		Title     string          `json:"title"`
		Subtitle  string          `json:"subtitle"`
		Kind      PanelKind       `json:"kind"`
		Status    PanelStatus     `json:"status"`
		Pinned    bool            `json:"pinned"`
		Scope     string          `json:"scope"`
		SessionID string          `json:"session_id"`
		Blueprint json.RawMessage `json:"blueprint"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if sessionID == "" && !strings.EqualFold(strings.TrimSpace(in.Scope), "global") {
		sessionID = strings.TrimSpace(call.Caller.SessionID)
	}
	presentInput := &PresentA2UIInput{
		PanelID:   in.PanelID,
		OwnerID:   ownerID,
		SessionID: sessionID,
		Scope:     in.Scope,
		AgentID:   cmp.Or(strings.TrimSpace(call.Caller.AgentID), "main"),
		Kind:      in.Kind,
		Title:     in.Title,
		Subtitle:  in.Subtitle,
		Status:    in.Status,
		Pinned:    in.Pinned,
		Tainted:   call.Caller.Tainted,
		Blueprint: in.Blueprint,
	}
	var saved Panel
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		p, txErr := o.service.PresentA2UITx(txCtx, presentInput)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		saved = p
		return operation.JSONResult(map[string]any{
			"id":             p.ID,
			"session_id":     p.SessionID,
			"schema_version": p.SchemaVersion,
			"kind":           p.Kind,
			"title":          p.Title,
			"status":         p.Status,
			"pinned":         p.Pinned,
			"tainted":        p.Tainted,
			"version":        p.Version,
			"updated_at":     formatTime(p.UpdatedAt),
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	o.service.BroadcastPanel(ctx, &saved)
	return result, nil
}

func (o *Operations) presentMCPApp(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		PanelID     string `json:"panel_id"`
		Title       string `json:"title"`
		Subtitle    string `json:"subtitle"`
		Pinned      bool   `json:"pinned"`
		Scope       string `json:"scope"`
		SessionID   string `json:"session_id"`
		MCPServer   string `json:"mcp_server"`
		ResourceURI string `json:"resource_uri"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if sessionID == "" && !strings.EqualFold(strings.TrimSpace(in.Scope), "global") {
		sessionID = strings.TrimSpace(call.Caller.SessionID)
	}
	presentInput := &PresentMCPAppInput{
		PanelID:     in.PanelID,
		OwnerID:     ownerID,
		SessionID:   sessionID,
		Scope:       in.Scope,
		AgentID:     cmp.Or(strings.TrimSpace(call.Caller.AgentID), "main"),
		Title:       in.Title,
		Subtitle:    in.Subtitle,
		Pinned:      in.Pinned,
		MCPServer:   in.MCPServer,
		ResourceURI: in.ResourceURI,
	}
	var saved Panel
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		p, txErr := o.service.PresentMCPAppTx(txCtx, presentInput)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		saved = p
		return operation.JSONResult(map[string]any{
			"id":             p.ID,
			"session_id":     p.SessionID,
			"schema_version": p.SchemaVersion,
			"mcp_server":     p.MCPServer,
			"resource_uri":   p.ResourceURI,
			"status":         p.Status,
			"tainted":        p.Tainted,
			"version":        p.Version,
			"updated_at":     formatTime(p.UpdatedAt),
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	o.service.BroadcastPanel(ctx, &saved)
	return result, nil
}

func (o *Operations) interact(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		PanelID        string          `json:"panel_id"`
		PanelVersion   int64           `json:"panel_version"`
		ActionID       string          `json:"action_id"`
		Payload        json.RawMessage `json:"payload"`
		SessionID      string          `json:"session_id"`
		IdempotencyKey string          `json:"idempotency_key"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	sessionID := cmp.Or(strings.TrimSpace(in.SessionID), strings.TrimSpace(call.Caller.SessionID))
	var saved InteractResult
	var replayed bool
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		res, wasReplayed, txErr := o.service.InteractTx(txCtx, ownerID, in.PanelID, &InteractRequest{
			PanelVersion:   in.PanelVersion,
			ActionID:       in.ActionID,
			Payload:        in.Payload,
			SessionID:      sessionID,
			IdempotencyKey: in.IdempotencyKey,
		})
		if txErr != nil {
			return operation.Result{}, txErr
		}
		saved = res
		replayed = wasReplayed
		return operation.JSONResult(map[string]any{
			"interaction_id":  res.InteractionID,
			"panel_id":        res.Panel.ID,
			"panel_version":   res.PanelVersion,
			"action_id":       res.ActionID,
			"submitted_turn":  res.SubmittedTurn,
			"session_id":      res.SessionID,
			"tainted":         res.Tainted,
			"unlock_required": res.UnlockRequired,
			"created_at":      formatTime(res.CreatedAt),
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	if !replayed {
		o.service.BroadcastInteractionRecorded(ctx, &saved)
	}
	return result, nil
}

func (o *Operations) update(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		PanelID          string          `json:"panel_id"`
		Title            *string         `json:"title"`
		Subtitle         *string         `json:"subtitle"`
		Status           *PanelStatus    `json:"status"`
		Pinned           *bool           `json:"pinned"`
		Components       json.RawMessage `json:"components"`
		ChecklistUpdates json.RawMessage `json:"checklist_updates"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	updateInput := &UpdateInput{
		PanelID:  in.PanelID,
		OwnerID:  ownerID,
		Title:    in.Title,
		Subtitle: in.Subtitle,
		Status:   in.Status,
		Pinned:   in.Pinned,
	}
	if trimmed := bytes.TrimSpace(in.Components); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var components []Component
		if err := json.Unmarshal(trimmed, &components); err != nil {
			return operation.Result{}, moduleFailure(wrapError(ErrorCodeInvalidSpec, "invalid components payload", err))
		}
		updateInput.Components = components
		updateInput.HasComponents = true
	}
	if trimmed := bytes.TrimSpace(in.ChecklistUpdates); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var updates []ChecklistUpdate
		if err := json.Unmarshal(trimmed, &updates); err != nil {
			return operation.Result{}, moduleFailure(wrapError(ErrorCodeInvalidSpec, "invalid checklist_updates payload", err))
		}
		updateInput.ChecklistUpdates = updates
	}
	var saved Panel
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		p, txErr := o.service.UpdateTx(txCtx, updateInput)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		saved = p
		return operation.JSONResult(panelSummaryRecord(&p))
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	o.service.BroadcastPanel(ctx, &saved)
	return result, nil
}

func (o *Operations) dismiss(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		PanelID string `json:"panel_id"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	var dismissed Panel
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		p, txErr := o.service.DismissTx(txCtx, ownerID, in.PanelID)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		dismissed = p
		return operation.JSONResult(map[string]any{
			"id":         p.ID,
			"session_id": p.SessionID,
			"status":     p.Status,
			"version":    p.Version,
			"updated_at": formatTime(p.UpdatedAt),
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	o.service.BroadcastDismissed(ctx, &dismissed)
	return result, nil
}

func (o *Operations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		SessionID        string `json:"session_id"`
		IncludeDismissed bool   `json:"include_dismissed"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if sessionID == "" && call.Caller.Surface == operation.SurfaceAgent {
		sessionID = strings.TrimSpace(call.Caller.SessionID)
	}
	panels, err := o.service.List(ctx, ListFilter{
		OwnerID:          ownerID,
		SessionID:        sessionID,
		IncludeDismissed: in.IncludeDismissed,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(panels))
	for i := range panels {
		rows = append(rows, panelSummaryRecord(&panels[i]))
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}
