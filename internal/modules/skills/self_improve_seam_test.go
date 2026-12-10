package skills_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestSkillActivationStatsRevisionStagingSupersedeRestoreAndRetire(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, skills.Schema())
	store, err := skills.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	root := t.TempDir()
	engine, err := skills.NewEngine(store, &skills.EngineConfig{
		Dirs:                 []string{root},
		MaxIndexed:           64,
		MaxInstructionRunes:  20000,
		MaxResourceBytes:     1 << 20,
		ScriptToolName:       "skill_run_script",
		ScriptToolCapability: "shell.execute",
		PolicyVersion:        skills.PolicyVersion,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	name64 := strings.Repeat("a", 64)
	sum1, err := engine.StageRevisionDraft(ctx, &skills.DraftSpec{
		Name:         name64,
		Description:  "First revision of a sixty-four character skill",
		Instructions: "# Rev 1\n\nFollow revision one.\n",
	}, root, nil)
	if err != nil {
		t.Fatalf("StageRevisionDraft rev1: %v", err)
	}
	if !sum1.Valid || !sum1.Inserted {
		t.Fatalf("sum1 = %+v, want Valid=true Inserted=true", sum1)
	}

	if _, err := engine.Reject(ctx, sum1.ID, "test reject before requeue"); err != nil {
		t.Fatalf("Reject rev1: %v", err)
	}
	requeued, err := engine.StageRevisionDraft(ctx, &skills.DraftSpec{
		Name:         name64,
		Description:  "First revision of a sixty-four character skill",
		Instructions: "# Rev 1\n\nFollow revision one.\n",
	}, root, nil)
	if err != nil {
		t.Fatalf("requeue identical rejected revision: %v", err)
	}
	if requeued.ID != sum1.ID || !requeued.Inserted {
		t.Fatalf("requeued = %+v, want ID=%s Inserted=true", requeued, sum1.ID)
	}

	superseded, err := engine.AcceptAndSupersede(ctx, sum1.ID, sum1.Digest, nil, "")
	if err != nil {
		t.Fatalf("AcceptAndSupersede rev1: %v", err)
	}
	if superseded != "" {
		t.Fatalf("superseded rev1 = %q, want empty", superseded)
	}

	act, err := engine.Activate(ctx, name64, "testing activation counter")
	if err != nil {
		t.Fatalf("Activate rev1: %v", err)
	}
	if act.SkillID != sum1.ID {
		t.Fatalf("Activate SkillID = %q, want %q", act.SkillID, sum1.ID)
	}

	stats, err := store.ListStats(ctx)
	if err != nil {
		t.Fatalf("ListStats: %v", err)
	}
	if len(stats) != 1 || stats[0].ID != sum1.ID || stats[0].ActivationCount != 1 || stats[0].LastActivatedAt.IsZero() {
		t.Fatalf("stats = %+v, want 1 active skill with ActivationCount=1", stats)
	}

	sum2, err := engine.StageRevisionDraft(ctx, &skills.DraftSpec{
		Name:         name64,
		Description:  "Second revision of a sixty-four character skill",
		Instructions: "# Rev 2\n\nFollow revision two.\n",
	}, root, nil)
	if err != nil {
		t.Fatalf("StageRevisionDraft rev2: %v", err)
	}
	superseded, err = engine.AcceptAndSupersede(ctx, sum2.ID, sum2.Digest, nil, "")
	if err != nil {
		t.Fatalf("AcceptAndSupersede rev2: %v", err)
	}
	if superseded != sum1.ID {
		t.Fatalf("superseded = %q, want %q", superseded, sum1.ID)
	}

	if err := engine.RestoreSkill(ctx, sum2.ID, sum1.ID, sum1.Digest, "undo promotion"); err != nil {
		t.Fatalf("RestoreSkill: %v", err)
	}
	actAfterRestore, err := engine.Activate(ctx, name64, "verify restored rev1")
	if err != nil || actAfterRestore.SkillID != sum1.ID {
		t.Fatalf("Activate after restore = (%+v, %v), want SkillID=%s", actAfterRestore, err, sum1.ID)
	}

	if err := engine.RestoreSkill(ctx, sum2.ID, sum1.ID, sum1.Digest, "stale undo"); !fault.HasCode(err, skills.ErrorCodeSkillInvalid) {
		t.Fatalf("stale RestoreSkill err = %v, want %s", err, skills.ErrorCodeSkillInvalid)
	}

	rev1Dir := filepath.Join(root, "pending", name64, sum1.Digest[:12])
	if err := os.WriteFile(filepath.Join(rev1Dir, "SKILL.md"), []byte("tampered"), 0o600); err != nil {
		t.Fatalf("tamper rev1: %v", err)
	}
	if err := engine.RetireSkill(ctx, sum1.ID, "stale unused skill"); err != nil {
		t.Fatalf("RetireSkill: %v", err)
	}
	if err := engine.RestoreSkill(ctx, "", sum1.ID, sum1.Digest, "restore tampered"); !fault.HasCode(err, skills.ErrorCodeSkillDigestChanged) {
		t.Fatalf("tampered RestoreSkill err = %v, want %s", err, skills.ErrorCodeSkillDigestChanged)
	}
	_ = time.Second
}
