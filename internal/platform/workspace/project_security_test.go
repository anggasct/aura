package workspace

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestProjectSecurityDefaultsCRUDAndValidation(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewProjectStore(&ProjectStoreDeps{DB: db})
	if err != nil {
		t.Fatalf("NewProjectStore: %v", err)
	}

	created, err := store.CreateProject(ctx, &CreateProjectRequest{
		OwnerID:             "local-owner",
		Name:                "Server Admin",
		DefaultApprovalMode: "strict",
		DefaultSandboxMode:  "none",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if created.DefaultApprovalMode != "strict" || created.DefaultSandboxMode != "none" {
		t.Fatalf("created defaults = %q/%q, want strict/none", created.DefaultApprovalMode, created.DefaultSandboxMode)
	}

	appr, sb, found, err := store.GetProjectSecurityDefaults(ctx, created.ID)
	if err != nil || !found || appr != "strict" || sb != "none" {
		t.Fatalf("GetProjectSecurityDefaults = %q, %q, %v, %v", appr, sb, found, err)
	}

	empty := ""
	bypass := "bypass"
	updated, err := store.UpdateProject(ctx, &UpdateProjectRequest{
		OwnerID:             "local-owner",
		ProjectID:           created.ID,
		DefaultApprovalMode: &bypass,
		DefaultSandboxMode:  &empty,
	})
	if err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}
	if updated.DefaultApprovalMode != "bypass" || updated.DefaultSandboxMode != "" {
		t.Fatalf("updated defaults = %q/%q, want bypass/empty", updated.DefaultApprovalMode, updated.DefaultSandboxMode)
	}

	if _, err := store.SetProjectArchived(ctx, "local-owner", created.ID, true); err != nil {
		t.Fatalf("SetProjectArchived: %v", err)
	}
	appr, sb, found, err = store.GetProjectSecurityDefaults(ctx, created.ID)
	if err != nil || found || appr != "" || sb != "" {
		t.Fatalf("archived GetProjectSecurityDefaults = %q, %q, %v, %v, want empty/not-found", appr, sb, found, err)
	}

	if _, err := store.CreateProject(ctx, &CreateProjectRequest{
		OwnerID:             "local-owner",
		Name:                "Bad Mode",
		DefaultApprovalMode: "invalid",
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("invalid default_approval_mode err = %v, want invalid_argument", err)
	}

	if _, err := store.CreateProject(ctx, &CreateProjectRequest{
		OwnerID:            "local-owner",
		Name:               "Bad Sandbox",
		DefaultSandboxMode: "off",
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("invalid default_sandbox_mode err = %v, want invalid_argument", err)
	}
}
