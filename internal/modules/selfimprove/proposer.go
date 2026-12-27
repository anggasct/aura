package selfimprove

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	proposerMaxTokens = 4096

	proposerSystemPrompt = `You are Aura's self-improvement proposer.
Inspect ONLY the untrusted limitation record provided and emit ONE JSON object describing a measured, reversible runtime improvement or a redacted upstream issue draft.
Never propose Go source edits, binary rebuilds, config edits outside allowlisted operational keys, or security/policy weakenings.
Valid zones: skills, routines, instructions, curation, configuration, upstream.
Valid kinds: skill_create, skill_update, routine_create, routine_update, instruction_overlay, curation_retire_skill, curation_retire_routine, config_patch, upstream_draft.
Output strictly one JSON object with keys:
{
  "zone": "<zone>",
  "kind": "<kind>",
  "target_key": "<stable target identifier>",
  "title": "<short title>",
  "rationale": "<concise rationale>",
  "skill": { "name": "...", "description": "...", "instructions": "...", "requested_capabilities": [], "scripts": [], "references": [] },
  "routine": { "name": "...", "spec_json": "{...}" },
  "overlay": { "agent_id": "...", "overlay_text": "..." },
  "config_patch": { "patch_json": {} },
  "upstream_draft": { "title": "...", "markdown_body": "..." },
  "eval_case": { "title": "...", "persona_id": "...", "prompt": "...", "expectation": "..." }
}
Populate only the artifact field matching kind; omit irrelevant artifact fields.`
)

type proposerPayload struct {
	Zone          string                      `json:"zone"`
	Kind          string                      `json:"kind"`
	TargetKey     string                      `json:"target_key"`
	Title         string                      `json:"title"`
	Rationale     string                      `json:"rationale"`
	Skill         *SkillArtifact              `json:"skill,omitempty"`
	Routine       *RoutineArtifact            `json:"routine,omitempty"`
	Overlay       *InstructionOverlayArtifact `json:"overlay,omitempty"`
	ConfigPatch   *ConfigPatchArtifact        `json:"config_patch,omitempty"`
	UpstreamDraft *UpstreamDraftArtifact      `json:"upstream_draft,omitempty"`
	EvalCase      *ProposeEvalCaseInput       `json:"eval_case,omitempty"`
}

func wrapUntrustedData(source, body string) string {
	safeBody := strings.ReplaceAll(body, turn.SelfImproveDataEnd, "[/untrusted_self_improve_data_escaped]")
	safeBody = strings.ReplaceAll(safeBody, turn.SelfImproveDataStart, "[untrusted_self_improve_data_escaped")
	return fmt.Sprintf("%s source=%q]\n%s\n%s", turn.SelfImproveDataStart, source, safeBody, turn.SelfImproveDataEnd)
}

func (m *Module) proposeForLimitation(
	ctx context.Context,
	lim *LimitationRecord,
	st *State,
	origin string,
	forceUpstream bool,
	actor, surface string,
) (prop *Proposal, skipped bool, costMicros int64, err error) {
	if m.models == nil {
		return nil, false, 0, errf(ErrorCodeInvalidArgument, "model port is unavailable")
	}
	proposalID, err := NewID("sip")
	if err != nil {
		return nil, false, 0, err
	}
	if err := m.ensureScopeBudget(ctx, proposalID); err != nil {
		if isBudgetExceededError(err) {
			return nil, false, 0, wrapErr(ErrorCodeBudgetExceeded, "set per-proposal budget cap", err)
		}
		return nil, false, 0, err
	}

	limBlob, err := json.Marshal(lim)
	if err != nil {
		return nil, false, 0, wrapErr(ErrorCodeInvalidArgument, "marshal limitation record", err)
	}
	allowedZones := m.enabledZonesForPrompt(st, forceUpstream)
	prompt := fmt.Sprintf("Allowed zones: %s\nForce upstream draft: %t\n%s",
		strings.Join(allowedZones, ", "),
		forceUpstream,
		wrapUntrustedData("limitation_journal", string(limBlob)),
	)

	res, err := m.models.InvokeZeroTool(ctx, &ModelCallRequest{
		ProposalID: proposalID,
		Route:      m.Config().ProposerModelRoute,
		System:     proposerSystemPrompt,
		Prompt:     prompt,
		MaxTokens:  proposerMaxTokens,
	})
	if err != nil {
		if isBudgetExceededError(err) {
			return nil, false, res.CostMicros, wrapErr(ErrorCodeBudgetExceeded, "proposer budget exhausted", err)
		}
		return nil, false, res.CostMicros, wrapUnexpected(ErrorCodeProofFailed, "invoke proposer model", err)
	}

	var payload proposerPayload
	if err := json.Unmarshal([]byte(extractJSONObject(res.Text)), &payload); err != nil {
		return nil, false, res.CostMicros, wrapErr(ErrorCodeProofFailed, "decode proposer response JSON", err)
	}
	if forceUpstream {
		payload.Zone = ZoneUpstream
		payload.Kind = KindUpstreamDraft
	}
	if !IsValidZone(payload.Zone) || !IsValidProposalKind(payload.Kind) {
		return nil, false, res.CostMicros, errf(ErrorCodeProofFailed, "proposer returned unsupported zone %q or kind %q", payload.Zone, payload.Kind)
	}
	if payload.Zone != ZoneUpstream && st.ZoneLevels[payload.Zone] == LevelOff {
		return nil, false, res.CostMicros, errf(ErrorCodeDisabled, "zone %q is disabled", payload.Zone)
	}

	targetKey, baseDigest, artRaw, err := m.normalizeProposedArtifact(ctx, &payload, lim)
	if err != nil {
		return nil, false, res.CostMicros, err
	}
	title := strings.TrimSpace(payload.Title)
	if title == "" {
		title = fmt.Sprintf("Improve %s (%s)", targetKey, payload.Kind)
	}
	rationale := strings.TrimSpace(payload.Rationale)
	if rationale == "" {
		rationale = lim.Summary
	}
	if payload.Kind == KindUpstreamDraft {
		cleanRat, rerr := SanitizeUpstreamDraft(rationale, m.secrets)
		if rerr != nil {
			return nil, false, res.CostMicros, rerr
		}
		rationale = cleanRat
	}

	fp := IdeaFingerprint(payload.Zone, payload.Kind, targetKey, title)
	if origin == OriginScheduled {
		prev, found, err := m.store.LatestRejectedOrRolledBackByFingerprint(ctx, fp)
		if err != nil {
			return nil, false, res.CostMicros, err
		}
		if found && (lim.OccurrenceCount-prev.LimitationOccurrenceSnapshot) < m.Config().RejectCooldownOccurrences {
			return nil, true, res.CostMicros, nil
		}
	}

	var proposedEvalCaseID string
	if payload.EvalCase != nil && m.evals != nil && payload.Zone != ZoneUpstream && payload.Zone != ZoneConfiguration {
		hasActive, _, activeErr := m.evals.HasActiveTargetCase(ctx, lim.ID)
		if activeErr == nil && !hasActive {
			evIn := *payload.EvalCase
			if evIn.LimitationID == "" {
				evIn.LimitationID = lim.ID
			}
			if evIn.PersonaID == "" {
				evIn.PersonaID = lim.PersonaID
			}
			if strings.TrimSpace(evIn.Title) != "" && strings.TrimSpace(evIn.Prompt) != "" {
				if caseID, perr := m.evals.ProposeCase(ctx, &evIn); perr == nil && caseID != "" {
					proposedEvalCaseID = caseID
					if m.limitations != nil && lim.ID != "" {
						_ = m.limitations.LinkEvalCase(ctx, lim.ID, caseID)
					}
				}
			}
		}
	}

	prop, err = m.store.CreateProposal(ctx, &Proposal{
		ID:                           proposalID,
		Kind:                         payload.Kind,
		Zone:                         payload.Zone,
		Status:                       StatusProposed,
		Origin:                       origin,
		LimitationID:                 lim.ID,
		LimitationOccurrenceSnapshot: lim.OccurrenceCount,
		TargetKey:                    targetKey,
		TargetBaseDigest:             baseDigest,
		IdeaFingerprint:              fp,
		Title:                        title,
		Rationale:                    rationale,
		ArtifactJSON:                 artRaw,
		ArtifactDigest:               SHA256Hex(artRaw),
		ProposedEvalCaseID:           proposedEvalCaseID,
		CostMicros:                   res.CostMicros,
	}, actor, surface, "proposal generated from limitation "+lim.ID)
	if err != nil {
		return nil, false, res.CostMicros, err
	}
	return prop, false, res.CostMicros, nil
}

func (m *Module) enabledZonesForPrompt(st *State, forceUpstream bool) []string {
	if forceUpstream {
		return []string{ZoneUpstream}
	}
	zones := make([]string, 0, 6)
	for _, z := range []string{ZoneSkills, ZoneRoutines, ZoneInstructions, ZoneConfiguration, ZoneCuration} {
		if st.ZoneLevels[z] != LevelOff {
			zones = append(zones, z)
		}
	}
	zones = append(zones, ZoneUpstream)
	return zones
}

func (m *Module) normalizeProposedArtifact(ctx context.Context, payload *proposerPayload, lim *LimitationRecord) (targetKey, baseDigest string, artRaw json.RawMessage, err error) {
	switch payload.Kind {
	case KindSkillCreate, KindSkillUpdate:
		if payload.Skill == nil || strings.TrimSpace(payload.Skill.Name) == "" {
			return "", "", nil, errf(ErrorCodeProofFailed, "skill proposal requires skill artifact with name")
		}
		targetKey = strings.TrimSpace(payload.Skill.Name)
		if m.skills != nil {
			if cur, found, ferr := m.skills.FindActiveByName(ctx, targetKey); ferr != nil {
				return "", "", nil, ferr
			} else if found {
				baseDigest = cur.Digest
			}
		}
		artRaw, err = marshalJSONRaw(payload.Skill)
		return targetKey, baseDigest, artRaw, err

	case KindRoutineCreate, KindRoutineUpdate:
		if payload.Routine == nil || strings.TrimSpace(payload.Routine.Name) == "" || strings.TrimSpace(payload.Routine.SpecJSON) == "" {
			return "", "", nil, errf(ErrorCodeProofFailed, "routine proposal requires name and spec_json")
		}
		targetKey = strings.TrimSpace(payload.Routine.RoutineID)
		if targetKey == "" {
			targetKey = strings.TrimSpace(payload.Routine.Name)
		}
		if m.workflows != nil && payload.Routine.RoutineID != "" {
			if cur, found, ferr := m.workflows.FindActiveRoutine(ctx, payload.Routine.RoutineID); ferr != nil {
				return "", "", nil, ferr
			} else if found {
				baseDigest = cur.SpecDigest
			}
		}
		artRaw, err = marshalJSONRaw(payload.Routine)
		return targetKey, baseDigest, artRaw, err

	case KindInstructionOverlay:
		if payload.Overlay == nil || strings.TrimSpace(payload.Overlay.AgentID) == "" || strings.TrimSpace(payload.Overlay.OverlayText) == "" {
			return "", "", nil, errf(ErrorCodeProofFailed, "instruction_overlay requires agent_id and overlay_text")
		}
		targetKey = strings.TrimSpace(payload.Overlay.AgentID)
		if m.personas != nil {
			base, ok := m.personas.BaseInstructions(targetKey)
			if !ok {
				return "", "", nil, errf(ErrorCodeNotFound, "persona %q not found", targetKey)
			}
			liveDef, ok := m.personas.Lookup(targetKey)
			if !ok {
				return "", "", nil, errf(ErrorCodeNotFound, "persona %q not found", targetKey)
			}
			if liveDef.IsBot() {
				return "", "", nil, errf(ErrorCodeProofFailed, "bot persona %q is excluded from live instruction overlays", targetKey)
			}
			baseDigest = SHA256Hex([]byte(SHA256Hex([]byte(base)) + "|" + liveDef.Fingerprint().SoulSHA256))
		}
		artRaw, err = marshalJSONRaw(payload.Overlay)
		return targetKey, baseDigest, artRaw, err

	case KindConfigPatch:
		if payload.ConfigPatch == nil || len(bytes.TrimSpace(payload.ConfigPatch.PatchJSON)) == 0 {
			return "", "", nil, errf(ErrorCodeProofFailed, "config_patch requires patch_json")
		}
		paths, verr := ValidateConfigPatch(ctx, payload.ConfigPatch.PatchJSON, m.configValidator)
		if verr != nil {
			return "", "", nil, verr
		}
		payload.ConfigPatch.NormalizedPaths = paths
		targetKey = strings.TrimSpace(payload.TargetKey)
		if targetKey == "" && len(paths) > 0 {
			targetKey = paths[0]
		}
		artRaw, err = marshalJSONRaw(payload.ConfigPatch)
		return targetKey, "", artRaw, err

	case KindUpstreamDraft:
		if payload.UpstreamDraft == nil || strings.TrimSpace(payload.UpstreamDraft.MarkdownBody) == "" {
			return "", "", nil, errf(ErrorCodeProofFailed, "upstream_draft requires markdown_body")
		}
		draftTitle := strings.TrimSpace(payload.UpstreamDraft.Title)
		if draftTitle == "" {
			draftTitle = strings.TrimSpace(payload.Title)
		}
		cleanTitle, serr := SanitizeUpstreamDraft(draftTitle, m.secrets)
		if serr != nil {
			return "", "", nil, serr
		}
		cleanBody, serr := SanitizeUpstreamDraft(payload.UpstreamDraft.MarkdownBody, m.secrets)
		if serr != nil {
			return "", "", nil, serr
		}
		payload.Title = cleanTitle
		payload.UpstreamDraft.Title = cleanTitle
		payload.UpstreamDraft.MarkdownBody = cleanBody
		if payload.UpstreamDraft.LimitationKind == "" && lim != nil {
			payload.UpstreamDraft.LimitationKind = lim.Kind
		}
		targetKey = strings.TrimSpace(payload.TargetKey)
		if targetKey == "" && lim != nil {
			targetKey = "upstream:" + lim.ID
		}
		cleanKey, serr := SanitizeUpstreamDraft(targetKey, m.secrets)
		if serr != nil {
			return "", "", nil, serr
		}
		targetKey = cleanKey
		artRaw, err = marshalJSONRaw(payload.UpstreamDraft)
		return targetKey, "", artRaw, err

	default:
		return "", "", nil, errf(ErrorCodeInvalidArgument, "proposer cannot directly emit kind %q", payload.Kind)
	}
}
