package attachments

import (
	"cmp"
	"context"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "attachments service must not be nil")
	}
	return &Operations{service: service}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationList, Handle: o.list},
		{ID: operationRead, Handle: o.read},
		{ID: operationSend, Handle: o.send},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func callerOwnerID(call *operation.Call) (string, error) {
	if call == nil {
		return "", errorf(ErrorCodeForbidden, "attachments caller is required")
	}
	if call.Caller.Surface != operation.SurfaceCLI && call.Caller.Class != principal.ClassOwner {
		return "", errorf(ErrorCodeForbidden, "attachments operations are owner-only")
	}
	return cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), principal.OwnerID), nil
}

func (o *Operations) ready(call *operation.Call, into any) (string, error) {
	if o == nil || o.service == nil {
		return "", moduleFailure(errorf(ErrorCodeUnavailable, "attachments module is unavailable"))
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

func (o *Operations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		SessionID string `json:"session_id"`
		Query     string `json:"query"`
		Limit     int    `json:"limit"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	items, err := o.service.List(ctx, ownerID, in.SessionID, in.Query, in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(items))
	for i := range items {
		item := &items[i]
		rows = append(rows, map[string]any{
			"artifact_id": item.ArtifactID,
			"session_id":  item.SessionID,
			"filename":    item.Filename,
			"media_type":  item.MediaType,
			"size_bytes":  item.SizeBytes,
			"created_at":  formatTime(item.CreatedAt),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) read(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ArtifactID string `json:"artifact_id"`
		Offset     int    `json:"offset"`
		Limit      int    `json:"limit"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := o.service.Read(ctx, ownerID, in.ArtifactID, in.Offset, in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"artifact_id": res.ArtifactID,
		"filename":    res.Filename,
		"media_type":  res.MediaType,
		"total_bytes": res.TotalBytes,
		"offset":      res.Offset,
		"content":     res.Content,
		"truncated":   res.Truncated,
		"next_offset": res.NextOffset,
	})
}

func (o *Operations) send(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		SessionID  string `json:"session_id"`
		ArtifactID string `json:"artifact_id"`
		Filename   string `json:"filename"`
		Content    string `json:"content"`
		MediaType  string `json:"media_type"`
		Path       string `json:"path"`
		Caption    string `json:"caption"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	sessionID := cmp.Or(strings.TrimSpace(in.SessionID), strings.TrimSpace(call.Caller.SessionID))
	sendReq := &SendRequest{
		OwnerID:    ownerID,
		SessionID:  sessionID,
		AgentID:    cmp.Or(strings.TrimSpace(call.Caller.AgentID), "Aura"),
		TurnID:     strings.TrimSpace(call.Caller.TurnID),
		ArtifactID: in.ArtifactID,
		Filename:   in.Filename,
		Content:    in.Content,
		MediaType:  in.MediaType,
		Path:       in.Path,
		Caption:    in.Caption,
	}
	var outcome SendOutcome
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		out, txErr := o.service.SendTx(txCtx, sendReq)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		outcome = out
		return operation.JSONResult(map[string]any{
			"artifact_id": out.Result.ArtifactID,
			"session_id":  out.Result.SessionID,
			"filename":    out.Result.Filename,
			"media_type":  out.Result.MediaType,
			"size_bytes":  out.Result.SizeBytes,
			"caption":     out.Result.Caption,
			"event_id":    out.Result.EventID,
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	o.service.BroadcastShared(&outcome)
	return result, nil
}
