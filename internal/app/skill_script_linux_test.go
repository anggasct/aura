//go:build linux

package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestSkillRunScriptApprovalCardExactDisplayAndNoStandingGrant(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	session := turn.Session{ID: "sess-skill-card", OwnerID: principal.OwnerID}
	if err := turnstore.NewSessionService(db).Create(ctx, &session); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	var prompts []toolbroker.ApprovalPrompt
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          executor,
		ApprovalDecider: func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
			prompts = append(prompts, *prompt)
			return false, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	noop := func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{}`)}, nil
	}
	if err := broker.RegisterProvider(skills.NewToolProvider(noop)); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	args := json.RawMessage(`{"skill_id":"skills/csv-clean@a1b2c3d4e5f6","script":"scripts/clean.py","cwd":"data","args":["--in","raw.csv"],"stdin":"a,b\n"}`)
	_, err = broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:       "req-card-1",
		TurnID:          "turn-1",
		SessionID:       session.ID,
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		ToolName:        skills.RunScriptToolName,
		ToolVersion:     tools.Version,
		Arguments:       args,
		Capabilities:    []string{"exec-linux"},
		Trust:           approval.TrustOwnerInput,
		Deadline:        time.Now().Add(time.Minute),
		IdempotencyKey:  "idem-card-1",
		EventSequence:   1,
		EventInvocation: "inv-card-1",
		EventBranch:     "main",
		EventAuthor:     "agent",
	})
	if err == nil {
		t.Fatal("expected approval denial error")
	}
	if len(prompts) != 1 {
		t.Fatalf("prompts = %d, want 1", len(prompts))
	}
	p := prompts[0]
	if p.StandingGrantAllowed {
		t.Fatal("StandingGrantAllowed = true, want false for NoStandingGrant tool")
	}
	if !strings.HasPrefix(p.Arguments, "skill_id: skills/csv-clean@a1b2c3d4e5f6\nscript: scripts/clean.py\ncwd: data\n") {
		t.Fatalf("exact display card order unexpected:\n%s", p.Arguments)
	}
}
