package workflow

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/durable"
)

type childRunRequest struct {
	WorkflowID  string
	Input       *RunInput
	ParentRunID string
	Origin      *RunOrigin
	DurableKey  string
}

func childActionKey(parentRunID, stepID string, attempt int) string {
	return "run/" + parentRunID + "/step/" + stepID + "/attempt/" + strconv.Itoa(attempt) + "/child"
}

func childDurableKey(actionKey string) string {
	return ChildKeyPrefix + actionKey
}

func (i *Interpreter) createChildRun(ctx context.Context, req *childRunRequest) (*RunSummary, error) {
	if req == nil || req.ParentRunID == "" || req.DurableKey == "" {
		return nil, codedError(ErrorCodeInvalidArgument, "child run request requires a parent run id and durable key")
	}
	compiled, ok := i.specs.get(req.WorkflowID)
	if !ok {
		return nil, codedError(ErrorCodeDefinitionNotFound, "definition "+req.WorkflowID+" is not loaded")
	}
	approval, err := i.requireSpecApproval(ctx, compiled.spec)
	if err != nil {
		return nil, err
	}
	claim, err := proposalClaimFor(approval, "")
	if err != nil {
		return nil, err
	}
	runOrigin, err := originUnderApproval(req.Origin, approval)
	if err != nil {
		return nil, err
	}
	if err := i.admitRun(ctx, compiled.spec, runOrigin); err != nil {
		return nil, err
	}
	if err := i.checkScheduledChild(ctx, req.ParentRunID, compiled.spec); err != nil {
		return nil, err
	}
	return i.store.getOrCreateRun(ctx, &runCreate{
		Spec:            compiled.spec,
		Input:           req.Input,
		Origin:          runOrigin,
		DurableKey:      req.DurableKey,
		ParentRunID:     req.ParentRunID,
		ClaimProposalID: claim,
	})
}

func (i *Interpreter) driveInline(ctx context.Context, inv durable.Invocation, runID string, inherited *runBudget) (string, error) {
	settled := false
	defer func() {
		if !settled {
			i.settleRunFailure(ctx, runID)
		}
	}()
	summary, err := i.store.Run(ctx, runID)
	if err != nil {
		return "", err
	}
	compiled, ok := i.compiledFor(ctx, summary.DefinitionID, summary.DefinitionVersion)
	if !ok {
		return "", codedError(ErrorCodeDefinitionNotFound, "definition "+summary.DefinitionID+" is not loaded")
	}
	digest, err := Digest(compiled.spec)
	if err != nil {
		return "", err
	}
	input, err := i.store.RunInputFor(ctx, runID)
	if err != nil {
		return "", err
	}
	if err := i.store.SetRunStatus(ctx, runID, RunRunning); err != nil {
		return "", err
	}
	execution := &stepExecution{
		interpreter:      i,
		invocation:       inv,
		spec:             compiled.spec,
		graph:            compiled.graph,
		runID:            runID,
		origin:           summary.Origin,
		definitionDigest: digest,
		input:            input,
		awaiting:         map[string]bool{},
		budget:           i.budgetFor(compiled.spec, inherited),
	}
	if err := execution.run(ctx); err != nil {
		return RunCancelled, err
	}
	settled = true
	return i.store.runStatus(context.WithoutCancel(ctx), runID)
}

func childUpdate(childID, status, childErrorCode string, err error) *stepUpdate {
	output := json.RawMessage(`{"run_id":` + strconv.Quote(childID) + `,"status":` + strconv.Quote(status) + `}`)
	if err == nil && status == RunSucceeded {
		return &stepUpdate{Status: StepSucceeded, Output: output, EndedAt: nowPtr()}
	}
	detail := "child run " + childID + " ended " + status
	if err != nil {
		detail += ": " + err.Error()
	}
	errCode := string(ErrorCodeChildFailed)
	if ErrorCode(childErrorCode) == ErrorCodePoolBudgetExhausted || ErrorCode(childErrorCode) == ErrorCodeScopeBudgetExhausted {
		errCode = childErrorCode
	}
	return &stepUpdate{Status: StepFailed, Output: output, ErrorCode: errCode, Detail: detail, EndedAt: nowPtr()}
}

func (e *stepExecution) childErrorCode(ctx context.Context, childID, status string) string {
	if status != RunFailed {
		return ""
	}
	child, err := e.interpreter.store.Run(context.WithoutCancel(ctx), childID)
	if err != nil {
		return ""
	}
	return child.ErrorCode
}

func (e *stepExecution) runWorkflowStep(ctx context.Context, step *StepSpec, attempt int) *stepUpdate {
	origin := e.originFor(step.ID)
	key := childActionKey(e.runID, step.ID, attempt)
	child, err := e.interpreter.createChildRun(ctx, &childRunRequest{
		WorkflowID:  *step.Executor.WorkflowID,
		Input:       e.input,
		ParentRunID: e.runID,
		Origin:      &origin,
		DurableKey:  childDurableKey(key),
	})
	if err != nil {
		return &stepUpdate{Status: StepFailed, ErrorCode: string(ErrorCodeChildFailed), Detail: err.Error(), EndedAt: nowPtr()}
	}
	status, err := e.interpreter.driveInline(ctx, e.invocation, child.ID, e.budget)
	update := childUpdate(child.ID, status, e.childErrorCode(ctx, child.ID, status), err)
	if acted, aerr := e.interpreter.store.RunHasActedStep(context.WithoutCancel(ctx), child.ID); aerr != nil || acted {
		update.Acted = true
	}
	return update
}

func (e *stepExecution) runWorkflowStepSerial(ctx context.Context, step *StepSpec, attempt int) (*stepUpdate, bool) {
	if err := e.terminal(ctx, step.ID, &stepUpdate{Status: StepRunning, Attempt: attempt}); err != nil {
		e.failRun(ctx, step.ID, err)
		return nil, true
	}
	key := childActionKey(e.runID, step.ID, attempt)
	raw, err := e.invocation.RunAction(ctx, key, func(actionCtx context.Context) ([]byte, error) {
		origin := e.originFor(step.ID)
		child, err := e.interpreter.createChildRun(actionCtx, &childRunRequest{
			WorkflowID:  *step.Executor.WorkflowID,
			Input:       e.input,
			ParentRunID: e.runID,
			Origin:      &origin,
			DurableKey:  childDurableKey(key),
		})
		if err != nil {
			return nil, err
		}
		return []byte(child.ID), nil
	})
	if err != nil {
		if !durable.Preempted(ctx) {
			e.failRun(ctx, step.ID, err)
		}
		return nil, true
	}
	status, driveErr := e.interpreter.driveSerial(ctx, e.invocation, string(raw), e.budget)
	if ctx.Err() != nil {
		return nil, true
	}
	update := childUpdate(string(raw), status, e.childErrorCode(ctx, string(raw), status), driveErr)
	if acted, aerr := e.interpreter.store.RunHasActedStep(context.WithoutCancel(ctx), string(raw)); aerr != nil || acted {
		update.Acted = true
	}
	update.Attempt = attempt + 1
	return update, false
}

const maxRunAncestry = 64

func (i *Interpreter) childLookup() ChildLookup {
	return func(id string) (*Spec, error) {
		compiled, ok := i.specs.get(id)
		if !ok {
			return nil, codedError(ErrorCodeDefinitionNotFound, "definition "+id+" is not loaded")
		}
		return compiled.spec, nil
	}
}

func (i *Interpreter) scheduledRoot(ctx context.Context, runID string) (bool, error) {
	for range maxRunAncestry {
		run, err := i.store.Run(ctx, runID)
		if err != nil {
			return false, err
		}
		if run.ParentRunID == "" {
			return strings.HasPrefix(run.DurableKey, ScheduledKeyPrefix), nil
		}
		runID = run.ParentRunID
	}
	return false, codedError(ErrorCodeCompositionInvalid, "the run has too many ancestors")
}

func (i *Interpreter) checkScheduledChild(ctx context.Context, parentRunID string, child *Spec) error {
	scheduled, err := i.scheduledRoot(ctx, parentRunID)
	if err != nil {
		return err
	}
	if !scheduled {
		return nil
	}
	parent, err := i.store.Run(ctx, parentRunID)
	if err != nil {
		return err
	}
	parentSpec, ok := i.compiledFor(ctx, parent.DefinitionID, parent.DefinitionVersion)
	if !ok {
		return codedError(ErrorCodeDefinitionNotFound, "definition "+parent.DefinitionID+" is not loaded")
	}
	deps := i.ValidationDeps()
	if err := CheckUnattendedSinks(parentSpec.spec, deps, i.childLookup()); err != nil {
		return err
	}
	return CheckUnattendedSinks(child, deps, i.childLookup())
}
