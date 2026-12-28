package canvas

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
)

type ViewsOperations struct {
	service *Service
}

func NewViewsOperations(service *Service) (*ViewsOperations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "canvas service must not be nil")
	}
	return &ViewsOperations{service: service}, nil
}

func UnavailableViewsOperations() *ViewsOperations {
	return &ViewsOperations{}
}

func (o *ViewsOperations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationViewsKeep, Handle: o.keep},
		{ID: operationViewsProposeKeep, Handle: o.proposeKeep},
		{ID: operationViewsList, Handle: o.list},
		{ID: operationViewsGet, Handle: o.get},
		{ID: operationViewsUpdate, Handle: o.update},
		{ID: operationViewsDelete, Handle: o.deleteView, Preview: o.previewDelete},
		{ID: operationViewsRenew, Handle: o.renew},
		{ID: operationViewsConfirm, Handle: o.confirm},
		{ID: operationViewsCommitRefresh, Handle: o.commitRefresh},
	}
}

func (o *ViewsOperations) ready(call *operation.Call, into any) (string, error) {
	if o == nil || o.service == nil {
		return "", moduleFailure(errorf(ErrorCodeUnavailable, "saved views service is unavailable"))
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

func (o *ViewsOperations) keep(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Title     string          `json:"title"`
		PanelID   string          `json:"panel_id"`
		Blueprint json.RawMessage `json:"blueprint"`
		Markdown  string          `json:"markdown"`
		ProjectID string          `json:"project_id"`
		SessionID string          `json:"session_id"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	sessionID := cmp.Or(strings.TrimSpace(in.SessionID), strings.TrimSpace(call.Caller.SessionID))
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		detail, kErr := o.service.KeepView(txCtx, &KeepSavedViewInput{
			OwnerID:        ownerID,
			Title:          in.Title,
			PanelID:        in.PanelID,
			Blueprint:      in.Blueprint,
			Markdown:       in.Markdown,
			ProjectID:      in.ProjectID,
			SessionID:      sessionID,
			Tainted:        call.Caller.Tainted,
			TaintSource:    call.Caller.TaintSource,
			IdempotencyKey: call.IdempotencyKey,
		})
		if kErr != nil {
			return operation.Result{}, kErr
		}
		return operation.JSONResult(map[string]any{
			"id":              detail.View.ID,
			"title":           detail.View.Title,
			"state":           detail.View.State,
			"current_version": detail.View.CurrentVersion,
			"tainted":         detail.View.Tainted,
			"updated_at":      formatTime(detail.View.UpdatedAt),
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}

func (o *ViewsOperations) proposeKeep(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		PanelID string `json:"panel_id"`
		Title   string `json:"title"`
		Reason  string `json:"reason"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := o.service.ProposeKeep(ctx, ownerID, in.PanelID, in.Title, in.Reason)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(res)
}

func (o *ViewsOperations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ProjectID string `json:"project_id"`
		Query     string `json:"q"`
		Limit     int    `json:"limit"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	items, _, _, err := o.service.ListViews(ctx, SavedViewListFilter{
		OwnerID:   ownerID,
		ProjectID: in.ProjectID,
		Query:     in.Query,
		Limit:     in.Limit,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(items))
	for i := range items {
		v := &items[i]
		rows = append(rows, map[string]any{
			"id":              v.ID,
			"title":           v.Title,
			"state":           v.State,
			"current_version": v.CurrentVersion,
			"updated_at":      formatTime(v.UpdatedAt),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *ViewsOperations) get(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ViewID string `json:"view_id"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	detail, err := o.service.GetView(ctx, ownerID, in.ViewID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":              detail.View.ID,
		"title":           detail.View.Title,
		"state":           detail.View.State,
		"current_version": detail.View.CurrentVersion,
		"tainted":         detail.View.Tainted,
		"taint_source":    detail.View.TaintSource,
		"updated_at":      formatTime(detail.View.UpdatedAt),
		"view":            detail.View,
		"blueprint":       detail.Blueprint,
	})
}

func (o *ViewsOperations) update(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ViewID               string  `json:"view_id"`
		Title                *string `json:"title"`
		ProjectID            *string `json:"project_id"`
		MaxMonthlyCostMicros *int64  `json:"max_monthly_cost_micros"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		sum, uErr := o.service.UpdateView(txCtx, &UpdateSavedViewInput{
			OwnerID:              ownerID,
			ViewID:               in.ViewID,
			Title:                in.Title,
			ProjectID:            in.ProjectID,
			MaxMonthlyCostMicros: in.MaxMonthlyCostMicros,
		})
		if uErr != nil {
			return operation.Result{}, uErr
		}
		return operation.JSONResult(map[string]any{
			"id":                      sum.ID,
			"title":                   sum.Title,
			"project_id":              sum.ProjectID,
			"max_monthly_cost_micros": sum.MaxMonthlyCostMicros,
			"state":                   sum.State,
			"updated_at":              formatTime(sum.UpdatedAt),
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}

func (o *ViewsOperations) previewDelete(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		ViewID string `json:"view_id"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	detail, err := o.service.GetView(ctx, ownerID, in.ViewID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	lines := []string{
		fmt.Sprintf("Delete saved view %q (%s) and its version history and linked schedule.", detail.View.Title, detail.View.ID),
	}
	return operation.Preview{Lines: lines}, nil
}

func (o *ViewsOperations) deleteView(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ViewID string `json:"view_id"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		if dErr := o.service.DeleteView(txCtx, ownerID, in.ViewID); dErr != nil {
			return operation.Result{}, dErr
		}
		return operation.JSONResult(map[string]any{
			"deleted": true,
			"id":      strings.TrimSpace(in.ViewID),
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}

func (o *ViewsOperations) renew(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ViewID string `json:"view_id"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := o.service.TriggerManualRenewal(ctx, ownerID, in.ViewID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(res)
}

func (o *ViewsOperations) confirm(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ViewID string `json:"view_id"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		sum, cErr := o.service.ConfirmView(txCtx, ownerID, in.ViewID)
		if cErr != nil {
			return operation.Result{}, cErr
		}
		return operation.JSONResult(map[string]any{
			"id":         sum.ID,
			"state":      sum.State,
			"tainted":    sum.Tainted,
			"updated_at": formatTime(sum.UpdatedAt),
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}

func (o *ViewsOperations) commitRefresh(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ViewID    string          `json:"view_id"`
		Blueprint json.RawMessage `json:"blueprint"`
		Summary   string          `json:"summary"`
		Unchanged bool            `json:"unchanged"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		res, cErr := o.service.CommitRefresh(txCtx, &CommitRefreshInput{
			SessionID: call.Caller.SessionID,
			TurnID:    call.Caller.TurnID,
			OwnerID:   ownerID,
			ViewID:    in.ViewID,
			Blueprint: in.Blueprint,
			Summary:   in.Summary,
			Unchanged: in.Unchanged,
			Tainted:   call.Caller.Tainted,
			TaintSrc:  call.Caller.TaintSource,
		})
		if cErr != nil {
			return operation.Result{}, cErr
		}
		return operation.JSONResult(res)
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}
