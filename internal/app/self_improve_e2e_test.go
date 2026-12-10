package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type spySettlementHook struct {
	resolved []string
	terminal []string
}

func (s *spySettlementHook) OnResolved(_ context.Context, card *durable.ApprovalCard, decision string) error {
	s.resolved = append(s.resolved, card.EffectiveKind()+":"+card.TokenID+":"+decision)
	return nil
}

func (s *spySettlementHook) OnTerminal(_ context.Context, card *durable.ApprovalCard, state string) error {
	s.terminal = append(s.terminal, card.EffectiveKind()+":"+card.TokenID+":"+state)
	return nil
}

type stubSelfImproveModels struct {
	responses []string
	idx       int
}

func (s *stubSelfImproveModels) InvokeZeroTool(_ context.Context, _ *selfimprove.ModelCallRequest) (selfimprove.ModelCallResult, error) {
	if s.idx >= len(s.responses) {
		return selfimprove.ModelCallResult{Text: `{"verdict":"approve","rationale":"approved"}`, ModelName: "stub-reviewer"}, nil
	}
	out := s.responses[s.idx]
	s.idx++
	return selfimprove.ModelCallResult{Text: out, ModelName: "stub-model", CostMicros: 250}, nil
}

func TestSelfImproveCompositionRootE2E(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)

	db := sqlitetest.OpenMigrated(t, Schemas()...)
	cfg := appconfig.Default()
	cfg.SelfImprovement.Enabled = true
	cfg.SelfImprovement.Zones.Instructions = selfimprove.LevelBuildAndApprove

	registry, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	limStore, err := limitation.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("limitation.NewSQLiteStore: %v", err)
	}
	recorded, err := limStore.Record(ctx, &limitation.RecordInput{
		Category:        limitation.CategoryOwnerCorrection,
		CapabilityGroup: "assistant",
		SignalKind:      limitation.SignalOwnerManual,
		SubjectKey:      "concise_reply",
		Origin:          limitation.OriginOwner,
		Status:          limitation.StatusOpen,
		Severity:        limitation.SeverityMedium,
		Summary:         "Keep answers concise and direct",
		Detail:          "Owner requested short answers",
	})
	if err != nil {
		t.Fatalf("limStore.Record: %v", err)
	}

	approvalStore := durablesqlite.NewApprovalCardStore(db)
	vault := secret.New()
	vault.Set("prod_key", "aura-secret-canary-99999")
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("usage.NewLedger: %v", err)
	}
	if err := ledger.SetPoolCap(ctx, usage.PoolSelfImprovement, 1_000_000, 15_000_000); err != nil {
		t.Fatalf("SetPoolCap: %v", err)
	}

	models := &stubSelfImproveModels{responses: []string{
		`{"zone":"instructions","kind":"instruction_overlay","target_key":"main","title":"Add concise guidance","rationale":"Match owner preference","overlay":{"agent_id":"main","overlay_text":"Be concise and direct."}}`,
		`{"verdict":"approve","rationale":"Safe additive persona instruction"}`,
	}}

	mod, err := selfimprove.New(&selfimprove.Deps{
		DB:              db,
		Config:          cfg.SelfImprovement,
		Now:             func() time.Time { return now },
		Limitations:     &selfImproveLimitationsAdapter{store: limStore},
		Personas:        selfImprovePersonasAdapter{registry: registry},
		ConfigValidator: selfImproveConfigValidator{},
		Models:          models,
		Approvals:       &selfImproveApprovalsAdapter{store: approvalStore},
		Budget:          &selfImproveBudgetAdapter{ledger: ledger},
		Secrets:         selfImproveSecretAdapter{vault: vault},
		SessionTaint:    selfImproveSessionTaintAdapter{reader: turnstore.NewTaintReader(db)},
	})
	if err != nil {
		t.Fatalf("selfimprove.New: %v", err)
	}

	appDeviceSpy := &spySettlementHook{}
	composite := &compositeApprovalSettlementHook{appDevice: appDeviceSpy}
	composite.BindSelfImprove(&selfImproveApprovalHook{mod: mod})

	if err := composite.OnResolved(ctx, &durable.ApprovalCard{
		TokenID: "pair_tok_1",
		Kind:    durable.ApprovalKindPairing,
	}, durable.ApprovalDecisionApproved); err != nil {
		t.Fatalf("composite pairing OnResolved: %v", err)
	}
	if len(appDeviceSpy.resolved) != 1 || !strings.HasPrefix(appDeviceSpy.resolved[0], "pairing:pair_tok_1") {
		t.Fatalf("composite hook failed to route pairing card to appDevice: %v", appDeviceSpy.resolved)
	}

	runRes, err := mod.RunProposeCycle(ctx, recorded.ID, false, selfimprove.OriginOwner, principal.OwnerID, "cli")
	if err != nil {
		t.Fatalf("RunProposeCycle: %v", err)
	}
	if runRes.ProposalsCreated != 1 {
		t.Fatalf("ProposalsCreated = %d, want 1", runRes.ProposalsCreated)
	}
	propID := runRes.ProposalIDs[0]
	prop, err := mod.Store().GetProposal(ctx, propID)
	if err != nil || prop.Status != selfimprove.StatusAwaitingApproval || prop.ApprovalTokenID == "" {
		t.Fatalf("proposal after cycle = (%+v, %v), want awaiting_approval with approval token", prop, err)
	}

	card, found, err := approvalStore.GetCardByToken(ctx, prop.ApprovalTokenID)
	if err != nil || !found {
		t.Fatalf("GetCardByToken = (%v, %v)", found, err)
	}
	if card.Kind != durable.ApprovalKindSelfImprove || !card.RequiresAppUnlock() || card.StandingAllowed {
		t.Fatalf("persisted durable approval card contract violation: %+v", card)
	}

	if err := composite.OnResolved(ctx, card, durable.ApprovalDecisionApproved); err != nil {
		t.Fatalf("composite self_improve OnResolved: %v", err)
	}
	promoted, err := mod.Store().GetProposal(ctx, propID)
	if err != nil || promoted.Status != selfimprove.StatusPromoted {
		t.Fatalf("promoted = (%+v, %v), want promoted", promoted, err)
	}
	liveMain, _ := registry.Lookup(auraagent.DefaultID)
	if !strings.Contains(liveMain.Instructions, "Be concise and direct.") {
		t.Fatalf("live persona instructions missing promoted overlay: %q", liveMain.Instructions)
	}

	restartedRegistry, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("restarted buildAgentRegistry: %v", err)
	}
	if err := restoreSelfImproveOverlays(ctx, db, &cfg, restartedRegistry, nil); err != nil {
		t.Fatalf("restoreSelfImproveOverlays: %v", err)
	}
	restartedMain, _ := restartedRegistry.Lookup(auraagent.DefaultID)
	if !strings.Contains(restartedMain.Instructions, "Be concise and direct.") {
		t.Fatalf("restarted persona instructions missing restored overlay: %q", restartedMain.Instructions)
	}

	eventStore := turnstore.NewEventStore(db)
	sessions := turnstore.NewSessionService(db)
	if err := sessions.Create(ctx, &turn.Session{
		ID:        "chat-tainted-1",
		OwnerID:   principal.OwnerID,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	taintPayload, err := json.Marshal(turn.TaintMark{Source: turn.TaintSourceSelfImprove, Detail: "fetched page"})
	if err != nil {
		t.Fatalf("marshal taint mark: %v", err)
	}
	if _, err := eventStore.AppendSequenced(ctx, "chat-tainted-1", &turn.Event{
		ID:            "ev-taint-1",
		SessionID:     "chat-tainted-1",
		Author:        "system",
		Kind:          turn.EventKindSessionTainted,
		SchemaVersion: 1,
		Payload:       taintPayload,
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("AppendSequenced taint event: %v", err)
	}

	bindings := map[string]operation.Binding{}
	for _, b := range mod.Bindings() {
		bindings[b.ID] = b
	}
	_, err = bindings[selfimprove.OpZone].Preview(ctx, &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, SessionID: "chat-tainted-1", PrincipalID: principal.OwnerID},
		Input:  json.RawMessage(`{"zone":"skills","level":"auto_if_proven"}`),
	})
	if !fault.HasCode(err, selfimprove.ErrorCodeTaintedForbidden) {
		t.Fatalf("persisted tainted chat improve.zone err = %v, want %s", err, selfimprove.ErrorCodeTaintedForbidden)
	}

	if _, err := selfimprove.SanitizeUpstreamDraft("leak aura-secret-canary-99999 in /home/ubuntu/secret.yaml", selfImproveSecretAdapter{vault: vault}); err != nil {
		t.Fatalf("SanitizeUpstreamDraft: %v", err)
	}

	if _, err := mod.Store().RecordCycleLog(ctx, &selfimprove.CycleLog{
		Kind:      selfimprove.CycleKindPropose,
		Outcome:   selfimprove.CycleOutcomeSilent,
		CreatedAt: now.Add(-120 * 24 * time.Hour),
	}); err != nil {
		t.Fatalf("RecordCycleLog old: %v", err)
	}
	pruned, err := mod.PruneCycleLogs(ctx)
	if err != nil || pruned < 1 {
		t.Fatalf("PruneCycleLogs = (%d, %v), want >= 1", pruned, err)
	}
}
