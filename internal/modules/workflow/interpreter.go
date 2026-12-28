package workflow

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
)

func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

const HandlerName = "workflow"

type Driver int

const (
	DriverSerial Driver = iota
	DriverConcurrent
)

type HaltGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type Options struct {
	MaxConcurrentSteps int
	HandlerName        string
	Driver             Driver
	AgentSteps         AgentStepRunner
	Tools              ToolRunner
	Artifacts          ArtifactSink
	Approvals          ApprovalRequester
	HaltGate           HaltGate
	Logger             logger
	GeneratedBudget    Budget
}

type logger interface {
	InfoContext(ctx context.Context, msg string, args ...any)
	WarnContext(ctx context.Context, msg string, args ...any)
}

type Interpreter struct {
	store      *Store
	durable    durable.Runtime
	specs      *definitionRegistry
	options    *Options
	inflight   chan struct{}
	depsMu     sync.Mutex
	agentMu    sync.RWMutex
	deps       ValidationDeps
	writeMu    sync.Mutex
	defGatesMu sync.Mutex
	defGates   map[string]chan struct{}
}

type definitionRegistry struct {
	mu    sync.Mutex
	specs map[string]*compiledSpec
}

type compiledSpec struct {
	spec  *Spec
	graph *Graph
}

func (r *definitionRegistry) put(spec *Spec, graph *Graph) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.specs[spec.ID] = &compiledSpec{spec: spec, graph: graph}
}

func (r *definitionRegistry) remove(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.specs, id)
}

func (r *definitionRegistry) get(id string) (*compiledSpec, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	compiled, ok := r.specs[id]
	return compiled, ok
}

func (r *definitionRegistry) list() []*Spec {
	r.mu.Lock()
	defer r.mu.Unlock()
	specs := make([]*Spec, 0, len(r.specs))
	for _, compiled := range r.specs {
		if compiled.spec.Source != SourceGenerated || compiled.spec.Name != "" {
			specs = append(specs, compiled.spec)
		}
	}
	slices.SortFunc(specs, func(a, b *Spec) int {
		return strings.Compare(a.ID, b.ID)
	})
	return specs
}

func NewInterpreter(store *Store, runtime durable.Runtime, options *Options) (*Interpreter, error) {
	if store == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "workflow interpreter requires a store")
	}
	if runtime == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "workflow interpreter requires a durable runtime")
	}
	if options == nil {
		options = &Options{}
	}
	if options.MaxConcurrentSteps <= 0 {
		options.MaxConcurrentSteps = 4
	}
	if options.HandlerName == "" {
		options.HandlerName = HandlerName
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	interpreter := &Interpreter{
		store:    store,
		durable:  runtime,
		specs:    &definitionRegistry{specs: map[string]*compiledSpec{}},
		options:  options,
		inflight: make(chan struct{}, options.MaxConcurrentSteps),
		defGates: map[string]chan struct{}{},
	}
	if registrar, ok := runtime.(durable.HandlerRegistrar); ok {
		registrar.RegisterHandler(options.HandlerName, interpreter.handlerFor(options.Driver))
	}
	return interpreter, nil
}

func (i *Interpreter) handlerFor(driver Driver) durable.Handler {
	if driver == DriverConcurrent {
		return i.handleInvocation
	}
	return i.HandleSerial
}

func shouldSerializeDefinition(origin *RunOrigin) bool {
	return origin != nil && origin.PrincipalClass == string(principal.ClassOwner)
}

func (i *Interpreter) acquireDefGate(ctx context.Context, defID string) (func(), error) {
	if i == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "workflow interpreter must not be nil")
	}
	if strings.TrimSpace(defID) == "" {
		return func() {}, nil
	}
	i.defGatesMu.Lock()
	if i.defGates == nil {
		i.defGates = map[string]chan struct{}{}
	}
	gate, ok := i.defGates[defID]
	if !ok {
		gate = make(chan struct{}, 1)
		i.defGates[defID] = gate
	}
	i.defGatesMu.Unlock()
	select {
	case gate <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-gate })
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (i *Interpreter) compiledFor(ctx context.Context, id string, version int) (*compiledSpec, bool) {
	cached, present := i.specs.get(id)
	if version == 0 {
		if latest, lerr := i.store.LatestApprovedDefinition(ctx, id); lerr == nil && latest != nil {
			if present && cached.spec.Version == latest.Version {
				return cached, true
			}
			deps := i.ValidationDeps()
			graph, cerr := Compile(latest, deps)
			if cerr == nil {
				savedSpec, savedGraph := latest, graph
				sqlite.AfterCommit(ctx, i.store.db, func() {
					i.specs.put(savedSpec, savedGraph)
				})
				return &compiledSpec{spec: latest, graph: graph}, true
			}
		}
	}
	if present && (version == 0 || cached.spec.Version == version) {
		return cached, true
	}
	var spec *Spec
	var err error
	if version == 0 {
		spec, err = i.store.LatestDefinition(ctx, id)
	} else {
		spec, err = i.store.Definition(ctx, id, version)
	}
	if err != nil {
		return nil, false
	}
	deps := i.ValidationDeps()
	graph, err := Compile(spec, deps)
	if err != nil {
		i.options.Logger.WarnContext(ctx, "stored workflow definition does not compile", "component", "workflow", "definition_id", id, "version", version, "error", err)
		return nil, false
	}
	if !present {
		savedSpec, savedGraph := spec, graph
		sqlite.AfterCommit(ctx, i.store.db, func() {
			i.specs.put(savedSpec, savedGraph)
		})
	}
	return &compiledSpec{spec: spec, graph: graph}, true
}

func (i *Interpreter) LoadAll(ctx context.Context, specs []*Spec, deps *ValidationDeps) error {
	return i.load(ctx, specs, deps, nil)
}

type Quarantined struct {
	ID      string
	Version int
	Err     error
}

func (i *Interpreter) LoadRoutines(ctx context.Context, specs []*Spec, deps *ValidationDeps) ([]Quarantined, error) {
	i.setDeps(deps)
	var quarantined []Quarantined
	pending := make(map[string]*Spec, len(specs))
	graphs := make(map[string]*Graph, len(specs))
	for _, spec := range specs {
		if spec == nil {
			continue
		}
		graph, err := Compile(spec, deps)
		if err != nil {
			quarantined = append(quarantined, Quarantined{ID: spec.ID, Version: spec.Version, Err: err})
			continue
		}
		pending[spec.ID] = spec
		graphs[spec.ID] = graph
	}
	lookup := func(id string) (*Spec, bool) {
		if spec, ok := pending[id]; ok {
			return spec, true
		}
		return i.Spec(id)
	}
	for changed := true; changed; {
		changed = false
		for _, spec := range specs {
			if spec == nil || pending[spec.ID] == nil {
				continue
			}
			if err := ValidateComposition(spec, lookup); err != nil {
				quarantined = append(quarantined, Quarantined{ID: spec.ID, Version: spec.Version, Err: err})
				delete(pending, spec.ID)
				delete(graphs, spec.ID)
				changed = true
			}
		}
	}
	for _, spec := range specs {
		if spec == nil || pending[spec.ID] == nil {
			continue
		}
		if err := i.store.saveDefinition(ctx, spec, nil); err != nil {
			return nil, err
		}
		i.specs.put(spec, graphs[spec.ID])
	}
	return quarantined, nil
}

func (i *Interpreter) Install(ctx context.Context, specs []*Spec, deps *ValidationDeps) error {
	return i.load(ctx, specs, deps, &Approval{Kind: ApprovalInstalled, ApproverID: principal.OwnerID})
}

func (i *Interpreter) load(ctx context.Context, specs []*Spec, deps *ValidationDeps, approval *Approval) error {
	i.setDeps(deps)
	pending := make(map[string]*Spec, len(specs))
	for _, spec := range specs {
		if spec != nil {
			pending[spec.ID] = spec
		}
	}
	lookup := func(id string) (*Spec, bool) {
		if spec, ok := pending[id]; ok {
			return spec, true
		}
		return i.Spec(id)
	}
	graphs := make([]*Graph, len(specs))
	for index, spec := range specs {
		graph, err := Compile(spec, deps)
		if err != nil {
			return fmt.Errorf("definition %s: %w", spec.ID, err)
		}
		if err := ValidateComposition(spec, lookup); err != nil {
			return fmt.Errorf("definition %s: %w", spec.ID, err)
		}
		graphs[index] = graph
	}
	for index, spec := range specs {
		if err := i.store.saveDefinition(ctx, spec, approval); err != nil {
			return err
		}
		savedSpec, savedGraph := spec, graphs[index]
		sqlite.AfterCommit(ctx, i.store.db, func() {
			i.specs.put(savedSpec, savedGraph)
		})
	}
	return nil
}

func (i *Interpreter) bindAgentSteps(runner AgentStepRunner) error {
	i.agentMu.Lock()
	defer i.agentMu.Unlock()
	if i.options.AgentSteps != nil {
		return codedError(ErrorCodeInvalidArgument, "the agent step runner is already bound")
	}
	i.options.AgentSteps = runner
	return nil
}

func (i *Interpreter) agentSteps() AgentStepRunner {
	i.agentMu.RLock()
	defer i.agentMu.RUnlock()
	return i.options.AgentSteps
}

func (i *Interpreter) Definitions() []*Spec {
	return i.specs.list()
}

func (i *Interpreter) Spec(id string) (*Spec, bool) {
	compiled, ok := i.specs.get(id)
	if !ok {
		return nil, false
	}
	return compiled.spec, true
}

func (i *Interpreter) Start(ctx context.Context, definitionID string, input *RunInput, origin *RunOrigin) (*RunSummary, error) {
	return i.start(ctx, &startRequest{definitionID: definitionID, input: input, origin: origin, durableKey: newID("dur")})
}

func (i *Interpreter) StartApproved(ctx context.Context, proposalID string, input *RunInput, origin *RunOrigin) (*RunSummary, error) {
	approval, err := i.store.proposalApproval(ctx, proposalID)
	if err != nil {
		return nil, err
	}
	return i.start(ctx, &startRequest{definitionID: approval.DefinitionID, input: input, origin: origin, durableKey: newID("dur"), claimProposalID: proposalID})
}

const (
	ScheduledKeyPrefix = "scheduled/"
	ChildKeyPrefix     = "child/"
)

type ConfiguredStart struct {
	DefinitionID string
	Input        *RunInput
	PrincipalID  string
	Class        principal.Class
	SessionID    string
	DurableKey   string
	Scheduled    bool
	Tainted      bool
}

func (i *Interpreter) StartConfigured(ctx context.Context, start *ConfiguredStart) (*RunSummary, error) {
	if start == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "configured start must not be nil")
	}
	keyed := start.DurableKey != ""
	durableKey := start.DurableKey
	if start.Scheduled {
		durableKey = ScheduledKeyPrefix + cmp.Or(durableKey, newID("dur"))
	} else {
		if strings.HasPrefix(durableKey, ScheduledKeyPrefix) {
			return nil, codedError(ErrorCodeInvalidArgument, "the durable key prefix "+ScheduledKeyPrefix+" is reserved for scheduled runs")
		}
		if strings.HasPrefix(durableKey, ChildKeyPrefix) {
			return nil, codedError(ErrorCodeInvalidArgument, "the durable key prefix "+ChildKeyPrefix+" is reserved for child runs")
		}
	}
	if keyed {
		existing, found, err := i.store.RunByDurableKey(ctx, durableKey)
		if err != nil {
			return nil, err
		}
		if found {
			return existing, nil
		}
	} else if durableKey == "" {
		durableKey = newID("dur")
	}
	origin := &RunOrigin{PrincipalID: start.PrincipalID, PrincipalClass: string(start.Class), SessionID: start.SessionID, Tainted: start.Tainted}
	return i.start(ctx, &startRequest{
		definitionID: start.DefinitionID,
		input:        start.Input,
		origin:       origin,
		durableKey:   durableKey,
		configured:   true,
		scheduled:    start.Scheduled,
		keyed:        keyed,
	})
}

type GoalRunStart struct {
	GoalID          string
	PlanRevision    int
	SlotName        string
	DurableKey      string
	Spec            *Spec
	Input           *RunInput
	AgentID         string
	SessionID       string
	Reply           ReplyTarget
	Tainted         bool
	ToolConstraints *turn.ToolRestriction
}

func goalDefinitionID(goalID string, planRev int, slotName string) string {
	sanitize := func(raw string) string {
		var b strings.Builder
		for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
			switch {
			case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-':
				b.WriteRune(r)
			default:
				b.WriteByte('_')
			}
		}
		return b.String()
	}
	candidate := fmt.Sprintf("goal_%s_r%d_%s", sanitize(goalID), planRev, sanitize(slotName))
	if ValidID(candidate) {
		return candidate
	}
	hash := sha256Hex([]byte(goalID + "\x00" + strconv.Itoa(planRev) + "\x00" + slotName))[:12]
	prefix := candidate
	if len(prefix) > 51 {
		prefix = prefix[:51]
	}
	return prefix + "_" + hash
}

func (i *Interpreter) StartGoalRun(ctx context.Context, start *GoalRunStart) (*RunSummary, error) {
	if i != nil && i.options != nil && i.options.HaltGate != nil {
		if err := halt.Check(ctx, i.options.HaltGate, principal.OwnerID); err != nil {
			return nil, err
		}
	}
	if start == nil || strings.TrimSpace(start.GoalID) == "" || start.PlanRevision <= 0 || strings.TrimSpace(start.SlotName) == "" || strings.TrimSpace(start.DurableKey) == "" || start.Spec == nil || strings.TrimSpace(start.AgentID) == "" {
		return nil, codedError(ErrorCodeInvalidArgument, "goal run start requires goal id, positive plan revision, slot name, durable key, spec, and agent id")
	}
	if strings.HasPrefix(start.DurableKey, ScheduledKeyPrefix) {
		return nil, codedError(ErrorCodeInvalidArgument, "the durable key prefix "+ScheduledKeyPrefix+" is reserved for scheduled runs")
	}
	if strings.HasPrefix(start.DurableKey, ChildKeyPrefix) {
		return nil, codedError(ErrorCodeInvalidArgument, "the durable key prefix "+ChildKeyPrefix+" is reserved for child runs")
	}
	existing, found, err := i.store.RunByDurableKey(ctx, start.DurableKey)
	if err != nil {
		return nil, err
	}
	if found {
		if existing.Origin.GoalID != start.GoalID {
			return nil, codedError(ErrorCodeApprovalConflict, "durable key "+start.DurableKey+" belongs to another goal")
		}
		return existing, nil
	}
	defID := goalDefinitionID(start.GoalID, start.PlanRevision, start.SlotName)
	normalized := NormalizeProposal(start.Spec, defID)
	graph, err := i.CompileProposal(normalized, start.AgentID)
	if err != nil {
		return nil, err
	}
	deps := i.ValidationDeps()
	pins, err := pinAgentSteps(normalized, deps.Agents)
	if err != nil {
		return nil, err
	}
	input := start.Input
	if input == nil {
		input = &RunInput{}
	}
	runOrigin := &RunOrigin{
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  string(principal.ClassOwner),
		AgentID:         start.AgentID,
		SessionID:       start.SessionID,
		Reply:           start.Reply,
		Tainted:         start.Tainted,
		BudgetPool:      usage.PoolProactive,
		BudgetScopeKey:  "goal:" + start.GoalID,
		GoalID:          start.GoalID,
		ToolConstraints: cloneToolRestriction(start.ToolConstraints),
	}
	approval := &Approval{
		Kind:        ApprovalGoal,
		GoalID:      start.GoalID,
		AgentID:     start.AgentID,
		ApproverID:  principal.OwnerID,
		Tainted:     start.Tainted,
		PersonaPins: pins,
	}
	if err := i.admitRun(ctx, normalized, runOrigin); err != nil {
		return nil, err
	}
	var summary *RunSummary
	txErr := sqlite.RunInTx(ctx, i.store.db, func(txCtx context.Context) error {
		existing, found, err := i.store.RunByDurableKey(txCtx, start.DurableKey)
		if err != nil {
			return err
		}
		if found {
			if existing.Origin.GoalID != start.GoalID {
				return codedError(ErrorCodeApprovalConflict, "durable key "+start.DurableKey+" belongs to another goal")
			}
			summary = existing
			return nil
		}
		if err := i.store.saveDefinition(txCtx, normalized, approval); err != nil {
			return err
		}
		savedSpec, savedGraph := normalized, graph
		sqlite.AfterCommit(txCtx, i.store.db, func() {
			i.specs.put(savedSpec, savedGraph)
		})
		created, err := i.store.createRun(txCtx, &runCreate{
			Spec:       normalized,
			Input:      input,
			Origin:     runOrigin,
			DurableKey: start.DurableKey,
		})
		if err != nil {
			return err
		}
		if _, err := i.durable.Start(txCtx, durable.StartRequest{
			Handler: i.options.HandlerName,
			Key:     created.DurableKey,
			Payload: mustEncode(tickPayload{RunID: created.ID, DefinitionID: normalized.ID, Version: normalized.Version}),
		}); err != nil {
			return fmt.Errorf("start durable goal run: %w", err)
		}
		summary = created
		return nil
	})
	if txErr != nil {
		if isConstraintUnique(txErr) && !sqlite.InTx(ctx, i.store.db) {
			existing, found, err := i.store.RunByDurableKey(ctx, start.DurableKey)
			if err != nil {
				return nil, err
			}
			if found {
				if existing.Origin.GoalID != start.GoalID {
					return nil, codedError(ErrorCodeApprovalConflict, "durable key "+start.DurableKey+" belongs to another goal")
				}
				return existing, nil
			}
		}
		return nil, txErr
	}
	return summary, nil
}

type startRequest struct {
	definitionID    string
	input           *RunInput
	origin          *RunOrigin
	durableKey      string
	claimProposalID string
	configured      bool
	scheduled       bool
	keyed           bool
}

func (i *Interpreter) start(ctx context.Context, req *startRequest) (*RunSummary, error) {
	if i != nil && i.options != nil && i.options.HaltGate != nil {
		if err := halt.Check(ctx, i.options.HaltGate, principal.OwnerID); err != nil {
			return nil, err
		}
	}
	compiled, ok := i.compiledFor(ctx, req.definitionID, 0)
	if !ok {
		return nil, codedError(ErrorCodeDefinitionNotFound, "definition "+req.definitionID+" is not loaded")
	}
	approval, err := i.requireSpecApproval(ctx, compiled.spec)
	if err != nil {
		return nil, err
	}
	claim, err := proposalClaimFor(approval, req.claimProposalID)
	if err != nil {
		return nil, err
	}
	runOrigin, err := originUnderApproval(req.origin, approval)
	if err != nil {
		return nil, err
	}
	if meta, hasMeta, merr := i.store.GetRoutineMeta(ctx, compiled.spec.ID); merr != nil {
		return nil, merr
	} else if hasMeta {
		if meta.NeedsCheck {
			return nil, codedError(ErrorCodeRoutineNeedsCheck, "automation "+compiled.spec.ID+" needs owner confirmation before running")
		}
		if meta.Tainted {
			runOrigin.Tainted = true
		}
		restriction := &turn.ToolRestriction{
			DenyAutomationMutations: true,
		}
		if meta.Context == "web_only" {
			restriction.Allowed = []string{toolWebSearch, toolWebFetch}
			restriction.DenyDestructive = true
			restriction.DenyTrustGrant = true
		}
		switch meta.Access {
		case "", "look":
			restriction.AccessLook = true
		case "ask":
			restriction.AccessAsk = true
		}
		runOrigin.ToolConstraints = restriction
	}
	if req.configured {
		runOrigin.AgentID = configuredAgent(compiled.spec, approval)
	}
	if req.scheduled {
		if err := CheckUnattendedSinks(compiled.spec, i.ValidationDeps(), i.childLookup()); err != nil {
			return nil, err
		}
	}
	if err := i.admitRun(ctx, compiled.spec, runOrigin); err != nil {
		return nil, err
	}
	var summary *RunSummary
	txErr := sqlite.RunInTx(ctx, i.store.db, func(txCtx context.Context) error {
		if req.keyed {
			existing, found, err := i.store.RunByDurableKey(txCtx, req.durableKey)
			if err != nil {
				return err
			}
			if found {
				summary = existing
				return nil
			}
		}
		if shouldSerializeDefinition(runOrigin) {
			_, suspendedCount, queuedCount, cerr := i.store.ActiveRunCountsForDefinition(txCtx, compiled.spec.ID)
			if cerr != nil {
				return cerr
			}
			if suspendedCount > 0 && queuedCount >= 1 {
				return codedError(ErrorCodeSkippedOverlap, "a start is already queued behind a suspended run for "+compiled.spec.ID)
			}
		}
		created, err := i.store.createRun(txCtx, &runCreate{Spec: compiled.spec, Input: req.input, Origin: runOrigin, DurableKey: req.durableKey, ClaimProposalID: claim})
		if err != nil {
			return err
		}
		if _, err := i.durable.Start(txCtx, durable.StartRequest{
			Handler: i.options.HandlerName,
			Key:     created.DurableKey,
			Payload: mustEncode(tickPayload{RunID: created.ID, DefinitionID: compiled.spec.ID, Version: compiled.spec.Version}),
		}); err != nil {
			return fmt.Errorf("start durable run: %w", err)
		}
		summary = created
		return nil
	})
	if txErr != nil {
		if req.keyed && isConstraintUnique(txErr) && !sqlite.InTx(ctx, i.store.db) {
			existing, found, err := i.store.RunByDurableKey(ctx, req.durableKey)
			if err != nil {
				return nil, err
			}
			if found {
				return existing, nil
			}
		}
		return nil, txErr
	}
	return summary, nil
}

type tickPayload struct {
	RunID        string `json:"run_id"`
	DefinitionID string `json:"definition_id"`
	Version      int    `json:"version"`
}

func mustEncode(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("workflow: encode tick: %v", err))
	}
	return encoded
}

func (i *Interpreter) Signal(ctx context.Context, runID, name string, payload []byte) error {
	summary, err := i.store.Run(ctx, runID)
	if err != nil {
		return err
	}
	return i.durable.Signal(ctx, durable.RunRef{Key: summary.DurableKey}, name, payload)
}

func (i *Interpreter) Cancel(ctx context.Context, runID string) error {
	summary, err := i.store.Run(ctx, runID)
	if err != nil {
		return err
	}
	if err := i.durable.Cancel(ctx, durable.RunRef{Key: summary.DurableKey}); err != nil {
		return err
	}
	return i.store.SetRunStatus(ctx, summary.ID, RunCancelled)
}

func (i *Interpreter) settleRunFailure(ctx context.Context, runID string) {
	if runID == "" || durable.Preempted(ctx) {
		return
	}
	target := RunFailed
	if ctx.Err() != nil {
		target = RunCancelled
	}
	persistCtx := context.WithoutCancel(ctx)
	if err := i.store.SetRunStatus(persistCtx, runID, target); err != nil && !fault.HasCode(err, ErrorCodeRunNotFound) {
		i.options.Logger.WarnContext(persistCtx, "workflow run failure status persist failed", "component", "workflow", "run_id", runID, "status", target, "error", err)
	}
}

func (i *Interpreter) RunStatus(ctx context.Context, runID string) (string, error) {
	summary, err := i.store.Run(ctx, runID)
	if err != nil {
		return "", err
	}
	return summary.Status, nil
}

func (i *Interpreter) handleInvocation(ctx context.Context, inv durable.Invocation) error {
	var tick tickPayload
	if err := json.Unmarshal(inv.Payload(), &tick); err != nil {
		return fmt.Errorf("decode invocation payload: %w", err)
	}
	settled := false
	defer func() {
		if !settled {
			i.settleRunFailure(ctx, tick.RunID)
		}
	}()
	compiled, ok := i.compiledFor(ctx, tick.DefinitionID, tick.Version)
	if !ok {
		return codedError(ErrorCodeDefinitionNotFound, "definition "+tick.DefinitionID+" is not loaded")
	}
	summary, err := i.store.Run(ctx, tick.RunID)
	if err != nil {
		return err
	}
	if summary.ParentRunID == "" && shouldSerializeDefinition(&summary.Origin) {
		releaseGate, gerr := i.acquireDefGate(ctx, summary.DefinitionID)
		if gerr != nil {
			if durable.Preempted(ctx) {
				return gerr
			}
			settled = true
			_ = i.store.SetRunStatus(context.WithoutCancel(ctx), tick.RunID, RunCancelled)
			return gerr
		}
		defer releaseGate()
	}
	digest, err := Digest(compiled.spec)
	if err != nil {
		return err
	}
	input, err := i.store.RunInputFor(ctx, tick.RunID)
	if err != nil {
		return err
	}
	if err := i.store.SetRunStatus(ctx, tick.RunID, RunRunning); err != nil {
		return err
	}
	execution := &stepExecution{
		interpreter:      i,
		invocation:       inv,
		spec:             compiled.spec,
		graph:            compiled.graph,
		runID:            tick.RunID,
		origin:           summary.Origin,
		definitionDigest: digest,
		input:            input,
		awaiting:         map[string]bool{},
		budget:           i.budgetFor(compiled.spec, nil),
	}
	if err := execution.run(ctx); err != nil {
		return err
	}
	settled = true
	return nil
}

type stepExecution struct {
	interpreter      *Interpreter
	invocation       durable.Invocation
	spec             *Spec
	graph            *Graph
	definitionDigest string
	runID            string
	origin           RunOrigin
	input            *RunInput
	outputs          map[string]json.RawMessage
	statuses         map[string]string
	stepAttempts     map[string]int
	stepRedoIter     map[string]int
	stepActed        map[string]bool
	redoComments     map[string]string
	redoPrevOutputs  map[string]json.RawMessage
	labels           *labelLedger
	failedStep       string
	failedCode       string
	stopped          bool
	budget           *runBudget
	mu               sync.Mutex
	statusMu         sync.Mutex
	awaiting         map[string]bool
}
