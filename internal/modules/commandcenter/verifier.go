package commandcenter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	maxProposalSummaryRunes     = 4000
	maxVerifierSummaryRunes     = 600
	maxFindingLocationRunes     = 160
	maxFindingIssueRunes        = 400
	maxFindingsPerVerdict       = 20
	maxVerdictBytes             = 32 * 1024
	maxArtifactRefs             = 16
	maxArtifactRefRunes         = 256
	maxAcceptanceCriteria       = 16
	maxAcceptanceCriterionRunes = 400
	verifierPollInterval        = 50 * time.Millisecond
	verifierPersistTimeout      = 5 * time.Second
	verifierRepairMinRemaining  = 5 * time.Second
	verifierBestEffortReadLimit = time.Second
)

type VerificationFailureReason string

const (
	VerificationFailureNone            VerificationFailureReason = ""
	VerificationFailureInvalidFormat   VerificationFailureReason = "invalid_format"
	VerificationFailureOversized       VerificationFailureReason = "oversized"
	VerificationFailureTrailingData    VerificationFailureReason = "trailing_data"
	VerificationFailureAmbiguousOutput VerificationFailureReason = "ambiguous_output"
	VerificationFailureInvalidSchema   VerificationFailureReason = "invalid_schema"
	VerificationFailureWorkerFailed    VerificationFailureReason = "worker_failed"
	VerificationFailureWorkerTimeout   VerificationFailureReason = "worker_timeout"
	VerificationFailureWorkerCancelled VerificationFailureReason = "worker_cancelled"
)

type VerifyProposalInput struct {
	RunID              string
	SessionID          string
	ParentInvocation   string
	OwnerID            string
	IdempotencyKey     string
	ProposalSummary    string
	ArtifactRefs       []string
	AcceptanceCriteria []string
	ParentCapabilities []string
	ParentTainted      bool
	ParentTaintSource  string
	Timeout            time.Duration
}

type VerifyProposalResult struct {
	Verdict       cc.VerificationVerdict `json:"verdict"`
	RunTainted    bool                   `json:"tainted"`
	VerifierID    string                 `json:"verifier_id"`
	ReadOnlyTools []string               `json:"read_only_tools,omitempty"`
}

type VerifierService struct {
	mgr       *Manager
	inspector ToolInspector
	observer  VerificationObserver
}

func NewVerifierService(mgr *Manager, inspector ToolInspector, observer VerificationObserver) *VerifierService {
	return &VerifierService{
		mgr:       mgr,
		inspector: inspector,
		observer:  observer,
	}
}

func FilterReadOnlyDefinitions(defs []tools.Definition, allowedNames, activeCapabilities []string) []string {
	if len(allowedNames) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(allowedNames))
	for _, n := range allowedNames {
		allowed[n] = true
	}
	active := make(map[string]bool, len(activeCapabilities))
	for _, capName := range activeCapabilities {
		if trimmed := strings.TrimSpace(capName); trimmed != "" {
			active[trimmed] = true
		}
	}
	out := make([]string, 0, len(defs))
	for i := range defs {
		d := &defs[i]
		if !allowed[d.Name] {
			continue
		}
		isReadOnlyCodeMode := d.Name == "code_mode_run"
		if d.Effectful || d.StateChanging || d.IsExternalSink() ||
			d.ReachesNetwork || d.RequiresApproval ||
			d.DurableWait || d.NoStandingGrant || d.FreshApproval || d.PreviewUntilApply ||
			(!isReadOnlyCodeMode && (d.Orchestration || d.OptIn || d.OwnerOptIn)) ||
			d.Operation != "" || d.Risk != "" || strings.HasPrefix(d.Name, "cc_") ||
			tools.IsOperationEntry(d.Name) || tools.IsMCPEntry(d.Name) || tools.IsPluginEntry(d.Name) {
			continue
		}
		if !hasAllCapabilities(d.RequiredCapabilities, active) {
			continue
		}
		out = append(out, d.Name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func hasAllCapabilities(required []string, active map[string]bool) bool {
	for _, capName := range required {
		if !active[strings.TrimSpace(capName)] {
			return false
		}
	}
	return true
}

func (v *VerifierService) VerifyProposal(ctx context.Context, in *VerifyProposalInput) (VerifyProposalResult, error) {
	if v == nil || v.mgr == nil || v.mgr.store == nil || v.mgr.launcher == nil {
		return VerifyProposalResult{}, Errorf(ErrorCodeUnavailable, "verifier service is unavailable")
	}
	if in == nil || strings.TrimSpace(in.RunID) == "" || strings.TrimSpace(in.ProposalSummary) == "" {
		return VerifyProposalResult{}, Errorf(ErrorCodeInvalidArgument, "run_id and proposal_summary are required")
	}
	if len([]rune(in.ProposalSummary)) > maxProposalSummaryRunes {
		return VerifyProposalResult{}, Errorf(ErrorCodeInvalidArgument, "proposal_summary exceeds %d runes", maxProposalSummaryRunes)
	}
	if len(in.ArtifactRefs) > maxArtifactRefs {
		return VerifyProposalResult{}, Errorf(ErrorCodeInvalidArgument, "artifact_refs exceeds %d items", maxArtifactRefs)
	}
	for _, ref := range in.ArtifactRefs {
		trimmed := strings.TrimSpace(ref)
		if trimmed == "" || len([]rune(trimmed)) > maxArtifactRefRunes {
			return VerifyProposalResult{}, Errorf(ErrorCodeInvalidArgument, "artifact_refs item must be 1..%d runes", maxArtifactRefRunes)
		}
	}
	if len(in.AcceptanceCriteria) > maxAcceptanceCriteria {
		return VerifyProposalResult{}, Errorf(ErrorCodeInvalidArgument, "acceptance_criteria exceeds %d items", maxAcceptanceCriteria)
	}
	for _, crit := range in.AcceptanceCriteria {
		trimmed := strings.TrimSpace(crit)
		if trimmed == "" || len([]rune(trimmed)) > maxAcceptanceCriterionRunes {
			return VerifyProposalResult{}, Errorf(ErrorCodeInvalidArgument, "acceptance_criteria item must be 1..%d runes", maxAcceptanceCriterionRunes)
		}
	}

	run, found, err := v.mgr.store.GetRun(ctx, in.RunID)
	if err != nil {
		return VerifyProposalResult{}, err
	}
	if !found {
		return VerifyProposalResult{}, Errorf(ErrorCodeRunNotFound, "command run %q not found", in.RunID)
	}
	if in.SessionID == "" || in.SessionID != run.SessionID {
		return VerifyProposalResult{}, Errorf(ErrorCodePermissionDenied, "session does not own command run %q", in.RunID)
	}
	if run.State.IsTerminal() {
		return VerifyProposalResult{}, Errorf(ErrorCodeRunTerminal, "command run %q is terminal (%s)", run.ID, run.State)
	}
	if err := v.mgr.checkRunBudgets(&run); err != nil {
		return VerifyProposalResult{}, err
	}

	var nextRound int
	var exhaustedResult *VerifyProposalResult
	if err := sqlite.RunInTx(ctx, v.mgr.store.db, func(txCtx context.Context) error {
		latest, ok, gErr := v.mgr.store.GetRun(txCtx, run.ID)
		if gErr != nil {
			return gErr
		}
		if !ok {
			return Errorf(ErrorCodeRunNotFound, "command run %q not found", run.ID)
		}
		if latest.State.IsTerminal() {
			return Errorf(ErrorCodeRunTerminal, "command run %q is terminal (%s)", run.ID, latest.State)
		}
		if latest.State == cc.RunStateVerifying {
			return Errorf(ErrorCodeWorkerConflict, "command run %q is already verifying", run.ID)
		}
		if bErr := v.mgr.checkRunBudgets(&latest); bErr != nil {
			return bErr
		}
		run = latest
		nextRound = latest.VerificationRound + 1
		if nextRound > v.mgr.cfg.MaxVerificationRounds {
			var prev cc.VerificationVerdict
			_ = json.Unmarshal([]byte(latest.VerificationJSON), &prev)
			prev.Status = cc.VerdictExhausted
			rawPrev, mErr := json.Marshal(prev)
			if mErr != nil {
				return Wrapf(ErrorCodeInvalidArgument, mErr, "marshal exhausted verdict")
			}
			if uErr := v.mgr.store.UpdateVerificationTx(txCtx, latest.ID, cc.VerdictExhausted, latest.VerificationRound, string(rawPrev), cc.RunStateRunning, latest.Tainted, v.mgr.now().UTC()); uErr != nil {
				return uErr
			}
			exhaustedResult = &VerifyProposalResult{Verdict: prev, RunTainted: latest.Tainted}
			return nil
		}
		updated, bErr := v.mgr.store.BeginVerificationTx(txCtx, run.ID, v.mgr.now().UTC())
		if bErr != nil {
			return bErr
		}
		if !updated {
			return Errorf(ErrorCodeWorkerConflict, "command run %q cannot enter verification state", run.ID)
		}
		return nil
	}); err != nil {
		return VerifyProposalResult{}, err
	}
	v.mgr.notifySnapshot(ctx, run.ID)
	if exhaustedResult != nil {
		return *exhaustedResult, Errorf(ErrorCodeVerificationExhausted, "command run %q exhausted max verification rounds (%d)", run.ID, v.mgr.cfg.MaxVerificationRounds)
	}

	var readOnlyTools []string
	if v.inspector != nil {
		readOnlyTools = v.inspector.ReadOnlyTools(in.ParentCapabilities)
	}
	workerName := "verifier-r" + strconv.Itoa(nextRound)
	prompt := buildVerifierPrompt(in.ProposalSummary, in.ArtifactRefs, in.AcceptanceCriteria, nextRound)

	startNow := v.mgr.now().UTC()
	remaining := run.DeadlineAt.Sub(startNow)
	timeout := in.Timeout
	if timeout <= 0 || timeout > remaining {
		timeout = remaining
	}
	verifyDeadline := startNow.Add(timeout)
	if !run.DeadlineAt.IsZero() && run.DeadlineAt.Before(verifyDeadline) {
		verifyDeadline = run.DeadlineAt.UTC()
	}

	parentTainted := run.Tainted || in.ParentTainted
	parentTaintSource := in.ParentTaintSource
	if parentTainted && parentTaintSource == "" {
		parentTaintSource = run.TaintSource
		if parentTaintSource == "" {
			parentTaintSource = "command_center"
		}
	}

	idemKey := strings.TrimSpace(in.IdempotencyKey)
	if idemKey == "" {
		idemKey = fmt.Sprintf("cc-verify:%s:%s:%s:r%d", in.SessionID, in.ParentInvocation, run.ID, nextRound)
	}

	spawnRes, err := v.mgr.launcher.SpawnWorker(ctx, &WorkerSpawnRequest{
		RunID:                    run.ID,
		WorkerName:               workerName,
		Role:                     cc.WorkerRoleVerifier,
		IdempotencyKey:           idemKey,
		ParentSessionID:          run.SessionID,
		ParentTurnID:             run.ParentTurnID,
		ParentInvocation:         in.ParentInvocation,
		OwnerID:                  in.OwnerID,
		ParentAgentID:            run.ParentAgentID,
		ParentOrigin:             turn.Origin(run.ParentOrigin),
		ParentReplyContextJSON:   run.ParentReplyContextJSON,
		ParentWakeupDepth:        run.ParentWakeupDepth,
		ParentTainted:            parentTainted,
		ParentTaintSource:        parentTaintSource,
		Task:                     prompt,
		RequestedCapabilities:    readOnlyTools,
		ParentCapabilities:       readOnlyTools,
		Timeout:                  timeout,
		Background:               false,
		SuppressCompletionWakeup: true,
	})
	if err != nil {
		_ = sqlite.RunInTx(context.WithoutCancel(ctx), v.mgr.store.db, func(txCtx context.Context) error {
			return v.mgr.store.AbortVerificationTx(txCtx, run.ID, v.mgr.now().UTC())
		})
		v.mgr.notifySnapshot(context.WithoutCancel(ctx), run.ID)
		return VerifyProposalResult{}, err
	}

	now := v.mgr.now().UTC()
	rec := WorkerRecord{
		RunID:          run.ID,
		WorkerName:     workerName,
		Role:           cc.WorkerRoleVerifier,
		ChildID:        spawnRes.ChildID,
		ChildSessionID: spawnRes.ChildSessionID,
		AgentID:        spawnRes.AgentID,
		State:          spawnRes.State,
		Tainted:        parentTainted,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := sqlite.RunInTx(ctx, v.mgr.store.db, func(txCtx context.Context) error {
		return v.mgr.store.InsertWorker(txCtx, &rec)
	}); err != nil {
		_, _ = v.mgr.launcher.CancelWorker(context.WithoutCancel(ctx), spawnRes.ChildID)
		_ = sqlite.RunInTx(context.WithoutCancel(ctx), v.mgr.store.db, func(txCtx context.Context) error {
			return v.mgr.store.AbortVerificationTx(txCtx, run.ID, v.mgr.now().UTC())
		})
		v.mgr.notifySnapshot(context.WithoutCancel(ctx), run.ID)
		return VerifyProposalResult{}, err
	}

	view1 := v.awaitVerifierView(ctx, spawnRes.ChildID, 0, timeout)
	view := view1
	var verdict cc.VerificationVerdict
	var reasonCode VerificationFailureReason
	if view1.State != "succeeded" {
		verdict, reasonCode = failClosedWorkerState(nextRound, spawnRes.ChildID, v.mgr.now().UTC(), view1.State)
	} else {
		verdict, reasonCode = parseVerificationVerdict(view1.ResultOutput, nextRound, spawnRes.ChildID, v.mgr.now().UTC())
	}

	if view1.State == "succeeded" && reasonCode != VerificationFailureNone {
		repairTimeout := remainingVerifyBudget(ctx, verifyDeadline, v.mgr.now().UTC())
		if ctx.Err() == nil && repairTimeout >= verifierRepairMinRemaining {
			repairTainted := parentTainted || view1.Tainted
			repairTaintSource := parentTaintSource
			if repairTainted && repairTaintSource == "" {
				repairTaintSource = "command_center"
			}
			repairIdemKey := fmt.Sprintf("cc-verify-repair:%s:r%d", spawnRes.ChildID, nextRound)
			repairPrompt := buildVerifierRepairPrompt(nextRound, reasonCode)
			msgCtx, msgCancel := context.WithTimeout(ctx, repairTimeout)
			msgErr := v.mgr.launcher.MessageWorker(msgCtx, spawnRes.ChildID, repairIdemKey, repairPrompt, false, repairTainted, repairTaintSource)
			msgCancel()
			if msgErr != nil {
				v.mgr.logger.WarnContext(ctx, "command center verifier repair message failed",
					"component", "commandcenter",
					"run_id", run.ID,
					"child_id", spawnRes.ChildID,
					"reason_code", string(reasonCode),
					"error", msgErr,
				)
			} else {
				waitTimeout := remainingVerifyBudget(ctx, verifyDeadline, v.mgr.now().UTC())
				minGen := max(view1.Generation, 1) + 1
				view2 := v.awaitVerifierView(ctx, spawnRes.ChildID, minGen, waitTimeout)
				view = mergeVerifierViews(&view1, &view2)
				if view2.State != "succeeded" {
					verdict, reasonCode = failClosedWorkerState(nextRound, spawnRes.ChildID, v.mgr.now().UTC(), view2.State)
				} else {
					verdict, reasonCode = parseVerificationVerdict(view2.ResultOutput, nextRound, spawnRes.ChildID, v.mgr.now().UTC())
				}
			}
		}
	}

	verdictRaw, err := json.Marshal(verdict)
	if err != nil {
		abortCtx, abortCancel := context.WithTimeout(context.WithoutCancel(ctx), verifierPersistTimeout)
		defer abortCancel()
		_ = sqlite.RunInTx(abortCtx, v.mgr.store.db, func(txCtx context.Context) error {
			return v.mgr.store.AbortVerificationTx(txCtx, run.ID, v.mgr.now().UTC())
		})
		v.mgr.notifySnapshot(abortCtx, run.ID)
		return VerifyProposalResult{}, Wrapf(ErrorCodeInvalidArgument, err, "marshal verification verdict")
	}
	finalTainted := parentTainted || view.Tainted
	persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(ctx), verifierPersistTimeout)
	defer persistCancel()
	if err := sqlite.RunInTx(persistCtx, v.mgr.store.db, func(txCtx context.Context) error {
		if err := v.mgr.store.UpdateWorkerVerdictTx(txCtx, spawnRes.ChildID, string(verdictRaw), view.State, finalTainted, view.TokensUsed, view.CostMicros, v.mgr.now().UTC()); err != nil {
			return err
		}
		if _, _, err := v.mgr.store.SyncWorkerSettlementTx(txCtx, spawnRes.ChildID, &view, v.mgr.now().UTC()); err != nil {
			return err
		}
		return v.mgr.store.UpdateVerificationTx(txCtx, run.ID, verdict.Status, nextRound, string(verdictRaw), cc.RunStateRunning, finalTainted, v.mgr.now().UTC())
	}); err != nil {
		abortCtx, abortCancel := context.WithTimeout(context.WithoutCancel(ctx), verifierPersistTimeout)
		defer abortCancel()
		_ = sqlite.RunInTx(abortCtx, v.mgr.store.db, func(txCtx context.Context) error {
			return v.mgr.store.AbortVerificationTx(txCtx, run.ID, v.mgr.now().UTC())
		})
		v.mgr.notifySnapshot(abortCtx, run.ID)
		return VerifyProposalResult{}, err
	}
	v.mgr.notifySnapshot(persistCtx, run.ID)
	if reasonCode != VerificationFailureNone && v.observer != nil {
		taintSource := parentTaintSource
		if finalTainted && taintSource == "" {
			taintSource = "command_center"
		}
		v.observer.ObserveVerificationFailure(persistCtx, &VerificationFailureEvent{
			RunID:       run.ID,
			SessionID:   run.SessionID,
			AgentID:     run.ParentAgentID,
			Round:       nextRound,
			ReasonCode:  reasonCode,
			Tainted:     finalTainted,
			TaintSource: taintSource,
		})
	}

	return VerifyProposalResult{
		Verdict:       verdict,
		RunTainted:    finalTainted,
		VerifierID:    spawnRes.ChildID,
		ReadOnlyTools: readOnlyTools,
	}, nil
}

func remainingVerifyBudget(ctx context.Context, verifyDeadline, now time.Time) time.Duration {
	remaining := verifyDeadline.Sub(now)
	if ctxDeadline, ok := ctx.Deadline(); ok {
		if ctxRemaining := time.Until(ctxDeadline); ctxRemaining < remaining {
			remaining = ctxRemaining
		}
	}
	return remaining
}

func isSettledForGeneration(view *WorkerStateView, minGen int) bool {
	if !isTerminalWorkerState(view.State) {
		return false
	}
	if minGen > 0 && view.Generation < minGen {
		return false
	}
	return true
}

func mergeVerifierViews(v1, v2 *WorkerStateView) WorkerStateView {
	merged := *v2
	if merged.ChildID == "" {
		merged.ChildID = v1.ChildID
	}
	if merged.ChildSessionID == "" {
		merged.ChildSessionID = v1.ChildSessionID
	}
	merged.Generation = max(v1.Generation, v2.Generation)
	merged.Tainted = v1.Tainted || v2.Tainted
	merged.TokensUsed = max(v1.TokensUsed, v2.TokensUsed)
	merged.CostMicros = max(v1.CostMicros, v2.CostMicros)
	if merged.CompletedAt.IsZero() {
		merged.CompletedAt = v1.CompletedAt
	}
	return merged
}

func (v *VerifierService) awaitVerifierView(ctx context.Context, childID string, minGen int, timeout time.Duration) WorkerStateView {
	view, ok, err := v.mgr.launcher.GetWorker(ctx, childID)
	if err == nil && ok && isSettledForGeneration(&view, minGen) {
		return view
	}
	waitCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	settled := make(chan struct{}, 1)
	unsub := v.mgr.launcher.SubscribeSettlements(func(id string) {
		if id == childID {
			select {
			case settled <- struct{}{}:
			default:
			}
		}
	})
	defer unsub()

	ticker := time.NewTicker(verifierPollInterval)
	defer ticker.Stop()
	for {
		view, ok, err = v.mgr.launcher.GetWorker(waitCtx, childID)
		if err == nil && ok && isSettledForGeneration(&view, minGen) {
			return view
		}
		select {
		case <-waitCtx.Done():
			_, _ = v.mgr.launcher.CancelWorker(context.WithoutCancel(ctx), childID)
			state := "deadline_exceeded"
			if ctx.Err() != nil {
				state = "cancelled"
			}
			readCtx, readCancel := context.WithTimeout(context.WithoutCancel(ctx), verifierBestEffortReadLimit)
			latest, got, getErr := v.mgr.launcher.GetWorker(readCtx, childID)
			readCancel()
			if getErr == nil && got {
				latest.State = state
				return latest
			}
			return WorkerStateView{ChildID: childID, State: state}
		case <-settled:
		case <-ticker.C:
		}
	}
}

type rawVerdictJSON struct {
	Verdict  string                   `json:"verdict"`
	Summary  string                   `json:"summary"`
	Findings []cc.VerificationFinding `json:"findings"`
}

func ParseVerificationVerdict(rawOutput string, round int, verifierID string, completedAt time.Time) cc.VerificationVerdict {
	verdict, _ := parseVerificationVerdict(rawOutput, round, verifierID, completedAt)
	return verdict
}

func parseVerificationVerdict(rawOutput string, round int, verifierID string, completedAt time.Time) (cc.VerificationVerdict, VerificationFailureReason) {
	if len(rawOutput) > maxVerdictBytes {
		return failClosedVerdict(round, verifierID, completedAt, "verifier output exceeded maximum verdict size"), VerificationFailureOversized
	}
	normalized := strings.ReplaceAll(rawOutput, "\r\n", "\n")
	trimmed := strings.TrimSpace(normalized)
	if trimmed == "" {
		return failClosedVerdict(round, verifierID, completedAt, "verifier did not produce a valid structured verdict"), VerificationFailureInvalidFormat
	}
	candidate, failureMsg, extractReason := extractVerdictCandidate(trimmed)
	if extractReason != VerificationFailureNone {
		return failClosedVerdict(round, verifierID, completedAt, failureMsg), extractReason
	}
	return parseStrictVerdictCandidate(candidate, round, verifierID, completedAt)
}

func extractVerdictCandidate(trimmed string) (candidate, failureMsg string, reason VerificationFailureReason) {
	if strings.HasPrefix(trimmed, "{") {
		dec := json.NewDecoder(strings.NewReader(trimmed))
		var generic map[string]any
		if err := dec.Decode(&generic); err == nil && generic != nil {
			if err := dec.Decode(&struct{}{}); errors.Is(err, io.EOF) {
				return trimmed, "", VerificationFailureNone
			}
			rem := trimmed[dec.InputOffset():]
			if preambleHasVerdictJSON(rem) {
				return "", "verifier output contained multiple ambiguous verdict blocks", VerificationFailureAmbiguousOutput
			}
			return "", "verifier output contained trailing data after verdict JSON", VerificationFailureTrailingData
		}
		if !strings.Contains(trimmed, "\n") {
			return "", "verifier did not produce a valid structured verdict", VerificationFailureInvalidFormat
		}
	}

	lines := strings.Split(trimmed, "\n")
	if strings.HasPrefix(trimmed, "```") && isJSONFenceOpen(lines[0]) {
		closeIdx := findClosingFenceLine(lines, 1)
		if closeIdx < 0 {
			return "", "verifier did not produce a valid structured verdict", VerificationFailureInvalidFormat
		}
		if closeIdx == len(lines)-1 {
			body := strings.TrimSpace(strings.Join(lines[1:closeIdx], "\n"))
			if !strings.HasPrefix(body, "{") {
				return "", "verifier did not produce a valid structured verdict", VerificationFailureInvalidFormat
			}
			return body, "", VerificationFailureNone
		}
		after := strings.Join(lines[closeIdx+1:], "\n")
		if strings.Contains(after, "```") || preambleHasVerdictJSON(after) {
			return "", "verifier output contained multiple ambiguous verdict blocks", VerificationFailureAmbiguousOutput
		}
		return "", "verifier output contained trailing data after verdict JSON", VerificationFailureTrailingData
	}

	if len(lines) >= 3 && strings.TrimSpace(lines[len(lines)-1]) == "```" {
		openIdx := -1
		for i := len(lines) - 2; i >= 1; i-- {
			if strings.HasPrefix(strings.TrimLeft(lines[i], " \t"), "```") {
				openIdx = i
				break
			}
		}
		if openIdx >= 1 {
			preamble := strings.Join(lines[:openIdx], "\n")
			if strings.Contains(preamble, "```") || preambleHasVerdictJSON(preamble) {
				return "", "verifier output contained multiple ambiguous verdict blocks", VerificationFailureAmbiguousOutput
			}
			if !isJSONFenceOpen(lines[openIdx]) {
				return "", "verifier did not produce a valid structured verdict", VerificationFailureInvalidFormat
			}
			body := strings.TrimSpace(strings.Join(lines[openIdx+1:len(lines)-1], "\n"))
			if !strings.HasPrefix(body, "{") {
				return "", "verifier did not produce a valid structured verdict", VerificationFailureInvalidFormat
			}
			return body, "", VerificationFailureNone
		}
	}

	if strings.HasSuffix(trimmed, "}") {
		for _, pos := range lineStartBracePositions(trimmed) {
			if isSingleJSONObjectToEOF(trimmed[pos:]) {
				preamble := trimmed[:pos]
				if strings.Contains(preamble, "```") || preambleHasVerdictJSON(preamble) {
					return "", "verifier output contained multiple ambiguous verdict blocks", VerificationFailureAmbiguousOutput
				}
				return trimmed[pos:], "", VerificationFailureNone
			}
		}
	}

	for i := range lines {
		if !isJSONFenceOpen(lines[i]) {
			continue
		}
		closeIdx := findClosingFenceLine(lines, i+1)
		if closeIdx > i && closeIdx < len(lines)-1 {
			after := strings.Join(lines[closeIdx+1:], "\n")
			if strings.Contains(after, "```") || preambleHasVerdictJSON(after) {
				return "", "verifier output contained multiple ambiguous verdict blocks", VerificationFailureAmbiguousOutput
			}
			return "", "verifier output contained trailing data after verdict JSON", VerificationFailureTrailingData
		}
	}

	for _, pos := range lineStartBracePositions(trimmed) {
		if strings.Contains(trimmed[:pos], "```") {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(trimmed[pos:]))
		var obj map[string]any
		if err := dec.Decode(&obj); err == nil && hasVerdictKey(obj) {
			if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
				rem := trimmed[pos+int(dec.InputOffset()):]
				if preambleHasVerdictJSON(rem) {
					return "", "verifier output contained multiple ambiguous verdict blocks", VerificationFailureAmbiguousOutput
				}
				return "", "verifier output contained trailing data after verdict JSON", VerificationFailureTrailingData
			}
		}
	}

	return "", "verifier did not produce a valid structured verdict", VerificationFailureInvalidFormat
}

func isJSONFenceOpen(line string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "```") {
		return false
	}
	lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
	return lang == "" || strings.EqualFold(lang, "json")
}

func findClosingFenceLine(lines []string, start int) int {
	for i := start; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "```" {
			return i
		}
	}
	return -1
}

func lineStartBracePositions(text string) []int {
	var positions []int
	lineStart := 0
	for {
		nl := strings.IndexByte(text[lineStart:], '\n')
		lineEnd := len(text)
		if nl >= 0 {
			lineEnd = lineStart + nl
		}
		if lineStart > 0 {
			i := lineStart
			for i < lineEnd && (text[i] == ' ' || text[i] == '\t') {
				i++
			}
			if i < lineEnd && text[i] == '{' {
				positions = append(positions, i)
			}
		}
		if nl < 0 {
			break
		}
		lineStart = lineEnd + 1
	}
	return positions
}

func isSingleJSONObjectToEOF(text string) bool {
	dec := json.NewDecoder(strings.NewReader(text))
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return false
	}
	return errors.Is(dec.Decode(&struct{}{}), io.EOF)
}

func preambleHasVerdictJSON(text string) bool {
	if !strings.Contains(strings.ToLower(text), "verdict") {
		return false
	}
	for i := range len(text) {
		if text[i] != '{' {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(text[i:]))
		var val any
		if err := dec.Decode(&val); err != nil {
			continue
		}
		if hasVerdictKey(val) {
			return true
		}
	}
	return false
}

func hasVerdictKey(val any) bool {
	switch node := val.(type) {
	case map[string]any:
		for k, child := range node {
			if strings.EqualFold(k, "verdict") {
				return true
			}
			if hasVerdictKey(child) {
				return true
			}
		}
	case []any:
		for _, item := range node {
			if hasVerdictKey(item) {
				return true
			}
		}
	}
	return false
}

func parseStrictVerdictCandidate(candidate string, round int, verifierID string, completedAt time.Time) (cc.VerificationVerdict, VerificationFailureReason) {
	genericDec := json.NewDecoder(strings.NewReader(candidate))
	var generic map[string]any
	if err := genericDec.Decode(&generic); err != nil || generic == nil {
		return failClosedVerdict(round, verifierID, completedAt, "verifier did not produce a valid structured verdict"), VerificationFailureInvalidFormat
	}
	if err := genericDec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		rem := candidate[genericDec.InputOffset():]
		if preambleHasVerdictJSON(rem) {
			return failClosedVerdict(round, verifierID, completedAt, "verifier output contained multiple ambiguous verdict blocks"), VerificationFailureAmbiguousOutput
		}
		return failClosedVerdict(round, verifierID, completedAt, "verifier output contained trailing data after verdict JSON"), VerificationFailureTrailingData
	}

	var parsed rawVerdictJSON
	dec := json.NewDecoder(strings.NewReader(candidate))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parsed); err != nil {
		return failClosedVerdict(round, verifierID, completedAt, "verifier did not produce a valid structured verdict"), VerificationFailureInvalidSchema
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return failClosedVerdict(round, verifierID, completedAt, "verifier output contained trailing data after verdict JSON"), VerificationFailureTrailingData
	}
	summary := strings.TrimSpace(parsed.Summary)
	if summary == "" || len([]rune(summary)) > maxVerifierSummaryRunes {
		return failClosedVerdict(round, verifierID, completedAt, "verifier verdict summary missing or out of bounds"), VerificationFailureInvalidSchema
	}

	var status cc.VerdictStatus
	switch strings.ToUpper(strings.TrimSpace(parsed.Verdict)) {
	case "APPROVED":
		status = cc.VerdictApproved
	case "CHANGES_REQUESTED":
		status = cc.VerdictChangesRequested
	default:
		return failClosedVerdict(round, verifierID, completedAt, "verifier verdict status is invalid"), VerificationFailureInvalidSchema
	}

	if len(parsed.Findings) > maxFindingsPerVerdict {
		return failClosedVerdict(round, verifierID, completedAt, "verifier returned too many findings"), VerificationFailureInvalidSchema
	}
	hasBlocking := false
	cleanFindings := make([]cc.VerificationFinding, 0, len(parsed.Findings))
	for i := range parsed.Findings {
		f := parsed.Findings[i]
		sev := cc.FindingSeverity(strings.ToUpper(strings.TrimSpace(string(f.Severity))))
		switch sev {
		case cc.SeverityP0, cc.SeverityP1:
			hasBlocking = true
		case cc.SeverityP2:
		default:
			return failClosedVerdict(round, verifierID, completedAt, "verifier finding has invalid severity"), VerificationFailureInvalidSchema
		}
		issue := strings.TrimSpace(f.Issue)
		loc := strings.TrimSpace(f.Location)
		sug := strings.TrimSpace(f.Suggestion)
		if issue == "" || len([]rune(issue)) > maxFindingIssueRunes || len([]rune(loc)) > maxFindingLocationRunes || len([]rune(sug)) > maxFindingIssueRunes {
			return failClosedVerdict(round, verifierID, completedAt, "verifier finding fields out of bounds"), VerificationFailureInvalidSchema
		}
		cleanFindings = append(cleanFindings, cc.VerificationFinding{
			Severity:   sev,
			Location:   loc,
			Issue:      issue,
			Suggestion: sug,
		})
	}

	if status == cc.VerdictApproved && hasBlocking {
		status = cc.VerdictChangesRequested
		cleanFindings = append(cleanFindings, cc.VerificationFinding{
			Severity: cc.SeverityP0,
			Issue:    "verifier returned APPROVED alongside blocking P0/P1 findings; downgraded fail-closed to CHANGES_REQUESTED",
		})
	}

	return cc.VerificationVerdict{
		Round:       round,
		Status:      status,
		Summary:     summary,
		Findings:    cleanFindings,
		VerifierID:  verifierID,
		CompletedAt: completedAt.UTC(),
	}, VerificationFailureNone
}

func failClosedWorkerState(round int, verifierID string, completedAt time.Time, state string) (cc.VerificationVerdict, VerificationFailureReason) {
	reason := VerificationFailureWorkerFailed
	switch state {
	case "deadline_exceeded":
		reason = VerificationFailureWorkerTimeout
	case "cancelled":
		reason = VerificationFailureWorkerCancelled
	}
	return failClosedVerdict(round, verifierID, completedAt, "verifier did not succeed ("+state+")"), reason
}

func failClosedVerdict(round int, verifierID string, completedAt time.Time, reason string) cc.VerificationVerdict {
	return cc.VerificationVerdict{
		Round:   round,
		Status:  cc.VerdictChangesRequested,
		Summary: reason,
		Findings: []cc.VerificationFinding{{
			Severity: cc.SeverityP0,
			Issue:    reason,
		}},
		VerifierID:  verifierID,
		CompletedAt: completedAt.UTC(),
	}
}

func buildVerifierRepairPrompt(round int, reason VerificationFailureReason) string {
	return fmt.Sprintf(
		"Your previous verification response for round %d could not be parsed (%s). "+
			"Respond ONLY with one strict JSON object matching "+
			`{"verdict":"APPROVED|CHANGES_REQUESTED","summary":"...","findings":[{"severity":"P0|P1|P2","location":"...","issue":"...","suggestion":"..."}]}`+
			" with no prose, no markdown fences, and no extra fields.",
		round,
		reason,
	)
}

func buildVerifierPrompt(summary string, artifacts, criteria []string, round int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are an independent adversarial read-only verifier (round %d).\n", round)
	b.WriteString("Actively hunt for defects, missing edge cases, security/taint risks, and unverified claims.\n")
	b.WriteString("Respond ONLY with strict JSON matching:\n")
	b.WriteString(`{"verdict":"APPROVED|CHANGES_REQUESTED","summary":"...","findings":[{"severity":"P0|P1|P2","location":"...","issue":"...","suggestion":"..."}]}` + "\n\n")
	b.WriteString("Proposal Summary:\n")
	b.WriteString(strings.TrimSpace(summary))
	if len(artifacts) > 0 {
		b.WriteString("\n\nArtifact References:\n")
		for _, ref := range artifacts {
			b.WriteString("- " + strings.TrimSpace(ref) + "\n")
		}
	}
	if len(criteria) > 0 {
		b.WriteString("\n\nAcceptance Criteria:\n")
		for _, c := range criteria {
			b.WriteString("- " + strings.TrimSpace(c) + "\n")
		}
	}
	return b.String()
}
