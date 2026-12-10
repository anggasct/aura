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
