package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type noopSkillActivationLog struct{}

func (noopSkillActivationLog) Activations(_ context.Context, _ string, _ int) ([]turn.SkillActivation, error) {
	return nil, nil
}

func TestAppDesktopSkillDraftStagerIntegratesWithSkillsEngine(t *testing.T) {
	t.Parallel()
	db, err := sqlite.Open(t.Context(), ":memory:", sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	migrations, err := sqlite.History(skills.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("migrate skills schema: %v", err)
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
	res, err := stager.StageDesktopSkillDraft(t.Context(), &desktop.SkillDraftInput{
		Name:                  "weekly-invoice-export",
		Description:           "Export weekly invoices safely",
		Instructions:          "Replay references/workflow.json steps.",
		RequestedCapabilities: []string{desktop.OpSessionStart, desktop.OpActBatch, desktop.OpCommit},
		References: []desktop.SkillDraftFile{
			{Path: "references/workflow.json", Content: `{"schema":"astral.workflow.v1","steps":[]}`},
		},
		AuthoredTaintSource: "desktop_session",
	})
	if err != nil {
		t.Fatalf("StageDesktopSkillDraft: %v", err)
	}
	if res.SkillID == "" {
		t.Fatalf("unexpected empty staged skill id: %+v", res)
	}

	wfPath := filepath.Join(root, "pending", "weekly-invoice-export", "references", "workflow.json")
	if _, err := os.Stat(wfPath); err != nil {
		t.Fatalf("expected staged references/workflow.json at %s: %v", wfPath, err)
	}
	bundle, err := mod.Engine().Review(t.Context(), res.SkillID)
	if err != nil {
		t.Fatalf("skills.Engine.Review: %v", err)
	}
	if bundle.AuthoredTaintSource != "desktop_session" {
		t.Fatalf("AuthoredTaintSource = %q, want desktop_session", bundle.AuthoredTaintSource)
	}
}
