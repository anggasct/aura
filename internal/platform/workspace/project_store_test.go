package workspace_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func openProjectTestDB(t *testing.T) *sql.DB {
	t.Helper()
	return sqlitetest.OpenMigrated(t, turnstore.Schema(), workspace.Schema())
}

func TestValidateStationFolderPathSecurity(t *testing.T) {
	base := t.TempDir()
	dataRoot := filepath.Join(base, "aura-data")
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		t.Fatalf("mkdir dataRoot: %v", err)
	}
	validRepo := filepath.Join(base, "My Aura Repo")
	if err := os.MkdirAll(filepath.Join(validRepo, ".git"), 0o700); err != nil {
		t.Fatalf("mkdir validRepo: %v", err)
	}
	siblingDir := filepath.Join(base, "docs")
	if err := os.MkdirAll(siblingDir, 0o700); err != nil {
		t.Fatalf("mkdir siblingDir: %v", err)
	}
	nestedUnderRepo := filepath.Join(validRepo, "sub")
	if err := os.MkdirAll(nestedUnderRepo, 0o700); err != nil {
		t.Fatalf("mkdir nestedUnderRepo: %v", err)
	}
	nestedUnderData := filepath.Join(dataRoot, "sub")
	if err := os.MkdirAll(nestedUnderData, 0o700); err != nil {
		t.Fatalf("mkdir nestedUnderData: %v", err)
	}
	regularFile := filepath.Join(base, "plain.txt")
	if err := os.WriteFile(regularFile, []byte("hello"), 0o600); err != nil {
		t.Fatalf("write regularFile: %v", err)
	}
	symlinkLeaf := filepath.Join(base, "link-repo")
	if err := os.Symlink(validRepo, symlinkLeaf); err != nil {
		t.Fatalf("symlink leaf: %v", err)
	}

	fakeHome := filepath.Join(base, "home")
	fakeHomeUpper := filepath.Join(base, "HOME")
	homeSub := filepath.Join(fakeHome, "work", "proj")
	if err := os.MkdirAll(homeSub, 0o700); err != nil {
		t.Fatalf("mkdir homeSub: %v", err)
	}
	if err := os.MkdirAll(fakeHomeUpper, 0o700); err != nil {
		t.Fatalf("mkdir fakeHomeUpper: %v", err)
	}
	t.Setenv("HOME", fakeHome)

	secretDirs := []string{
		filepath.Join(fakeHome, ".ssh"),
		filepath.Join(fakeHome, ".gnupg"),
		filepath.Join(fakeHome, ".aws"),
		filepath.Join(fakeHome, ".kube"),
		filepath.Join(fakeHome, ".docker"),
		filepath.Join(fakeHome, ".azure"),
		filepath.Join(fakeHome, ".config", "gcloud"),
		filepath.Join(fakeHome, ".config", "aura"),
		filepath.Join(fakeHome, ".config", "aura", "nested"),
		filepath.Join(fakeHome, ".aura"),
		filepath.Join(fakeHome, ".password-store"),
		filepath.Join(fakeHome, "Keychains"),
	}
	for _, dir := range secretDirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir secret dir %s: %v", dir, err)
		}
	}

	symlinkToSecret := filepath.Join(base, "sneaky")
	if err := os.Symlink(filepath.Join(fakeHome, ".ssh"), symlinkToSecret); err != nil {
		t.Fatalf("symlink to secret: %v", err)
	}
	secretChild := filepath.Join(fakeHome, ".ssh", "sub")
	if err := os.MkdirAll(secretChild, 0o700); err != nil {
		t.Fatalf("mkdir secretChild: %v", err)
	}

	t.Run("valid git repo and non-git dir", func(t *testing.T) {
		got, err := workspace.ValidateStationFolderPath(validRepo, dataRoot, nil)
		if err != nil {
			t.Fatalf("ValidateStationFolderPath(validRepo): %v", err)
		}
		if !got.IsGitRepo {
			t.Error("expected IsGitRepo=true")
		}
		if len(got.RootDigestSHA256) != 64 {
			t.Errorf("RootDigestSHA256 len = %d, want 64", len(got.RootDigestSHA256))
		}
		if got.SuggestedAlias != "my-aura-repo" || got.SuggestedSlug != "my-aura-repo" {
			t.Errorf("unexpected suggestions: alias=%q slug=%q", got.SuggestedAlias, got.SuggestedSlug)
		}
		if got.SuggestedName != "My Aura Repo" {
			t.Errorf("SuggestedName = %q, want %q", got.SuggestedName, "My Aura Repo")
		}

		gotSub, err := workspace.ValidateStationFolderPath(homeSub, dataRoot, []string{validRepo})
		if err != nil {
			t.Fatalf("ValidateStationFolderPath(homeSub): %v", err)
		}
		if gotSub.IsGitRepo {
			t.Error("expected IsGitRepo=false for homeSub")
		}
	})

	cases := []struct {
		name     string
		path     string
		existing []string
		wantCode workspace.ErrorCode
	}{
		{name: "empty", path: "", wantCode: workspace.ErrorCodeProjectPathInvalid},
		{name: "relative", path: "relative/dir", wantCode: workspace.ErrorCodeProjectPathInvalid},
		{name: "nul byte", path: "/tmp/a\x00b", wantCode: workspace.ErrorCodeProjectPathInvalid},
		{name: "dotdot traversal", path: base + "/docs/../docs", wantCode: workspace.ErrorCodeProjectPathInvalid},
		{name: "non-existent", path: filepath.Join(base, "missing-dir"), wantCode: workspace.ErrorCodeProjectRootUnavailable},
		{name: "regular file", path: regularFile, wantCode: workspace.ErrorCodeProjectPathInvalid},
		{name: "symlink leaf", path: symlinkLeaf, wantCode: workspace.ErrorCodeProjectPathSymlinkDenied},
		{name: "ancestor symlink to secret", path: filepath.Join(symlinkToSecret, "sub"), wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "storage exact", path: dataRoot, wantCode: workspace.ErrorCodeProjectPathNested},
		{name: "storage child", path: nestedUnderData, wantCode: workspace.ErrorCodeProjectPathNested},
		{name: "storage parent", path: base, wantCode: workspace.ErrorCodeProjectPathNested},
		{name: "overlap exact", path: validRepo, existing: []string{validRepo}, wantCode: workspace.ErrorCodeProjectFolderOverlapping},
		{name: "overlap child", path: nestedUnderRepo, existing: []string{validRepo}, wantCode: workspace.ErrorCodeProjectFolderOverlapping},
		{name: "overlap parent", path: validRepo, existing: []string{nestedUnderRepo}, wantCode: workspace.ErrorCodeProjectFolderOverlapping},
		{name: "root slash", path: "/", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "etc", path: "/etc", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "etc child", path: "/etc/ssl", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "usr", path: "/usr", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "var", path: "/var", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "proc", path: "/proc", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "sys", path: "/sys", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "dev", path: "/dev", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "boot", path: "/boot", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "root home", path: "/root", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "bin", path: "/bin", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "sbin", path: "/sbin", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "lib", path: "/lib", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "lib64", path: "/lib64", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "run", path: "/run", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "macos System", path: "/System", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "macos system lowercase", path: "/system", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "macos Library", path: "/Library", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "macos library lowercase", path: "/library", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "macos private etc", path: "/private/etc", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "macos private ETC mixed case", path: "/private/ETC", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "macos PRIVATE mixed case", path: "/PRIVATE", wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "windows drive root", path: `C:\`, wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "windows dir", path: `C:\Windows`, wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "windows program files", path: `C:\Program Files\App`, wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "exact HOME", path: fakeHome, wantCode: workspace.ErrorCodeProjectPathDenied},
		{name: "case-folded HOME", path: fakeHomeUpper, wantCode: workspace.ErrorCodeProjectPathDenied},
	}

	for _, dir := range secretDirs {
		cases = append(cases, struct {
			name     string
			path     string
			existing []string
			wantCode workspace.ErrorCode
		}{
			name:     "secret " + filepath.Base(dir),
			path:     dir,
			wantCode: workspace.ErrorCodeProjectPathDenied,
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := workspace.ValidateStationFolderPath(tc.path, dataRoot, tc.existing)
			if !fault.HasCode(err, tc.wantCode) {
				t.Fatalf("ValidateStationFolderPath(%q) err = %v, want code %s", tc.path, err, tc.wantCode)
			}
		})
	}
}

func TestProjectStoreCRUDInvariantsAndAtomicDelete(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openProjectTestDB(t)
	base := t.TempDir()
	dataRoot := filepath.Join(base, "data")
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		t.Fatalf("mkdir dataRoot: %v", err)
	}

	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	tick := func() time.Time {
		now = now.Add(time.Second)
		return now
	}

	vault := secret.New()
	vault.Set("canary", "super-secret-configured-canary-999")

	store, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{
		DB:              db,
		StorageDataRoot: dataRoot,
		SecretScreen:    vault,
		Clock:           tick,
	})
	if err != nil {
		t.Fatalf("NewProjectStore: %v", err)
	}

	t.Run("instructions secret screening fail closed", func(t *testing.T) {
		_, err := store.CreateProject(ctx, &workspace.CreateProjectRequest{
			OwnerID:      "owner-1",
			Name:         "Secret Pattern",
			Instructions: "token is ghp_1234567890abcdefghijklmnopqrstuvwxyz1234",
		})
		if !fault.HasCode(err, workspace.ErrorCodeProjectInstructionsSecretRejected) {
			t.Fatalf("CreateProject with github token = %v, want %s", err, workspace.ErrorCodeProjectInstructionsSecretRejected)
		}

		_, err = store.CreateProject(ctx, &workspace.CreateProjectRequest{
			OwnerID:      "owner-1",
			Name:         "Secret Vault",
			Instructions: "never expose super-secret-configured-canary-999 here",
		})
		if !fault.HasCode(err, workspace.ErrorCodeProjectInstructionsSecretRejected) {
			t.Fatalf("CreateProject with vault secret = %v, want %s", err, workspace.ErrorCodeProjectInstructionsSecretRejected)
		}

		clean, err := store.CreateProject(ctx, &workspace.CreateProjectRequest{
			OwnerID:      "owner-1",
			Name:         "Finances",
			Instructions: "Track monthly cashflow in IDR.",
			Color:        "emerald",
			Icon:         "book",
			Pinned:       true,
		})
		if err != nil {
			t.Fatalf("CreateProject clean: %v", err)
		}
		if clean.HostKind() != workspace.ProjectHostKindNone || len(clean.Folders) != 0 {
			t.Fatalf("expected 0-folder project, got host=%s folders=%d", clean.HostKind(), len(clean.Folders))
		}

		bad := "AKIAIOSFODNN7EXAMPLE"
		_, err = store.UpdateProject(ctx, &workspace.UpdateProjectRequest{
			OwnerID:      "owner-1",
			ProjectID:    clean.ID,
			Instructions: &bad,
		})
		if !fault.HasCode(err, workspace.ErrorCodeProjectInstructionsSecretRejected) {
			t.Fatalf("UpdateProject with AWS key = %v, want %s", err, workspace.ErrorCodeProjectInstructionsSecretRejected)
		}
	})

	t.Run("multi-root station invariants primary promotion and same-host", func(t *testing.T) {
		codeDir := filepath.Join(base, "code")
		docsDir := filepath.Join(base, "docs")
		notesDir := filepath.Join(base, "notes")
		nestedDir := filepath.Join(codeDir, "pkg")
		for _, d := range []string{codeDir, docsDir, notesDir, nestedDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatalf("mkdir %s: %v", d, err)
			}
		}

		proj, err := store.CreateProject(ctx, &workspace.CreateProjectRequest{
			OwnerID: "owner-1",
			Name:    "Aura",
			Slug:    "aura",
			Folders: []workspace.AddProjectFolderInput{
				{
					Alias:         "docs",
					Location:      workspace.FolderLocationStation,
					RootPath:      docsDir,
					ReadOnly:      true,
					OwnerApproved: true,
				},
			},
		})
		if err != nil {
			t.Fatalf("CreateProject aura: %v", err)
		}
		if len(proj.Folders) != 1 || !proj.Folders[0].IsPrimary || !proj.Folders[0].ReadOnly {
			t.Fatalf("unexpected initial folder: %+v", proj.Folders)
		}
		docsFolderID := proj.Folders[0].ID

		_, _, err = store.AddFolder(ctx, &workspace.AddProjectFolderRequest{
			OwnerID:   "owner-1",
			ProjectID: proj.ID,
			Folder: workspace.AddProjectFolderInput{
				Alias:          "remote-mix",
				Location:       workspace.FolderLocationNode,
				DeviceID:       "node-1",
				WorkspaceAlias: "repo",
			},
		})
		if !fault.HasCode(err, workspace.ErrorCodeProjectFolderHostMismatch) {
			t.Fatalf("mixed station+node err = %v, want %s", err, workspace.ErrorCodeProjectFolderHostMismatch)
		}

		proj, codeFolder, err := store.AddFolder(ctx, &workspace.AddProjectFolderRequest{
			OwnerID:   "owner-1",
			ProjectID: proj.ID,
			Folder: workspace.AddProjectFolderInput{
				Alias:         "code",
				Location:      workspace.FolderLocationStation,
				RootPath:      codeDir,
				ReadOnly:      false,
				OwnerApproved: true,
			},
		})
		if err != nil {
			t.Fatalf("AddFolder code: %v", err)
		}
		if len(proj.Folders) != 2 || !proj.Folders[0].IsPrimary || proj.Folders[0].ID != docsFolderID || codeFolder.IsPrimary {
			t.Fatalf("unexpected folders after adding code: %+v", proj.Folders)
		}

		_, _, err = store.AddFolder(ctx, &workspace.AddProjectFolderRequest{
			OwnerID:   "owner-1",
			ProjectID: proj.ID,
			Folder: workspace.AddProjectFolderInput{
				Alias:    "nested",
				Location: workspace.FolderLocationStation,
				RootPath: nestedDir,
			},
		})
		if !fault.HasCode(err, workspace.ErrorCodeProjectFolderOverlapping) {
			t.Fatalf("overlapping station folder err = %v, want %s", err, workspace.ErrorCodeProjectFolderOverlapping)
		}

		_, _, err = store.AddFolder(ctx, &workspace.AddProjectFolderRequest{
			OwnerID:   "owner-1",
			ProjectID: proj.ID,
			Folder: workspace.AddProjectFolderInput{
				Alias:    "code",
				Location: workspace.FolderLocationStation,
				RootPath: notesDir,
			},
		})
		if !fault.HasCode(err, workspace.ErrorCodeProjectFolderAliasConflict) {
			t.Fatalf("duplicate alias err = %v, want %s", err, workspace.ErrorCodeProjectFolderAliasConflict)
		}

		proj, notesFolder, err := store.AddFolder(ctx, &workspace.AddProjectFolderRequest{
			OwnerID:   "owner-1",
			ProjectID: proj.ID,
			Folder: workspace.AddProjectFolderInput{
				Alias:         "notes",
				Location:      workspace.FolderLocationStation,
				RootPath:      notesDir,
				OwnerApproved: true,
			},
		})
		if err != nil {
			t.Fatalf("AddFolder notes: %v", err)
		}

		promote := true
		proj, updatedCode, err := store.UpdateFolder(ctx, &workspace.UpdateProjectFolderRequest{
			OwnerID:   "owner-1",
			ProjectID: proj.ID,
			FolderID:  codeFolder.ID,
			IsPrimary: &promote,
		})
		if err != nil {
			t.Fatalf("UpdateFolder promote code: %v", err)
		}
		if !updatedCode.IsPrimary || proj.Folders[0].ID != codeFolder.ID {
			t.Fatalf("expected code to become primary, got %+v", proj.Folders)
		}

		proj, err = store.RemoveFolder(ctx, "owner-1", proj.ID, codeFolder.ID)
		if err != nil {
			t.Fatalf("RemoveFolder primary code: %v", err)
		}
		if len(proj.Folders) != 2 || !proj.Folders[0].IsPrimary || proj.Folders[0].ID != docsFolderID {
			t.Fatalf("expected docs (sort_order 0) promoted to primary, got %+v", proj.Folders)
		}

		proj, err = store.RemoveFolder(ctx, "owner-1", proj.ID, docsFolderID)
		if err != nil {
			t.Fatalf("RemoveFolder docs: %v", err)
		}
		if len(proj.Folders) != 1 || !proj.Folders[0].IsPrimary || proj.Folders[0].ID != notesFolder.ID {
			t.Fatalf("expected notes promoted to primary, got %+v", proj.Folders)
		}

		proj, err = store.RemoveFolder(ctx, "owner-1", proj.ID, notesFolder.ID)
		if err != nil {
			t.Fatalf("RemoveFolder last folder: %v", err)
		}
		if len(proj.Folders) != 0 || proj.HostKind() != workspace.ProjectHostKindNone {
			t.Fatalf("expected clean 0-folder project after removing last folder, got %+v", proj)
		}

		proj, readded, err := store.AddFolder(ctx, &workspace.AddProjectFolderRequest{
			OwnerID:   "owner-1",
			ProjectID: proj.ID,
			Folder: workspace.AddProjectFolderInput{
				Alias:         "docs",
				Location:      workspace.FolderLocationStation,
				RootPath:      docsDir,
				ReadOnly:      true,
				OwnerApproved: true,
			},
		})
		if err != nil {
			t.Fatalf("AddFolder before archive: %v", err)
		}
		if _, err := store.SetProjectArchived(ctx, "owner-1", proj.ID, true); err != nil {
			t.Fatalf("SetProjectArchived: %v", err)
		}
		widen := false
		if _, _, err := store.UpdateFolder(ctx, &workspace.UpdateProjectFolderRequest{
			OwnerID:   "owner-1",
			ProjectID: proj.ID,
			FolderID:  readded.ID,
			ReadOnly:  &widen,
		}); !fault.HasCode(err, workspace.ErrorCodeProjectArchived) {
			t.Fatalf("UpdateFolder on archived project = %v, want %s", err, workspace.ErrorCodeProjectArchived)
		}
	})

	t.Run("node same-host and folder limit of 8", func(t *testing.T) {
		proj, err := store.CreateProject(ctx, &workspace.CreateProjectRequest{
			OwnerID: "owner-1",
			Name:    "Remote Mac",
			Slug:    "remote-mac",
			Folders: []workspace.AddProjectFolderInput{
				{Alias: "f1", Location: workspace.FolderLocationNode, DeviceID: "dev-a", WorkspaceAlias: "ws-1"},
			},
		})
		if err != nil {
			t.Fatalf("CreateProject remote: %v", err)
		}
		_, _, err = store.AddFolder(ctx, &workspace.AddProjectFolderRequest{
			OwnerID:   "owner-1",
			ProjectID: proj.ID,
			Folder: workspace.AddProjectFolderInput{
				Alias: "other-node", Location: workspace.FolderLocationNode, DeviceID: "dev-b", WorkspaceAlias: "ws-1",
			},
		})
		if !fault.HasCode(err, workspace.ErrorCodeProjectFolderHostMismatch) {
			t.Fatalf("different device_id err = %v, want %s", err, workspace.ErrorCodeProjectFolderHostMismatch)
		}
		for i := 2; i <= workspace.MaxFoldersPerProject; i++ {
			_, _, err = store.AddFolder(ctx, &workspace.AddProjectFolderRequest{
				OwnerID:   "owner-1",
				ProjectID: proj.ID,
				Folder: workspace.AddProjectFolderInput{
					Alias:          fmt.Sprintf("f%d", i),
					Location:       workspace.FolderLocationNode,
					DeviceID:       "dev-a",
					WorkspaceAlias: fmt.Sprintf("ws-%d", i),
				},
			})
			if err != nil {
				t.Fatalf("AddFolder %d: %v", i, err)
			}
		}
		_, _, err = store.AddFolder(ctx, &workspace.AddProjectFolderRequest{
			OwnerID:   "owner-1",
			ProjectID: proj.ID,
			Folder: workspace.AddProjectFolderInput{
				Alias: "f9", Location: workspace.FolderLocationNode, DeviceID: "dev-a", WorkspaceAlias: "ws-9",
			},
		})
		if !fault.HasCode(err, workspace.ErrorCodeProjectFolderLimitExceeded) {
			t.Fatalf("9th folder err = %v, want %s", err, workspace.ErrorCodeProjectFolderLimitExceeded)
		}
	})

	t.Run("atomic delete detaches sessions and preserves events and session counts", func(t *testing.T) {
		dir := filepath.Join(base, "delete-proj")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir dir: %v", err)
		}
		proj, err := store.CreateProject(ctx, &workspace.CreateProjectRequest{
			OwnerID: "owner-del",
			Name:    "Disposable",
			Slug:    "disposable",
			Folders: []workspace.AddProjectFolderInput{
				{Alias: "repo", Location: workspace.FolderLocationStation, RootPath: dir, OwnerApproved: true},
			},
		})
		if err != nil {
			t.Fatalf("CreateProject disposable: %v", err)
		}

		ts := turnstore.NewTurnStore(db)
		createdAt := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		for _, s := range []turn.Session{
			{ID: "main/app/p1", OwnerID: "owner-del", AgentID: "main", Origin: "app", ProjectID: proj.ID, CreatedAt: createdAt, UpdatedAt: createdAt},
			{ID: "main/app/p2", OwnerID: "owner-del", AgentID: "main", Origin: "app", ProjectID: proj.ID, CreatedAt: createdAt, UpdatedAt: createdAt.Add(time.Minute)},
			{ID: "main/app/gen1", OwnerID: "owner-del", AgentID: "main", Origin: "app", ProjectID: "", CreatedAt: createdAt, UpdatedAt: createdAt},
			{ID: "wf-internal-1", OwnerID: "owner-del", AgentID: "main", Origin: "internal", ProjectID: proj.ID, CreatedAt: createdAt, UpdatedAt: createdAt},
		} {
			sess := s
			if err := ts.CreateSession(ctx, &sess); err != nil {
				t.Fatalf("CreateSession %s: %v", sess.ID, err)
			}
		}
		if err := ts.AppendEvent(ctx, &turn.Event{
			ID: "ev-keep-1", SessionID: "main/app/p1", Sequence: 1, TurnID: "t1", InvocationID: "inv1",
			Author: "user", Kind: "turn.message", SchemaVersion: 1, Payload: json.RawMessage(`{"text":"keep me"}`), CreatedAt: createdAt,
		}); err != nil {
			t.Fatalf("AppendEvent: %v", err)
		}

		counts, err := store.SessionCounts(ctx, "owner-del")
		if err != nil {
			t.Fatalf("SessionCounts: %v", err)
		}
		if counts.GeneralSessionCount != 1 {
			t.Fatalf("GeneralSessionCount = %d, want 1", counts.GeneralSessionCount)
		}
		if counts.ByProject[proj.ID].SessionCount != 2 {
			t.Fatalf("project SessionCount = %d, want 2", counts.ByProject[proj.ID].SessionCount)
		}

		detached, err := store.DeleteProject(ctx, "owner-del", proj.ID)
		if err != nil {
			t.Fatalf("DeleteProject: %v", err)
		}
		if detached != 3 {
			t.Fatalf("detached = %d, want 3", detached)
		}

		if _, err := store.GetProject(ctx, "owner-del", proj.ID); !fault.HasCode(err, workspace.ErrorCodeProjectNotFound) {
			t.Fatalf("GetProject after delete = %v, want %s", err, workspace.ErrorCodeProjectNotFound)
		}
		var folderCount int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM project_folder WHERE project_id = ?`, proj.ID).Scan(&folderCount); err != nil || folderCount != 0 {
			t.Fatalf("project_folder rows after delete = (%d, %v), want 0", folderCount, err)
		}
		sess1, err := ts.Get(ctx, "main/app/p1")
		if err != nil {
			t.Fatalf("Get detached session: %v", err)
		}
		if sess1.ProjectID != "" {
			t.Fatalf("detached session ProjectID = %q, want empty", sess1.ProjectID)
		}
		if !sess1.UpdatedAt.Equal(createdAt) {
			t.Fatalf("detached session UpdatedAt = %v, want preserved %v", sess1.UpdatedAt, createdAt)
		}
		events, err := ts.ListSessionEvents(ctx, "main/app/p1", turn.EventFilter{})
		if err != nil || len(events) != 1 || events[0].ID != "ev-keep-1" {
			t.Fatalf("events after project delete = (%+v, %v), want preserved event", events, err)
		}
	})

	t.Run("max active projects cap 100", func(t *testing.T) {
		for i := range workspace.MaxActiveProjects {
			if _, err := store.CreateProject(ctx, &workspace.CreateProjectRequest{
				OwnerID: "owner-cap",
				Name:    fmt.Sprintf("Project %d", i),
				Slug:    fmt.Sprintf("proj-%d", i),
			}); err != nil {
				t.Fatalf("CreateProject %d: %v", i, err)
			}
		}
		_, err := store.CreateProject(ctx, &workspace.CreateProjectRequest{
			OwnerID: "owner-cap",
			Name:    "Project Overflow",
			Slug:    "proj-overflow",
		})
		if !fault.HasCode(err, workspace.ErrorCodeProjectLimitExceeded) {
			t.Fatalf("101st project err = %v, want %s", err, workspace.ErrorCodeProjectLimitExceeded)
		}
	})
}

func TestMigrationUpgradeFromV125ToV127(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	all, err := sqlite.History(turnstore.Schema(), workspace.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	var pre126 []sqlite.Migration
	for _, m := range all {
		if m.Version <= 125 {
			pre126 = append(pre126, m)
		}
	}
	db := sqlitetest.OpenMigrations(t, pre126)
	nowRaw := sqlite.FormatTime(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, origin, delivery_mode, title, title_locked, metadata_json, created_at, updated_at)
		VALUES ('main/app/legacy', 'owner-1', 'main', 'app', '', 'Legacy', 0, '{}', ?, ?)`,
		nowRaw, nowRaw,
	); err != nil {
		t.Fatalf("seed pre-v126 session: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workspace_checkpoint (
			id, session_id, turn_id, event_sequence, kind, workspace_root, shadow_repo,
			tree_oid, git_head_oid, file_count, byte_size, skipped_large_files, tainted, label, created_at
		) VALUES ('chk_legacy', 'main/app/legacy', 'turn-legacy', 1, 'pre_turn', '/tmp/ws', '/tmp/shadow.git',
			'0123456789abcdef0123456789abcdef01234567', '', 1, 10, 0, 0, 'legacy', ?)`,
		nowRaw,
	); err != nil {
		t.Fatalf("seed pre-v126 checkpoint: %v", err)
	}

	if err := sqlite.Migrate(ctx, db, all); err != nil {
		t.Fatalf("Migrate v125->v127: %v", err)
	}

	sess, err := turnstore.NewTurnStore(db).Get(ctx, "main/app/legacy")
	if err != nil {
		t.Fatalf("Get legacy session after v127: %v", err)
	}
	if sess.ProjectID != "" {
		t.Fatalf("legacy session ProjectID = %q, want empty", sess.ProjectID)
	}

	var projID, folderID string
	if err := db.QueryRowContext(ctx, `SELECT project_id, folder_id FROM workspace_checkpoint WHERE id = 'chk_legacy'`).Scan(&projID, &folderID); err != nil {
		t.Fatalf("query legacy checkpoint after v126: %v", err)
	}
	if projID != "" || folderID != "" {
		t.Fatalf("legacy checkpoint defaults = (%q, %q), want empty", projID, folderID)
	}
}
