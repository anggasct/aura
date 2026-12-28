package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type OperationDeps struct {
	Store          *Store
	Interpreter    *Interpreter
	Controller     *Controller
	DefinitionsDir string
	ValidationDeps func() (*ValidationDeps, error)
	Secrets        []string
	Now            func() time.Time
}

type Operations struct {
	store          *Store
	interpreter    *Interpreter
	controller     *Controller
	definitionsDir string
	validationDeps func() (*ValidationDeps, error)
	secrets        []string
	now            func() time.Time
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "workflow operation dependencies must not be nil")
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Operations{
		store:          deps.Store,
		interpreter:    deps.Interpreter,
		controller:     deps.Controller,
		definitionsDir: deps.DefinitionsDir,
		validationDeps: deps.ValidationDeps,
		secrets:        slices.Clone(deps.Secrets),
		now:            now,
	}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{now: time.Now}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationApprove, Handle: o.approve},
		{ID: operationCancel, Handle: o.cancel},
		{ID: operationDefinitions, Handle: o.definitions},
		{ID: operationInspect, Handle: o.inspect},
		{ID: operationProposalApprove, Handle: o.proposalApprove},
		{ID: operationProposalReject, Handle: o.proposalReject},
		{ID: operationProposalShow, Handle: o.proposalShow},
		{ID: operationProposals, Handle: o.proposals},
		{ID: operationPropose, Handle: o.propose},
		{ID: operationRuns, Handle: o.runs},
		{ID: operationSaveProposal, Handle: o.saveProposal, Preview: o.previewSaveProposal},
		{ID: operationSaveRoutine, Handle: o.saveRoutine},
		{ID: operationSignal, Handle: o.signal},
		{ID: operationStart, Handle: o.start},
		{ID: operationValidate, Handle: o.validate},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func (o *Operations) requireStore() error {
	if o == nil || o.store == nil {
		return codedError(ErrorCodeInvalidArgument, "workflow store is not available")
	}
	return nil
}

func (o *Operations) requireInterpreter() error {
	if o == nil || o.interpreter == nil {
		return codedError(ErrorCodeInvalidArgument, "workflow interpreter is not available")
	}
	return nil
}

func callerFor(call *operation.Call) *Caller {
	if call.Caller.Surface == operation.SurfaceCLI {
		return &Caller{
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
		}
	}
	class := call.Caller.Class
	if class == "" {
		class = principal.ClassOwner
	}
	return &Caller{
		SessionID:      call.Caller.SessionID,
		PrincipalID:    call.Caller.PrincipalID,
		PrincipalClass: class,
		AgentID:        call.Caller.AgentID,
		Tainted:        call.Caller.Tainted,
	}
}

func (o *Operations) permitsCaller(ctx context.Context, caller *Caller, id string) bool {
	if o.controller != nil {
		return o.controller.permits(ctx, caller, id)
	}
	return caller.PrincipalClass == principal.ClassOwner
}

func (o *Operations) visibleRunFor(ctx context.Context, caller *Caller, runID string) (*RunSummary, error) {
	if o.controller != nil {
		return o.controller.visibleRun(ctx, caller, runID)
	}
	run, err := o.store.Run(ctx, runID)
	if fault.HasCode(err, ErrorCodeRunNotFound) {
		return nil, codedError(ErrorCodeRunNotFound, "no such workflow run")
	}
	if err != nil {
		return nil, err
	}
	if caller.PrincipalClass != principal.ClassOwner && (run.Origin.PrincipalID == "" || run.Origin.PrincipalID != caller.PrincipalID) {
		return nil, codedError(ErrorCodeRunNotFound, "no such workflow run")
	}
	return run, nil
}

func workflowSet(specs []*Spec) func(id string) (*Spec, bool) {
	byID := make(map[string]*Spec, len(specs))
	for _, spec := range specs {
		byID[spec.ID] = spec
	}
	return func(id string) (*Spec, bool) {
		spec, ok := byID[id]
		return spec, ok
	}
}

func decodeStrictJSON(raw json.RawMessage, into any, name string) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("parameter %s is invalid JSON: %v", name, err))
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("parameter %s must contain one JSON value", name))
	}
	return nil
}

func (o *Operations) validate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.validationDeps == nil {
		return operation.Result{}, moduleFailure(codedError(ErrorCodeInvalidArgument, "workflow validation dependencies are not available"))
	}
	file, err := call.File(ctx, "file")
	if err != nil {
		return operation.Result{}, err
	}
	content, err := io.ReadAll(io.LimitReader(file, maxDefinitionBytes+1))
	if err != nil {
		return operation.Result{}, moduleFailure(codedError(ErrorCodeSpecInvalid, "workflow definition file could not be read"))
	}
	if len(content) > maxDefinitionBytes {
		return operation.Result{}, moduleFailure(codedError(ErrorCodeSpecInvalid, "workflow definition exceeds maximum size"))
	}
	spec, err := parseSpec(content)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	vdeps, err := o.validationDeps()
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	siblings, err := LoadDefinitionsDir(o.definitionsDir)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if _, err := Compile(spec, vdeps); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if err := ValidateComposition(spec, workflowSet(append(siblings, spec))); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":    spec.ID,
		"valid": true,
	})
}

func (o *Operations) definitions(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireInterpreter(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	caller := callerFor(call)
	specs := o.interpreter.Definitions()
	rows := make([]map[string]any, 0, len(specs))
	for _, spec := range specs {
		if !o.permitsCaller(ctx, caller, spec.ID) {
			continue
		}
		stepIDs := make([]string, 0, len(spec.Steps))
		for i := range spec.Steps {
			stepIDs = append(stepIDs, spec.Steps[i].ID)
		}
		row := map[string]any{
			"id":      spec.ID,
			"version": spec.Version,
			"goal":    spec.Goal,
		}
		if call.Caller.Surface != operation.SurfaceAgent {
			row["steps"] = strings.Join(stepIDs, ",")
		}
		rows = append(rows, row)
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) start(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireInterpreter(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID          string          `json:"id"`
		Objective   string          `json:"objective"`
		Resources   json.RawMessage `json:"resources"`
		Artifacts   json.RawMessage `json:"artifacts"`
		Permissions []string        `json:"permissions"`
		Metadata    json.RawMessage `json:"metadata"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if call.Caller.Surface == operation.SurfaceCLI {
		var resources []ResourceRef
		if err := decodeStrictJSON(in.Resources, &resources, "resources"); err != nil {
			return operation.Result{}, err
		}
		var artifacts []ArtifactRef
		if err := decodeStrictJSON(in.Artifacts, &artifacts, "artifacts"); err != nil {
			return operation.Result{}, err
		}
		var metadata map[string]string
		if err := decodeStrictJSON(in.Metadata, &metadata, "metadata"); err != nil {
			return operation.Result{}, err
		}
		runInput := &RunInput{
			Objective:   strings.TrimSpace(in.Objective),
			Resources:   resources,
			Artifacts:   artifacts,
			Permissions: in.Permissions,
			Metadata:    metadata,
		}
		committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
			summary, err := o.interpreter.StartConfigured(ctx, &ConfiguredStart{
				DefinitionID: in.ID,
				Input:        runInput,
				PrincipalID:  principal.OwnerID,
				Class:        principal.ClassOwner,
			})
			if err != nil {
				return operation.Result{}, err
			}
			return operation.JSONResult(RunState{
				RunID:      summary.ID,
				WorkflowID: summary.DefinitionID,
				Status:     summary.Status,
			})
		})
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return committed, nil
	}
	if o.controller == nil {
		return operation.Result{}, moduleFailure(codedError(ErrorCodeInvalidArgument, "workflow controller is not available"))
	}
	caller := callerFor(call)
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		state, err := o.controller.Start(ctx, caller, in.ID, in.Objective)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(state)
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) runs(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		Status string `json:"status"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	list, err := o.store.Runs(ctx, in.Status)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(list))
	for _, run := range list {
		row := map[string]any{
			"id":         run.ID,
			"status":     run.Status,
			"definition": fmt.Sprintf("%s@v%d", run.DefinitionID, run.DefinitionVersion),
			"goal":       run.Goal,
		}
		if run.Status == RunSuspended {
			if steps, sErr := o.store.Steps(ctx, run.ID); sErr == nil {
				kinds := o.stepKindsForRun(ctx, run)
				awaitingID, awaitingKind := awaitingStepForRun(run.Status, steps, kinds)
				if awaitingID != "" {
					row["awaiting_step_id"] = awaitingID
				}
				if awaitingKind != "" {
					row["awaiting_step_kind"] = string(awaitingKind)
					row["waiting_approval"] = awaitingKind == KindApproval
				}
			}
		}
		rows = append(rows, row)
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) stepKindsForRun(ctx context.Context, run *RunSummary) map[string]Kind {
	if o == nil || o.store == nil || run == nil {
		return nil
	}
	spec, err := o.store.Definition(ctx, run.DefinitionID, run.DefinitionVersion)
	if err != nil || spec == nil {
		return nil
	}
	kinds := make(map[string]Kind, len(spec.Steps))
	for i := range spec.Steps {
		kinds[spec.Steps[i].ID] = spec.Steps[i].Executor.Kind
	}
	return kinds
}

func awaitingStepForRun(runStatus string, steps []*StepRun, kinds map[string]Kind) (string, Kind) {
	if runStatus != RunSuspended {
		return "", ""
	}
	for _, step := range steps {
		if step.Status == StepRunning && kinds[step.StepID] == KindApproval {
			return step.StepID, KindApproval
		}
	}
	for _, step := range steps {
		if step.Status == StepRunning && kinds[step.StepID] == KindWait {
			return step.StepID, KindWait
		}
	}
	for _, step := range steps {
		if step.Status == StepRunning {
			return step.StepID, kinds[step.StepID]
		}
	}
	return "", ""
}

type inspectedStep struct {
	ID             string          `json:"id"`
	Kind           string          `json:"kind,omitempty"`
	Status         string          `json:"status"`
	Attempt        int             `json:"attempt"`
	ErrorCode      string          `json:"error_code,omitempty"`
	ArtifactDigest string          `json:"artifact_digest,omitempty"`
	Output         json.RawMessage `json:"output,omitempty"`
}

type inspectedCorrelation struct {
	Source     string `json:"source"`
	EventType  string `json:"event_type"`
	ExternalID string `json:"external_id"`
	SignalName string `json:"signal_name"`
	State      string `json:"state"`
}

func (o *Operations) inspect(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		RunID string `json:"run_id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	caller := callerFor(call)
	run, err := o.visibleRunFor(ctx, caller, in.RunID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	steps, err := o.store.Steps(ctx, run.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if call.Caller.Surface == operation.SurfaceAgent {
		agentSteps := make([]StepState, 0, len(steps))
		for _, step := range steps {
			agentSteps = append(agentSteps, StepState{ID: step.StepID, Status: step.Status})
		}
		return operation.JSONResult(RunState{
			RunID:      run.ID,
			WorkflowID: run.DefinitionID,
			Status:     run.Status,
			Steps:      agentSteps,
		})
	}
	kinds := o.stepKindsForRun(ctx, run)
	detailedSteps := make([]inspectedStep, 0, len(steps))
	for _, step := range steps {
		entry := inspectedStep{
			ID:             step.StepID,
			Kind:           string(kinds[step.StepID]),
			Status:         step.Status,
			Attempt:        step.Attempt,
			ErrorCode:      step.ErrorCode,
			ArtifactDigest: step.OutputArtifactDigest,
		}
		if entry.ArtifactDigest == "" && len(step.Output) > 0 {
			trimmed := bytes.TrimSpace(step.Output)
			if json.Valid(trimmed) {
				entry.Output = trimmed
			}
		}
		detailedSteps = append(detailedSteps, entry)
	}
	correlations, err := o.store.ListCorrelationsByRun(ctx, run.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	detailedCorrelations := make([]inspectedCorrelation, 0, len(correlations))
	for _, correlation := range correlations {
		state := "awaiting"
		if correlation.DedupeKey != "" {
			state = "matched"
		}
		detailedCorrelations = append(detailedCorrelations, inspectedCorrelation{
			Source:     correlation.Source,
			EventType:  correlation.EventType,
			ExternalID: correlation.ExternalID,
			SignalName: correlation.SignalName,
			State:      state,
		})
	}
	record := map[string]any{
		"run_id":             run.ID,
		"workflow_id":        run.DefinitionID,
		"definition_version": run.DefinitionVersion,
		"status":             run.Status,
		"goal":               run.Goal,
		"steps":              detailedSteps,
	}
	if awaitingID, awaitingKind := awaitingStepForRun(run.Status, steps, kinds); awaitingID != "" {
		record["awaiting_step_id"] = awaitingID
		if awaitingKind != "" {
			record["awaiting_step_kind"] = string(awaitingKind)
		}
	}
	if len(detailedCorrelations) > 0 {
		record["correlations"] = detailedCorrelations
	}
	return operation.JSONResult(record)
}

func (o *Operations) cancel(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if err := o.requireInterpreter(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		RunID string `json:"run_id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	caller := callerFor(call)
	if caller.Tainted {
		return operation.Result{}, moduleFailure(codedError(ErrorCodeNotPermitted, "this workflow is not available on an untrusted turn"))
	}
	_, replayed, err := call.CheckReceipt(ctx)
	if err != nil {
		return operation.Result{}, err
	}
	if !replayed {
		run, err := o.visibleRunFor(ctx, caller, in.RunID)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		if !isTerminalRunStatus(run.Status) {
			if err := o.interpreter.Cancel(ctx, run.ID); err != nil && !errors.Is(err, durable.ErrUnknownRun) {
				return operation.Result{}, moduleFailure(err)
			}
		}
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		current, err := o.visibleRunFor(ctx, caller, in.RunID)
		if err != nil {
			return operation.Result{}, err
		}
		status := current.Status
		if !isTerminalRunStatus(status) {
			if err := o.store.SetRunStatus(ctx, current.ID, RunCancelled); err != nil {
				return operation.Result{}, err
			}
			updated, err := o.store.Run(ctx, current.ID)
			if err != nil {
				return operation.Result{}, err
			}
			status = updated.Status
		}
		return operation.JSONResult(RunState{
			RunID:      current.ID,
			WorkflowID: current.DefinitionID,
			Status:     status,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) approve(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireInterpreter(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		RunID    string `json:"run_id"`
		Step     string `json:"step"`
		Decision string `json:"decision"`
		Comment  string `json:"comment"`
		Reject   bool   `json:"reject"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	decision := strings.ToLower(strings.TrimSpace(in.Decision))
	switch decision {
	case "":
		if in.Reject {
			decision = "stop"
		} else {
			decision = "continue"
		}
	case "continue", "redo", "stop":
	default:
		return operation.Result{}, moduleFailure(codedError(ErrorCodeInvalidArgument, "decision must be continue, redo, or stop"))
	}
	comment := strings.TrimSpace(in.Comment)
	if len([]rune(comment)) > maxApprovalCommentSize {
		return operation.Result{}, moduleFailure(codedError(ErrorCodeInvalidArgument, "comment exceeds 2000 characters"))
	}
	if decision == "redo" && o.store != nil {
		run, err := o.store.Run(ctx, in.RunID)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		compiled, ok := o.interpreter.compiledFor(ctx, run.DefinitionID, run.DefinitionVersion)
		if !ok {
			return operation.Result{}, moduleFailure(codedError(ErrorCodeDefinitionNotFound, "definition "+run.DefinitionID+" is not loaded"))
		}
		stepSpec := compiled.graph.ByStep[in.Step]
		if stepSpec == nil || stepSpec.Executor.Kind != KindApproval {
			return operation.Result{}, moduleFailure(codedError(ErrorCodeInvalidArgument, "step "+in.Step+" is not an approval step"))
		}
		steps, err := o.store.Steps(ctx, run.ID)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		byID := make(map[string]*StepRun, len(steps))
		for _, st := range steps {
			byID[st.StepID] = st
		}
		if approvalStep := byID[in.Step]; approvalStep != nil && approvalStep.RedoCount >= MaxRedoCount {
			return operation.Result{}, moduleFailure(codedError(ErrorCodeRedoLimit, "this step has already been redone the maximum number of times"))
		}
		for _, sid := range RedoSubgraph(compiled.graph, stepSpec) {
			if sr := byID[sid]; sr != nil && sr.Acted {
				return operation.Result{}, moduleFailure(codedError(ErrorCodeStepAlreadyActed, "cannot redo because step "+sid+" already acted"))
			}
		}
	}
	sigObj := map[string]string{"decision": decision}
	if comment != "" {
		sigObj["comment"] = comment
	}
	payload, err := json.Marshal(sigObj)
	if err != nil {
		return operation.Result{}, moduleFailure(fmt.Errorf("encode approval decision: %w", err))
	}
	signal := "approval." + in.Step
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if err := o.interpreter.Signal(ctx, in.RunID, signal, payload); err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"run_id":   in.RunID,
			"signal":   signal,
			"decision": decision,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) signal(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireInterpreter(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		RunID   string          `json:"run_id"`
		Step    string          `json:"step"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	signal := "wait." + in.Step
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if err := o.interpreter.Signal(ctx, in.RunID, signal, in.Payload); err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"run_id": in.RunID,
			"signal": signal,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) propose(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.controller == nil || o.store == nil {
		return operation.Result{}, moduleFailure(codedError(ErrorCodeInvalidArgument, "workflow controller is not available"))
	}
	var in struct {
		Spec json.RawMessage `json:"spec"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	caller := callerFor(call)
	proposal, summary, err := o.controller.prepareProposal(caller, in.Spec)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	didCreate := false
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if err := o.store.CreateProposal(ctx, proposal); err != nil {
			return operation.Result{}, err
		}
		sqlite.AfterCommit(ctx, o.store.db, func() {
			didCreate = true
		})
		return operation.JSONResult(summary)
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if didCreate {
		o.controller.offerProposal(ctx, caller.SessionID, ProposalCard{
			ID:      proposal.ID,
			AgentID: caller.AgentID,
			Plan:    proposal.PlanText,
			Tainted: caller.Tainted,
		})
	}
	return committed, nil
}

func (o *Operations) previewSaveProposal(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if err := o.requireStore(); err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	var in struct {
		ProposalID string `json:"proposal_id"`
		Name       string `json:"name"`
		Digest     string `json:"digest"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	id, err := RoutineID(in.Name)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	proposal, err := o.store.Proposal(ctx, strings.TrimSpace(in.ProposalID), o.now())
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if proposal.Status != ProposalProposed {
		return operation.Preview{}, moduleFailure(codedError(ErrorCodeProposalDecided, "proposal "+proposal.ID+" is not awaiting a decision"))
	}
	if proposal.Tainted {
		return operation.Preview{}, moduleFailure(codedError(ErrorCodeRoutineInvalid, "a routine cannot be saved from a proposal that untrusted input shaped"))
	}
	if strings.TrimSpace(in.Digest) != proposal.Digest {
		return operation.Preview{}, moduleFailure(codedError(ErrorCodeDigestMismatch, "proposal digest does not match"))
	}
	version := 1
	if latest, lerr := o.store.LatestDefinition(ctx, id); lerr == nil {
		version = latest.Version + 1
	}
	lines := []string{
		fmt.Sprintf("Save routine: %s (%s v%d)", strings.TrimSpace(in.Name), id, version),
		fmt.Sprintf("Proposal: %s | Digest: %s", proposal.ID, proposal.Digest[:min(16, len(proposal.Digest))]),
		fmt.Sprintf("Steps: %d", len(proposal.Spec.Steps)),
	}
	previewDigest := sha256Hex([]byte(proposal.ID + "\x00" + id + "\x00" + strconv.Itoa(version) + "\x00" + proposal.Digest))
	return operation.Preview{Lines: lines, Digest: previewDigest}, nil
}

func (o *Operations) saveProposal(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireInterpreter(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ProposalID string `json:"proposal_id"`
		Name       string `json:"name"`
		Digest     string `json:"digest"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		if call.PreviewDigest != "" {
			id, rerr := RoutineID(in.Name)
			if rerr != nil {
				return operation.Result{}, rerr
			}
			proposal, perr := o.store.Proposal(txCtx, strings.TrimSpace(in.ProposalID), time.Now().UTC())
			if perr != nil {
				return operation.Result{}, perr
			}
			version := 1
			if latest, lerr := o.store.LatestDefinition(txCtx, id); lerr == nil {
				version = latest.Version + 1
			} else if !fault.HasCode(lerr, ErrorCodeDefinitionNotFound) {
				return operation.Result{}, lerr
			}
			curDigest := sha256Hex([]byte(proposal.ID + "\x00" + id + "\x00" + strconv.Itoa(version) + "\x00" + proposal.Digest))
			if curDigest != call.PreviewDigest {
				return operation.Result{}, operation.NotPerformed(
					operation.ErrorCodePreviewStale,
					operation.NewError(operation.ErrorCodePreviewStale, "the proposal or routine version changed after the preview"),
				)
			}
		}
		routine, serr := o.interpreter.SaveProposalAsRoutine(txCtx, in.ProposalID, in.Name, in.Digest)
		if serr != nil {
			return operation.Result{}, serr
		}
		digest, _ := Digest(routine)
		return operation.JSONResult(map[string]any{
			"id":      routine.ID,
			"version": routine.Version,
			"name":    routine.Name,
			"digest":  digest,
		})
	})
	if err != nil {
		if fault.HasCode(err, operation.ErrorCodePreviewStale) {
			return operation.Result{}, err
		}
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) saveRoutine(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireInterpreter(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		RunID string `json:"run_id"`
		Name  string `json:"name"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	caller := callerFor(call)
	if caller.PrincipalClass != principal.ClassOwner {
		return operation.Result{}, moduleFailure(codedError(ErrorCodeNotPermitted, "this workflow is not available here"))
	}
	if caller.Tainted {
		return operation.Result{}, moduleFailure(codedError(ErrorCodeNotPermitted, "this workflow is not available on an untrusted turn"))
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		routine, err := o.interpreter.SaveRoutine(ctx, in.RunID, in.Name)
		if fault.HasCode(err, ErrorCodeRunNotFound) {
			return operation.Result{}, codedError(ErrorCodeRunNotFound, "no such workflow run")
		}
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(RoutineSummary{
			ID:      routine.ID,
			Version: routine.Version,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) proposals(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		Status string `json:"status"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	list, err := o.store.Proposals(ctx, in.Status, o.now())
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(list))
	for _, proposal := range list {
		rows = append(rows, map[string]any{
			"id":      proposal.ID,
			"status":  proposal.Status,
			"persona": proposal.AgentID,
			"created": proposal.CreatedAt.UTC().Format(time.RFC3339),
			"goal":    proposal.Spec.Goal,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) proposalShow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	proposal, err := o.store.Proposal(ctx, in.ID, o.now())
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	plan := proposal.PlanText
	if plan == "" {
		plan = planNotStoredLine
	}
	record := map[string]any{
		"proposal_id": proposal.ID,
		"status":      proposal.Status,
		"persona":     proposal.AgentID,
		"session":     proposal.SessionID,
		"digest":      proposal.Digest,
		"tainted":     proposal.Tainted,
		"plan":        plan,
	}
	if proposal.Tainted {
		record["notice"] = approval.UntrustedInputNotice
	}
	if proposal.RunID != "" {
		record["run_id"] = proposal.RunID
	}
	return operation.JSONResult(record)
}

func (o *Operations) proposalApprove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if err := o.requireInterpreter(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		var runID string
		var err error
		if o.controller != nil && o.controller.ShowCall() != nil {
			runID, err = ApproveRenderedProposal(ctx, o.interpreter, o.store, in.ID, o.controller.ShowCall(), o.now())
		} else {
			runID, err = ApproveStoredProposal(ctx, o.interpreter, o.store, in.ID, o.secrets, o.now())
		}
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"approved": in.ID,
			"run_id":   runID,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) proposalReject(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		now := o.now()
		if _, err := o.store.Proposal(ctx, in.ID, now); err != nil {
			return operation.Result{}, err
		}
		if err := o.store.DecideProposal(ctx, in.ID, ProposalRejected, "", now); err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"rejected": in.ID,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}
