package selfimprove

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func (m *Module) finalizeAfterReview(
	ctx context.Context,
	out *proofOutcome,
	st *State,
	actor, surface string,
) (*Proposal, error) {
	p := out.Proposal
	zoneLevel := st.ZoneLevels[p.Zone]
	if p.Zone == ZoneUpstream {
		zoneLevel = LevelProposeOnly
	}
	dec, err := EvaluateApprovalPolicy(zoneLevel, &ApprovalPolicyInput{
		Zone:                      p.Zone,
		Kind:                      p.Kind,
		HasActiveTargetEvalCase:   out.HasActiveTargetEvalCase,
		SkillHasScripts:           out.SkillHasScripts,
		SkillRequestedCaps:        out.SkillRequestedCaps,
		RoutineHasSideEffects:     out.RoutineHasSideEffects,
		TargetPersonaAudience:     out.TargetPersonaAudience,
		CurationHasActiveSchedule: out.CurationHasActiveSched,
	})
	if err != nil {
		return nil, err
	}

	if p.Zone == ZoneConfiguration || p.Zone == ZoneUpstream || zoneLevel == LevelProposeOnly {
		updated, terr := m.store.TransitionProposal(ctx, p.ID, StatusReviewing, func(cur *Proposal) error {
			cur.Status = StatusProposed
			cur.RequiresOwnerApproval = true
			cur.ApprovalReason = dec.Reason
			cur.OutcomeNote = "validated proposal ready for owner review"
			return nil
		}, actor, surface, "proposal validated in propose_only mode")
		if terr != nil {
			return nil, terr
		}
		m.notifyOwner(ctx, "Self-improvement proposal ready", fmt.Sprintf("Proposal %s (%s/%s on %s) is ready for review. Inspect with `improve.show %s`.", updated.ID, updated.Zone, updated.Kind, updated.TargetKey, updated.ID))
		return updated, nil
	}

	if dec.RequiresApproval {
		return m.openApprovalGate(ctx, p, dec, actor, surface)
	}
	promoted, err := m.promoteProposal(ctx, p, StatusReviewing, actor, surface)
	if err != nil {
		return nil, err
	}
	m.notifyPromoted(ctx, promoted)
	return promoted, nil
}

func (m *Module) openApprovalGate(
	ctx context.Context,
	p *Proposal,
	dec ApprovalPolicyDecision,
	actor, surface string,
) (*Proposal, error) {
	tokenID, err := NewID("siapp")
	if err != nil {
		return nil, err
	}
	now := m.now().UTC()
	ttl := time.Duration(m.Config().ApprovalTTL)
	if ttl <= 0 {
		ttl = defaultApprovalTTL
	}
	fullArgs := string(p.ArtifactJSON)
	if m.secrets != nil {
		fullArgs = m.secrets.RedactSensitive(fullArgs)
	}
	if len(fullArgs) > durable.MaxApprovalFullArgumentsBytes {
		fullArgs = fullArgs[:durable.MaxApprovalFullArgumentsBytes]
	}
	cardText := fmt.Sprintf("Self-improvement proposal %s\nZone: %s | Kind: %s | Target: %s\nReason: %s\nReviewer: %s\nInspect: improve.show %s",
		p.ID, p.Zone, p.Kind, p.TargetKey, dec.Reason, p.ReviewerVerdict, p.ID)

	if m.approvals != nil {
		card := &durable.ApprovalCard{
			TokenID:           tokenID,
			ApprovalID:        p.ID,
			Kind:              durable.ApprovalKindSelfImprove,
			RiskClass:         dec.RiskClass,
			FreshApproval:     true,
			ToolName:          "improve.decide",
			ArgumentsDigest:   p.ArtifactDigest,
			Requester:         "self_improvement",
			RequesterClass:    "owner",
			PersonaID:         agent.DefaultID,
			Channel:           durable.ApprovalChannelApp,
			CardText:          cardText,
			FullArgumentsText: &fullArgs,
			ReasonCode:        dec.Reason,
			StandingAllowed:   false,
			State:             durable.ApprovalCardStatePending,
			CreatedAt:         now,
			ExpiresAt:         now.Add(ttl),
		}
		if err := m.approvals.OpenCard(ctx, card); err != nil {
			return nil, wrapUnexpected(ErrorCodeStorageUnavailable, "open self_improve approval card", err)
		}
	}

	updated, err := m.store.TransitionProposal(ctx, p.ID, StatusReviewing, func(cur *Proposal) error {
		cur.Status = StatusAwaitingApproval
		cur.RequiresOwnerApproval = true
		cur.ApprovalReason = dec.Reason
		cur.ApprovalTokenID = tokenID
		return nil
	}, actor, surface, "opened durable approval card "+tokenID)
	if err != nil {
		if m.approvals != nil {
			_ = m.approvals.CloseCard(ctx, tokenID, durable.ApprovalCardStateCancelled, now)
		}
		return nil, err
	}
	m.notifyOwner(ctx, "Self-improvement approval requested", cardText)
	return updated, nil
}

func (m *Module) promoteProposal(ctx context.Context, p *Proposal, expectedStatus, actor, surface string) (*Proposal, error) {
	if p.ReviewerVerdict != VerdictApprove {
		return nil, errf(ErrorCodeProofFailed, "proposal %q cannot promote without reviewer approval", p.ID)
	}
	switch p.Kind {
	case KindSkillCreate, KindSkillUpdate:
		return m.promoteSkill(ctx, p, expectedStatus, actor, surface)
	case KindRoutineCreate, KindRoutineUpdate:
		return m.promoteRoutine(ctx, p, expectedStatus, actor, surface)
	case KindInstructionOverlay:
		return m.promoteInstructionOverlay(ctx, p, expectedStatus, actor, surface)
	case KindCurationRetireSkill:
		return m.promoteCurationRetireSkill(ctx, p, expectedStatus, actor, surface)
	case KindCurationRetireRout:
		return m.promoteCurationRetireRoutine(ctx, p, expectedStatus, actor, surface)
	default:
		return nil, errf(ErrorCodeProtectedCore, "proposal kind %q cannot be promoted automatically", p.Kind)
	}
}

func (m *Module) promoteSkill(ctx context.Context, p *Proposal, expectedStatus, actor, surface string) (*Proposal, error) {
	if m.skills == nil {
		return nil, errf(ErrorCodeInvalidArgument, "skill port is unavailable")
	}
	var art SkillArtifact
	if err := json.Unmarshal(p.ArtifactJSON, &art); err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "decode skill artifact", err)
	}
	var result *Proposal
	err := sqlite.RunInTx(ctx, m.store.DB(), func(txCtx context.Context) error {
		cur, found, ferr := m.skills.FindActiveByName(txCtx, art.Name)
		if ferr != nil {
			return ferr
		}
		if p.TargetBaseDigest == "" && found {
			return errf(ErrorCodeStaleTarget, "skill %q already became active before promotion", art.Name)
		}
		if p.TargetBaseDigest != "" && (!found || cur.Digest != p.TargetBaseDigest) {
			return errf(ErrorCodeStaleTarget, "skill %q changed since proposal proof", art.Name)
		}
		if art.StagedSkillID == "" || art.StagedDigest == "" {
			skillID, digest, serr := m.skills.StageRevision(txCtx, &art)
			if serr != nil {
				return serr
			}
			art.StagedSkillID = skillID
			art.StagedDigest = digest
		}
		supersededID, aerr := m.skills.AcceptAndSupersede(txCtx, art.StagedSkillID, art.StagedDigest, art.RequestedCapabilities)
		if aerr != nil {
			return aerr
		}
		snapRaw, merr := marshalJSONRaw(&RollbackSnapshot{
			PromotedSkillID:     art.StagedSkillID,
			PreviousSkillID:     supersededID,
			PreviousSkillDigest: cur.Digest,
		})
		if merr != nil {
			return merr
		}
		promoted, perr := m.markPromoted(txCtx, p.ID, expectedStatus, snapRaw, actor, surface, "promoted skill "+art.StagedSkillID)
		if perr != nil {
			return perr
		}
		result = promoted
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (m *Module) promoteRoutine(ctx context.Context, p *Proposal, expectedStatus, actor, surface string) (*Proposal, error) {
	if m.workflows == nil {
		return nil, errf(ErrorCodeInvalidArgument, "workflow port is unavailable")
	}
	var art RoutineArtifact
	if err := json.Unmarshal(p.ArtifactJSON, &art); err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "decode routine artifact", err)
	}
	var result *Proposal
	err := sqlite.RunInTx(ctx, m.store.DB(), func(txCtx context.Context) error {
		var prevVersion int
		if art.RoutineID != "" {
			cur, found, ferr := m.workflows.FindActiveRoutine(txCtx, art.RoutineID)
			if ferr != nil {
				return ferr
			}
			if p.TargetBaseDigest != "" && (!found || cur.SpecDigest != p.TargetBaseDigest) {
				return errf(ErrorCodeStaleTarget, "routine %q changed since proposal proof", art.RoutineID)
			}
			if found {
				prevVersion = cur.Version
			}
		}
		routineID, version, serr := m.workflows.SaveSelfImprovedRoutine(txCtx, art.Name, art.SpecJSON, p.ID)
		if serr != nil {
			return serr
		}
		snapRaw, merr := marshalJSONRaw(&RollbackSnapshot{
			PromotedRoutineID:      routineID,
			PromotedRoutineVersion: version,
			PreviousRoutineVersion: prevVersion,
		})
		if merr != nil {
			return merr
		}
		promoted, perr := m.markPromoted(txCtx, p.ID, expectedStatus, snapRaw, actor, surface, fmt.Sprintf("promoted routine %s v%d", routineID, version))
		if perr != nil {
			return perr
		}
		result = promoted
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (m *Module) promoteInstructionOverlay(ctx context.Context, p *Proposal, expectedStatus, actor, surface string) (*Proposal, error) {
	if m.personas == nil {
		return nil, errf(ErrorCodeInvalidArgument, "persona port is unavailable")
	}
	var art InstructionOverlayArtifact
	if err := json.Unmarshal(p.ArtifactJSON, &art); err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "decode instruction overlay artifact", err)
	}
	var result *Proposal
	err := sqlite.RunInTx(ctx, m.store.DB(), func(txCtx context.Context) error {
		base, ok := m.personas.BaseInstructions(art.AgentID)
		if !ok {
			return errf(ErrorCodeNotFound, "persona %q not found", art.AgentID)
		}
		liveDef, ok := m.personas.Lookup(art.AgentID)
		if !ok {
			return errf(ErrorCodeNotFound, "persona %q not found", art.AgentID)
		}
		if liveDef.IsBot() {
			return errf(ErrorCodeProofFailed, "bot persona %q is excluded from live instruction overlays", art.AgentID)
		}
		baseHash := SHA256Hex([]byte(base))
		expectedTarget := SHA256Hex([]byte(baseHash + "|" + liveDef.Fingerprint().SoulSHA256))
		if p.TargetBaseDigest != "" && p.TargetBaseDigest != expectedTarget && p.TargetBaseDigest != baseHash {
			return errf(ErrorCodeStaleTarget, "persona %q instructions changed since proposal proof", art.AgentID)
		}
		if m.workflows != nil {
			pinned, perr := m.workflows.HasActiveRunsPinnedToPersona(txCtx, art.AgentID, liveDef.Fingerprint().SoulSHA256)
			if perr != nil {
				return perr
			}
			if pinned {
				if expectedStatus == StatusDeferredPin && p.PendingPinAction == PinActionPromote {
					result = p
					return nil
				}
				deferred, terr := m.store.TransitionProposal(txCtx, p.ID, expectedStatus, func(cur *Proposal) error {
					cur.Status = StatusDeferredPin
					cur.PendingPinAction = PinActionPromote
					cur.OutcomeNote = "deferred promotion while active workflow run is pinned to persona"
					return nil
				}, actor, surface, "deferred promotion due to active pinned workflow run")
				if terr != nil {
					return terr
				}
				result = deferred
				return nil
			}
		}

		_, previewDef, cerr := m.personas.CloneWithInstructionOverlay(art.AgentID, agent.InstructionOverlay{
			RevisionID:  p.ID,
			OverlayText: art.OverlayText,
			UpdatedAt:   m.now().UTC(),
		})
		if cerr != nil {
			return cerr
		}
		if art.CandidateDigest != "" && previewDef.EvalDigest() != art.CandidateDigest {
			return errf(ErrorCodeStaleTarget, "persona %q candidate eval digest changed since proof", art.AgentID)
		}

		prevOverlay, hasPrev, gerr := m.store.GetActiveOverlay(txCtx, art.AgentID)
		if gerr != nil {
			return gerr
		}
		if m.personaEvals != nil && art.CandidateDigest != "" {
			if rerr := m.personaEvals.RecordCandidatePass(txCtx, art.AgentID, &PersonaEvalGateResult{
				Evaluated:           true,
				Passed:              true,
				EvalDigest:          art.CandidateDigest,
				PolicyCasesTotal:    art.PolicyCasesTotal,
				BehaviorEvaluated:   art.BehaviorEvaluated,
				BehaviorPassed:      art.BehaviorPassed,
				BehaviorCasesTotal:  art.BehaviorCasesTotal,
				BehaviorCasesFailed: art.BehaviorCasesFailed,
				BehaviorScore:       art.BehaviorScore,
			}); rerr != nil {
				return wrapUnexpected(ErrorCodeProofFailed, "record persona eval gate pass", rerr)
			}
		}

		ov, aerr := m.store.ActivateOverlay(txCtx, art.AgentID, p.ID, art.OverlayText, baseHash, previewDef.Fingerprint().SoulSHA256)
		if aerr != nil {
			return aerr
		}
		snap := RollbackSnapshot{
			AgentID:                 art.AgentID,
			PromotedOverlayID:       ov.ID,
			PromotedOverlayRevision: ov.Revision,
			BaseSoulSHA256:          baseHash,
		}
		if hasPrev && prevOverlay != nil {
			snap.PreviousOverlayID = prevOverlay.ID
			snap.PreviousOverlayRevision = prevOverlay.Revision
			snap.PreviousOverlayText = prevOverlay.OverlayText
		}
		snapRaw, merr := marshalJSONRaw(&snap)
		if merr != nil {
			return merr
		}
		promoted, perr := m.markPromoted(txCtx, p.ID, expectedStatus, snapRaw, actor, surface, fmt.Sprintf("activated persona overlay %s rev %d", ov.ID, ov.Revision))
		if perr != nil {
			return perr
		}
		sqlite.OnTxComplete(txCtx, func() {
			_, _ = m.personas.ApplyInstructionOverlay(art.AgentID, agent.InstructionOverlay{
				RevisionID:  ov.ID,
				OverlayText: ov.OverlayText,
				UpdatedAt:   ov.ActivatedAt,
			})
		}, nil)
		result = promoted
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (m *Module) promoteCurationRetireSkill(ctx context.Context, p *Proposal, expectedStatus, actor, surface string) (*Proposal, error) {
	if m.skills == nil {
		return nil, errf(ErrorCodeInvalidArgument, "skill port is unavailable")
	}
	var art CurationArtifact
	if err := json.Unmarshal(p.ArtifactJSON, &art); err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "decode curation artifact", err)
	}
	var result *Proposal
	err := sqlite.RunInTx(ctx, m.store.DB(), func(txCtx context.Context) error {
		cur, found, ferr := m.skills.FindActiveByName(txCtx, art.TargetName)
		if ferr != nil {
			return ferr
		}
		if !found || cur.ID != art.TargetID || (p.TargetBaseDigest != "" && cur.Digest != p.TargetBaseDigest) {
			return errf(ErrorCodeStaleTarget, "skill %q changed before curation retirement", art.TargetID)
		}
		if rerr := m.skills.RetireSkill(txCtx, art.TargetID, art.Reason); rerr != nil {
			return rerr
		}
		snapRaw, merr := marshalJSONRaw(&RollbackSnapshot{
			RetiredSkillID:     art.TargetID,
			RetiredSkillDigest: cur.Digest,
		})
		if merr != nil {
			return merr
		}
		promoted, perr := m.markPromoted(txCtx, p.ID, expectedStatus, snapRaw, actor, surface, "retired stale skill "+art.TargetID)
		if perr != nil {
			return perr
		}
		result = promoted
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (m *Module) promoteCurationRetireRoutine(ctx context.Context, p *Proposal, expectedStatus, actor, surface string) (*Proposal, error) {
	if m.workflows == nil {
		return nil, errf(ErrorCodeInvalidArgument, "workflow port is unavailable")
	}
	var art CurationArtifact
	if err := json.Unmarshal(p.ArtifactJSON, &art); err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "decode curation artifact", err)
	}
	var result *Proposal
	err := sqlite.RunInTx(ctx, m.store.DB(), func(txCtx context.Context) error {
		cur, found, ferr := m.workflows.FindActiveRoutine(txCtx, art.TargetID)
		if ferr != nil {
			return ferr
		}
		if !found || cur.Version != art.TargetVersion || (p.TargetBaseDigest != "" && cur.SpecDigest != p.TargetBaseDigest) {
			return errf(ErrorCodeStaleTarget, "routine %q changed before curation retirement", art.TargetID)
		}
		if rerr := m.workflows.RetireRoutine(txCtx, art.TargetID, art.TargetVersion, art.Reason); rerr != nil {
			return rerr
		}
		snapRaw, merr := marshalJSONRaw(&RollbackSnapshot{
			RetiredRoutineID:      art.TargetID,
			RetiredRoutineVersion: art.TargetVersion,
		})
		if merr != nil {
			return merr
		}
		promoted, perr := m.markPromoted(txCtx, p.ID, expectedStatus, snapRaw, actor, surface, fmt.Sprintf("retired stale routine %s v%d", art.TargetID, art.TargetVersion))
		if perr != nil {
			return perr
		}
		result = promoted
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (m *Module) markPromoted(ctx context.Context, id, expectedStatus string, snapRaw json.RawMessage, actor, surface, detail string) (*Proposal, error) {
	now := m.now().UTC()
	return m.store.TransitionProposal(ctx, id, expectedStatus, func(cur *Proposal) error {
		cur.Status = StatusPromoted
		cur.PendingPinAction = PinActionNone
		cur.RollbackSnapshotJSON = snapRaw
		cur.PromotedAt = now
		cur.OutcomeNote = detail
		return nil
	}, actor, surface, detail)
}

func (m *Module) DecideProposal(ctx context.Context, id, decision, note, actor, surface string) (*Proposal, error) {
	p, err := m.store.GetProposal(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.Status != StatusAwaitingApproval {
		return nil, errf(ErrorCodeConflict, "proposal %q is in status %q, not awaiting_approval", id, p.Status)
	}
	normalized := strings.ToLower(strings.TrimSpace(decision))
	if normalized != "approve" && normalized != "reject" {
		return nil, errf(ErrorCodeInvalidArgument, "decision must be approve or reject")
	}

	var result *Proposal
	err = sqlite.RunInTx(ctx, m.store.DB(), func(txCtx context.Context) error {
		if m.approvals != nil && p.ApprovalTokenID != "" {
			if cerr := m.approvals.CloseCard(txCtx, p.ApprovalTokenID, durable.ApprovalCardStateCancelled, m.now().UTC()); cerr != nil {
				return wrapUnexpected(ErrorCodeStorageUnavailable, "close linked approval card", cerr)
			}
		}
		if normalized == "reject" {
			rejected, terr := m.store.TransitionProposal(txCtx, p.ID, StatusAwaitingApproval, func(cur *Proposal) error {
				cur.Status = StatusRejected
				cur.OutcomeNote = strings.TrimSpace(note)
				return nil
			}, actor, surface, "rejected by owner")
			if terr != nil {
				return terr
			}
			result = rejected
			return nil
		}
		promoted, perr := m.promoteProposal(txCtx, p, StatusAwaitingApproval, actor, surface)
		if perr != nil {
			return perr
		}
		result = promoted
		return nil
	})
	if err != nil {
		return nil, err
	}
	m.notifyPromoted(ctx, result)
	return result, nil
}

func (m *Module) HandleApprovalResolved(ctx context.Context, tokenID, decision, actor, surface string) error {
	p, found, err := m.store.GetProposalByApprovalToken(ctx, tokenID)
	if err != nil || !found {
		return err
	}
	if p.Status != StatusAwaitingApproval {
		return nil
	}
	if durable.IsApprovedDecision(decision) {
		promoted, pErr := m.promoteProposal(ctx, p, StatusAwaitingApproval, actor, surface)
		if pErr != nil {
			return pErr
		}
		m.notifyPromoted(ctx, promoted)
		return nil
	}
	_, err = m.store.TransitionProposal(ctx, p.ID, StatusAwaitingApproval, func(cur *Proposal) error {
		cur.Status = StatusRejected
		cur.OutcomeNote = "rejected via approval card"
		return nil
	}, actor, surface, "rejected via durable approval card")
	return err
}

func (m *Module) HandleApprovalTerminal(ctx context.Context, tokenID, state string) error {
	p, found, err := m.store.GetProposalByApprovalToken(ctx, tokenID)
	if err != nil || !found {
		return err
	}
	if p.Status != StatusAwaitingApproval {
		return nil
	}
	targetStatus := StatusExpired
	if state == durable.ApprovalCardStateCancelled {
		targetStatus = StatusRejected
	}
	_, err = m.store.TransitionProposal(ctx, p.ID, StatusAwaitingApproval, func(cur *Proposal) error {
		cur.Status = targetStatus
		cur.OutcomeNote = "approval card " + state
		return nil
	}, "system", "approval_card", "approval card reached terminal state "+state)
	return err
}

func (m *Module) UndoProposal(ctx context.Context, id, reason, actor, surface string) (*Proposal, error) {
	if strings.TrimSpace(reason) == "" {
		return nil, errf(ErrorCodeInvalidArgument, "undo reason must not be empty")
	}
	p, err := m.store.GetProposal(ctx, id)
	if err != nil {
		return nil, err
	}
	expectedStatus := StatusPromoted
	if p.Status == StatusDeferredPin && p.PendingPinAction == PinActionRollback {
		expectedStatus = StatusDeferredPin
	} else if p.Status != StatusPromoted {
		return nil, errf(ErrorCodeConflict, "proposal %q cannot be undone from status %q", id, p.Status)
	}

	var snap RollbackSnapshot
	if len(p.RollbackSnapshotJSON) > 0 {
		if err := json.Unmarshal(p.RollbackSnapshotJSON, &snap); err != nil {
			return nil, wrapErr(ErrorCodeStorageUnavailable, "decode rollback snapshot", err)
		}
	}

	var result *Proposal
	err = sqlite.RunInTx(ctx, m.store.DB(), func(txCtx context.Context) error {
		switch p.Kind {
		case KindSkillCreate, KindSkillUpdate:
			if m.skills == nil {
				return errf(ErrorCodeInvalidArgument, "skill port is unavailable")
			}
			var art SkillArtifact
			if uerr := json.Unmarshal(p.ArtifactJSON, &art); uerr != nil {
				return wrapErr(ErrorCodeStorageUnavailable, "decode skill artifact", uerr)
			}
			cur, found, ferr := m.skills.FindActiveByName(txCtx, art.Name)
			if ferr != nil {
				return ferr
			}
			if !found || cur.ID != snap.PromotedSkillID {
				return errf(ErrorCodeStaleTarget, "skill %q is no longer at promoted revision %q", art.Name, snap.PromotedSkillID)
			}
			if snap.PreviousSkillID != "" {
				if rerr := m.skills.RestoreSkill(txCtx, snap.PromotedSkillID, snap.PreviousSkillID, snap.PreviousSkillDigest, reason); rerr != nil {
					return rerr
				}
			} else {
				if rerr := m.skills.RetireSkill(txCtx, snap.PromotedSkillID, reason); rerr != nil {
					return rerr
				}
			}

		case KindRoutineCreate, KindRoutineUpdate:
			if m.workflows == nil {
				return errf(ErrorCodeInvalidArgument, "workflow port is unavailable")
			}
			cur, found, ferr := m.workflows.FindActiveRoutine(txCtx, snap.PromotedRoutineID)
			if ferr != nil {
				return ferr
			}
			if !found || cur.Version != snap.PromotedRoutineVersion {
				return errf(ErrorCodeStaleTarget, "routine %q is no longer at promoted version %d", snap.PromotedRoutineID, snap.PromotedRoutineVersion)
			}
			if rerr := m.workflows.RetireRoutine(txCtx, snap.PromotedRoutineID, snap.PromotedRoutineVersion, reason); rerr != nil {
				return rerr
			}
			if snap.PreviousRoutineVersion > 0 {
				if rerr := m.workflows.RestoreRoutine(txCtx, snap.PromotedRoutineID, snap.PreviousRoutineVersion); rerr != nil {
					return rerr
				}
			}

		case KindInstructionOverlay:
			if m.personas == nil {
				return errf(ErrorCodeInvalidArgument, "persona port is unavailable")
			}
			activeOv, found, gerr := m.store.GetActiveOverlay(txCtx, snap.AgentID)
			if gerr != nil {
				return gerr
			}
			if !found || activeOv.ID != snap.PromotedOverlayID {
				return errf(ErrorCodeStaleTarget, "persona %q active overlay no longer matches promoted overlay %q", snap.AgentID, snap.PromotedOverlayID)
			}
			liveDef, ok := m.personas.Lookup(snap.AgentID)
			if !ok {
				return errf(ErrorCodeNotFound, "persona %q not found", snap.AgentID)
			}
			if m.workflows != nil {
				pinned, perr := m.workflows.HasActiveRunsPinnedToPersona(txCtx, snap.AgentID, liveDef.Fingerprint().SoulSHA256)
				if perr != nil {
					return perr
				}
				if pinned {
					if expectedStatus == StatusDeferredPin && p.PendingPinAction == PinActionRollback {
						result = p
						return nil
					}
					deferred, terr := m.store.TransitionProposal(txCtx, p.ID, expectedStatus, func(cur *Proposal) error {
						cur.Status = StatusDeferredPin
						cur.PendingPinAction = PinActionRollback
						cur.OutcomeNote = reason
						return nil
					}, actor, surface, "deferred rollback due to active pinned workflow run")
					if terr != nil {
						return terr
					}
					result = deferred
					return nil
				}
			}
			if snap.PreviousOverlayID != "" {
				restored, rerr := m.store.RestoreOverlayRevision(txCtx, snap.AgentID, snap.PromotedOverlayID, snap.PreviousOverlayID)
				if rerr != nil {
					return rerr
				}
				sqlite.OnTxComplete(txCtx, func() {
					_, _ = m.personas.ApplyInstructionOverlay(snap.AgentID, agent.InstructionOverlay{
						RevisionID:  restored.ID,
						OverlayText: restored.OverlayText,
						UpdatedAt:   restored.ActivatedAt,
					})
				}, nil)
			} else {
				if derr := m.store.DeactivateActiveOverlay(txCtx, snap.AgentID, snap.PromotedOverlayID); derr != nil {
					return derr
				}
				sqlite.OnTxComplete(txCtx, func() {
					_, _ = m.personas.ClearInstructionOverlay(snap.AgentID)
				}, nil)
			}

		case KindCurationRetireSkill:
			if m.skills == nil {
				return errf(ErrorCodeInvalidArgument, "skill port is unavailable")
			}
			if rerr := m.skills.RestoreSkill(txCtx, "", snap.RetiredSkillID, snap.RetiredSkillDigest, reason); rerr != nil {
				return rerr
			}

		case KindCurationRetireRout:
			if m.workflows == nil {
				return errf(ErrorCodeInvalidArgument, "workflow port is unavailable")
			}
			if rerr := m.workflows.RestoreRoutine(txCtx, snap.RetiredRoutineID, snap.RetiredRoutineVersion); rerr != nil {
				return rerr
			}

		default:
			return errf(ErrorCodeConflict, "proposal kind %q cannot be undone", p.Kind)
		}

		var evalCaseID string
		if m.evals != nil {
			caseID, perr := m.evals.ProposeCase(txCtx, &ProposeEvalCaseInput{
				LimitationID: p.LimitationID,
				Title:        "Regression guard after undo of " + p.TargetKey,
				PersonaID:    snap.AgentID,
				Prompt:       fmt.Sprintf("Verify behavior after rolling back proposal %s (%s): %s", p.ID, p.Title, reason),
				Expectation:  "Avoid regression that caused rollback: " + reason,
			})
			if perr == nil && caseID != "" {
				evalCaseID = caseID
				if m.limitations != nil && p.LimitationID != "" {
					_ = m.limitations.LinkEvalCase(txCtx, p.LimitationID, caseID)
				}
			}
		}

		now := m.now().UTC()
		rolledBack, terr := m.store.TransitionProposal(txCtx, p.ID, expectedStatus, func(cur *Proposal) error {
			cur.Status = StatusRolledBack
			cur.PendingPinAction = PinActionNone
			cur.UndoneAt = now
			cur.OutcomeNote = reason
			if evalCaseID != "" {
				cur.ProposedEvalCaseID = evalCaseID
			}
			return nil
		}, actor, surface, "rolled back promoted proposal")
		if terr != nil {
			return terr
		}
		result = rolledBack
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
