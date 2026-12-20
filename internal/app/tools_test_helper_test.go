package app

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/modules/fetch"
	"github.com/anggasct/aura/internal/modules/filesystem"
	"github.com/anggasct/aura/internal/modules/search"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func seedTestProject(t *testing.T, db *sql.DB, dataRoot, ownerID, sessionID, workspaceDir string) string {
	t.Helper()
	if strings.TrimSpace(ownerID) == "" {
		ownerID = principal.OwnerID
	}
	store, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{
		DB:              db,
		StorageDataRoot: dataRoot,
	})
	if err != nil {
		t.Fatalf("NewProjectStore: %v", err)
	}
	validated, err := workspace.ValidateStationFolderPath(workspaceDir, dataRoot, nil)
	if err != nil {
		t.Fatalf("ValidateStationFolderPath(%q): %v", workspaceDir, err)
	}
	existing, err := store.ListProjects(t.Context(), ownerID, false)
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	var projID string
	for i := range existing {
		for j := range existing[i].Folders {
			if existing[i].Folders[j].RootPath == validated.CanonicalPath {
				projID = existing[i].ID
				break
			}
		}
		if projID != "" {
			break
		}
	}
	if projID == "" {
		proj, createErr := store.CreateProject(t.Context(), &workspace.CreateProjectRequest{
			OwnerID: ownerID,
			Name:    "Test Project",
			Slug:    workspace.SlugifyProjectIdentifier(validated.RootDigestSHA256[:12], "test-project"),
			Folders: []workspace.AddProjectFolderInput{
				{
					Alias:            "primary",
					Location:         workspace.FolderLocationStation,
					RootPath:         validated.CanonicalPath,
					IsPrimary:        true,
					OwnerApproved:    true,
					RootDigestSHA256: validated.RootDigestSHA256,
					ApprovedAt:       time.Now().UTC().Format(time.RFC3339Nano),
					ApprovedBy:       ownerID,
				},
			},
		})
		if createErr != nil {
			t.Fatalf("CreateProject: %v", createErr)
		}
		projID = proj.ID
	}
	if strings.TrimSpace(sessionID) != "" {
		if err := turnstore.NewTurnStore(db).SetSessionProject(t.Context(), ownerID, sessionID, projID); err != nil {
			t.Fatalf("SetSessionProject: %v", err)
		}
	}
	return projID
}

func registerCoreTools(broker *toolbroker.Broker, in *toolExecutorInput, emailAdapters ...*email.Adapter) error {
	toolsCfg := in.result.Config.Tools
	shellMod, err := shellexec.New(&shellexec.Deps{
		Config: toolsCfg.Exec,
	})
	if err != nil {
		return err
	}
	if err := broker.RegisterProvider(shellMod); err != nil {
		return err
	}
	fsMod, err := filesystem.New(&filesystem.Deps{})
	if err != nil {
		return err
	}
	if err := broker.RegisterProvider(fsMod); err != nil {
		return err
	}
	fetchMod, err := fetch.New(&fetch.Deps{
		Config: &toolsCfg.Fetch,
	})
	if err != nil {
		return err
	}
	if err := broker.RegisterProvider(fetchMod); err != nil {
		return err
	}
	searchMod, err := search.New(&search.Deps{
		Config:       &toolsCfg.WebSearch,
		Timeout:      time.Duration(toolsCfg.Fetch.Timeout),
		MaxBodyBytes: toolsCfg.Fetch.MaxDecodedBytes,
	})
	if err != nil {
		return err
	}
	if err := broker.RegisterProvider(searchMod); err != nil {
		return err
	}
	return broker.RegisterProvider(email.NewToolProvider(emailAdapters...))
}

func newTestToolExecutor(in *toolExecutorInput, emailAdapters ...*email.Adapter) (*harness.BrokerExecutor, error) {
	if in != nil && in.projectResolver == nil && in.db != nil {
		dataRoot := ""
		if in.result != nil && in.result.Config != nil {
			dataRoot, _ = storage.ResolveDataRoot(&in.result.Config.Storage)
		}
		if ps, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{
			DB:              in.db,
			StorageDataRoot: dataRoot,
		}); err == nil {
			in.projectResolver = &projectTargetResolver{
				store:    ps,
				sessions: turnstore.NewSessionService(in.db),
			}
		}
	}
	broker, executor, _, err := newToolBroker(in)
	if err != nil {
		return nil, err
	}
	if err := registerCoreTools(broker, in, emailAdapters...); err != nil {
		return nil, err
	}
	return executor, nil
}
