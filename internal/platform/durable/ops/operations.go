package durableops

import (
	"context"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type OperationDeps struct {
	Store    durable.ApprovalCardStore
	Resolver durable.ApprovalResolver
}

type Operations struct {
	store    durable.ApprovalCardStore
	resolver durable.ApprovalResolver
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Store == nil {
		return nil, fault.New(durablesqlite.ErrorCodeInvalidArgument, "approval operations require an approval card store")
	}
	return &Operations{
		store:    deps.Store,
		resolver: deps.Resolver,
	}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationList, Handle: o.list},
		{ID: operationShow, Handle: o.show},
		{ID: operationResolve, Handle: o.resolve},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[durablesqlite.ErrorCode](err)
}

func (o *Operations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, moduleFailure(fault.New(durablesqlite.ErrorCodeInvalidArgument, "approval card store is not configured"))
	}
	var in struct {
		Session string `json:"session"`
		Limit   int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	cards, err := o.store.ListOpenCards(ctx, strings.TrimSpace(in.Session), in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(cards))
	for i := range cards {
		card := &cards[i]
		rows = append(rows, map[string]any{
			"token_id":    card.TokenID,
			"session_id":  card.SessionID,
			"tool_name":   card.ToolName,
			"channel":     card.Channel,
			"reason_code": card.ReasonCode,
			"expires_at":  card.ExpiresAt.UTC().Format(time.RFC3339Nano),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) show(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, moduleFailure(fault.New(durablesqlite.ErrorCodeInvalidArgument, "approval card store is not configured"))
	}
	var in struct {
		TokenID string `json:"token_id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	card, found, err := o.store.GetCardByToken(ctx, in.TokenID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !found {
		return operation.Result{}, moduleFailure(fault.New(durablesqlite.ErrorCodeApprovalNotFound, "approval card not found"))
	}
	fullArgs := ""
	if card.FullArgumentsText != nil && (card.State == durable.ApprovalCardStateOpening || card.State == durable.ApprovalCardStatePending) {
		fullArgs = *card.FullArgumentsText
	}
	return operation.JSONResult(map[string]any{
		"token_id":         card.TokenID,
		"approval_id":      card.ApprovalID,
		"session_id":       card.SessionID,
		"turn_id":          card.TurnID,
		"tool_name":        card.ToolName,
		"arguments_digest": card.ArgumentsDigest,
		"preview_digest":   card.PreviewDigest,
		"arguments":        card.CardText,
		"full_arguments":   fullArgs,
		"reason_code":      card.ReasonCode,
		"taint_source":     card.TaintSource,
		"state":            card.State,
		"expires_at":       card.ExpiresAt.UTC().Format(time.RFC3339Nano),
	})
}

func (o *Operations) resolve(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.resolver == nil {
		return operation.Result{}, moduleFailure(fault.New(durablesqlite.ErrorCodeInvalidArgument, "approval resolver is not configured"))
	}
	var in struct {
		TokenID       string `json:"token_id"`
		Decision      string `json:"decision"`
		Digest        string `json:"digest"`
		PreviewDigest string `json:"preview_digest"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	resolvedBy := principal.OwnerID
	if call.Caller.PrincipalID != "" {
		resolvedBy = call.Caller.PrincipalID
	}
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		res, err := o.resolver.Resolve(txCtx, &durable.ResolveApprovalCardRequest{
			TokenID:         in.TokenID,
			Action:          in.Decision,
			ArgumentsDigest: in.Digest,
			PreviewDigest:   in.PreviewDigest,
			ResolvedBy:      resolvedBy,
			CheckDigest:     true,
		})
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"token_id":    res.Card.TokenID,
			"approval_id": res.Card.ApprovalID,
			"state":       durable.ApprovalCardStateResolved,
			"decision":    res.Decision,
			"resolved_at": res.ResolvedAt.UTC().Format(time.RFC3339Nano),
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}
