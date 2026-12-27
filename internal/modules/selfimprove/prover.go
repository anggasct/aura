package selfimprove

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/anggasct/aura/internal/platform/agent"
)

type proofOutcome struct {
	Proposal                *Proposal
	HasActiveTargetEvalCase bool
	SkillHasScripts         bool
	SkillRequestedCaps      bool
	RoutineHasSideEffects   bool
	TargetPersonaAudience   string
	CurationHasActiveSched  bool
}

func (m *Module) proveProposal(ctx context.Context, proposalID, actor, surface string) (*proofOutcome, error) {
	p, err := m.store.GetProposal(ctx, proposalID)
	if err != nil {
		return nil, err
	}
	if err := m.ensureScopeBudget(ctx, p.ID); err != nil {
		if isBudgetExceededError(err) {
			return nil, wrapErr(ErrorCodeBudgetExceeded, "set per-proposal budget cap", err)
		}
		return nil, err
	}

	p, err = m.store.TransitionProposal(ctx, p.ID, StatusProposed, func(cur *Proposal) error {
		cur.Status = StatusProving
		return nil
	}, actor, surface, "starting isolated proof")
	if err != nil {
		return nil, err
	}

	out, proofErr := m.runProofForProposal(ctx, p)
	if proofErr != nil {
		if isBudgetExceededError(proofErr) {
			_, _ = m.store.TransitionProposal(ctx, p.ID, StatusProving, func(cur *Proposal) error {
				cur.Status = StatusProposed
				cur.OutcomeNote = "budget paused during proof: " + sanitizeNonEmptyError(proofErr)
				return nil
			}, actor, surface, "budget exhausted during proof")
			return nil, wrapErr(ErrorCodeBudgetExceeded, "proof budget exhausted", proofErr)
		}
		_, _ = m.store.TransitionProposal(ctx, p.ID, StatusProving, func(cur *Proposal) error {
			cur.Status = StatusFailed
			cur.OutcomeNote = sanitizeNonEmptyError(proofErr)
			return nil
		}, actor, surface, "proof failed")
		return nil, wrapUnexpected(ErrorCodeProofFailed, "proposal proof failed", proofErr)
	}
	return out, nil
}

func (m *Module) runProofForProposal(ctx context.Context, p *Proposal) (*proofOutcome, error) {
	out := &proofOutcome{Proposal: p}
	var targetCases []string
	if m.evals != nil && p.LimitationID != "" {
		hasActive, ids, err := m.evals.HasActiveTargetCase(ctx, p.LimitationID)
		if err != nil {
			return nil, err
		}
		out.HasActiveTargetEvalCase = hasActive
		targetCases = ids
	}

	switch p.Kind {
	case KindSkillCreate, KindSkillUpdate:
		return m.proveSkill(ctx, p, out, targetCases)
	case KindRoutineCreate, KindRoutineUpdate:
		return m.proveRoutine(ctx, p, out, targetCases)
	case KindInstructionOverlay:
		return m.proveInstructionOverlay(ctx, p, out, targetCases)
	case KindConfigPatch:
		return m.proveConfigPatch(ctx, p, out)
	case KindUpstreamDraft:
		return m.proveUpstreamDraft(ctx, p, out)
	case KindCurationRetireSkill, KindCurationRetireRout:
		return m.proveCuration(ctx, p, out, targetCases)
	default:
		return nil, errf(ErrorCodeInvalidArgument, "unsupported proposal kind %q", p.Kind)
	}
}

func (m *Module) proveSkill(ctx context.Context, p *Proposal, out *proofOutcome, targetCases []string) (*proofOutcome, error) {
	var art SkillArtifact
	if err := json.Unmarshal(p.ArtifactJSON, &art); err != nil {
		return nil, wrapErr(ErrorCodeProofFailed, "decode skill artifact", err)
	}
	out.SkillHasScripts = len(art.Scripts) > 0
	out.SkillRequestedCaps = len(art.RequestedCapabilities) > 0
	if m.skills != nil {
		skillID, digest, err := m.skills.StageRevision(ctx, &art)
		if err != nil {
			return nil, err
		}
		art.StagedSkillID = skillID
		art.StagedDigest = digest
	}
	updatedRaw, err := marshalJSONRaw(&art)
	if err != nil {
		return nil, err
	}
	if err := m.runCapabilityEvalGate(ctx, p, &CandidateEvalRequest{
		ProposalID:     p.ID,
		Zone:           p.Zone,
		TargetCaseIDs:  targetCases,
		CandidateSkill: &art,
	}, updatedRaw, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *Module) proveRoutine(ctx context.Context, p *Proposal, out *proofOutcome, targetCases []string) (*proofOutcome, error) {
	var art RoutineArtifact
	if err := json.Unmarshal(p.ArtifactJSON, &art); err != nil {
		return nil, wrapErr(ErrorCodeProofFailed, "decode routine artifact", err)
	}
	if m.workflows != nil {
		routineID, hasSideEffects, err := m.workflows.ValidateCandidateRoutine(ctx, art.Name, art.SpecJSON)
		if err != nil {
			return nil, err
		}
		if routineID != "" {
			art.RoutineID = routineID
		}
		art.HasSideEff = hasSideEffects
	}
	out.RoutineHasSideEffects = art.HasSideEff
	updatedRaw, err := marshalJSONRaw(&art)
	if err != nil {
		return nil, err
	}
	if err := m.runCapabilityEvalGate(ctx, p, &CandidateEvalRequest{
		ProposalID:       p.ID,
		Zone:             p.Zone,
		TargetCaseIDs:    targetCases,
		CandidateRoutine: &art,
	}, updatedRaw, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *Module) proveInstructionOverlay(ctx context.Context, p *Proposal, out *proofOutcome, targetCases []string) (*proofOutcome, error) {
	if m.personas == nil {
		return nil, errf(ErrorCodeInvalidArgument, "persona port is unavailable")
	}
	var art InstructionOverlayArtifact
	if err := json.Unmarshal(p.ArtifactJSON, &art); err != nil {
		return nil, wrapErr(ErrorCodeProofFailed, "decode instruction overlay artifact", err)
	}
	def, ok := m.personas.Lookup(art.AgentID)
	if !ok {
		return nil, errf(ErrorCodeNotFound, "persona %q not found", art.AgentID)
	}
	if def.IsBot() {
		return nil, errf(ErrorCodeProofFailed, "bot persona %q is excluded from live instruction overlays", art.AgentID)
	}
	out.TargetPersonaAudience = def.Audience

	clonedReg, candidateDef, err := m.personas.CloneWithInstructionOverlay(art.AgentID, agent.InstructionOverlay{
		RevisionID:  p.ID,
		OverlayText: art.OverlayText,
		UpdatedAt:   m.now().UTC(),
	})
	if err != nil {
		return nil, wrapErr(ErrorCodeProofFailed, "clone persona registry with candidate overlay", err)
	}
	art.CandidateDigest = candidateDef.EvalDigest()

	if m.personaEvals != nil {
		gateRes, gerr := m.personaEvals.EvaluateCandidate(ctx, p.ID, clonedReg, art.AgentID)
		if gerr != nil {
			return nil, gerr
		}
		if gateRes.Evaluated && !gateRes.Passed {
			return nil, errf(ErrorCodeProofFailed, "persona eval gate rejected candidate overlay (%d policy failures, behavior passed=%t)", gateRes.PolicyCasesFailed, gateRes.BehaviorPassed)
		}
		if gateRes.EvalDigest != "" {
			art.CandidateDigest = gateRes.EvalDigest
		}
		art.PolicyPassed = gateRes.Passed
		art.PolicyCasesTotal = gateRes.PolicyCasesTotal
		art.BehaviorEvaluated = gateRes.BehaviorEvaluated
		art.BehaviorPassed = gateRes.BehaviorPassed
		art.BehaviorCasesTotal = gateRes.BehaviorCasesTotal
		art.BehaviorCasesFailed = gateRes.BehaviorCasesFailed
		art.BehaviorScore = gateRes.BehaviorScore
	}

	updatedRaw, err := marshalJSONRaw(&art)
	if err != nil {
		return nil, err
	}
	if err := m.runCapabilityEvalGate(ctx, p, &CandidateEvalRequest{
		ProposalID:        p.ID,
		Zone:              p.Zone,
		TargetCaseIDs:     targetCases,
		CandidateOverlay:  &art,
		CandidateRegistry: clonedReg,
	}, updatedRaw, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *Module) proveConfigPatch(ctx context.Context, p *Proposal, out *proofOutcome) (*proofOutcome, error) {
	var art ConfigPatchArtifact
	if err := json.Unmarshal(p.ArtifactJSON, &art); err != nil {
		return nil, wrapErr(ErrorCodeProofFailed, "decode config_patch artifact", err)
	}
	paths, err := ValidateConfigPatch(ctx, art.PatchJSON, m.configValidator)
	if err != nil {
		return nil, err
	}
	art.NormalizedPaths = paths
	updatedRaw, err := marshalJSONRaw(&art)
	if err != nil {
		return nil, err
	}
	updated, err := m.store.TransitionProposal(ctx, p.ID, StatusProving, func(cur *Proposal) error {
		cur.ArtifactJSON = updatedRaw
		cur.ArtifactDigest = SHA256Hex(updatedRaw)
		return nil
	}, "system", "loop", "config patch validated")
	if err != nil {
		return nil, err
	}
	out.Proposal = updated
	return out, nil
}

func (m *Module) proveUpstreamDraft(ctx context.Context, p *Proposal, out *proofOutcome) (*proofOutcome, error) {
	var art UpstreamDraftArtifact
	if err := json.Unmarshal(p.ArtifactJSON, &art); err != nil {
		return nil, wrapErr(ErrorCodeProofFailed, "decode upstream_draft artifact", err)
	}
	cleanTitle, err := SanitizeUpstreamDraft(art.Title, m.secrets)
	if err != nil {
		return nil, err
	}
	cleanBody, err := SanitizeUpstreamDraft(art.MarkdownBody, m.secrets)
	if err != nil {
		return nil, err
	}
	if _, err := SanitizeUpstreamDraft(p.Rationale, m.secrets); err != nil {
		return nil, err
	}
	if _, err := SanitizeUpstreamDraft(p.TargetKey, m.secrets); err != nil {
		return nil, err
	}
	art.Title = cleanTitle
	art.MarkdownBody = cleanBody
	updatedRaw, err := marshalJSONRaw(&art)
	if err != nil {
		return nil, err
	}
	updated, err := m.store.TransitionProposal(ctx, p.ID, StatusProving, func(cur *Proposal) error {
		cur.ArtifactJSON = updatedRaw
		cur.ArtifactDigest = SHA256Hex(updatedRaw)
		return nil
	}, "system", "loop", "upstream draft redaction verified")
	if err != nil {
		return nil, err
	}
	out.Proposal = updated
	return out, nil
}

func (m *Module) proveCuration(ctx context.Context, p *Proposal, out *proofOutcome, targetCases []string) (*proofOutcome, error) {
	var art CurationArtifact
	if err := json.Unmarshal(p.ArtifactJSON, &art); err != nil {
		return nil, wrapErr(ErrorCodeProofFailed, "decode curation artifact", err)
	}
	if p.Kind == KindCurationRetireRout && m.schedules != nil {
		hasSched, err := m.schedules.HasActiveScheduleForWorkflow(ctx, art.TargetID)
		if err != nil {
			return nil, err
		}
		art.HasActiveSched = hasSched
		out.CurationHasActiveSched = hasSched
	}
	updatedRaw, err := marshalJSONRaw(&art)
	if err != nil {
		return nil, err
	}
	if len(targetCases) > 0 && m.evals != nil {
		if err := m.runCapabilityEvalGate(ctx, p, &CandidateEvalRequest{
			ProposalID:    p.ID,
			Zone:          p.Zone,
			TargetCaseIDs: targetCases,
		}, updatedRaw, out); err != nil {
			return nil, err
		}
		return out, nil
	}
	updated, err := m.store.TransitionProposal(ctx, p.ID, StatusProving, func(cur *Proposal) error {
		cur.ArtifactJSON = updatedRaw
		cur.ArtifactDigest = SHA256Hex(updatedRaw)
		return nil
	}, "system", "loop", "curation checks passed")
	if err != nil {
		return nil, err
	}
	out.Proposal = updated
	return out, nil
}

func (m *Module) runCapabilityEvalGate(
	ctx context.Context,
	p *Proposal,
	req *CandidateEvalRequest,
	updatedArtifact json.RawMessage,
	out *proofOutcome,
) error {
	var evRes CandidateEvalResult
	var compareRaw json.RawMessage
	if m.evals != nil {
		res, err := m.evals.RunBaselineAndCandidate(ctx, req)
		if err != nil {
			return err
		}
		evRes = res
		if strings.EqualFold(evRes.CandidateStatus, "budget_exhausted") {
			return errf(ErrorCodeBudgetExceeded, "candidate evaluation exhausted budget")
		}
		if evRes.HasActiveEvalCases {
			out.HasActiveTargetEvalCase = true
		}
		compareRaw, err = marshalJSONRaw(&evRes.Compare)
		if err != nil {
			return err
		}
		if evRes.Compare.Verdict != "pass" || len(evRes.Compare.Regressed) > 0 || len(evRes.Compare.MissingTargets) > 0 {
			_, _ = m.store.TransitionProposal(ctx, p.ID, StatusProving, func(cur *Proposal) error {
				cur.ArtifactJSON = updatedArtifact
				cur.ArtifactDigest = SHA256Hex(updatedArtifact)
				cur.BaselineEvalRunID = evRes.BaselineRunID
				cur.CandidateEvalRunID = evRes.CandidateRunID
				cur.EvalCompareJSON = compareRaw
				cur.CostMicros += evRes.CostMicros
				return nil
			}, "system", "loop", "eval comparison failed")
			return errf(ErrorCodeProofFailed, "candidate eval failed zero-regression gate: verdict=%s regressed=%d missing=%d",
				evRes.Compare.Verdict, len(evRes.Compare.Regressed), len(evRes.Compare.MissingTargets))
		}
	}

	if m.benchmarks != nil && m.Config().BenchmarkGateEnabled {
		hasActive, fixtureIDs, err := m.benchmarks.HasActiveFixtures(ctx, p.LimitationID)
		if err != nil {
			return err
		}
		if hasActive {
			bmReq := *req
			bmReq.TargetFixtureIDs = fixtureIDs
			bmRes, err := m.benchmarks.RunABGate(ctx, &bmReq)
			if err != nil {
				return err
			}
			if bmRes.Verdict == "inconclusive_budget" {
				return errf(ErrorCodeBudgetExceeded, "candidate benchmark gate exhausted budget")
			}
			summary := bmRes.Summary
			evRes.Compare.Benchmark = &summary
			if evRes.Compare.Verdict == "" {
				evRes.Compare.Verdict = bmRes.Verdict
			}
			evRes.CostMicros += bmRes.CostMicros
			compareRaw, err = marshalJSONRaw(&evRes.Compare)
			if err != nil {
				return err
			}
			if bmRes.Verdict != "pass" {
				_, _ = m.store.TransitionProposal(ctx, p.ID, StatusProving, func(cur *Proposal) error {
					cur.ArtifactJSON = updatedArtifact
					cur.ArtifactDigest = SHA256Hex(updatedArtifact)
					cur.BaselineEvalRunID = evRes.BaselineRunID
					cur.CandidateEvalRunID = evRes.CandidateRunID
					cur.EvalCompareJSON = compareRaw
					cur.CostMicros += evRes.CostMicros
					return nil
				}, "system", "loop", "benchmark regression gate failed")
				return errf(ErrorCodeProofFailed, "candidate failed replay benchmark gate: verdict=%s violations=%d",
					bmRes.Verdict, len(bmRes.Summary.Violations))
			}
		}
	}

	if m.evals == nil && len(compareRaw) == 0 {
		updated, err := m.store.TransitionProposal(ctx, p.ID, StatusProving, func(cur *Proposal) error {
			cur.ArtifactJSON = updatedArtifact
			cur.ArtifactDigest = SHA256Hex(updatedArtifact)
			return nil
		}, "system", "loop", "structural proof passed")
		if err != nil {
			return err
		}
		out.Proposal = updated
		return nil
	}

	updated, err := m.store.TransitionProposal(ctx, p.ID, StatusProving, func(cur *Proposal) error {
		cur.ArtifactJSON = updatedArtifact
		cur.ArtifactDigest = SHA256Hex(updatedArtifact)
		cur.BaselineEvalRunID = evRes.BaselineRunID
		cur.CandidateEvalRunID = evRes.CandidateRunID
		cur.EvalCompareJSON = compareRaw
		cur.CostMicros += evRes.CostMicros
		return nil
	}, "system", "loop", "isolated capability eval passed")
	if err != nil {
		return err
	}
	out.Proposal = updated
	return nil
}
