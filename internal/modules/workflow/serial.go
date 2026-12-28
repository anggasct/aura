package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
)

type journaledAttempt struct {
	Status         string          `json:"status"`
	Attempt        int             `json:"attempt"`
	StartedAt      *time.Time      `json:"started_at,omitempty"`
	EndedAt        *time.Time      `json:"ended_at,omitempty"`
	Output         json.RawMessage `json:"output,omitempty"`
	ArtifactDigest string          `json:"artifact_digest,omitempty"`
	ErrorCode      string          `json:"error_code,omitempty"`
	Detail         string          `json:"detail,omitempty"`
	Tokens         int64           `json:"tokens,omitempty"`
	Tainted        bool            `json:"tainted,omitempty"`
	Private        bool            `json:"private,omitempty"`
	Acted          bool            `json:"acted,omitempty"`
	RedoCount      int             `json:"redo_count,omitempty"`
	Comment        string          `json:"comment,omitempty"`
}

func journaledFromUpdate(update *stepUpdate) journaledAttempt {
	return journaledAttempt{
		Status:         update.Status,
		Attempt:        update.Attempt,
		StartedAt:      update.StartedAt,
		EndedAt:        update.EndedAt,
		Output:         update.Output,
		ArtifactDigest: update.ArtifactDigest,
		ErrorCode:      update.ErrorCode,
		Detail:         update.Detail,
		Tokens:         update.Tokens,
		Tainted:        update.Tainted,
		Private:        update.Private,
		Acted:          update.Acted,
		RedoCount:      update.RedoCount,
		Comment:        update.Comment,
	}
}

func updateFromJournaled(record *journaledAttempt) *stepUpdate {
	return &stepUpdate{
		Status:         record.Status,
		Attempt:        record.Attempt,
		StartedAt:      record.StartedAt,
		EndedAt:        record.EndedAt,
		Output:         []byte(record.Output),
		ArtifactDigest: record.ArtifactDigest,
		ErrorCode:      record.ErrorCode,
		Detail:         record.Detail,
		Tokens:         record.Tokens,
		Tainted:        record.Tainted,
		Private:        record.Private,
		Acted:          record.Acted,
		RedoCount:      record.RedoCount,
		Comment:        record.Comment,
	}
}

func (i *Interpreter) HandleSerial(ctx context.Context, inv durable.Invocation) error {
	if inv == nil {
		return codedError(ErrorCodeStepFailed, "serial run requires an invocation")
	}
	var tick struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(inv.Payload(), &tick); err != nil {
		return codedError(ErrorCodeStepFailed, "decode serial run payload: "+err.Error())
	}
	if tick.RunID == "" {
		return codedError(ErrorCodeStepFailed, "serial run payload has no run id")
	}
	_, err := i.DriveSerial(ctx, inv, tick.RunID)
	return err
}

func (i *Interpreter) DriveSerial(ctx context.Context, inv durable.Invocation, runID string) (string, error) {
	return i.driveSerial(ctx, inv, runID, nil)
}

func (i *Interpreter) driveSerial(ctx context.Context, inv durable.Invocation, runID string, inherited *runBudget) (string, error) {
	settled := false
	defer func() {
		if !settled {
			i.settleRunFailure(ctx, runID)
		}
	}()
	if inv == nil {
		return "", codedError(ErrorCodeStepFailed, "serial drive requires an invocation")
	}
	summary, err := i.store.Run(ctx, runID)
	if err != nil {
		return "", err
	}
	if summary.ParentRunID == "" && shouldSerializeDefinition(&summary.Origin) {
		releaseGate, gerr := i.acquireDefGate(ctx, summary.DefinitionID)
		if gerr != nil {
			if durable.Preempted(ctx) {
				return "", gerr
			}
			settled = true
			_ = i.store.SetRunStatus(context.WithoutCancel(ctx), runID, RunCancelled)
			return RunCancelled, gerr
		}
		defer releaseGate()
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
		outputs:          map[string]json.RawMessage{},
		statuses:         map[string]string{},
		stepAttempts:     map[string]int{},
		stepRedoIter:     map[string]int{},
		stepActed:        map[string]bool{},
		redoComments:     map[string]string{},
		redoPrevOutputs:  map[string]json.RawMessage{},
		labels:           newLabelLedger(),
		awaiting:         map[string]bool{},
		budget:           i.budgetFor(compiled.spec, inherited),
	}
	for _, stepID := range compiled.graph.Order {
		execution.driveStep(ctx, compiled.graph.ByStep[stepID])
		if ctx.Err() != nil || execution.isStopped() {
			break
		}
	}
	if durable.Preempted(ctx) {
		return "", ctx.Err()
	}
	persistCtx := context.WithoutCancel(ctx)
	if err := ctx.Err(); err != nil {
		if setErr := i.store.SetRunStatus(persistCtx, runID, RunCancelled); setErr != nil {
			return "", setErr
		}
		settled = true
		return "", err
	}
	if execution.isStopped() {
		if setErr := i.store.SetRunStatus(persistCtx, runID, RunCancelled); setErr != nil {
			return "", setErr
		}
		settled = true
		return RunCancelled, nil
	}
	if execution.failedStep != "" {
		if err := i.store.SetRunFailure(persistCtx, runID, execution.failedCode); err != nil {
			return "", err
		}
		settled = true
		return RunFailed, nil
	}
	if err := i.store.SetRunStatus(persistCtx, runID, RunSucceeded); err != nil {
		return "", err
	}
	settled = true
	return RunSucceeded, nil
}

func (e *stepExecution) driveStep(ctx context.Context, step *StepSpec) {
	if e.isFailed() || e.isStopped() {
		return
	}
	if !e.gate(ctx, step) {
		return
	}
	e.driveStepAttemptsSerial(ctx, step, e.nextAttemptFor(step.ID))
}

func (e *stepExecution) driveStepAttemptsSerial(ctx context.Context, step *StepSpec, baseAttempt int) bool {
	attempt := baseAttempt
	maxAttempt := baseAttempt + step.Retry.Attempts
	for {
		if !e.budget.admit() {
			e.exhaustBudget(ctx, step, attempt, "max_steps")
			return false
		}
		update, ended := e.executeSerial(ctx, step, attempt)
		if ended || durable.Preempted(ctx) {
			return false
		}
		e.recordAttemptUsed(step.ID, update.Attempt)
		if update.Acted {
			e.markStepActed(step.ID)
		}
		if e.isStopped() {
			_ = e.terminal(ctx, step.ID, update)
			return false
		}
		if !e.budget.spend(update.Tokens) {
			e.exhaustBudget(ctx, step, update.Attempt, "max_tokens")
			return false
		}
		if update.Status == StepSucceeded && update.ErrorCode == "" {
			if err := e.sinkOutput(ctx, update); err != nil {
				if terminalErr := e.terminal(ctx, step.ID, &stepUpdate{Status: StepFailed, Attempt: update.Attempt, ErrorCode: string(ErrorCodeStepFailed), Detail: err.Error(), EndedAt: nowPtr()}); terminalErr != nil {
					err = errors.Join(err, terminalErr)
				}
				e.failRun(ctx, step.ID, err)
				return false
			}
			if err := e.terminal(ctx, step.ID, update); err != nil {
				e.failRun(ctx, step.ID, err)
				return false
			}
			e.recordSuccess(step.ID, update)
			return true
		}
		if update.ErrorCode == "" {
			update.ErrorCode = string(ErrorCodeStepFailed)
		}
		if attempt >= maxAttempt || finalFailure(update.ErrorCode) {
			if err := e.terminal(ctx, step.ID, update); err != nil {
				e.failRun(ctx, step.ID, err)
				return false
			}
			e.failRun(ctx, step.ID, finalStepError(step.ID, attempt, update.ErrorCode))
			return false
		}
		if err := e.terminal(ctx, step.ID, &stepUpdate{Status: StepFailed, Attempt: attempt, ErrorCode: update.ErrorCode, Acted: update.Acted}); err != nil {
			e.failRun(ctx, step.ID, err)
			return false
		}
		if err := e.invocation.Sleep(step.Retry.Backoff); err != nil {
			return false
		}
		attempt++
	}
}

func (e *stepExecution) executeSerial(ctx context.Context, step *StepSpec, attempt int) (*stepUpdate, bool) {
	switch step.Executor.Kind {
	case KindAgent, KindTool:
		return e.executeActionSerial(ctx, step, attempt)
	case KindWait:
		return e.runWaitStepSerial(ctx, step, attempt), false
	case KindApproval:
		return e.runApprovalStepSerial(ctx, step, attempt), false
	case KindWorkflow:
		return e.runWorkflowStepSerial(ctx, step, attempt)
	default:
		return &stepUpdate{Status: StepFailed, ErrorCode: string(ErrorCodeExecutorInvalid), Detail: fmt.Sprintf("kind %q is not executable", step.Executor.Kind), EndedAt: nowPtr()}, false
	}
}

func (e *stepExecution) executeActionSerial(ctx context.Context, step *StepSpec, attempt int) (*stepUpdate, bool) {
	if err := e.terminal(ctx, step.ID, &stepUpdate{Status: StepRunning, Attempt: attempt}); err != nil {
		e.failRun(ctx, step.ID, err)
		return nil, true
	}
	attemptCtx, cancel := context.WithTimeout(ctx, step.Timeout)
	defer cancel()
	key := "run/" + e.runID + "/step/" + step.ID + "/attempt/" + strconv.Itoa(attempt)
	raw, err := e.invocation.RunAction(attemptCtx, key, func(actionCtx context.Context) ([]byte, error) {
		update := e.invokeExecutor(actionCtx, step, attempt)
		if update.Status != StepSucceeded && durable.Preempted(actionCtx) {
			return nil, context.Cause(actionCtx)
		}
		update.Attempt = attempt + 1
		return json.Marshal(journaledFromUpdate(update))
	})
	if err != nil {
		if !durable.Preempted(ctx) {
			e.failRun(ctx, step.ID, err)
		}
		return nil, true
	}
	var record journaledAttempt
	if err := json.Unmarshal(raw, &record); err != nil {
		e.failRun(ctx, step.ID, err)
		return nil, true
	}
	if attemptCtx.Err() != nil {
		return &stepUpdate{
			Status:    StepFailed,
			Attempt:   attempt + 1,
			EndedAt:   nowPtr(),
			ErrorCode: string(ErrorCodeStepTimeout),
		}, false
	}
	return updateFromJournaled(&record), false
}

func (e *stepExecution) bindWaitCorrelation(ctx context.Context, step *StepSpec, attempt int) (*stepUpdate, bool) {
	if step.Executor.ExternalRef == nil || step.Executor.Event == nil {
		return nil, false
	}
	output, ok := e.resolvedOutput(*step.Executor.ExternalRef)
	if !ok {
		return &stepUpdate{Status: StepFailed, Attempt: attempt + 1, ErrorCode: string(ErrorCodeExecutorInvalid), Detail: fmt.Sprintf("wait step %s binds no output from step %q", step.ID, *step.Executor.ExternalRef), EndedAt: nowPtr()}, true
	}
	var decoded struct {
		ExternalID string `json:"external_id"`
	}
	if err := json.Unmarshal(output, &decoded); err != nil || decoded.ExternalID == "" {
		return &stepUpdate{Status: StepFailed, Attempt: attempt + 1, ErrorCode: string(ErrorCodeExecutorInvalid), Detail: fmt.Sprintf("wait step %s needs an external_id in step %q output", step.ID, *step.Executor.ExternalRef), EndedAt: nowPtr()}, true
	}
	source := "github"
	if step.Executor.Source != nil {
		source = *step.Executor.Source
	}
	err := e.interpreter.store.BindCorrelation(ctx, &Correlation{
		Source:     source,
		EventType:  *step.Executor.Event,
		ExternalID: decoded.ExternalID,
		RunID:      e.runID,
		SignalName: "wait." + step.ID,
		DedupeKey:  "",
	})
	if err != nil {
		if fault.HasCode(err, ErrorCodeCorrelationConflict) {
			return nil, false
		}
		return &stepUpdate{Status: StepFailed, Attempt: attempt + 1, ErrorCode: string(ErrorCodeStepFailed), Detail: err.Error(), EndedAt: nowPtr()}, true
	}
	return nil, false
}

func (e *stepExecution) runWaitStepSerial(ctx context.Context, step *StepSpec, attempt int) *stepUpdate {
	if update, failed := e.bindWaitCorrelation(ctx, step, attempt); failed {
		return update
	}
	e.suspendRun(ctx, step.ID)
	payload, timedOut, ok := e.invocation.Wait(ctx, "wait."+step.ID, step.Timeout)
	e.resumeRun(ctx, step.ID)
	switch {
	case !ok:
		return &stepUpdate{Status: StepFailed, Attempt: attempt + 1, ErrorCode: string(waitCancelErrorCode(ctx)), EndedAt: nowPtr(), Detail: errWaitCancelled.Error()}
	case timedOut:
		return &stepUpdate{
			Status:    StepFailed,
			Attempt:   attempt + 1,
			EndedAt:   nowPtr(),
			ErrorCode: string(ErrorCodeStepTimeout),
		}
	default:
		tainted, private := e.labels.outputOf(step, e.origin.Tainted, reportedLabels{tainted: true})
		return &stepUpdate{Status: StepSucceeded, Attempt: attempt + 1, EndedAt: nowPtr(), Output: payload, Tainted: tainted, Private: private}
	}
}

func (e *stepExecution) runApprovalStepSerial(ctx context.Context, step *StepSpec, attempt int) *stepUpdate {
	redoCount := 0
	for {
		if requester := e.interpreter.options.Approvals; requester != nil {
			if _, err := e.invocation.RunAction(ctx, "run/"+e.runID+"/step/"+step.ID+"/approval-request/attempt/"+strconv.Itoa(attempt+redoCount), func(actionCtx context.Context) ([]byte, error) {
				if err := requester.Request(actionCtx, e.runID, step.ID); err != nil {
					return nil, err
				}
				return []byte(`{}`), nil
			}); err != nil {
				return &stepUpdate{Status: StepFailed, Attempt: attempt + 1, ErrorCode: string(ErrorCodeStepFailed), Detail: err.Error(), EndedAt: nowPtr(), RedoCount: redoCount}
			}
		}
		e.suspendRun(ctx, step.ID)
		payload, timedOut, ok := e.invocation.Wait(ctx, "approval."+step.ID, step.Timeout)
		e.resumeRun(ctx, step.ID)
		if !ok {
			return &stepUpdate{Status: StepFailed, Attempt: attempt + 1, ErrorCode: string(waitCancelErrorCode(ctx)), EndedAt: nowPtr(), Detail: errWaitCancelled.Error(), RedoCount: redoCount}
		}
		if timedOut {
			return &stepUpdate{
				Status:    StepFailed,
				Attempt:   attempt + 1,
				EndedAt:   nowPtr(),
				ErrorCode: string(ErrorCodeStepTimeout),
				RedoCount: redoCount,
			}
		}
		parsed, err := parseApprovalSignal(payload)
		if err != nil {
			return &stepUpdate{Status: StepFailed, Attempt: attempt + 1, ErrorCode: string(ErrorCodeStepFailed), Detail: "approval signal payload must carry a decision", EndedAt: nowPtr(), RedoCount: redoCount}
		}
		if parsed.stop {
			e.markStopped()
			return &stepUpdate{Status: StepSkipped, Attempt: attempt + 1, EndedAt: nowPtr(), Output: payload, RedoCount: redoCount, Comment: parsed.comment}
		}
		if parsed.redo {
			subgraph := RedoSubgraph(e.graph, step)
			if e.subgraphHasActed(subgraph) {
				return &stepUpdate{Status: StepFailed, Attempt: attempt + 1, ErrorCode: string(ErrorCodeStepAlreadyActed), Detail: "cannot redo because a step in the redo subgraph already acted", EndedAt: nowPtr(), RedoCount: redoCount, Comment: parsed.comment}
			}
			if redoCount >= MaxRedoCount {
				return &stepUpdate{Status: StepFailed, Attempt: attempt + 1, ErrorCode: string(ErrorCodeRedoLimit), Detail: "redo limit reached", EndedAt: nowPtr(), RedoCount: redoCount, Comment: parsed.comment}
			}
			redoCount++
			_ = e.terminal(ctx, step.ID, &stepUpdate{Status: StepRunning, Attempt: attempt, RedoCount: redoCount, Comment: parsed.comment})
			if !e.redoSubgraphSerial(ctx, subgraph, parsed.comment) {
				return &stepUpdate{Status: StepFailed, Attempt: attempt + 1, ErrorCode: string(ErrorCodeStepFailed), Detail: "redo subgraph failed", EndedAt: nowPtr(), RedoCount: redoCount, Comment: parsed.comment}
			}
			continue
		}
		if !parsed.approved {
			return &stepUpdate{Status: StepFailed, Attempt: attempt + 1, ErrorCode: string(ErrorCodeApprovalRejected), Detail: "approval was rejected", EndedAt: nowPtr(), RedoCount: redoCount, Comment: parsed.comment}
		}
		tainted, private := e.labels.outputOf(step, e.origin.Tainted, reportedLabels{tainted: parsed.tainted})
		return &stepUpdate{Status: StepSucceeded, Attempt: attempt + 1, EndedAt: nowPtr(), Output: payload, Tainted: tainted, Private: private, RedoCount: redoCount, Comment: parsed.comment}
	}
}

func (e *stepExecution) redoSubgraphSerial(ctx context.Context, subgraph []string, comment string) bool {
	for _, sid := range subgraph {
		e.setRedoContext(sid, comment)
		subStep := e.graph.ByStep[sid]
		if subStep == nil {
			continue
		}
		if !e.driveStepAttemptsSerial(ctx, subStep, e.nextAttemptFor(sid)) {
			return false
		}
	}
	return true
}
