package effectops

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

const maxApprovalLifetime = 24 * time.Hour

type OperationDeps struct {
	Journal     *effect.Journal
	Executor    *effect.Executor
	Reconcilers effect.ReconcilerResolver
	Clock       durable.Clock
}

type Operations struct {
	journal     *effect.Journal
	executor    *effect.Executor
	reconcilers effect.ReconcilerResolver
	clock       durable.Clock
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Journal == nil {
		return nil, fault.New(effect.ErrorCodeInvalidArgument, "effect operations require a journal")
	}
	clock := deps.Clock
	if clock == nil {
		clock = durable.RealClock()
	}
	return &Operations{
		journal:     deps.Journal,
		executor:    deps.Executor,
		reconcilers: deps.Reconcilers,
		clock:       clock,
	}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationApprove, Handle: o.approve},
		{ID: operationList, Handle: o.list},
		{ID: operationMark, Handle: o.mark},
		{ID: operationPrune, Handle: o.prune},
		{ID: operationReconcile, Handle: o.reconcile},
		{ID: operationRetry, Handle: o.retry},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[effect.ErrorCode](err)
}

func notPerformedFailure(err error) error {
	if code, ok := fault.CodeOf[operation.ErrorCode](err); ok {
		return operation.NotPerformed(code, err)
	}
	if code, ok := fault.CodeOf[effect.ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[effect.ErrorCode](err))
	}
	return moduleFailure(err)
}

func (o *Operations) requireJournal() error {
	if o == nil || o.journal == nil {
		return fault.New(effect.ErrorCodeInvalidArgument, "effect operations require a journal")
	}
	return nil
}

func approvalAction(raw string) effect.ApprovalAction {
	return effect.ApprovalAction(strings.ReplaceAll(raw, "-", "_"))
}

func resolveApprovalToken(provided string, terminal *operation.Terminal) (string, error) {
	if provided != "" {
		return provided, nil
	}
	if terminal == nil || terminal.In == nil {
		return "", operation.NewError(operation.ErrorCodeInputInvalid, "approval token is required: pass --approval-token-file or pipe it on standard input")
	}
	reader := bufio.NewReader(io.LimitReader(terminal.In, maxApprovalTokenBytes+1))
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", operation.NewError(operation.ErrorCodeInputInvalid, "the approval token cannot be read from standard input")
	}
	if len(line) > maxApprovalTokenBytes {
		return "", operation.NewError(operation.ErrorCodeInputInvalid, "the approval token exceeds the maximum size")
	}
	token := strings.TrimRight(line, "\r\n")
	if token == "" {
		return "", operation.NewError(operation.ErrorCodeInputInvalid, "approval token is required: pass --approval-token-file or pipe it on standard input")
	}
	return token, nil
}

func (o *Operations) approve(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireJournal(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID      string `json:"id"`
		Action  string `json:"action"`
		Reason  string `json:"reason"`
		Expires string `json:"expires"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if strings.TrimSpace(in.Reason) == "" {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "reason must not be blank")
	}
	expires, err := time.ParseDuration(in.Expires)
	if err != nil || expires <= 0 || expires > maxApprovalLifetime {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "expires must be positive and at most 24h")
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		approval, err := o.journal.Approve(ctx, &effect.ApprovalRequest{
			IntentID:  in.ID,
			Action:    approvalAction(in.Action),
			Reason:    in.Reason,
			ExpiresIn: expires,
		})
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"token":      approval.Token,
			"expires_at": approval.ExpiresAt.UTC().Format(time.RFC3339Nano),
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireJournal(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		State string `json:"state"`
		Limit int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	intents, err := o.journal.ListByState(ctx, effect.State(in.State), in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	now := o.clock.Now().UTC()
	rows := make([]map[string]any, 0, len(intents))
	for i := range intents {
		intent := &intents[i]
		age := max(now.Sub(intent.UpdatedAt), 0).Round(time.Second)
		row := map[string]any{
			"id":             intent.ID,
			"state":          string(intent.State),
			"provider":       intent.Provider,
			"operation":      intent.Operation,
			"classification": string(intent.Classification),
			"updated_at":     intent.UpdatedAt.UTC().Format(time.RFC3339Nano),
			"age":            age.String(),
		}
		if intent.ReviewerDecisionID != "" {
			row["reviewer_decision_id"] = intent.ReviewerDecisionID
		}
		if intent.ReviewerRuleID != "" {
			row["reviewer_rule_id"] = intent.ReviewerRuleID
		}
		rows = append(rows, row)
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) mark(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireJournal(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID            string `json:"id"`
		Succeeded     bool   `json:"succeeded"`
		Failed        bool   `json:"failed"`
		Reason        string `json:"reason"`
		ApprovalToken string `json:"approval_token"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if in.Succeeded == in.Failed {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "effects mark requires exactly one of --succeeded or --failed")
	}
	if strings.TrimSpace(in.Reason) == "" {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "reason must not be blank")
	}
	token, err := resolveApprovalToken(in.ApprovalToken, call.Terminal)
	if err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		intent, err := o.journal.MarkWithApproval(ctx, in.ID, in.Succeeded, in.Reason, token)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"id":    intent.ID,
			"state": string(intent.State),
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) prune(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireJournal(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		Before string `json:"before"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	cutoff := o.clock.Now().UTC().Add(-effect.DefaultTerminalRetention)
	if in.Before != "" {
		parsed, err := time.Parse(time.RFC3339Nano, in.Before)
		if err != nil {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, "before must be an RFC3339Nano timestamp")
		}
		cutoff = parsed
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		report, err := o.journal.Prune(ctx, cutoff)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"deleted":          report.Deleted,
			"deleted_audits":   report.DeletedAudits,
			"preserved_audits": report.PreservedAudits,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) retry(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireJournal(); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	var in struct {
		ID            string `json:"id"`
		ApprovalToken string `json:"approval_token"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	token, err := resolveApprovalToken(in.ApprovalToken, call.Terminal)
	if err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	intent, err := o.journal.RetryWithApproval(ctx, in.ID, token)
	if err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":       intent.ID,
		"retry_of": intent.RetryOf,
		"state":    string(intent.State),
	})
}

func (o *Operations) reconcile(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireJournal(); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	intent, err := o.journal.Get(ctx, in.ID)
	if err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	if intent.State == effect.StateStarted {
		claimed, err := o.journal.ClaimViaTakeover(ctx, in.ID)
		if err != nil {
			return operation.Result{}, notPerformedFailure(err)
		}
		intent, err = o.journal.Get(ctx, in.ID)
		if err != nil {
			return operation.Result{}, notPerformedFailure(err)
		}
		if !claimed && intent.State == effect.StateStarted {
			return operation.Result{}, notPerformedFailure(fault.New(effect.ErrorCodeInProgress, "effect intent is held under a live lease"))
		}
	}
	if intent.State != effect.StateUnknown {
		return operation.Result{}, notPerformedFailure(fault.New(effect.ErrorCodeTransitionInvalid, "only unknown effect intents can be reconciled"))
	}
	if o.executor == nil || o.reconcilers == nil {
		return operation.Result{}, notPerformedFailure(fault.New(effect.ErrorCodeReconciliationUnsupported, "no reconciler is registered for this effect intent"))
	}
	provider, reconciler, ok := o.reconcilers.Resolve(intent.Provider, intent.Operation)
	if !ok {
		return operation.Result{}, notPerformedFailure(fault.New(effect.ErrorCodeReconciliationUnsupported, "no reconciler is registered for this effect intent"))
	}
	updated, err := o.executor.Reconcile(ctx, intent.ID, provider, reconciler)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":       updated.ID,
		"state":    string(updated.State),
		"resolved": updated.State != effect.StateUnknown,
	})
}
