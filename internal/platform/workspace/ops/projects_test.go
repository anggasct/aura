package workspaceops

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func TestProjectsCatalogAndOperations(t *testing.T) {
	t.Parallel()
	cat := ProjectsCatalog()
	if cat.Group.Name != ProjectsGroupName {
		t.Fatalf("group = %q, want %q", cat.Group.Name, ProjectsGroupName)
	}
	if len(cat.Descriptors) != 8 || len(cat.Descriptors) > 10 {
		t.Fatalf("descriptor count = %d, want 8 (<= 10)", len(cat.Descriptors))
	}
	for i := range cat.Descriptors {
		if cat.Descriptors[i].Exposure != operation.ExposureOwner {
			t.Errorf("descriptor %s exposure = %q, want owner", cat.Descriptors[i].ID, cat.Descriptors[i].Exposure)
		}
	}

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), workspace.Schema())
	dataRoot := t.TempDir()
	store, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{
		DB:              db,
		StorageDataRoot: dataRoot,
	})
	if err != nil {
		t.Fatalf("NewProjectStore: %v", err)
	}
	ops, err := NewProjectsOperations(&ProjectsOperationsDeps{Store: store})
	if err != nil {
		t.Fatalf("NewProjectsOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{cat},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return ops.Bindings()
		},
	})
	reg := rig.Registry

	ownerCaller := operation.Caller{
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Surface:     operation.SurfaceCLI,
		Direct:      true,
	}

	addInput := json.RawMessage(`{"name":"Writing Desk","instructions":"Keep prose crisp"}`)
	addPreview, err := reg.Preview(t.Context(), OpProjectsAdd, &operation.Call{
		Caller: ownerCaller,
		Input:  addInput,
	})
	if err != nil {
		t.Fatalf("projects.add preview: %v", err)
	}
	addRes, err := reg.Invoke(t.Context(), OpProjectsAdd, &operation.Call{
		Caller:        ownerCaller,
		Input:         addInput,
		PreviewDigest: addPreview.Digest,
		Confirmation:  addPreview.Code,
	})
	if err != nil {
		t.Fatalf("projects.add: %v", err)
	}
	var added struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal(addRes.Data, &added); err != nil || added.ID == "" {
		t.Fatalf("decode add result: %v (%s)", err, addRes.Data)
	}

	dirA := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirA, "README.md"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	folderInput, err := json.Marshal(map[string]any{
		"project":   added.Slug,
		"alias":     "docs",
		"path":      dirA,
		"read_only": true,
		"primary":   true,
	})
	if err != nil {
		t.Fatalf("Marshal folderInput: %v", err)
	}
	folderPreview, err := reg.Preview(t.Context(), OpProjectsFolderAdd, &operation.Call{
		Caller: ownerCaller,
		Input:  folderInput,
	})
	if err != nil {
		t.Fatalf("projects.folder.add preview: %v", err)
	}
	folderRes, err := reg.Invoke(t.Context(), OpProjectsFolderAdd, &operation.Call{
		Caller:        ownerCaller,
		Input:         folderInput,
		PreviewDigest: folderPreview.Digest,
		Confirmation:  folderPreview.Code,
	})
	if err != nil {
		t.Fatalf("projects.folder.add: %v", err)
	}
	var addedFolder struct {
		ID       string `json:"id"`
		ReadOnly bool   `json:"read_only"`
	}
	if err := json.Unmarshal(folderRes.Data, &addedFolder); err != nil || !addedFolder.ReadOnly {
		t.Fatalf("decode folder.add: %v (%s)", err, folderRes.Data)
	}

	listRes, err := reg.Invoke(t.Context(), OpProjectsList, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("projects.list: %v", err)
	}
	var listed struct {
		Rows []struct {
			ID          string `json:"id"`
			FolderCount int    `json:"folder_count"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listed); err != nil || len(listed.Rows) != 1 || listed.Rows[0].FolderCount != 1 {
		t.Fatalf("decode list: %v (%s)", err, listRes.Data)
	}

	nonOwnerCaller := operation.Caller{
		PrincipalID: "guest-1",
		Class:       principal.ClassTrusted,
		Surface:     operation.SurfaceChat,
	}
	if _, err := reg.Invoke(context.Background(), OpProjectsList, &operation.Call{
		Caller: nonOwnerCaller,
		Input:  json.RawMessage(`{}`),
	}); err == nil {
		t.Fatal("non-owner projects.list unexpectedly succeeded")
	}

	removeInput, err := json.Marshal(map[string]any{"project": added.ID})
	if err != nil {
		t.Fatalf("Marshal removeInput: %v", err)
	}
	removePreview, err := reg.Preview(t.Context(), OpProjectsRemove, &operation.Call{
		Caller: ownerCaller,
		Input:  removeInput,
	})
	if err != nil {
		t.Fatalf("projects.remove preview: %v", err)
	}
	if _, err := reg.Invoke(t.Context(), OpProjectsRemove, &operation.Call{
		Caller:        ownerCaller,
		Input:         removeInput,
		PreviewDigest: removePreview.Digest,
		Confirmation:  removePreview.Code,
	}); err != nil {
		t.Fatalf("projects.remove: %v", err)
	}
}
