package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type noopSkillActivationLog struct{}

func (noopSkillActivationLog) Activations(_ context.Context, _ string, _ int) ([]turn.SkillActivation, error) {
	return nil, nil
}

func TestAppDesktopSkillDraftStagerIntegratesWithSkillsEngine(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "astral-skill-compile.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	migrations, err := sqlite.History(skills.Schema(), desktop.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("migrate schemas: %v", err)
	}

	root := t.TempDir()
	cfg := skills.Default()
	cfg.Roots = []string{root}
	mod, err := skills.New(t.Context(), &skills.ModuleDeps{
		DB:          db,
		Config:      &cfg,
		Activations: noopSkillActivationLog{},
	})
	if err != nil {
		t.Fatalf("skills.New: %v", err)
	}
	stager := &appDesktopSkillDraftStager{
		engine: mod.Engine(),
		root:   root,
	}

	dStore, err := desktop.NewStore(db)
	if err != nil {
		t.Fatalf("desktop.NewStore: %v", err)
	}
	now := time.Now().UTC()
	if err := dStore.CreateSession(t.Context(), &desktop.SessionRecord{
		ID:                    "ds_real_compile",
		OwnerID:               "owner-1",
		ConversationSessionID: "conv-real-compile",
		TargetKind:            desktop.TargetVirtual,
		Mode:                  desktop.ModeBackground,
		State:                 desktop.StateCompleted,
		MaxSteps:              50,
		StartedAt:             now,
		EndedAt:               now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := dStore.AppendAudit(t.Context(), &desktop.ActionAuditEntry{
		ID:              "da_real_1",
		SessionID:       "ds_real_compile",
		StepSeq:         1,
		OperationID:     desktop.OpNavigate,
		ActionKind:      "click",
		TargetAppID:     "com.erp.Portal",
		CommitClass:     desktop.CommitClassNavigate,
		Outcome:         desktop.OutcomeSucceeded,
		StepLocatorJSON: `{"app_id":"com.erp.Portal","role":"button","name":"Export","action_kind":"click"}`,
		CreatedAt:       now,
	}); err != nil {
		t.Fatalf("AppendAudit: %v", err)
	}

	dCfg := desktop.Default()
	dCfg.Enabled = true
	dSvc, err := desktop.NewService(&desktop.ServiceDeps{
		Config:      dCfg,
		Store:       dStore,
		SkillStager: stager,
	})
	if err != nil {
		t.Fatalf("desktop.NewService: %v", err)
	}

	first, err := dSvc.CompileSkill(t.Context(), &desktop.CompileSkillInput{
		OwnerID:     "owner-1",
		SessionID:   "ds_real_compile",
		SkillName:   "weekly-invoice-export",
		Description: "Export weekly invoices safely",
	})
	if err != nil {
		t.Fatalf("first CompileSkill: %v", err)
	}
	if first.SkillID == "" || first.AlreadyCompiled {
		t.Fatalf("unexpected first compile result: %+v", first)
	}

	wfPath := filepath.Join(root, "pending", "weekly-invoice-export", "references", "workflow.json")
	if _, err := os.Stat(wfPath); err != nil {
		t.Fatalf("expected staged references/workflow.json at %s: %v", wfPath, err)
	}
	bundle, err := mod.Engine().Review(t.Context(), first.SkillID)
	if err != nil {
		t.Fatalf("skills.Engine.Review: %v", err)
	}
	if bundle.AuthoredTaintSource != "desktop_session" {
		t.Fatalf("AuthoredTaintSource = %q, want desktop_session", bundle.AuthoredTaintSource)
	}

	_ = db.Close()
	db2, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("reopen sqlite: %v", err)
	}
	defer func() { _ = db2.Close() }()
	mod2, err := skills.New(t.Context(), &skills.ModuleDeps{
		DB:          db2,
		Config:      &cfg,
		Activations: noopSkillActivationLog{},
	})
	if err != nil {
		t.Fatalf("skills.New after restart: %v", err)
	}
	dStore2, err := desktop.NewStore(db2)
	if err != nil {
		t.Fatalf("desktop.NewStore after restart: %v", err)
	}
	dSvc2, err := desktop.NewService(&desktop.ServiceDeps{
		Config: dCfg,
		Store:  dStore2,
		SkillStager: &appDesktopSkillDraftStager{
			engine: mod2.Engine(),
			root:   root,
		},
	})
	if err != nil {
		t.Fatalf("desktop.NewService after restart: %v", err)
	}

	second, err := dSvc2.CompileSkill(t.Context(), &desktop.CompileSkillInput{
		OwnerID:   "owner-1",
		SessionID: "ds_real_compile",
		SkillName: "weekly-invoice-export",
	})
	if err != nil {
		t.Fatalf("idempotent re-compile after restart: %v", err)
	}
	if !second.AlreadyCompiled || second.SkillID != first.SkillID {
		t.Fatalf("expected idempotent hit with skill_id=%q, got %+v", first.SkillID, second)
	}

	if _, err := dSvc2.CompileSkill(t.Context(), &desktop.CompileSkillInput{
		OwnerID:   "owner-1",
		SessionID: "ds_real_compile",
		SkillName: "other-export-slug",
	}); !fault.HasCode(err, desktop.ErrorCodeAlreadyCompiled) {
		t.Fatalf("different slug without force_new must fail already_compiled, got %v", err)
	}

	forced, err := dSvc2.CompileSkill(t.Context(), &desktop.CompileSkillInput{
		OwnerID:   "owner-1",
		SessionID: "ds_real_compile",
		SkillName: "other-export-slug",
		ForceNew:  true,
	})
	if err != nil {
		t.Fatalf("force_new re-compile: %v", err)
	}
	if forced.AlreadyCompiled || forced.SkillID == first.SkillID {
		t.Fatalf("expected new staged skill id for force_new, got %+v", forced)
	}
}
