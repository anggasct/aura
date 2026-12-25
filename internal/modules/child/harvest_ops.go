package child

import (
	stdcontext "context"
	"errors"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type diffInput struct {
	ID       string `json:"id"`
	StatOnly bool   `json:"stat_only"`
	MaxBytes int    `json:"max_bytes"`
}

type diffOutput struct {
	ID           string   `json:"id"`
	Branch       string   `json:"branch"`
	BaseCommit   string   `json:"base_commit"`
	CommitsAhead int      `json:"commits_ahead"`
	Dirty        bool     `json:"dirty"`
	ChangedFiles []string `json:"changed_files"`
	DiffStat     string   `json:"diff_stat"`
	Patch        string   `json:"patch"`
	Truncated    bool     `json:"truncated"`
	HarvestState string   `json:"harvest_state"`
}

type mergeInput struct {
	ID            string `json:"id"`
	Strategy      string `json:"strategy"`
	CommitMessage string `json:"commit_message"`
	Cleanup       *bool  `json:"cleanup"`
}

type mergeOutput struct {
	ID                 string `json:"id"`
	Branch             string `json:"branch"`
	Strategy           string `json:"strategy"`
	CommitOID          string `json:"commit_oid"`
	SafetyCheckpointID string `json:"safety_checkpoint_id,omitempty"`
	CleanedUp          bool   `json:"cleaned_up"`
	HarvestState       string `json:"harvest_state"`
}

type discardInput struct {
	ID    string `json:"id"`
	Force bool   `json:"force"`
}

type discardOutput struct {
	ID              string `json:"id"`
	Branch          string `json:"branch"`
	RemovedWorktree bool   `json:"removed_worktree"`
	DeletedBranch   bool   `json:"deleted_branch"`
	HarvestState    string `json:"harvest_state"`
}

func isRunTainted(run *Run) bool {
	if run == nil {
		return false
	}
	return run.ParentTainted || run.ResultTrust == "derived_untrusted" || run.ResultTrust == "untrusted_external"
}

func (o *Operations) authorizeRunAccess(ctx stdcontext.Context, call *operation.Call, run *Run) error {
	if call == nil || run == nil || o.sessions == nil {
		return Errorf(ErrorCodeChildForbidden, "child access denied")
	}
	callerPrincipal := strings.TrimSpace(call.Caller.PrincipalID)
	if callerPrincipal == "" {
		return Errorf(ErrorCodeChildForbidden, "caller principal is required")
	}
	sess, err := o.sessions.Get(ctx, run.ParentSessionID)
	if err != nil || strings.TrimSpace(sess.OwnerID) == "" || sess.OwnerID != callerPrincipal {
		return Errorf(ErrorCodeChildForbidden, "caller does not own this child run")
	}
	if call.Caller.Surface == operation.SurfaceAgent {
		if strings.TrimSpace(call.Caller.SessionID) == "" || call.Caller.SessionID != run.ParentSessionID {
			return Errorf(ErrorCodeChildForbidden, "agent caller must match parent session")
		}
		return nil
	}
	if call.Caller.Class != "" && call.Caller.Class != principal.ClassOwner {
		return Errorf(ErrorCodeChildForbidden, "only the owner may access this child run")
	}
	return nil
}

func (o *Operations) loadWorktreeRun(ctx stdcontext.Context, call *operation.Call, rawID string) (Run, error) {
	id := strings.TrimSpace(rawID)
	if id == "" {
		return Run{}, usage("child id must not be blank")
	}
	run, found, err := o.store.GetRun(ctx, id)
	if err != nil {
		return Run{}, moduleFailure(err)
	}
	if !found {
		return Run{}, moduleFailure(Errorf(ErrorCodeChildNotFound, "child is not found"))
	}
	if err := o.authorizeRunAccess(ctx, call, &run); err != nil {
		return Run{}, moduleFailure(err)
	}
	if strings.TrimSpace(run.WorktreeRepo) == "" || strings.TrimSpace(run.WorktreeBranch) == "" || strings.TrimSpace(run.WorktreeBaseCommit) == "" {
		return Run{}, moduleFailure(Errorf(ErrorCodeHarvestNotWorktree, "child run does not have an isolated git worktree"))
	}
	if err := workspace.ValidateHarvestBranch(run.WorktreeBranch); err != nil {
		return Run{}, moduleFailure(Errorf(ErrorCodeChildInvalid, "child worktree branch does not carry required prefix"))
	}
	return run, nil
}

func (o *Operations) redactText(text string) string {
	if text == "" {
		return ""
	}
	var vault *secret.Vault
	if o != nil {
		vault = o.vault
	}
	return secret.RedactSensitive(text, vault)
}

func (o *Operations) diff(ctx stdcontext.Context, call *operation.Call) (operation.Result, error) {
	var in diffInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	run, err := o.loadWorktreeRun(ctx, call, in.ID)
	if err != nil {
		return operation.Result{}, err
	}
	if run.Private && !o.canAgentReadPrivate(call) {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeStaffPrivateResult, "private diff is kept on this computer"))
	}
	maxBytes := in.MaxBytes
	if maxBytes <= 0 {
		maxBytes = workspace.DefaultDiffMaxBytes
	}
	diff, err := workspace.DiffWorktree(ctx, run.WorktreeRepo, run.WorkspaceRoot, run.WorktreeBranch, run.WorktreeBaseCommit, workspace.DiffOptions{
		StatOnly: in.StatOnly,
		MaxBytes: maxBytes,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildInvalid, "%v", err))
	}
	return operation.JSONResult(diffOutput{
		ID:           run.ID,
		Branch:       diff.Branch,
		BaseCommit:   diff.BaseCommit,
		CommitsAhead: diff.CommitsAhead,
		Dirty:        diff.Dirty,
		ChangedFiles: diff.ChangedFiles,
		DiffStat:     o.redactText(diff.DiffStat),
		Patch:        o.redactText(diff.Patch),
		Truncated:    diff.Truncated,
		HarvestState: run.HarvestState,
	})
}

func (o *Operations) enforceAgentMergeGuard(ctx stdcontext.Context, call *operation.Call, run *Run) error {
	if call == nil || call.Caller.Surface != operation.SurfaceAgent {
		return nil
	}
	if run == nil || !run.GroupBound || o.mergeGuard == nil {
		return Errorf(ErrorCodeStaffCheckRequired, "agent merge requires an approved group check")
	}
	if err := o.mergeGuard.CheckAgentMerge(ctx, run.ID, max(run.Generation, 1)); err != nil {
		return Errorf(ErrorCodeStaffCheckRequired, "agent merge requires an approved group check")
	}
	return nil
}

func (o *Operations) previewMerge(ctx stdcontext.Context, call *operation.Call) (operation.Preview, error) {
	var in mergeInput
	if err := o.ready(call, &in); err != nil {
		return operation.Preview{}, err
	}
	run, err := o.loadWorktreeRun(ctx, call, in.ID)
	if err != nil {
		return operation.Preview{}, err
	}
	if err := o.enforceAgentMergeGuard(ctx, call, &run); err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if !isTerminalState(run.State) {
		return operation.Preview{}, moduleFailure(Errorf(ErrorCodeChildConflict, "cannot merge a non-terminal child run"))
	}
	if run.HarvestState != "" {
		return operation.Preview{}, moduleFailure(Errorf(ErrorCodeHarvestAlreadyDone, "child worktree has already been harvested"))
	}
	strategy := strings.TrimSpace(in.Strategy)
	if strategy == "" {
		strategy = workspace.HarvestStrategySquash
	}
	diff, err := workspace.DiffWorktree(ctx, run.WorktreeRepo, run.WorkspaceRoot, run.WorktreeBranch, run.WorktreeBaseCommit, workspace.DiffOptions{StatOnly: true})
	if err != nil {
		return operation.Preview{}, moduleFailure(Errorf(ErrorCodeChildInvalid, "%v", err))
	}
	lines := []string{
		"child_id: " + run.ID,
		"branch: " + run.WorktreeBranch,
		"target_repo: " + run.WorktreeRepo,
		"strategy: " + strategy,
		fmt.Sprintf("commits_ahead: %d", diff.CommitsAhead),
		"changed_files: " + strings.Join(diff.ChangedFiles, ", "),
	}
	if diff.DiffStat != "" {
		lines = append(lines, "diff_stat: "+o.redactText(diff.DiffStat))
	}
	if isRunTainted(&run) {
		lines = append(lines, "WARNING: TAINTED child run (merging will propagate workspace taint)")
	}
	return operation.Preview{
		Lines:  lines,
		Digest: operation.Digest([]byte(strings.Join(lines, "\n"))),
	}, nil
}

func (o *Operations) merge(ctx stdcontext.Context, call *operation.Call) (operation.Result, error) {
	var in mergeInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	if o.harvests == nil {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildUnavailable, "child harvest store is not available"))
	}
	run, err := o.loadWorktreeRun(ctx, call, in.ID)
	if err != nil {
		return operation.Result{}, err
	}
	if err := o.enforceAgentMergeGuard(ctx, call, &run); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !isTerminalState(run.State) {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildConflict, "cannot merge a non-terminal child run"))
	}
	if run.HarvestState != "" {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeHarvestAlreadyDone, "child worktree has already been harvested"))
	}
	strategy := strings.TrimSpace(in.Strategy)
	if strategy == "" {
		strategy = workspace.HarvestStrategySquash
	}
	cleanup := true
	if in.Cleanup != nil {
		cleanup = *in.Cleanup
	}

	var safetyCheckpointID string
	if o.checkpoints != nil && o.checkpoints.Enabled() {
		var eventSeq uint64
		if o.latestEventSequence != nil {
			if latest, seqErr := o.latestEventSequence(ctx, run.ParentSessionID); seqErr == nil {
				eventSeq = latest
			}
		}
		chk, chkErr := o.checkpoints.Capture(ctx, &workspace.CaptureCheckpointRequest{
			SessionID:     run.ParentSessionID,
			EventSequence: eventSeq,
			Kind:          workspace.CheckpointKindPreHarvest,
			WorkspaceRoot: run.WorktreeRepo,
			Label:         "pre-harvest child " + run.ID,
		})
		if chkErr != nil {
			return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildInvalid, "pre-harvest checkpoint failed: %v", chkErr))
		}
		safetyCheckpointID = chk.ID
	}

	harvestRes, err := workspace.HarvestWorktree(ctx, &workspace.HarvestWorktreeOptions{
		RepoRoot:      run.WorktreeRepo,
		WorktreePath:  run.WorkspaceRoot,
		BranchName:    run.WorktreeBranch,
		BaseCommit:    run.WorktreeBaseCommit,
		Strategy:      strategy,
		CommitMessage: in.CommitMessage,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(mapHarvestError(err))
	}

	if isRunTainted(&run) && o.tracker != nil {
		if store := o.tracker.Store(); store != nil {
			_, _ = store.RecordWorkspaceWide(ctx, "child_harvest:"+run.ID, run.ParentSessionID)
		}
	}

	cleanedUp := false
	if cleanup {
		removedWT, deletedBr, rmErr := workspace.RemoveWorktreeDetailed(ctx, run.WorktreeRepo, run.WorkspaceRoot, run.WorktreeBranch, true)
		if rmErr != nil {
			if o.logger != nil {
				o.logger.WarnContext(ctx, "child worktree cleanup after merge failed",
					"component", "child",
					"child_id", run.ID,
					"error", rmErr,
				)
			}
		} else {
			cleanedUp = removedWT || deletedBr
		}
	}

	result, err := call.Commit(ctx, func(txCtx stdcontext.Context) (operation.Result, error) {
		if setErr := o.harvests.SetHarvestState(txCtx, run.ID, HarvestStateMerged, strategy, harvestRes.CommitOID, o.now().UTC()); setErr != nil {
			return operation.Result{}, setErr
		}
		return operation.JSONResult(mergeOutput{
			ID:                 run.ID,
			Branch:             run.WorktreeBranch,
			Strategy:           strategy,
			CommitOID:          harvestRes.CommitOID,
			SafetyCheckpointID: safetyCheckpointID,
			CleanedUp:          cleanedUp,
			HarvestState:       HarvestStateMerged,
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}

func (o *Operations) previewDiscard(ctx stdcontext.Context, call *operation.Call) (operation.Preview, error) {
	var in discardInput
	if err := o.ready(call, &in); err != nil {
		return operation.Preview{}, err
	}
	run, err := o.loadWorktreeRun(ctx, call, in.ID)
	if err != nil {
		return operation.Preview{}, err
	}
	if !isTerminalState(run.State) {
		return operation.Preview{}, moduleFailure(Errorf(ErrorCodeChildConflict, "cannot discard a non-terminal child run"))
	}
	if run.HarvestState != "" {
		return operation.Preview{}, moduleFailure(Errorf(ErrorCodeHarvestAlreadyDone, "child worktree has already been harvested"))
	}
	diff, err := workspace.DiffWorktree(ctx, run.WorktreeRepo, run.WorkspaceRoot, run.WorktreeBranch, run.WorktreeBaseCommit, workspace.DiffOptions{StatOnly: true})
	if err != nil {
		return operation.Preview{}, moduleFailure(Errorf(ErrorCodeChildInvalid, "%v", err))
	}
	lines := []string{
		"child_id: " + run.ID,
		"branch: " + run.WorktreeBranch,
		fmt.Sprintf("dirty: %v", diff.Dirty),
		fmt.Sprintf("commits_ahead: %d", diff.CommitsAhead),
		fmt.Sprintf("force: %v", in.Force),
	}
	return operation.Preview{
		Lines:  lines,
		Digest: operation.Digest([]byte(strings.Join(lines, "\n"))),
	}, nil
}

func (o *Operations) discard(ctx stdcontext.Context, call *operation.Call) (operation.Result, error) {
	var in discardInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	if o.harvests == nil {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildUnavailable, "child harvest store is not available"))
	}
	run, err := o.loadWorktreeRun(ctx, call, in.ID)
	if err != nil {
		return operation.Result{}, err
	}
	if err := o.enforceAgentMergeGuard(ctx, call, &run); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !isTerminalState(run.State) {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildConflict, "cannot discard a non-terminal child run"))
	}
	if run.HarvestState != "" {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeHarvestAlreadyDone, "child worktree has already been harvested"))
	}
	diff, err := workspace.DiffWorktree(ctx, run.WorktreeRepo, run.WorkspaceRoot, run.WorktreeBranch, run.WorktreeBaseCommit, workspace.DiffOptions{StatOnly: true})
	if err != nil {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildInvalid, "%v", err))
	}
	if (diff.Dirty || diff.CommitsAhead > 0) && !in.Force {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildInvalid, "worktree has uncommitted changes or commits ahead; set force=true to discard"))
	}

	removedWT, deletedBr, err := workspace.RemoveWorktreeDetailed(ctx, run.WorktreeRepo, run.WorkspaceRoot, run.WorktreeBranch, true)
	if err != nil {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildInvalid, "remove worktree: %v", err))
	}

	result, err := call.Commit(ctx, func(txCtx stdcontext.Context) (operation.Result, error) {
		if setErr := o.harvests.SetHarvestState(txCtx, run.ID, HarvestStateDiscarded, "", "", o.now().UTC()); setErr != nil {
			return operation.Result{}, setErr
		}
		return operation.JSONResult(discardOutput{
			ID:              run.ID,
			Branch:          run.WorktreeBranch,
			RemovedWorktree: removedWT,
			DeletedBranch:   deletedBr,
			HarvestState:    HarvestStateDiscarded,
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}

func mapHarvestError(err error) error {
	if fault.HasCode(err, workspace.ErrorCodeTargetRepoDirty) {
		return Errorf(ErrorCodeHarvestDirtyTarget, "target repository has uncommitted changes")
	}
	if fault.HasCode(err, workspace.ErrorCodeChildWorktreeDirty) {
		return Errorf(ErrorCodeHarvestDirtyChild, "child worktree has uncommitted changes")
	}
	var conflictErr *workspace.HarvestConflictError
	if errors.As(err, &conflictErr) {
		return Errorf(ErrorCodeHarvestConflict, "merge conflict rolled back cleanly on: %s", strings.Join(conflictErr.ConflictedFiles, ", "))
	}
	return Errorf(ErrorCodeChildInvalid, "%v", err)
}
