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
	Verdict     cc.VerificationVerdict `json:"verdict"`
	RunTainted  bool                   `json:"tainted"`
	VerifierID  string                 `json:"verifier_id"`
	ReadOnlyCap []string               `json:"read_only_capabilities,omitempty"`
}

type VerifierService struct {
	mgr       *Manager
	inspector ToolInspector
}

func NewVerifierService(mgr *Manager, inspector ToolInspector) *VerifierService {
	return &VerifierService{
		mgr:       mgr,
		inspector: inspector,
	}
}

func FilterReadOnlyDefinitions(defs []tools.Definition, allowedNames []string) []string {
	if len(allowedNames) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(allowedNames))
	for _, n := range allowedNames {
		allowed[n] = true
	}
	out := make([]string, 0, len(defs))
	for i := range defs {
		d := &defs[i]
		if !allowed[d.Name] {
			continue
		}
		if d.Effectful || d.StateChanging || d.IsExternalSink() ||
			d.ReachesNetwork || d.RequiresApproval || d.Orchestration ||
			d.DurableWait || d.NoStandingGrant || d.FreshApproval || d.PreviewUntilApply ||
			d.OptIn || d.OwnerOptIn ||
			d.Operation != "" || d.Risk != "" || strings.HasPrefix(d.Name, "cc_") ||
			tools.IsOperationEntry(d.Name) || tools.IsMCPEntry(d.Name) || tools.IsPluginEntry(d.Name) {
			continue
		}
		out = append(out, d.Name)
	}
	slices.Sort(out)
	return slices.Compact(out)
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

	var readOnlyCaps []string
	if v.inspector != nil {
		readOnlyCaps = v.inspector.ReadOnlyCapabilities(in.ParentCapabilities)
	}
	workerName := "verifier-r" + strconv.Itoa(nextRound)
	prompt := buildVerifierPrompt(in.ProposalSummary, in.ArtifactRefs, in.AcceptanceCriteria, nextRound)

	remaining := run.DeadlineAt.Sub(v.mgr.now().UTC())
	timeout := in.Timeout
	if timeout <= 0 || timeout > remaining {
		timeout = remaining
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
		RequestedCapabilities:    readOnlyCaps,
		ParentCapabilities:       readOnlyCaps,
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

	view := v.awaitVerifierView(ctx, spawnRes.ChildID, timeout)
	verdict := ParseVerificationVerdict(view.ResultOutput, nextRound, spawnRes.ChildID, v.mgr.now().UTC())
	if view.State != "succeeded" {
		verdict = failClosedVerdict(nextRound, spawnRes.ChildID, v.mgr.now().UTC(), "verifier did not succeed ("+view.State+")")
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

	return VerifyProposalResult{
		Verdict:     verdict,
		RunTainted:  finalTainted,
		VerifierID:  spawnRes.ChildID,
		ReadOnlyCap: readOnlyCaps,
	}, nil
}

func (v *VerifierService) awaitVerifierView(ctx context.Context, childID string, timeout time.Duration) WorkerStateView {
	view, ok, err := v.mgr.launcher.GetWorker(ctx, childID)
	if err == nil && ok && isTerminalWorkerState(view.State) {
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
		if err == nil && ok && isTerminalWorkerState(view.State) {
			return view
		}
		select {
		case <-waitCtx.Done():
			_, _ = v.mgr.launcher.CancelWorker(context.WithoutCancel(ctx), childID)
			state := "deadline_exceeded"
			if ctx.Err() != nil {
				state = "cancelled"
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
	trimmed := strings.TrimSpace(rawOutput)
	if trimmed == "" {
		return failClosedVerdict(round, verifierID, completedAt, "verifier did not produce a valid structured verdict")
	}
	if len(trimmed) > maxVerdictBytes {
		return failClosedVerdict(round, verifierID, completedAt, "verifier output exceeded maximum verdict size")
	}
	var parsed rawVerdictJSON
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parsed); err != nil {
		return failClosedVerdict(round, verifierID, completedAt, "verifier did not produce a valid structured verdict")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return failClosedVerdict(round, verifierID, completedAt, "verifier output contained trailing data after verdict JSON")
	}
	summary := strings.TrimSpace(parsed.Summary)
	if summary == "" || len([]rune(summary)) > maxVerifierSummaryRunes {
		return failClosedVerdict(round, verifierID, completedAt, "verifier verdict summary missing or out of bounds")
	}

	var status cc.VerdictStatus
	switch strings.ToUpper(strings.TrimSpace(parsed.Verdict)) {
	case "APPROVED":
		status = cc.VerdictApproved
	case "CHANGES_REQUESTED":
		status = cc.VerdictChangesRequested
	default:
		return failClosedVerdict(round, verifierID, completedAt, "verifier verdict status is invalid")
	}

	if len(parsed.Findings) > maxFindingsPerVerdict {
		return failClosedVerdict(round, verifierID, completedAt, "verifier returned too many findings")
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
			return failClosedVerdict(round, verifierID, completedAt, "verifier finding has invalid severity")
		}
		issue := strings.TrimSpace(f.Issue)
		loc := strings.TrimSpace(f.Location)
		sug := strings.TrimSpace(f.Suggestion)
		if issue == "" || len([]rune(issue)) > maxFindingIssueRunes || len([]rune(loc)) > maxFindingLocationRunes || len([]rune(sug)) > maxFindingIssueRunes {
			return failClosedVerdict(round, verifierID, completedAt, "verifier finding fields out of bounds")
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
	}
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
