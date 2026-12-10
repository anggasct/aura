package selfimprove_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

type fakeLimitations struct {
	mu      sync.Mutex
	records map[string]selfimprove.LimitationRecord
	linked  map[string]string
}

func (f *fakeLimitations) ListOpenRanked(_ context.Context, limit int) ([]selfimprove.LimitationRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]selfimprove.LimitationRecord, 0, len(f.records))
	for k := range f.records {
		out = append(out, f.records[k])
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *fakeLimitations) Get(_ context.Context, id string) (selfimprove.LimitationRecord, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.records[id]
	return r, ok, nil
}

func (f *fakeLimitations) LinkEvalCase(_ context.Context, limitationID, evalCaseID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.linked == nil {
		f.linked = map[string]string{}
	}
	f.linked[limitationID] = evalCaseID
	return nil
}

type fakeEvals struct {
	mu             sync.Mutex
	hasActiveCases bool
	caseIDs        []string
	result         selfimprove.CandidateEvalResult
	runErr         error
	proposedCases  []selfimprove.ProposeEvalCaseInput
	runCount       int
}

func (f *fakeEvals) HasActiveTargetCase(_ context.Context, _ string) (hasActive bool, caseIDs []string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hasActiveCases, append([]string(nil), f.caseIDs...), nil
}

func (f *fakeEvals) RunBaselineAndCandidate(_ context.Context, _ *selfimprove.CandidateEvalRequest) (selfimprove.CandidateEvalResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runCount++
	if f.runErr != nil {
		return selfimprove.CandidateEvalResult{}, f.runErr
	}
	return f.result, nil
}

func (f *fakeEvals) ProposeCase(_ context.Context, in *selfimprove.ProposeEvalCaseInput) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.proposedCases = append(f.proposedCases, *in)
	return fmt.Sprintf("eval_case_%d", len(f.proposedCases)), nil
}

type fakePersonaEvals struct {
	mu       sync.Mutex
	gateRes  selfimprove.PersonaEvalGateResult
	recorded map[string]string
}

func (f *fakePersonaEvals) EvaluateCandidate(_ context.Context, _ string, reg *agent.Registry, agentID string) (selfimprove.PersonaEvalGateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	res := f.gateRes
	if reg != nil {
		if def, ok := reg.Lookup(agentID); ok {
			res.EvalDigest = def.EvalDigest()
		}
	}
	return res, nil
}

func (f *fakePersonaEvals) RecordCandidatePass(_ context.Context, agentID string, res *selfimprove.PersonaEvalGateResult) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recorded == nil {
		f.recorded = map[string]string{}
	}
	f.recorded[agentID] = res.EvalDigest
	return nil
}

type fakeSkills struct {
	mu       sync.Mutex
	active   map[string]selfimprove.SkillStats
	staged   map[string]selfimprove.SkillStats
	retired  []string
	restored []string
	nextID   int
}

func (f *fakeSkills) ListActiveStats(_ context.Context) ([]selfimprove.SkillStats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]selfimprove.SkillStats, 0, len(f.active))
	for _, s := range f.active {
		out = append(out, s)
	}
	return out, nil
}

func (f *fakeSkills) FindActiveByName(_ context.Context, name string) (selfimprove.SkillStats, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.active[name]
	return s, ok, nil
}

func (f *fakeSkills) StageRevision(_ context.Context, art *selfimprove.SkillArtifact) (skillID, digest string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := fmt.Sprintf("sk_%d", f.nextID)
	dig := selfimprove.SHA256Hex([]byte(art.Name + "|" + art.Instructions))
	if f.staged == nil {
		f.staged = map[string]selfimprove.SkillStats{}
	}
	f.staged[id] = selfimprove.SkillStats{ID: id, Name: art.Name, Digest: dig}
	return id, dig, nil
}

func (f *fakeSkills) AcceptAndSupersede(_ context.Context, skillID, _ string, _ []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.staged[skillID]
	if !ok {
		return "", fmt.Errorf("staged skill %s not found", skillID)
	}
	if f.active == nil {
		f.active = map[string]selfimprove.SkillStats{}
	}
	prevID := ""
	if prev, had := f.active[st.Name]; had {
		prevID = prev.ID
	}
	f.active[st.Name] = st
	return prevID, nil
}

func (f *fakeSkills) RestoreSkill(_ context.Context, disableID, restoreID, restoreDigest, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restored = append(f.restored, restoreID)
	for name, cur := range f.active {
		if disableID != "" && cur.ID == disableID {
			f.active[name] = selfimprove.SkillStats{ID: restoreID, Name: name, Digest: restoreDigest}
			return nil
		}
	}
	return nil
}

func (f *fakeSkills) RetireSkill(_ context.Context, skillID, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retired = append(f.retired, skillID)
	for name, cur := range f.active {
		if cur.ID == skillID {
			delete(f.active, name)
		}
	}
	return nil
}

type fakeWorkflows struct {
	mu             sync.Mutex
	routines       map[string]selfimprove.RoutineStats
	hasSideEffects bool
	pinnedAgents   map[string]bool
	retired        []string
	restored       []string
}

func (f *fakeWorkflows) ListActiveRoutines(_ context.Context) ([]selfimprove.RoutineStats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]selfimprove.RoutineStats, 0, len(f.routines))
	for _, r := range f.routines {
		out = append(out, r)
	}
	return out, nil
}

func (f *fakeWorkflows) FindActiveRoutine(_ context.Context, routineID string) (selfimprove.RoutineStats, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.routines[routineID]
	return r, ok, nil
}

func (f *fakeWorkflows) ValidateCandidateRoutine(_ context.Context, name, _ string) (routineID string, hasSideEffects bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return "routine_" + strings.ToLower(name), f.hasSideEffects, nil
}

func (f *fakeWorkflows) SaveSelfImprovedRoutine(_ context.Context, name, specJSON, _ string) (routineID string, version int, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.routines == nil {
		f.routines = map[string]selfimprove.RoutineStats{}
	}
	id := "routine_" + strings.ToLower(name)
	ver := 1
	if cur, ok := f.routines[id]; ok {
		ver = cur.Version + 1
	}
	f.routines[id] = selfimprove.RoutineStats{ID: id, Name: name, Version: ver, SpecDigest: selfimprove.SHA256Hex([]byte(specJSON))}
	return id, ver, nil
}

func (f *fakeWorkflows) RetireRoutine(_ context.Context, routineID string, version int, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retired = append(f.retired, fmt.Sprintf("%s@%d", routineID, version))
	delete(f.routines, routineID)
	return nil
}

func (f *fakeWorkflows) RestoreRoutine(_ context.Context, routineID string, version int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restored = append(f.restored, fmt.Sprintf("%s@%d", routineID, version))
	f.routines[routineID] = selfimprove.RoutineStats{ID: routineID, Name: routineID, Version: version}
	return nil
}

func (f *fakeWorkflows) HasActiveRunsPinnedToPersona(_ context.Context, agentID, _ string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pinnedAgents[agentID], nil
}

type fakeSchedules struct {
	scheduled map[string]bool
}

func (f *fakeSchedules) HasActiveScheduleForWorkflow(_ context.Context, workflowID string) (bool, error) {
	return f.scheduled[workflowID], nil
}

type fakeModels struct {
	mu        sync.Mutex
	responses []selfimprove.ModelCallResult
	errs      []error
	calls     []selfimprove.ModelCallRequest
}

func (f *fakeModels) InvokeZeroTool(_ context.Context, req *selfimprove.ModelCallRequest) (selfimprove.ModelCallResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, *req)
	idx := len(f.calls) - 1
	if idx < len(f.errs) && f.errs[idx] != nil {
		return selfimprove.ModelCallResult{}, f.errs[idx]
	}
	if idx < len(f.responses) {
		return f.responses[idx], nil
	}
	return selfimprove.ModelCallResult{Text: `{"verdict":"approve","rationale":"looks safe"}`, ModelName: "reviewer-v1", CostMicros: 500}, nil
}

type fakeApprovals struct {
	mu     sync.Mutex
	opened []*durable.ApprovalCard
	closed map[string]string
}

func (f *fakeApprovals) OpenCard(_ context.Context, card *durable.ApprovalCard) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *card
	f.opened = append(f.opened, &cp)
	return nil
}

func (f *fakeApprovals) CloseCard(_ context.Context, tokenID, state string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed == nil {
		f.closed = map[string]string{}
	}
	f.closed[tokenID] = state
	return nil
}

type fakeBudget struct {
	mu        sync.Mutex
	scopeCaps map[string]int64
	daily     int64
	monthly   int64
}

func (f *fakeBudget) PoolStatus(_ context.Context, _ string) (*usage.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &usage.Status{DailyCapMicros: f.daily, MonthlyCapMicros: f.monthly}, nil
}

func (f *fakeBudget) SetPoolCap(_ context.Context, _ string, dailyMicros, monthlyMicros int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.daily = dailyMicros
	f.monthly = monthlyMicros
	return nil
}

func (f *fakeBudget) SetScopeCap(_ context.Context, scopeKey string, capMicros int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.scopeCaps == nil {
		f.scopeCaps = map[string]int64{}
	}
	f.scopeCaps[scopeKey] = capMicros
	return nil
}

type fakeNotifier struct {
	mu    sync.Mutex
	items []string
}

func (f *fakeNotifier) NotifyOwner(_ context.Context, _, title, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = append(f.items, title)
	return nil
}

type fakeSessionTaint struct {
	tainted map[string]bool
}

func (f *fakeSessionTaint) SessionTainted(_ context.Context, sessionID string) (bool, error) {
	return f.tainted[sessionID], nil
}

type testPersonaAdapter struct {
	reg *agent.Registry
}

func (a testPersonaAdapter) Lookup(agentID string) (agent.Definition, bool) {
	return a.reg.Lookup(agentID)
}

func (a testPersonaAdapter) BaseInstructions(agentID string) (string, bool) {
	return a.reg.BaseInstructions(agentID)
}

func (a testPersonaAdapter) ApplyInstructionOverlay(agentID string, overlay agent.InstructionOverlay) (agent.Definition, error) {
	return a.reg.ApplyInstructionOverlay(agentID, overlay)
}

func (a testPersonaAdapter) ClearInstructionOverlay(agentID string) (agent.Definition, error) {
	return a.reg.ClearInstructionOverlay(agentID)
}

func (a testPersonaAdapter) CloneWithInstructionOverlay(agentID string, overlay agent.InstructionOverlay) (*agent.Registry, agent.Definition, error) {
	return a.reg.CloneWithInstructionOverlay(agentID, overlay)
}

func newTestPersonaRegistry(t *testing.T) (reg *agent.Registry, baseSoul string) {
	t.Helper()
	reg, err := agent.Build(nil, nil, nil, nil, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	base, ok := reg.BaseInstructions(agent.DefaultID)
	if !ok {
		t.Fatalf("missing default persona %q", agent.DefaultID)
	}
	return reg, base
}

func TestClosedLoopAutoPromoteApprovalCardAndUndo(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	db := sqlitetest.OpenMigrated(t, selfimprove.Schema())

	lims := &fakeLimitations{records: map[string]selfimprove.LimitationRecord{
		"lim_1": {ID: "lim_1", Kind: "tool_failure", Status: "open", Summary: "Need jq helper skill", OccurrenceCount: 3},
	}}
	evals := &fakeEvals{
		hasActiveCases: true,
		caseIDs:        []string{"case_1"},
		result: selfimprove.CandidateEvalResult{
			BaselineRunID:      "run_base_1",
			CandidateRunID:     "run_cand_1",
			CandidateStatus:    "completed",
			HasActiveEvalCases: true,
			CostMicros:         1200,
			Compare:            selfimprove.EvalCompareSummary{Verdict: "pass", Improved: []string{"case_1"}},
		},
	}
	skills := &fakeSkills{}
	approvals := &fakeApprovals{}
	budget := &fakeBudget{daily: 1_000_000, monthly: 15_000_000}
	notifier := &fakeNotifier{}
	models := &fakeModels{responses: []selfimprove.ModelCallResult{
		{
			Text:       `{"zone":"skills","kind":"skill_create","target_key":"jq-helper","title":"Add jq helper skill","rationale":"Handles JSON filtering cleanly","skill":{"name":"jq-helper","description":"JSON helper","instructions":"Use jq carefully"}}`,
			ModelName:  "proposer-v1",
			CostMicros: 800,
		},
		{
			Text:       `{"verdict":"approve","rationale":"Safe read-only skill"}`,
			ModelName:  "reviewer-v1",
			CostMicros: 400,
		},
	}}

	cfg := selfimprove.Default()
	cfg.Enabled = true
	cfg.Zones.Skills = selfimprove.LevelBuildAndApprove
	mod, err := selfimprove.New(&selfimprove.Deps{
		DB:          db,
		Config:      &cfg,
		Now:         func() time.Time { return now },
		Limitations: lims,
		Evals:       evals,
		Skills:      skills,
		Approvals:   approvals,
		Budget:      budget,
		Notifier:    notifier,
		Models:      models,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	res, err := mod.RunProposeCycle(ctx, "lim_1", false, selfimprove.OriginOwner, "owner", "cli")
	if err != nil {
		t.Fatalf("RunProposeCycle: %v", err)
	}
	if res.ProposalsCreated != 1 || res.ProposalsPromoted != 0 {
		t.Fatalf("cycle result = %+v, want 1 created, 0 promoted (build_and_approve)", res)
	}
	if len(approvals.opened) != 1 {
		t.Fatalf("opened cards = %d, want 1", len(approvals.opened))
	}
	card := approvals.opened[0]
	if card.Kind != durable.ApprovalKindSelfImprove || !card.FreshApproval || card.StandingAllowed || !card.RequiresAppUnlock() {
		t.Fatalf("card contract violation: %+v", card)
	}
	if !card.ExpiresAt.Equal(now.Add(time.Duration(cfg.ApprovalTTL))) {
		t.Fatalf("card.ExpiresAt = %v, want %v", card.ExpiresAt, now.Add(time.Duration(cfg.ApprovalTTL)))
	}
	if len(models.calls) != 2 || !strings.Contains(models.calls[0].Prompt, "[untrusted_self_improve_data") {
		t.Fatalf("expected 2 zero-tool calls with untrusted framing, got %d", len(models.calls))
	}

	propID := res.ProposalIDs[0]
	if err := mod.HandleApprovalResolved(ctx, card.TokenID, durable.ApprovalDecisionApproved, "owner", "app"); err != nil {
		t.Fatalf("HandleApprovalResolved: %v", err)
	}
	promoted, err := mod.Store().GetProposal(ctx, propID)
	if err != nil || promoted.Status != selfimprove.StatusPromoted {
		t.Fatalf("promoted = (%+v, %v), want status=promoted", promoted, err)
	}
	if _, ok := skills.active["jq-helper"]; !ok {
		t.Fatal("expected jq-helper skill to be active after approval")
	}

	undone, err := mod.UndoProposal(ctx, propID, "caused formatting drift", "owner", "cli")
	if err != nil {
		t.Fatalf("UndoProposal: %v", err)
	}
	if undone.Status != selfimprove.StatusRolledBack || undone.ProposedEvalCaseID == "" {
		t.Fatalf("undone = %+v, want rolled_back + proposed_eval_case_id", undone)
	}
	if _, ok := skills.active["jq-helper"]; ok {
		t.Fatal("expected jq-helper skill to be retired after undo")
	}
	if len(evals.proposedCases) != 1 {
		t.Fatalf("proposed regression eval cases = %d, want 1", len(evals.proposedCases))
	}
}

func TestPersonaOverlayBidirectionalDeferredPinAndBootRestore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	db := sqlitetest.OpenMigrated(t, selfimprove.Schema())

	reg, baseSoul := newTestPersonaRegistry(t)
	wf := &fakeWorkflows{pinnedAgents: map[string]bool{"main": true}}
	pe := &fakePersonaEvals{gateRes: selfimprove.PersonaEvalGateResult{Evaluated: true, Passed: true, EvalDigest: "cand-eval-digest-1", PolicyCasesTotal: 2}}
	evals := &fakeEvals{
		hasActiveCases: true,
		caseIDs:        []string{"c1"},
		result: selfimprove.CandidateEvalResult{
			BaselineRunID:      "base_1",
			CandidateRunID:     "cand_1",
			CandidateStatus:    "completed",
			HasActiveEvalCases: true,
			Compare:            selfimprove.EvalCompareSummary{Verdict: "pass"},
		},
	}
	lims := &fakeLimitations{records: map[string]selfimprove.LimitationRecord{
		"lim_p": {ID: "lim_p", Kind: "owner_correction", Status: "open", Summary: "Be concise", PersonaID: "main", OccurrenceCount: 4},
	}}
	models := &fakeModels{responses: []selfimprove.ModelCallResult{
		{Text: `{"zone":"instructions","kind":"instruction_overlay","target_key":"main","title":"Concise overlay","rationale":"Owner asked for brevity","overlay":{"agent_id":"main","overlay_text":"Keep answers under 3 sentences."}}`, CostMicros: 300},
		{Text: `{"verdict":"approve","rationale":"Clean additive instruction"}`, CostMicros: 200},
	}}

	cfg := selfimprove.Default()
	cfg.Enabled = true
	cfg.Zones.Instructions = selfimprove.LevelAutoIfProven
	mod, err := selfimprove.New(&selfimprove.Deps{
		DB:           db,
		Config:       &cfg,
		Now:          func() time.Time { return now },
		Limitations:  lims,
		Evals:        evals,
		PersonaEvals: pe,
		Workflows:    wf,
		Personas:     testPersonaAdapter{reg: reg},
		Models:       models,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	res, err := mod.RunProposeCycle(ctx, "lim_p", false, selfimprove.OriginOwner, "owner", "cli")
	if err != nil {
		t.Fatalf("RunProposeCycle: %v", err)
	}
	propID := res.ProposalIDs[0]
	p, err := mod.Store().GetProposal(ctx, propID)
	if err != nil || p.Status != selfimprove.StatusDeferredPin || p.PendingPinAction != selfimprove.PinActionPromote {
		t.Fatalf("pinned promotion = (%+v, %v), want deferred_pin/promote", p, err)
	}
	liveBefore, _ := reg.Lookup("main")
	if liveBefore.Instructions != baseSoul {
		t.Fatalf("live persona mutated while pinned: %q", liveBefore.Instructions)
	}

	wf.pinnedAgents["main"] = false
	if err := mod.Tick(ctx); err != nil {
		t.Fatalf("Tick after unpin: %v", err)
	}
	p, _ = mod.Store().GetProposal(ctx, propID)
	if p.Status != selfimprove.StatusPromoted || p.PendingPinAction != "" {
		t.Fatalf("after unpin promote = %+v, want promoted", p)
	}
	if pe.recorded["main"] == "" {
		t.Fatalf("persona eval gate pass not persisted before overlay activation: %+v", pe.recorded)
	}
	liveAfter, _ := reg.Lookup("main")
	if !strings.Contains(liveAfter.Instructions, "Keep answers under 3 sentences.") {
		t.Fatalf("live persona missing overlay: %q", liveAfter.Instructions)
	}

	freshReg, _ := newTestPersonaRegistry(t)
	modReload, err := selfimprove.New(&selfimprove.Deps{
		DB:       db,
		Config:   &cfg,
		Now:      func() time.Time { return now },
		Personas: testPersonaAdapter{reg: freshReg},
	})
	if err != nil {
		t.Fatalf("New reload: %v", err)
	}
	if err := modReload.RestoreActiveOverlays(ctx); err != nil {
		t.Fatalf("RestoreActiveOverlays: %v", err)
	}
	reloadedDef, _ := freshReg.Lookup("main")
	if !strings.Contains(reloadedDef.Instructions, "Keep answers under 3 sentences.") {
		t.Fatalf("reloaded persona missing overlay: %q", reloadedDef.Instructions)
	}

	wf.pinnedAgents["main"] = true
	undoneDeferred, err := mod.UndoProposal(ctx, propID, "too brief", "owner", "cli")
	if err != nil {
		t.Fatalf("UndoProposal while pinned: %v", err)
	}
	if undoneDeferred.Status != selfimprove.StatusDeferredPin || undoneDeferred.PendingPinAction != selfimprove.PinActionRollback {
		t.Fatalf("pinned undo = %+v, want deferred_pin/rollback", undoneDeferred)
	}

	wf.pinnedAgents["main"] = false
	if err := mod.Tick(ctx); err != nil {
		t.Fatalf("Tick after rollback unpin: %v", err)
	}
	finalProp, _ := mod.Store().GetProposal(ctx, propID)
	if finalProp.Status != selfimprove.StatusRolledBack {
		t.Fatalf("finalProp = %+v, want rolled_back", finalProp)
	}
	restoredDef, _ := reg.Lookup("main")
	if restoredDef.Instructions != baseSoul {
		t.Fatalf("persona not restored to base: %q", restoredDef.Instructions)
	}
}

func TestAntiRepeatBudgetPauseCurationUpstreamAndOperationsTaint(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 7, 10, 8, 0, 0, 0, time.UTC)
	db := sqlitetest.OpenMigrated(t, selfimprove.Schema())

	vault := secret.New()
	vault.Set("api_key", "sk-live-secret-token-987654321")
	sp := stubSecretPort{vault: vault}
	notifier := &fakeNotifier{}
	approvals := &fakeApprovals{}
	taint := &fakeSessionTaint{tainted: map[string]bool{"sess_tainted": true}}

	lims := &fakeLimitations{records: map[string]selfimprove.LimitationRecord{
		"lim_core": {ID: "lim_core", Kind: "missing_capability", Status: "open", Summary: "Core parser bug", OccurrenceCount: 2},
	}}
	skills := &fakeSkills{active: map[string]selfimprove.SkillStats{
		"old-skill": {ID: "sk_old", Name: "old-skill", Digest: "dig_old", CreatedAt: now.Add(-45 * 24 * time.Hour)},
	}}
	wf := &fakeWorkflows{routines: map[string]selfimprove.RoutineStats{
		"routine_old": {ID: "routine_old", Name: "old", Version: 1, SpecDigest: "spec_old", CreatedAt: now.Add(-45 * 24 * time.Hour)},
	}}
	scheds := &fakeSchedules{scheduled: map[string]bool{"routine_old": true}}
	models := &fakeModels{responses: []selfimprove.ModelCallResult{
		{Text: `{"zone":"upstream","kind":"upstream_draft","target_key":"upstream:lim_core","title":"Fix parser in /home/ubuntu/src","rationale":"Needs binary fix","upstream_draft":{"title":"Bug on mybox.tail12.ts.net","markdown_body":"Token sk-live-secret-token-987654321 failed at /home/ubuntu/app"}}`, CostMicros: 200},
		{Text: `{"verdict":"approve","rationale":"Clean upstream draft"}`, CostMicros: 100},
		{Text: `{"verdict":"approve","rationale":"Safe skill retirement"}`, CostMicros: 100},
		{Text: `{"verdict":"approve","rationale":"Safe routine retirement"}`, CostMicros: 100},
	}}

	cfg := selfimprove.Default()
	cfg.Enabled = true
	cfg.Zones.Curation = selfimprove.LevelAutoIfProven
	mod, err := selfimprove.New(&selfimprove.Deps{
		DB:           db,
		Config:       &cfg,
		Now:          func() time.Time { return now },
		Limitations:  lims,
		Skills:       skills,
		Workflows:    wf,
		Schedules:    scheds,
		Approvals:    approvals,
		Notifier:     notifier,
		Secrets:      sp,
		Models:       models,
		SessionTaint: taint,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	upRes, err := mod.RunProposeCycle(ctx, "lim_core", true, selfimprove.OriginOwner, "owner", "cli")
	if err != nil {
		t.Fatalf("upstream RunProposeCycle: %v", err)
	}
	upProp, err := mod.Store().GetProposal(ctx, upRes.ProposalIDs[0])
	if err != nil || upProp.Status != selfimprove.StatusProposed {
		t.Fatalf("upstream proposal = (%+v, %v), want proposed (never auto-published)", upProp, err)
	}
	if strings.Contains(string(upProp.ArtifactJSON), "sk-live-secret-token-987654321") || strings.Contains(string(upProp.ArtifactJSON), "/home/ubuntu") {
		t.Fatalf("upstream draft leaked sensitive info: %s", upProp.ArtifactJSON)
	}

	curRes, err := mod.RunCurationCycle(ctx, selfimprove.OriginOwner, "owner", "cli")
	if err != nil {
		t.Fatalf("RunCurationCycle: %v", err)
	}
	if curRes.ProposalsCreated != 2 {
		t.Fatalf("curation created = %d, want 2 (1 skill + 1 routine)", curRes.ProposalsCreated)
	}
	var routineProp *selfimprove.Proposal
	for _, id := range curRes.ProposalIDs {
		p, _ := mod.Store().GetProposal(ctx, id)
		if p.Kind == selfimprove.KindCurationRetireRout {
			routineProp = p
		}
	}
	if routineProp == nil || routineProp.Status != selfimprove.StatusAwaitingApproval {
		t.Fatalf("scheduled routine curation = %+v, want awaiting_approval override", routineProp)
	}
	if err := mod.HandleApprovalTerminal(ctx, routineProp.ApprovalTokenID, durable.ApprovalCardStateExpired); err != nil {
		t.Fatalf("HandleApprovalTerminal: %v", err)
	}
	expiredProp, _ := mod.Store().GetProposal(ctx, routineProp.ID)
	if expiredProp.Status != selfimprove.StatusExpired {
		t.Fatalf("expiredProp status = %s, want expired", expiredProp.Status)
	}

	poolErr := fault.New(usage.ErrorCodePoolBudgetExceeded, "self_improvement daily pool cap reached")
	budgetModels := &fakeModels{errs: []error{poolErr, poolErr}}
	budgetMod, err := selfimprove.New(&selfimprove.Deps{
		DB:          db,
		Config:      &cfg,
		Now:         func() time.Time { return now },
		Limitations: lims,
		Notifier:    notifier,
		Models:      budgetModels,
	})
	if err != nil {
		t.Fatalf("New budgetMod: %v", err)
	}
	beforeNotices := len(notifier.items)
	bRes1, err := budgetMod.RunProposeCycle(ctx, "", false, selfimprove.OriginScheduled, "system", "scheduler")
	if err != nil || bRes1.Outcome != selfimprove.CycleOutcomeBudgetPaused {
		t.Fatalf("budget cycle 1 = (%+v, %v), want budget_paused", bRes1, err)
	}
	bRes2, err := budgetMod.RunProposeCycle(ctx, "", false, selfimprove.OriginScheduled, "system", "scheduler")
	if err != nil || bRes2.Outcome != selfimprove.CycleOutcomeBudgetPaused {
		t.Fatalf("budget cycle 2 = (%+v, %v), want budget_paused", bRes2, err)
	}
	if len(notifier.items)-beforeNotices != 1 {
		t.Fatalf("budget pause notifications = %d, want exactly 1 per day window", len(notifier.items)-beforeNotices)
	}

	cat := selfimprove.Catalog()
	if len(cat.Descriptors) != 9 || len(selfimprove.Behaviors()) != 1 {
		t.Fatalf("catalog descriptors = %d, behaviors = %d", len(cat.Descriptors), len(selfimprove.Behaviors()))
	}
	for _, d := range cat.Descriptors {
		if d.Surfaces != nil {
			t.Fatalf("descriptor %s must keep Surfaces nil", d.ID)
		}
		if d.Risk != operation.RiskRead && d.Exposure != operation.ExposureOwner {
			t.Fatalf("mutating descriptor %s has exposure %s, want owner", d.ID, d.Exposure)
		}
	}

	bindings := map[string]operation.Binding{}
	for _, b := range mod.Bindings() {
		bindings[b.ID] = b
	}
	_, err = bindings[selfimprove.OpZone].Preview(ctx, &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, SessionID: "sess_tainted"},
		Input:  json.RawMessage(`{"zone":"skills","level":"auto_if_proven"}`),
	})
	if !fault.HasCode(err, selfimprove.ErrorCodeTaintedForbidden) {
		t.Fatalf("tainted chat improve.zone err = %v, want %s", err, selfimprove.ErrorCodeTaintedForbidden)
	}
}
