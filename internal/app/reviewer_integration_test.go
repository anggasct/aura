package app

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func newReviewerCRUDTestRig(t *testing.T, decider toolbroker.ApprovalDecider) (*toolbroker.Broker, *reviewer.Module) {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), operation.Schema(), reviewer.Schema())
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID:        "sess-crud",
		OwnerID:   principal.OwnerID,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db), Clock: clock})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	cfg := reviewer.Default()
	cfg.Enabled = true
	mod, err := reviewer.New(&reviewer.Deps{
		DB:     db,
		Config: cfg,
		Clock:  clock,
	})
	if err != nil {
		t.Fatalf("reviewer.New: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:         effects,
		ApprovalDecider: decider,
		ApprovalReachable: func(string) bool {
			return true
		},
		ActionReviewer: mod,
		Clock:          clock,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	confirmer, err := operation.NewConfirmer(t.TempDir())
	if err != nil {
		t.Fatalf("NewConfirmer: %v", err)
	}
	reg, err := operation.NewRegistry([]operation.Catalog{reviewer.Catalog()}, mod.Bindings(), &operation.Deps{
		DB:        db,
		Effects:   effects,
		Tools:     broker,
		Confirmer: confirmer,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := broker.RegisterProvider(reg); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	return broker, mod
}

func TestReviewerRuleCRUDRequiresOwnerCard(t *testing.T) {
	t.Parallel()
	var ownerPrompts atomic.Int32
	broker, mod := newReviewerCRUDTestRig(t, func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
		if !prompt.FreshApproval {
			t.Errorf("expected FreshApproval=true on %s", prompt.ToolName)
		}
		ownerPrompts.Add(1)
		return true, nil
	})

	addArgs := json.RawMessage(`{
		"name": "Calendar standups",
		"description": "Approve personal calendar standup events",
		"effect": "allow",
		"scope": {"targets":["calendar_create"],"argument_constraints":[{"field":"calendar","op":"equals","value":"personal"}]},
		"limits": {"max_approvals_per_day":10,"max_approvals_per_session":3,"allowed_origins":["terminal"]}
	}`)
	addRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:             "call-add-1",
		TurnID:                "turn-1",
		SessionID:             "sess-crud",
		PrincipalID:           principal.OwnerID,
		PrincipalClass:        principal.ClassOwner,
		AgentID:               "default",
		ToolName:              "aura_reviewer_rule_add",
		ToolVersion:           tools.Version,
		Arguments:             addArgs,
		Trust:                 approval.TrustOwnerInput,
		IdempotencyKey:        "idem-add-1",
		AllocateEventSequence: true,
		EventAuthor:           "default",
		Origin:                turn.OriginTerminal,
	})
	if err != nil {
		t.Fatalf("Execute reviewer.rule.add: %v", err)
	}
	if ownerPrompts.Load() != 1 {
		t.Fatalf("ownerPrompts after add = %d, want 1", ownerPrompts.Load())
	}

	var added struct {
		ID         string `json:"id"`
		Version    int    `json:"version"`
		RuleSHA256 string `json:"rule_sha256"`
	}
	if err := json.Unmarshal(addRes.Output, &added); err != nil {
		t.Fatalf("unmarshal add output: %v (raw=%s)", err, string(addRes.Output))
	}
	if added.ID == "" || added.Version != 1 || len(added.RuleSHA256) != 64 {
		t.Fatalf("unexpected added rule: %+v", added)
	}

	revs, err := mod.Store().ListRuleRevisions(t.Context(), added.ID)
	if err != nil || len(revs) != 1 || revs[0].ChangeKind != "create" || revs[0].RuleSHA256 != added.RuleSHA256 {
		t.Fatalf("revisions after add = (%+v, %v), want 1 create revision with sha256", revs, err)
	}
}

func TestReviewerRuleCRUDRefusedOnTaintedSession(t *testing.T) {
	t.Parallel()
	var ownerPrompts atomic.Int32
	broker, _ := newReviewerCRUDTestRig(t, func(_ context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
		ownerPrompts.Add(1)
		return true, nil
	})

	addArgs := json.RawMessage(`{
		"name": "Tainted rule attempt",
		"description": "Should be refused on tainted session",
		"effect": "allow",
		"scope": {"targets":["calendar_create"],"argument_constraints":[{"field":"calendar","op":"equals","value":"personal"}]},
		"limits": {"max_approvals_per_day":10,"max_approvals_per_session":3,"allowed_origins":["terminal"]}
	}`)
	_, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:             "call-tainted-1",
		TurnID:                "turn-1",
		SessionID:             "sess-crud",
		PrincipalID:           principal.OwnerID,
		PrincipalClass:        principal.ClassOwner,
		AgentID:               "default",
		ToolName:              "aura_reviewer_rule_add",
		ToolVersion:           tools.Version,
		Arguments:             addArgs,
		Trust:                 approval.TrustDerivedUntrusted,
		Tainted:               true,
		IdempotencyKey:        "idem-tainted-1",
		AllocateEventSequence: true,
		EventAuthor:           "default",
		Origin:                turn.OriginTerminal,
	})
	if !fault.HasCode(err, toolbroker.ResultUntrustedInputTrustGrant) {
		t.Fatalf("tainted reviewer.rule.add err = %v, want ResultUntrustedInputTrustGrant", err)
	}
	if ownerPrompts.Load() != 0 {
		t.Fatalf("ownerPrompts on tainted rule add = %d, want 0", ownerPrompts.Load())
	}
}
