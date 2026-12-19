package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/clarify"
	"github.com/anggasct/aura/internal/modules/codemode"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/handoff"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestStepToolNamesDropWorkflowAndHandoffTools(t *testing.T) {
	t.Parallel()
	got := stepToolNames([]string{"read_file", "handoff_to_owner", "workflow_list", "workflow_start", "write_file"})
	if want := []string{"read_file", "write_file"}; !slices.Equal(got, want) {
		t.Fatalf("stepToolNames = %v, want %v", got, want)
	}
	if got := stepToolNames([]string{"plugin_github_comment"}); !slices.Equal(got, []string{"plugin_github_comment"}) {
		t.Errorf("stepToolNames kept %v, want the tool with no builtin definition kept", got)
	}
	if got := stepToolNames(nil); got != nil {
		t.Errorf("stepToolNames(nil) = %v, want nil", got)
	}
}

func TestEveryOrchestrationToolIsFlagged(t *testing.T) {
	t.Parallel()
	builtins := appconfig.BuiltinToolDefinitions()
	for i := range builtins {
		name := builtins[i].Name
		want := strings.HasPrefix(name, "workflow_") ||
			name == handoff.ToolName ||
			name == clarify.ToolName ||
			name == child.SpawnToolName ||
			name == child.WaitToolName ||
			name == child.MessageToolName ||
			name == codemode.ToolName ||
			name == commandcenter.StartRunToolName ||
			name == commandcenter.SpawnWorkerToolName ||
			name == commandcenter.UpdateStepsToolName ||
			name == commandcenter.VerifyProposalToolName ||
			name == commandcenter.FinishRunToolName
		if builtins[i].Orchestration != want {
			t.Errorf("%s Orchestration = %t, want %t", name, builtins[i].Orchestration, want)
		}
	}
}

func TestStaticCatalogIgnoresTheCapabilitySet(t *testing.T) {
	t.Parallel()
	if got, want := len(definitionNames()), 53; got != want {
		t.Fatalf("definitionNames() = %d names, want %d", got, want)
	}
	if got, want := len(catalogDefinitions()), 53; got != want {
		t.Fatalf("catalogDefinitions() = %d entries, want %d", got, want)
	}
}

func TestOnlyTheWorkflowAndChildDefinitionsAreOwnerOptIn(t *testing.T) {
	t.Parallel()
	ownerOptInNames := []string{}
	for _, definition := range workflow.ToolDefinitions() {
		ownerOptInNames = append(ownerOptInNames, definition.Name)
		if !definition.OwnerOptIn {
			t.Errorf("%s OwnerOptIn = false, want true", definition.Name)
		}
	}
	for _, definition := range child.ToolDefinitions() {
		ownerOptInNames = append(ownerOptInNames, definition.Name)
		if !definition.OwnerOptIn {
			t.Errorf("%s OwnerOptIn = false, want true", definition.Name)
		}
	}
	if definition := codemode.ToolDefinition(); !definition.OwnerOptIn {
		t.Errorf("%s OwnerOptIn = false, want true", definition.Name)
	} else {
		ownerOptInNames = append(ownerOptInNames, definition.Name)
	}
	for _, definition := range commandcenter.ToolDefinitions() {
		ownerOptInNames = append(ownerOptInNames, definition.Name)
		if !definition.OwnerOptIn {
			t.Errorf("%s OwnerOptIn = false, want true", definition.Name)
		}
	}
	if definition := federation.ToolDefinition(); !definition.OwnerOptIn {
		t.Errorf("%s OwnerOptIn = false, want true", definition.Name)
	} else {
		ownerOptInNames = append(ownerOptInNames, definition.Name)
	}
	if len(ownerOptInNames) != 16 {
		t.Fatalf("owner opt-in definitions = %v, want 16", ownerOptInNames)
	}
	if definition := handoff.ToolDefinition(); definition.OwnerOptIn {
		t.Errorf("%s OwnerOptIn = true, want false", definition.Name)
	}
	builtins := appconfig.BuiltinToolDefinitions()
	for i := range builtins {
		if want := slices.Contains(ownerOptInNames, builtins[i].Name); builtins[i].OwnerOptIn != want {
			t.Errorf("%s OwnerOptIn = %t, want %t", builtins[i].Name, builtins[i].OwnerOptIn, want)
		}
	}
}

func TestCatalogDefinitionsCarryTheOwnerOptInFlag(t *testing.T) {
	t.Parallel()
	builtins := appconfig.BuiltinToolDefinitions()
	catalog := catalogDefinitions()
	if len(catalog) != len(builtins) {
		t.Fatalf("catalogDefinitions() = %d entries, want %d", len(catalog), len(builtins))
	}
	ownerOptIn := 0
	for i := range catalog {
		if catalog[i].OwnerOptIn != builtins[i].OwnerOptIn {
			t.Errorf("%s OwnerOptIn = %t, want %t", catalog[i].Name, catalog[i].OwnerOptIn, builtins[i].OwnerOptIn)
		}
		if catalog[i].OwnerOptIn {
			ownerOptIn++
		}
	}
	if ownerOptIn != 16 {
		t.Fatalf("owner opt-in catalog definitions = %d, want 16", ownerOptIn)
	}
}

func TestNewChannelEffectsBuildsExecutor(t *testing.T) {
	t.Parallel()
	if _, err := newChannelEffects(nil, nil); err == nil {
		t.Fatal("nil database accepted")
	}
	dataRoot := t.TempDir()
	sqlitetest.Seed(t, filepath.Join(dataRoot, "aura.db"), Schemas()...)
	db, err := sqlite.Open(t.Context(), filepath.Join(dataRoot, "aura.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := newChannelEffects(db, nil); err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
}

func TestNewRefusesANilLiveEventsPublisher(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	sqlitetest.Seed(t, filepath.Join(dataRoot, "aura.db"), Schemas()...)
	db, err := sqlite.Open(t.Context(), filepath.Join(dataRoot, "aura.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := appconfig.Default()
	cfg.Tools.Workspace = t.TempDir()
	_, executor, _, err := newToolBroker(&toolExecutorInput{
		result:       &appconfig.LoadResult{Config: &cfg, CapabilityReport: capabilitytest.All(t)},
		db:           db,
		artifactRoot: dataRoot,
		wiring:       &toolWiring{},
	})
	if err == nil {
		t.Fatal("newToolBroker accepted a nil live events publisher")
	}
	if executor != nil {
		t.Fatalf("newToolBroker returned an executor with a nil live events publisher: %v", executor)
	}
	if code, ok := fault.CodeOf[turn.ErrorCode](err); !ok || code != turn.ErrorCodeInvalidArgument {
		t.Fatalf("code = %q (%v), want %q", code, ok, turn.ErrorCodeInvalidArgument)
	}
}
