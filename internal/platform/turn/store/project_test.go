package turnstore_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func TestSessionProjectBindingFilterForkAndArchive(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), workspace.Schema())
	ts := turnstore.NewTurnStore(db)

	projStore, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{DB: db})
	if err != nil {
		t.Fatalf("NewProjectStore: %v", err)
	}
	projA, err := projStore.CreateProject(ctx, &workspace.CreateProjectRequest{
		OwnerID: "owner-1",
		Name:    "Alpha",
		Slug:    "alpha",
	})
	if err != nil {
		t.Fatalf("CreateProject alpha: %v", err)
	}
	projB, err := projStore.CreateProject(ctx, &workspace.CreateProjectRequest{
		OwnerID: "owner-1",
		Name:    "Beta",
		Slug:    "beta",
	})
	if err != nil {
		t.Fatalf("CreateProject beta: %v", err)
	}
	projArchived, err := projStore.CreateProject(ctx, &workspace.CreateProjectRequest{
		OwnerID: "owner-1",
		Name:    "Archived",
		Slug:    "archived",
	})
	if err != nil {
		t.Fatalf("CreateProject archived: %v", err)
	}
	if _, err := projStore.SetProjectArchived(ctx, "owner-1", projArchived.ID, true); err != nil {
		t.Fatalf("SetProjectArchived: %v", err)
	}
	projOtherOwner, err := projStore.CreateProject(ctx, &workspace.CreateProjectRequest{
		OwnerID: "owner-2",
		Name:    "Other",
		Slug:    "other",
	})
	if err != nil {
		t.Fatalf("CreateProject other owner: %v", err)
	}

	baseTime := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	for _, s := range []turn.Session{
		{ID: "main/app/s-general-1", OwnerID: "owner-1", AgentID: "main", Origin: "app", CreatedAt: baseTime, UpdatedAt: baseTime},
		{ID: "main/app/s-general-2", OwnerID: "owner-1", AgentID: "main", Origin: "app", CreatedAt: baseTime, UpdatedAt: baseTime.Add(time.Minute)},
		{ID: "main/app/s-alpha-1", OwnerID: "owner-1", AgentID: "main", Origin: "app", ProjectID: projA.ID, CreatedAt: baseTime, UpdatedAt: baseTime.Add(2 * time.Minute)},
		{ID: "main/app/s-alpha-2", OwnerID: "owner-1", AgentID: "main", Origin: "app", ProjectID: projA.ID, CreatedAt: baseTime, UpdatedAt: baseTime.Add(3 * time.Minute)},
	} {
		sess := s
		if err := ts.CreateSession(ctx, &sess); err != nil {
			t.Fatalf("CreateSession %s: %v", sess.ID, err)
		}
	}

	t.Run("ListOwnerSessions filters by project_id and none with pagination", func(t *testing.T) {
		alphaPage1, err := ts.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{
			OwnerID:   "owner-1",
			ProjectID: projA.ID,
			Limit:     1,
		})
		if err != nil {
			t.Fatalf("ListOwnerSessions alpha page1: %v", err)
		}
		if len(alphaPage1.Sessions) != 1 || alphaPage1.Sessions[0].ID != "main/app/s-alpha-2" || alphaPage1.Sessions[0].ProjectID != projA.ID || !alphaPage1.HasMore {
			t.Fatalf("unexpected alpha page1: %+v", alphaPage1)
		}
		alphaPage2, err := ts.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{
			OwnerID:   "owner-1",
			ProjectID: projA.ID,
			Cursor:    alphaPage1.NextCursor,
			Limit:     1,
		})
		if err != nil {
			t.Fatalf("ListOwnerSessions alpha page2: %v", err)
		}
		if len(alphaPage2.Sessions) != 1 || alphaPage2.Sessions[0].ID != "main/app/s-alpha-1" || alphaPage2.HasMore {
			t.Fatalf("unexpected alpha page2: %+v", alphaPage2)
		}

		generalPage, err := ts.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{
			OwnerID:   "owner-1",
			ProjectID: turnstore.ProjectFilterNone,
			Limit:     10,
		})
		if err != nil {
			t.Fatalf("ListOwnerSessions general: %v", err)
		}
		if len(generalPage.Sessions) != 2 {
			t.Fatalf("general session count = %d, want 2", len(generalPage.Sessions))
		}
		for _, item := range generalPage.Sessions {
			if item.ProjectID != "" {
				t.Fatalf("general session %s unexpectedly has ProjectID=%q", item.ID, item.ProjectID)
			}
		}
	})

	t.Run("SetSessionProject validates owner archived missing and detaches to General", func(t *testing.T) {
		if err := ts.SetSessionProject(ctx, "owner-1", "main/app/s-general-1", projB.ID); err != nil {
			t.Fatalf("SetSessionProject bind to beta: %v", err)
		}
		got, err := ts.Get(ctx, "main/app/s-general-1")
		if err != nil || got.ProjectID != projB.ID {
			t.Fatalf("Get after bind = (%q, %v), want %q", got.ProjectID, err, projB.ID)
		}

		if err := ts.SetSessionProject(ctx, "owner-1", "main/app/s-general-1", ""); err != nil {
			t.Fatalf("SetSessionProject detach to General: %v", err)
		}
		got, err = ts.Get(ctx, "main/app/s-general-1")
		if err != nil || got.ProjectID != "" {
			t.Fatalf("Get after detach = (%q, %v), want empty", got.ProjectID, err)
		}

		if err := ts.SetSessionProject(ctx, "owner-1", "main/app/s-general-1", projArchived.ID); !fault.HasCode(err, turnstore.ErrorCodeProjectArchived) {
			t.Fatalf("SetSessionProject archived = %v, want %s", err, turnstore.ErrorCodeProjectArchived)
		}
		if err := ts.SetSessionProject(ctx, "owner-1", "main/app/s-general-1", projOtherOwner.ID); !fault.HasCode(err, turnstore.ErrorCodeProjectNotFound) {
			t.Fatalf("SetSessionProject other owner project = %v, want %s", err, turnstore.ErrorCodeProjectNotFound)
		}
		if err := ts.SetSessionProject(ctx, "owner-1", "main/app/s-general-1", "proj_missing"); !fault.HasCode(err, turnstore.ErrorCodeProjectNotFound) {
			t.Fatalf("SetSessionProject missing project = %v, want %s", err, turnstore.ErrorCodeProjectNotFound)
		}
		if err := ts.SetSessionProject(ctx, "owner-2", "main/app/s-general-1", ""); !fault.HasCode(err, turnstore.ErrorCodePolicyDenied) {
			t.Fatalf("SetSessionProject wrong session owner = %v, want %s", err, turnstore.ErrorCodePolicyDenied)
		}
		if err := ts.SetSessionProject(ctx, "owner-1", "main/app/missing", ""); !fault.HasCode(err, turnstore.ErrorCodeSessionNotFound) {
			t.Fatalf("SetSessionProject missing session = %v, want %s", err, turnstore.ErrorCodeSessionNotFound)
		}
	})

	t.Run("ForkSession inherits source ProjectID", func(t *testing.T) {
		if err := ts.AppendEvent(ctx, &turn.Event{
			ID: "ev-fork-1", SessionID: "main/app/s-alpha-1", Sequence: 1, TurnID: "t1", InvocationID: "inv1",
			Author: "user", Kind: "turn.message", SchemaVersion: 1, Payload: json.RawMessage(`{"text":"hello"}`), CreatedAt: baseTime,
		}); err != nil {
			t.Fatalf("AppendEvent: %v", err)
		}

		res, err := turnstore.ForkSession(ctx, db, &turnstore.ForkRequest{
			SourceSessionID: "main/app/s-alpha-1",
			SourceSequence:  1,
			CallerOwnerID:   "owner-1",
			Now:             baseTime.Add(5 * time.Minute),
		})
		if err != nil {
			t.Fatalf("ForkSession: %v", err)
		}
		child, err := ts.Get(ctx, res.ChildSessionID)
		if err != nil {
			t.Fatalf("Get forked child: %v", err)
		}
		if child.ProjectID != projA.ID {
			t.Fatalf("forked child ProjectID = %q, want %q", child.ProjectID, projA.ID)
		}
	})

	t.Run("ArchiveSession preserves ProjectID", func(t *testing.T) {
		archived, err := ts.ListOwnerSessionsForArchive(ctx, "owner-1")
		if err != nil {
			t.Fatalf("ListOwnerSessionsForArchive: %v", err)
		}
		var foundAlpha *turnstore.ArchiveSession
		for i := range archived {
			if archived[i].ID == "main/app/s-alpha-1" {
				foundAlpha = &archived[i]
				break
			}
		}
		if foundAlpha == nil || foundAlpha.ProjectID != projA.ID {
			t.Fatalf("archive session missing ProjectID: %+v", foundAlpha)
		}

		db2 := sqlitetest.OpenMigrated(t, turnstore.Schema(), workspace.Schema())
		ts2 := turnstore.NewTurnStore(db2)
		imported, err := ts2.ImportArchiveSession(ctx, foundAlpha)
		if err != nil || !imported {
			t.Fatalf("ImportArchiveSession = (%v, %v), want (true, nil)", imported, err)
		}
		reloaded, err := ts2.Get(ctx, foundAlpha.ID)
		if err != nil || reloaded.ProjectID != projA.ID {
			t.Fatalf("reloaded archived session ProjectID = (%q, %v), want %q", reloaded.ProjectID, err, projA.ID)
		}
	})
}
