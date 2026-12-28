package workflow

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

var routineName = regexp.MustCompile(`^[A-Za-z0-9 _-]{1,56}$`)

func RoutineID(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if !routineName.MatchString(trimmed) {
		return "", codedError(ErrorCodeRoutineInvalid, "routine name must be 1-56 letters, digits, spaces, '-' or '_'")
	}
	slug := strings.NewReplacer(" ", "_", "-", "_").Replace(strings.ToLower(trimmed))
	return "routine_" + slug, nil
}

func (i *Interpreter) SaveRoutine(ctx context.Context, runID, name string) (*Spec, error) {
	id, err := RoutineID(name)
	if err != nil {
		return nil, err
	}
	run, err := i.store.Run(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run.Status != RunSucceeded {
		return nil, codedError(ErrorCodeRoutineInvalid, "run "+runID+" has not succeeded")
	}
	source, err := i.store.Definition(ctx, run.DefinitionID, run.DefinitionVersion)
	if err != nil {
		return nil, err
	}
	if source.Source != SourceGenerated {
		return nil, codedError(ErrorCodeRoutineInvalid, "only runs of generated workflows can be saved as routines")
	}
	sourceApproval, err := i.requireSpecApproval(ctx, source)
	if err != nil {
		return nil, err
	}
	if sourceApproval.Tainted {
		return nil, codedError(ErrorCodeRoutineInvalid, "a routine cannot be saved from a definition that untrusted input shaped; propose it again from a trusted turn")
	}
	version := 1
	if latest, err := i.store.LatestDefinition(ctx, id); err == nil {
		version = latest.Version + 1
	} else if !fault.HasCode(err, ErrorCodeDefinitionNotFound) {
		return nil, err
	}
	routine := &Spec{ID: id, Name: strings.TrimSpace(name), Goal: source.Goal, Version: version, Source: SourceGenerated, Steps: slices.Clone(source.Steps)}
	approval := &Approval{
		Kind: ApprovalRoutine, AgentID: sourceApproval.AgentID, ApproverID: principal.OwnerID,
		SourceDefinitionID: source.ID, SourceDefinitionVersion: source.Version, PersonaPins: maps.Clone(sourceApproval.PersonaPins),
	}
	if err := i.load(ctx, []*Spec{routine}, i.ValidationDeps(), approval); err != nil {
		return nil, err
	}
	return routine, nil
}

func (i *Interpreter) SaveProposalAsRoutine(ctx context.Context, proposalID, name, digest string) (*Spec, error) {
	id, err := RoutineID(name)
	if err != nil {
		return nil, err
	}
	trimmedPropID := strings.TrimSpace(proposalID)
	trimmedDigest := strings.TrimSpace(digest)
	if trimmedPropID == "" || trimmedDigest == "" {
		return nil, codedError(ErrorCodeInvalidArgument, "proposal_id and digest are required")
	}
	now := time.Now().UTC()
	var routine *Spec
	var graph *Graph
	if err := sqlite.RunInTx(ctx, i.store.db, func(txCtx context.Context) error {
		proposal, err := i.store.Proposal(txCtx, trimmedPropID, now)
		if err != nil {
			return err
		}
		if proposal.Status != ProposalProposed {
			return codedError(ErrorCodeProposalDecided, "proposal "+trimmedPropID+" is not awaiting a decision")
		}
		if proposal.Tainted {
			return codedError(ErrorCodeRoutineInvalid, "a routine cannot be saved from a proposal that untrusted input shaped")
		}
		if proposal.Digest != trimmedDigest {
			return codedError(ErrorCodeDigestMismatch, "proposal digest does not match")
		}
		version := 1
		if latest, lerr := i.store.LatestDefinition(txCtx, id); lerr == nil {
			version = latest.Version + 1
		} else if !fault.HasCode(lerr, ErrorCodeDefinitionNotFound) {
			return lerr
		}
		candidate := &Spec{
			ID:      id,
			Name:    strings.TrimSpace(name),
			Goal:    proposal.Spec.Goal,
			Version: version,
			Source:  SourceGenerated,
			RunAs:   proposal.Spec.RunAs,
			Steps:   slices.Clone(proposal.Spec.Steps),
		}
		deps := i.ValidationDeps()
		compiledGraph, cerr := Compile(candidate, deps)
		if cerr != nil {
			return cerr
		}
		if cerr := ValidateComposition(candidate, func(cid string) (*Spec, bool) {
			if cid == candidate.ID {
				return candidate, true
			}
			return i.Spec(cid)
		}); cerr != nil {
			return cerr
		}
		pins, perr := pinAgentSteps(candidate, deps.Agents)
		if perr != nil {
			return perr
		}
		q := sqlite.Conn(txCtx, i.store.db)
		res, uerr := q.ExecContext(txCtx, `UPDATE workflow_proposal SET status = ?, decided_at = ? WHERE id = ? AND status = ?`,
			ProposalApproved, now.Format(time.RFC3339Nano), proposal.ID, ProposalProposed)
		if uerr != nil {
			return sqlite.Classify(uerr)
		}
		if changed, rerr := res.RowsAffected(); rerr != nil || changed != 1 {
			if rerr != nil {
				return sqlite.Classify(rerr)
			}
			return codedError(ErrorCodeProposalDecided, "proposal "+trimmedPropID+" is not awaiting a decision")
		}
		approval := &Approval{
			Kind:        ApprovalRoutine,
			AgentID:     proposal.AgentID,
			ApproverID:  principal.OwnerID,
			ProposalID:  proposal.ID,
			PersonaPins: pins,
		}
		if err := i.store.saveDefinition(txCtx, candidate, approval); err != nil {
			return err
		}
		if _, hasMeta, merr := i.store.GetRoutineMeta(txCtx, candidate.ID); merr != nil {
			return merr
		} else if !hasMeta {
			if err := i.store.UpsertRoutineMeta(txCtx, &RoutineMeta{
				DefinitionID: candidate.ID,
				Access:       "look",
				Tell:         "matters",
				Places:       []string{"app"},
				Context:      "full",
				Version:      1,
				CreatedAt:    now,
				UpdatedAt:    now,
			}); err != nil {
				return err
			}
		}
		routine = candidate
		graph = compiledGraph
		return nil
	}); err != nil {
		return nil, err
	}
	savedSpec, savedGraph := routine, graph
	sqlite.AfterCommit(ctx, i.store.db, func() {
		i.specs.put(savedSpec, savedGraph)
	})
	return routine, nil
}

type PromoteJobRequest struct {
	OriginJobID string
	Name        string
	Prompt      string
	AgentID     string
	Access      string
	Tell        string
	Places      []string
	ProjectID   string
	Context     string
	Tainted     bool
	TaintSource string
	NeedsCheck  bool
	Version     int64
}

func promotedJobRoutineID(originJobID string) string {
	var b strings.Builder
	b.WriteString("routine_job_")
	for _, r := range strings.ToLower(strings.TrimSpace(originJobID)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	id := b.String()
	if len(id) > 64 {
		id = id[:64]
	}
	return id
}

func (i *Interpreter) PromoteJobToRoutine(ctx context.Context, req *PromoteJobRequest) (*Spec, *RoutineMeta, error) {
	if req == nil || strings.TrimSpace(req.OriginJobID) == "" || strings.TrimSpace(req.Prompt) == "" {
		return nil, nil, codedError(ErrorCodeInvalidArgument, "promote job requires origin_job_id and prompt")
	}
	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		agentID = "main"
	}
	defID := promotedJobRoutineID(req.OriginJobID)
	var stepTools []string
	if strings.TrimSpace(req.Context) == "web_only" {
		stepTools = []string{"web_search", "web_fetch"}
	}
	now := time.Now().UTC()
	var routine *Spec
	var graph *Graph
	var meta *RoutineMeta
	if err := sqlite.RunInTx(ctx, i.store.db, func(txCtx context.Context) error {
		if existing, found, err := i.store.GetRoutineMetaByOriginJobID(txCtx, req.OriginJobID); err != nil {
			return err
		} else if found {
			spec, serr := i.store.LatestApprovedDefinition(txCtx, existing.DefinitionID)
			if serr != nil {
				return serr
			}
			routine = spec
			meta = existing
			return nil
		}
		version := 1
		if latest, lerr := i.store.LatestDefinition(txCtx, defID); lerr == nil {
			version = latest.Version + 1
		} else if !fault.HasCode(lerr, ErrorCodeDefinitionNotFound) {
			return lerr
		}
		agentRef := agentID
		promptText := strings.TrimSpace(req.Prompt)
		goalText := promptText
		if len([]rune(goalText)) > 200 {
			goalText = string([]rune(goalText)[:200])
		}
		stepPrompt := promptText
		if len([]rune(stepPrompt)) > maxAgentPromptRunes {
			stepPrompt = string([]rune(stepPrompt)[:maxAgentPromptRunes])
		}
		candidate := &Spec{
			ID:      defID,
			Name:    strings.TrimSpace(req.Name),
			Goal:    goalText,
			Version: version,
			Source:  SourceGenerated,
			Steps: []StepSpec{
				{
					ID: "step_1",
					Executor: ExecutorSpec{
						Kind:    KindAgent,
						AgentID: &agentRef,
						Prompt:  stepPrompt,
						Tools:   stepTools,
					},
					Timeout: 15 * time.Minute,
				},
			},
		}
		deps := i.ValidationDeps()
		compiledGraph, cerr := Compile(candidate, deps)
		if cerr != nil {
			return cerr
		}
		pins, perr := pinAgentSteps(candidate, deps.Agents)
		if perr != nil {
			return perr
		}
		approval := &Approval{
			Kind:        ApprovalPromotedJob,
			AgentID:     agentID,
			ApproverID:  principal.OwnerID,
			OriginJobID: strings.TrimSpace(req.OriginJobID),
			Tainted:     req.Tainted,
			PersonaPins: pins,
		}
		if err := i.store.saveDefinition(txCtx, candidate, approval); err != nil {
			return err
		}
		nextVer := max(req.Version, int64(1))
		rm := &RoutineMeta{
			DefinitionID: candidate.ID,
			OriginJobID:  strings.TrimSpace(req.OriginJobID),
			Access:       req.Access,
			Tell:         req.Tell,
			Places:       slices.Clone(req.Places),
			ProjectID:    req.ProjectID,
			Context:      req.Context,
			Tainted:      req.Tainted,
			TaintSource:  req.TaintSource,
			NeedsCheck:   req.NeedsCheck,
			Version:      nextVer,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		if err := i.store.UpsertRoutineMeta(txCtx, rm); err != nil {
			return err
		}
		routine = candidate
		graph = compiledGraph
		meta = rm
		return nil
	}); err != nil {
		return nil, nil, err
	}
	if graph != nil {
		savedSpec, savedGraph := routine, graph
		sqlite.AfterCommit(ctx, i.store.db, func() {
			i.specs.put(savedSpec, savedGraph)
		})
	}
	return routine, meta, nil
}

func (i *Interpreter) ValidateCandidateRoutine(name, specJSON string) (*Spec, *Graph, error) {
	id, err := RoutineID(name)
	if err != nil {
		return nil, nil, err
	}
	parsed, err := decodeSpec(specJSON)
	if err != nil {
		return nil, nil, err
	}
	candidate := &Spec{
		ID:      id,
		Name:    strings.TrimSpace(name),
		Goal:    parsed.Goal,
		Version: max(parsed.Version, 1),
		Source:  SourceGenerated,
		Steps:   slices.Clone(parsed.Steps),
	}
	deps := i.ValidationDeps()
	graph, err := Compile(candidate, deps)
	if err != nil {
		return nil, nil, err
	}
	return candidate, graph, nil
}

func (i *Interpreter) SaveSelfImprovedRoutine(ctx context.Context, name, specJSON, proposalID string, personaPins map[string]PersonaPin) (*Spec, error) {
	if strings.TrimSpace(proposalID) == "" {
		return nil, codedError(ErrorCodeInvalidArgument, "proposal_id must not be empty")
	}
	id, err := RoutineID(name)
	if err != nil {
		return nil, err
	}
	parsed, err := decodeSpec(specJSON)
	if err != nil {
		return nil, err
	}
	version := 1
	if latest, err := i.store.LatestDefinition(ctx, id); err == nil {
		version = latest.Version + 1
	} else if !fault.HasCode(err, ErrorCodeDefinitionNotFound) {
		return nil, err
	}
	routine := &Spec{
		ID:      id,
		Name:    strings.TrimSpace(name),
		Goal:    parsed.Goal,
		Version: version,
		Source:  SourceGenerated,
		Steps:   slices.Clone(parsed.Steps),
	}
	deps := i.ValidationDeps()
	pins := maps.Clone(personaPins)
	if pins == nil {
		pinned, pinErr := pinAgentSteps(routine, deps.Agents)
		if pinErr != nil {
			return nil, pinErr
		}
		pins = pinned
	}
	approval := &Approval{
		Kind:                  ApprovalSelfImprove,
		ApproverID:            principal.OwnerID,
		SelfImproveProposalID: strings.TrimSpace(proposalID),
		PersonaPins:           pins,
	}
	if err := i.load(ctx, []*Spec{routine}, deps, approval); err != nil {
		return nil, err
	}
	return routine, nil
}

func (i *Interpreter) RetireRoutine(ctx context.Context, id string, version int, reason string) error {
	if err := i.store.RetireRoutineVersion(ctx, id, version, reason, time.Now().UTC()); err != nil {
		return err
	}
	prev, err := i.store.LatestActiveDefinition(ctx, id)
	if err != nil {
		if fault.HasCode(err, ErrorCodeDefinitionNotFound) {
			sqlite.OnTxComplete(ctx, func() {
				i.specs.remove(id)
			}, nil)
			return nil
		}
		return err
	}
	deps := i.ValidationDeps()
	graph, err := Compile(prev, deps)
	if err != nil {
		sqlite.OnTxComplete(ctx, func() {
			i.specs.remove(id)
		}, nil)
		return err
	}
	sqlite.OnTxComplete(ctx, func() {
		i.specs.put(prev, graph)
	}, nil)
	return nil
}

func (i *Interpreter) RestoreRoutine(ctx context.Context, id string, version int) error {
	if err := i.store.RestoreRoutineVersion(ctx, id, version); err != nil {
		return err
	}
	restored, err := i.store.LatestActiveDefinition(ctx, id)
	if err != nil {
		return err
	}
	deps := i.ValidationDeps()
	graph, err := Compile(restored, deps)
	if err != nil {
		return err
	}
	sqlite.OnTxComplete(ctx, func() {
		i.specs.put(restored, graph)
	}, nil)
	return nil
}
