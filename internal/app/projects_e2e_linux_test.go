//go:build linux

package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func TestMultiFolderTurnCapturesDistinctPreTurnCheckpointsAndMeshScopeNodeLocal(t *testing.T) {
	t.Parallel()
	if !configcontrol.IsNodeLocalPath("project_folder.root_path") {
		t.Fatal("project_folder.root_path must be MeshScopeNodeLocal")
	}

	dataRoot := t.TempDir()
	dirA := t.TempDir()
	dirB := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirA, "a.txt"), []byte("before-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "b.txt"), []byte("before-b"), 0o600); err != nil {
		t.Fatal(err)
	}

	sqlitetest.Seed(t, filepath.Join(dataRoot, "aura.db"), Schemas()...)
	db, err := sqlite.Open(t.Context(), filepath.Join(dataRoot, "aura.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	projStore, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{
		DB:              db,
		StorageDataRoot: dataRoot,
	})
	if err != nil {
		t.Fatalf("NewProjectStore: %v", err)
	}
	valA, err := workspace.ValidateStationFolderPath(dirA, dataRoot, nil)
	if err != nil {
		t.Fatalf("validate dirA: %v", err)
	}
	valB, err := workspace.ValidateStationFolderPath(dirB, dataRoot, []string{valA.CanonicalPath})
	if err != nil {
		t.Fatalf("validate dirB: %v", err)
	}
	nowRaw := time.Now().UTC().Format(time.RFC3339Nano)
	proj, err := projStore.CreateProject(t.Context(), &workspace.CreateProjectRequest{
		OwnerID:      principal.OwnerID,
		Name:         "Dual Root Repo",
		Instructions: "Follow Go conventions strictly.",
		Folders: []workspace.AddProjectFolderInput{
			{
				Alias:            "folder-a",
				Location:         workspace.FolderLocationStation,
				RootPath:         valA.CanonicalPath,
				IsPrimary:        true,
				OwnerApproved:    true,
				RootDigestSHA256: valA.RootDigestSHA256,
				ApprovedAt:       nowRaw,
				ApprovedBy:       principal.OwnerID,
			},
			{
				Alias:            "folder-b",
				Location:         workspace.FolderLocationStation,
				RootPath:         valB.CanonicalPath,
				IsPrimary:        false,
				OwnerApproved:    true,
				RootDigestSHA256: valB.RootDigestSHA256,
				ApprovedAt:       nowRaw,
				ApprovedBy:       principal.OwnerID,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	sessID := "sess-dual-chk"
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID:        sessID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		ProjectID: proj.ID,
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}

	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	chkMgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:                  db,
		DataRoot:            dataRoot,
		Config:              cfg.Tools.Checkpoints,
		LatestEventSequence: turnstore.NewEventStore(db).LastSequence,
		Logger:              slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}

	executor, err := newTestToolExecutor(&toolExecutorInput{
		result:       &appconfig.LoadResult{Config: &cfg, CapabilityReport: capabilitytest.All(t)},
		db:           db,
		artifactRoot: dataRoot,
		logger:       slog.New(slog.DiscardHandler),
		wiring: &toolWiring{
			decider: func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil },
		},
		events:      turn.NewEventBus(slog.New(slog.DiscardHandler)),
		checkpoints: chkMgr,
	})
	if err != nil {
		t.Fatalf("newTestToolExecutor: %v", err)
	}

	if _, err := executor.Execute(t.Context(), &harness.BuiltinToolRequest{
		RequestID:      "req-a",
		TurnID:         "turn-dual-1",
		SessionID:      sessID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		ToolName:       "write_file",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"folder":"folder-a","path":"a.txt","content":"after-a","overwrite":true}`),
		Capabilities:   []string{"workspace-write"},
		Trust:          string(approval.TrustOwnerInput),
		IdempotencyKey: "dual/a",
	}); err != nil {
		t.Fatalf("write_file folder-a: %v", err)
	}
	if _, err := executor.Execute(t.Context(), &harness.BuiltinToolRequest{
		RequestID:      "req-b",
		TurnID:         "turn-dual-1",
		SessionID:      sessID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		ToolName:       "write_file",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"folder":"folder-b","path":"b.txt","content":"after-b","overwrite":true}`),
		Capabilities:   []string{"workspace-write"},
		Trust:          string(approval.TrustOwnerInput),
		IdempotencyKey: "dual/b",
	}); err != nil {
		t.Fatalf("write_file folder-b: %v", err)
	}

	cps, err := chkMgr.List(t.Context(), sessID, 10)
	if err != nil {
		t.Fatalf("List checkpoints: %v", err)
	}
	if len(cps) != 2 {
		t.Fatalf("checkpoints = %d, want 2 distinct per-folder checkpoints (%+v)", len(cps), cps)
	}
	seenFolders := map[string]bool{}
	for i := range cps {
		if cps[i].ProjectID != proj.ID || cps[i].FolderID == "" {
			t.Errorf("checkpoint[%d] missing project/folder metadata: %+v", i, cps[i])
		}
		seenFolders[cps[i].FolderID] = true
	}
	if len(seenFolders) != 2 {
		t.Fatalf("distinct folder_ids = %v, want 2", seenFolders)
	}

	b := newBuild(&Options{
		Surface:   SurfaceChat,
		Config:    &appconfig.LoadResult{Config: &cfg, CapabilityReport: capabilitytest.All(t)},
		LogLevel:  "error",
		LogFormat: "text",
		LogOutput: os.Stderr,
		Chat: ChatOptions{
			In:      strings.NewReader(""),
			Out:     os.Stdout,
			Diag:    os.Stderr,
			Project: proj.Slug,
			Plain:   true,
		},
	})
	b.db = db
	b.turns = turnstore.NewTurnStore(db)
	b.sessions = turnstore.NewSessionService(db)
	b.projectStore = projStore
	resolved, err := b.projectStore.ResolveProjectRef(t.Context(), principal.OwnerID, proj.Slug)
	if err != nil || resolved.ID != proj.ID {
		t.Fatalf("ResolveProjectRef(%q) = %+v (%v), want %s", proj.Slug, resolved, err, proj.ID)
	}
}
