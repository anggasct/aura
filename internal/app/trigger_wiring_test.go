package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestTriggerScriptSourceServerAndCLILazyWiring(t *testing.T) {
	t.Parallel()
	skillRoot := t.TempDir()
	scriptContent := "#!/bin/sh\nprintf '{\"triggered\":false}\\n'\n"
	sum := sha256.Sum256([]byte(scriptContent))
	wantDigest := hex.EncodeToString(sum[:])

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), operation.Schema(), skills.Schema(), schedule.Schema(), selfimprove.Schema())
	skillsCfg := skills.Default()
	skillsCfg.Enabled = true
	skillsCfg.Roots = []string{skillRoot}

	mod, err := skills.New(t.Context(), &skills.ModuleDeps{
		Config:      &skillsCfg,
		DB:          db,
		Activations: &skillActivationLog{events: turnstore.NewEventKindReader(db)},
	})
	if err != nil {
		t.Fatalf("skills.New: %v", err)
	}
	staged, err := mod.Engine().StageDraftPackage(t.Context(), &skills.DraftSpec{
		Name:                  "ops-check",
		Description:           "Health pre-check trigger skill.",
		Instructions:          "Run bundled pre-check script.",
		RequestedCapabilities: []string{skills.DefaultScriptCapability},
		Scripts: []skills.DraftFile{
			{Path: "scripts/check.sh", Content: scriptContent},
		},
	}, skillRoot, nil)
	if err != nil {
		t.Fatalf("StageDraftPackage: %v", err)
	}
	if _, err := mod.Engine().Accept(t.Context(), staged.ID, staged.Digest, []string{skills.DefaultScriptCapability}); err != nil {
		t.Fatalf("Accept: %v", err)
	}

	serverSource := &skillsScriptSource{engine: mod.Engine()}
	gotContent, gotDigest, err := serverSource.ResolveAndVerify(t.Context(), staged.ID, "scripts/check.sh", wantDigest)
	if err != nil || gotDigest != wantDigest || string(gotContent) != scriptContent {
		t.Fatalf("serverSource.ResolveAndVerify = (%q, %q, %v), want digest %s", string(gotContent), gotDigest, err, wantDigest)
	}

	cfg := appconfig.Default()
	cfg.Skills = &skillsCfg
	cliApp := &App{
		result: &appconfig.LoadResult{Config: &cfg},
		db:     db,
	}
	reg, err := cliApp.commandOperations(t.Context())
	if err != nil {
		t.Fatalf("commandOperations: %v", err)
	}
	preview, err := reg.Preview(t.Context(), "cron.add", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, Direct: true},
		Input: json.RawMessage(fmt.Sprintf(`{
			"name": "cli-trigger",
			"schedule": "0 * * * *",
			"channel": "telegram",
			"destination": "default",
			"overlap": "skip",
			"trigger": {"skill_id": %q, "script": "scripts/check.sh", "mode": "direct_broadcast"}
		}`, staged.ID)),
	})
	if err != nil {
		t.Fatalf("CLI cron.add preview with trigger: %v", err)
	}
	if !strings.Contains(strings.Join(preview.Lines, "\n"), "sha256:"+wantDigest[:12]) {
		t.Fatalf("CLI preview missing pinned sha256: %v", preview.Lines)
	}
}
