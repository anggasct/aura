package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/modules/ambient"
	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/modules/artifacts"
	"github.com/anggasct/aura/internal/modules/attachments"
	"github.com/anggasct/aura/internal/modules/avatar"
	"github.com/anggasct/aura/internal/modules/bots"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/clarify"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/codemode"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/modules/devices"
	benchmark "github.com/anggasct/aura/internal/modules/eval/benchmark"
	capabilityeval "github.com/anggasct/aura/internal/modules/eval/capability"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/fetch"
	"github.com/anggasct/aura/internal/modules/filesystem"
	"github.com/anggasct/aura/internal/modules/gitsync"
	"github.com/anggasct/aura/internal/modules/gittools"
	"github.com/anggasct/aura/internal/modules/handoff"
	imagegenmod "github.com/anggasct/aura/internal/modules/imagegen"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/modules/lsptools"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/meetings"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/modules/nodes"
	"github.com/anggasct/aura/internal/modules/plan"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/purchases"
	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/modules/search"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/smarthome"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/nodeclient"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	agentops "github.com/anggasct/aura/internal/platform/agent/ops"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/delegation"
	"github.com/anggasct/aura/internal/platform/diagnostics"
	durableops "github.com/anggasct/aura/internal/platform/durable/ops"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	effectops "github.com/anggasct/aura/internal/platform/effect/ops"
	"github.com/anggasct/aura/internal/platform/halt"
	hooksops "github.com/anggasct/aura/internal/platform/hooks/ops"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	principalops "github.com/anggasct/aura/internal/platform/principal/ops"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/security"
	securityops "github.com/anggasct/aura/internal/platform/security/ops"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	storageops "github.com/anggasct/aura/internal/platform/storage/ops"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	turnops "github.com/anggasct/aura/internal/platform/turn/ops"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/workspace"
	workspaceops "github.com/anggasct/aura/internal/platform/workspace/ops"
)

type goldenWorkflowController struct{}

func (goldenWorkflowController) List(context.Context, *workflow.Caller) ([]workflow.Info, error) {
	return nil, nil
}

func (goldenWorkflowController) Start(context.Context, *workflow.Caller, string, string) (workflow.RunState, error) {
	return workflow.RunState{}, nil
}

func (goldenWorkflowController) Status(context.Context, *workflow.Caller, string) (workflow.RunState, error) {
	return workflow.RunState{}, nil
}

func (goldenWorkflowController) Cancel(context.Context, *workflow.Caller, string) (workflow.RunState, error) {
	return workflow.RunState{}, nil
}

type catalogDefinition struct {
	Key                  string          `json:"key"`
	Name                 string          `json:"name"`
	Version              string          `json:"version"`
	Server               string          `json:"server"`
	Plugin               bool            `json:"plugin"`
	Description          string          `json:"description,omitempty"`
	Schema               json.RawMessage `json:"schema"`
	RequiredCapabilities []string        `json:"required_capabilities"`
	RequiresApproval     bool            `json:"requires_approval"`
	Effectful            bool            `json:"effectful"`
	OptIn                bool            `json:"opt_in"`
	OwnerOptIn           bool            `json:"owner_opt_in"`
	ExternalSink         bool            `json:"external_sink"`
	StateChanging        bool            `json:"state_changing,omitempty"`
	NoStandingGrant      bool            `json:"no_standing_grant"`
	ExactDisplay         bool            `json:"exact_display"`
	Orchestration        bool            `json:"orchestration"`
	Display              []string        `json:"display"`
	HasValidator         bool            `json:"has_validator"`
	Risk                 string          `json:"risk"`
	Operation            string          `json:"operation"`
	FreshApproval        bool            `json:"fresh_approval"`
	OwnerNotice          bool            `json:"owner_notice"`
	UntrustedOutput      bool            `json:"untrusted_output"`
}

type catalogRule struct {
	ToolName             string                `json:"tool_name"`
	ToolVersion          string                `json:"tool_version"`
	RequiresApproval     bool                  `json:"requires_approval"`
	RequiredCapabilities []string              `json:"required_capabilities"`
	AllowedTrust         []approval.TrustLabel `json:"allowed_trust"`
	Constraints          approval.Constraints  `json:"constraints"`
}

type toolCatalog struct {
	PolicyVersion string              `json:"policy_version"`
	Definitions   []catalogDefinition `json:"definitions"`
	Rules         []catalogRule       `json:"rules"`
}

type goldenArtifactStore struct{}

func (goldenArtifactStore) Put(context.Context, io.Reader, *storage.ArtifactMetadata) (storage.ArtifactRef, error) {
	return storage.ArtifactRef{}, errors.New("unused")
}

func (goldenArtifactStore) Open(context.Context, string) (io.ReadCloser, storage.ArtifactMetadata, error) {
	return nil, storage.ArtifactMetadata{}, errors.New("unused")
}

func (goldenArtifactStore) Link(context.Context, *storage.ArtifactLink) error { return nil }
func (goldenArtifactStore) Unlink(context.Context, string) error              { return nil }

type goldenArtifactSessionAccess struct{}

func (goldenArtifactSessionAccess) SessionOwner(context.Context, string) (string, error) {
	return "", errors.New("unused")
}

func (goldenArtifactSessionAccess) IsAncestorSession(context.Context, string, string) (bool, error) {
	return false, nil
}

func registerAllBuiltinToolProviders(t *testing.T, broker *toolbroker.Broker) {
	t.Helper()
	noop := func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{}`)}, nil
	}
	fetchMod, err := fetch.New(&fetch.Deps{})
	if err != nil {
		t.Fatalf("fetch.New: %v", err)
	}
	searchMod, err := search.New(&search.Deps{})
	if err != nil {
		t.Fatalf("search.New: %v", err)
	}
	workflowProvider, err := workflow.NewToolProvider(goldenWorkflowController{})
	if err != nil {
		t.Fatalf("workflow.NewToolProvider: %v", err)
	}
	childProvider, err := child.NewToolProvider(nil)
	if err != nil {
		t.Fatalf("child.NewToolProvider: %v", err)
	}
	artifactsMod, err := artifacts.New(&artifacts.Deps{
		Artifacts: goldenArtifactStore{},
		Access:    goldenArtifactSessionAccess{},
	})
	if err != nil {
		t.Fatalf("artifacts.New: %v", err)
	}
	providers := []toolbroker.ToolProvider{
		shellexec.NewToolProvider(noop),
		codeexec.NewToolProvider(noop, nil),
		artifactsMod,
		filesystem.NewToolProvider(map[string]toolbroker.Adapter{
			filesystem.ReadFileToolName + "@" + tools.Version:     noop,
			filesystem.WriteFileToolName + "@" + tools.Version:    noop,
			filesystem.EditFileToolName + "@" + tools.Version:     noop,
			filesystem.MultiEditToolName + "@" + tools.Version:    noop,
			filesystem.DeleteFileToolName + "@" + tools.Version:   noop,
			filesystem.MoveFileToolName + "@" + tools.Version:     noop,
			filesystem.ListDirToolName + "@" + tools.Version:      noop,
			filesystem.GrepSearchToolName + "@" + tools.Version:   noop,
			filesystem.FindFilesToolName + "@" + tools.Version:    noop,
			filesystem.InspectImageToolName + "@" + tools.Version: noop,
		}),
		fetchMod,
		searchMod,
		knowledge.NewToolProvider(nil),
		handoff.NewToolProvider(nil),
		federation.NewToolProvider(nil),
		clarify.NewToolProvider(nil),
		email.NewToolProvider(),
		skills.NewToolProvider(noop),
		workflowProvider,
		childProvider,
		commandcenter.NewToolProvider(nil, nil, nil),
		staff.NewToolProvider(nil),
		plan.NewToolProvider(nil),
		lsptools.NewToolProvider(nil),
	}
	gitCfg := gittools.Default()
	gitCfg.Enabled = true
	gitMod, err := gittools.New(&gittools.Deps{
		Workspace: t.TempDir(),
		Config:    gitCfg,
	})
	if err != nil {
		t.Fatalf("gittools.New: %v", err)
	}
	providers = append(providers, gitMod)
	cmProvider, err := codemode.New(&codemode.Deps{
		Config:  codemode.Default(),
		Broker:  broker,
		RunRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("codemode.New: %v", err)
	}
	providers = append(providers, cmProvider)
	browserStore, err := dist.NewStore(dist.StoreOptions{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("dist.NewStore: %v", err)
	}
	browserMod, err := browser.New(&browser.Deps{
		Config: browser.Default(),
		Store:  browserStore,
	})
	if err != nil {
		t.Fatalf("browser.New: %v", err)
	}
	providers = append(providers, browserMod)
	for i, provider := range providers {
		if err := broker.RegisterProvider(provider); err != nil {
			t.Fatalf("RegisterProvider[%d]: %v", i, err)
		}
	}
}

func registerOperationToolProvider(t *testing.T, broker *toolbroker.Broker) {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	effects, err := newChannelEffects(db, nil)
	if err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
	jobs, err := schedule.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("schedule.NewSQLiteStore: %v", err)
	}
	service, err := schedule.NewService(jobs)
	if err != nil {
		t.Fatalf("schedule.NewService: %v", err)
	}
	operations, err := schedule.NewOperations(&schedule.OperationDeps{Config: schedule.Default(), Store: jobs, Service: service})
	if err != nil {
		t.Fatalf("schedule.NewOperations: %v", err)
	}
	broadcastStore, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("broadcast.NewSQLiteStore: %v", err)
	}
	broadcastOps, err := broadcast.NewOperations(&broadcast.OperationDeps{Config: broadcast.Default(), Store: broadcastStore})
	if err != nil {
		t.Fatalf("broadcast.NewOperations: %v", err)
	}
	handoffStore, err := handoff.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("handoff.NewSQLiteStore: %v", err)
	}
	handoffOps, err := handoff.NewOperations(&handoff.OperationDeps{Store: handoffStore})
	if err != nil {
		t.Fatalf("handoff.NewOperations: %v", err)
	}
	mcpRegistry, err := mcp.NewSQLiteTrustRegistry(db)
	if err != nil {
		t.Fatalf("mcp.NewSQLiteTrustRegistry: %v", err)
	}
	mcpOps, err := mcp.NewOperations(&mcp.OperationDeps{Registry: mcpRegistry})
	if err != nil {
		t.Fatalf("mcp.NewOperations: %v", err)
	}
	effectOps, err := effectops.NewOperations(&effectops.OperationDeps{Journal: effects.Journal()})
	if err != nil {
		t.Fatalf("effectops.NewOperations: %v", err)
	}
	agentReg, err := auraagent.Build(nil, definitionNames(), nil, nil, "en")
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	agentOps, err := agentops.NewOperations(&agentops.OperationDeps{Registry: agentReg})
	if err != nil {
		t.Fatalf("agentops.NewOperations: %v", err)
	}
	modelOps, err := model.NewOperations(&model.OperationDeps{DB: db})
	if err != nil {
		t.Fatalf("model.NewOperations: %v", err)
	}
	privacyOps, err := privacy.NewOperations(&privacy.OperationDeps{Config: privacy.Default()})
	if err != nil {
		t.Fatalf("privacy.NewOperations: %v", err)
	}
	usagePrices := usage.NewPriceRegistry()
	usageDefaults := usage.Default()
	usageLedger, err := usage.NewTurnLedger(&usageDefaults, nil, db, usagePrices, nil)
	if err != nil {
		t.Fatalf("usage.NewTurnLedger: %v", err)
	}
	usageOps, err := usage.NewOperations(&usage.OperationDeps{Ledger: usageLedger, Prices: usagePrices})
	if err != nil {
		t.Fatalf("usage.NewOperations: %v", err)
	}
	evalStore, err := personaeval.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("personaeval.NewSQLiteStore: %v", err)
	}
	evalSvc, err := personaeval.NewService(&personaeval.ServiceDeps{Store: evalStore})
	if err != nil {
		t.Fatalf("personaeval.NewService: %v", err)
	}
	personaOps, err := personaeval.NewOperations(&personaeval.OperationDeps{Registry: agentReg, Service: evalSvc})
	if err != nil {
		t.Fatalf("personaeval.NewOperations: %v", err)
	}
	principalOps, err := principalops.NewOperations(&principalops.OperationDeps{DB: db})
	if err != nil {
		t.Fatalf("principalops.NewOperations: %v", err)
	}
	approvalOps, err := durableops.NewOperations(&durableops.OperationDeps{Store: durablesqlite.NewApprovalCardStore(db)})
	if err != nil {
		t.Fatalf("durableops.NewOperations: %v", err)
	}
	secPolicy, err := security.NewPolicy(security.Default(), security.NewStore(db, nil), nil)
	if err != nil {
		t.Fatalf("security.NewPolicy: %v", err)
	}
	securityOperations := securityops.NewOperations(secPolicy)
	haltSvc, err := halt.NewService(&halt.ServiceOptions{Store: halt.NewStore(db, nil)})
	if err != nil {
		t.Fatalf("halt.NewService: %v", err)
	}
	safetyOperations := halt.NewSafetyOperations(haltSvc, nil)
	hooksOperations := hooksops.NewOperations(nil)
	planMod, err := plan.New(&plan.ServiceOptions{Config: plan.Default()})
	if err != nil {
		t.Fatalf("plan.New: %v", err)
	}
	proactiveCfg := appconfig.Default()
	proactiveMod, err := buildProactiveModule(&proactiveModuleWiring{
		cfg: &proactiveCfg,
		db:  db,
	})
	if err != nil {
		t.Fatalf("buildProactiveModule: %v", err)
	}
	goalsMod, err := buildGoalsModule(t.Context(), &goalsModuleWiring{
		cfg: &proactiveCfg,
		db:  db,
	})
	if err != nil {
		t.Fatalf("buildGoalsModule: %v", err)
	}
	workspaceOperations := workspaceops.NewOperations(workspace.NewTaintStore(db))
	diagnosticsStore, err := diagnostics.NewStore(db, nil)
	if err != nil {
		t.Fatalf("diagnostics.NewStore: %v", err)
	}
	diagnosticsOperations, err := diagnostics.NewOperations(&diagnostics.OperationDeps{Store: diagnosticsStore})
	if err != nil {
		t.Fatalf("diagnostics.NewOperations: %v", err)
	}
	storageOperations := storageops.NewOperations(nil)
	turnOperations := turnops.NewOperations(&turnops.OperationDeps{DB: db})
	voiceMod, _, _, err := buildSpeechAndVoice(&proactiveCfg, db, t.TempDir(), nil, nil, nil, "", nil)
	if err != nil {
		t.Fatalf("buildSpeechAndVoice: %v", err)
	}
	devicesStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db})
	devicesMod, err := devices.New(&devices.ModuleDeps{Store: devicesStore})
	if err != nil {
		t.Fatalf("devices.New: %v", err)
	}
	selfImproveMod, err := selfimprove.New(&selfimprove.Deps{DB: db})
	if err != nil {
		t.Fatalf("selfimprove.New: %v", err)
	}
	reviewerMod, err := reviewer.New(&reviewer.Deps{DB: db, Config: reviewer.Default()})
	if err != nil {
		t.Fatalf("reviewer.New: %v", err)
	}
	canvasMod, err := canvas.New(&canvas.ModuleDeps{DB: db})
	if err != nil {
		t.Fatalf("canvas.New: %v", err)
	}
	talkMod, err := talk.New(&talk.ModuleDeps{DB: db})
	if err != nil {
		t.Fatalf("talk.New: %v", err)
	}
	telephonyMod, err := telephony.New(&telephony.ModuleDeps{DB: db, Config: telephony.Default()})
	if err != nil {
		t.Fatalf("telephony.New: %v", err)
	}
	avatarMod, err := avatar.New(&avatar.ModuleDeps{DB: db})
	if err != nil {
		t.Fatalf("avatar.New: %v", err)
	}
	federationMod, err := federation.New(&federation.ModuleDeps{DB: db})
	if err != nil {
		t.Fatalf("federation.New: %v", err)
	}
	delegationStore, err := delegation.NewStore(&delegation.StoreOptions{DB: db})
	if err != nil {
		t.Fatalf("delegation.NewStore: %v", err)
	}
	nodesMod, err := buildNodesModule(&nodesModuleWiring{cfg: nodes.Default(), db: db, devices: devicesStore})
	if err != nil {
		t.Fatalf("buildNodesModule: %v", err)
	}
	archiveMod, err := archive.New(&archive.ModuleDeps{
		DB:       db,
		DataRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("archive.New: %v", err)
	}
	meshMod, err := mesh.New(&mesh.ModuleDeps{
		Config:   mesh.Default(),
		DB:       db,
		DataRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mesh.New: %v", err)
	}
	constitutionMod, err := constitution.New(&constitution.ModuleDeps{
		DB:       db,
		DataRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("constitution.New: %v", err)
	}
	attachmentsMod, err := attachments.New(&attachments.ModuleDeps{
		DB:        db,
		Artifacts: storage.NewArtifactStore(db, filepath.Join(t.TempDir(), "artifacts"), storage.DefaultArtifactQuotaBytes),
	})
	if err != nil {
		t.Fatalf("attachments.New: %v", err)
	}
	smarthomeMod, err := smarthome.New(&smarthome.ModuleDeps{
		Config: smarthome.Default(),
		DB:     db,
	})
	if err != nil {
		t.Fatalf("smarthome.New: %v", err)
	}
	purchasesMod, err := purchases.New(&purchases.ModuleDeps{
		Config: purchases.Default(),
		DB:     db,
	})
	if err != nil {
		t.Fatalf("purchases.New: %v", err)
	}
	ambientMod, err := ambient.New(&ambient.ModuleDeps{
		Config: ambient.Default(),
		DB:     db,
	})
	if err != nil {
		t.Fatalf("ambient.New: %v", err)
	}
	meetingsMod, err := meetings.New(&meetings.ModuleDeps{
		Config: meetings.Default(),
		DB:     db,
	})
	if err != nil {
		t.Fatalf("meetings.New: %v", err)
	}
	projectStore, err := workspace.NewProjectStore(&workspace.ProjectStoreDeps{DB: db})
	if err != nil {
		t.Fatalf("workspace.NewProjectStore: %v", err)
	}
	projectsOperations, err := workspaceops.NewProjectsOperations(&workspaceops.ProjectsOperationsDeps{Store: projectStore})
	if err != nil {
		t.Fatalf("workspaceops.NewProjectsOperations: %v", err)
	}
	bindings := slices.Concat(
		auraBindings(nil, nil, capability.Report{}, nil),
		agentOps.Bindings(),
		bots.UnavailableOperations().Bindings(),
		approvalOps.Bindings(),
		archiveMod.Bindings(),
		meshMod.Bindings(),
		attachmentsMod.Bindings(),
		broadcastOps.Bindings(),
		browser.UnavailableOperations(nil).Bindings(),
		canvasMod.Bindings(),
		canvasMod.ViewsBindings(),
		imagegenmod.UnavailableOperations().Bindings(),
		commandcenter.UnavailableOperations().Bindings(),
		child.UnavailableOperations().Bindings(),
		configBindings(nil, "", capability.Report{}),
		constitutionMod.Bindings(),
		constitutionMod.LimitsBindings(),
		secretsBindings(nil, "", nil),
		devicesMod.Bindings(),
		nodeclient.Bindings(),
		nodesMod.Bindings(),
		desktop.NewOperations(nil).Bindings(),
		effectOps.Bindings(),
		capabilityeval.UnavailableOperations().Bindings(),
		benchmark.UnavailableOperations().Bindings(),
		shellexec.UnavailableOperations().Bindings(),
		goalsMod.Bindings(),
		smarthomeMod.Bindings(),
		purchasesMod.Bindings(),
		ambientMod.Bindings(),
		handoffOps.Bindings(),
		codeexec.UnavailableOperations(nil).Bindings(),
		operations.Bindings(),
		operations.ReminderBindings(),
		operations.AutomationBindings(),
		knowledge.UnavailableOperations().Bindings(),
		limitation.UnavailableOperations().Bindings(),
		mcpOps.Bindings(),
		meetingsMod.Bindings(),
		memory.UnavailableOperations().Bindings(),
		modelOps.Bindings(),
		privacyOps.Bindings(),
		personaOps.Bindings(),
		planMod.Bindings(),
		plugin.UnavailableOperations().Bindings(),
		principalOps.Bindings(),
		proactiveMod.Bindings(),
		profile.UnavailableOperations().Bindings(),
		reviewerMod.Bindings(),
		safetyOperations.Bindings(),
		securityOperations.Bindings(),
		hooksOperations.Bindings(),
		selfImproveMod.Bindings(),
		turnOperations.Bindings(),
		skills.UnavailableOperations().Bindings(),
		staff.UnavailableOperations().Bindings(),
		storageOperations.Bindings(),
		storageOperations.BackupBindings(),
		estateBindings(nil, nil),
		gitsync.NewOperations(nil).Bindings(),
		avatarMod.Bindings(),
		talkMod.Bindings(),
		telephonyMod.Bindings(),
		federationMod.Bindings(),
		delegationStore.Bindings(),
		usageOps.Bindings(),
		voiceMod.Bindings(),
		workflow.UnavailableOperations().Bindings(),
		workspaceOperations.Bindings(),
		projectsOperations.Bindings(),
		diagnosticsOperations.Bindings(),
	)
	confirmer, err := operation.NewConfirmer(t.TempDir())
	if err != nil {
		t.Fatalf("operation.NewConfirmer: %v", err)
	}
	registry, err := operation.NewRegistry(operationCatalogs(), bindings, &operation.Deps{DB: db, Effects: effects, Tools: broker, Confirmer: confirmer})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}
	if err := broker.RegisterProvider(registry); err != nil {
		t.Fatalf("RegisterProvider(operations): %v", err)
	}
	discovery, err := operation.NewDiscovery(&operation.DiscoveryDeps{Registry: registry})
	if err != nil {
		t.Fatalf("operation.NewDiscovery: %v", err)
	}
	if err := broker.RegisterProvider(discovery); err != nil {
		t.Fatalf("RegisterProvider(discovery): %v", err)
	}
}

func TestToolCatalogGolden(t *testing.T) {
	t.Parallel()
	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	registerAllBuiltinToolProviders(t, broker)
	if staticCount := len(appconfig.BuiltinToolDefinitions()); staticCount != len(broker.Definitions()) {
		t.Fatalf("BuiltinToolDefinitions() = %d, want %d", staticCount, len(broker.Definitions()))
	}
	registerOperationToolProvider(t, broker)

	definitions := broker.Definitions()
	if len(definitions) < 100 {
		t.Fatalf("registered definitions = %d, want at least 100", len(definitions))
	}

	catalog := toolCatalog{}
	for i := range definitions {
		definition := &definitions[i]
		if definition.Validator == nil {
			t.Fatalf("tool %s has nil Validator", definition.Key())
		}
		var schema map[string]any
		if err := json.Unmarshal(definition.Schema, &schema); err != nil {
			t.Fatalf("schema %s: %v", definition.Key(), err)
		}
		if schema["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
			t.Errorf("schema %s has unexpected dialect", definition.Key())
		}
		if definition.Effectful || definition.RequiresTaintedApproval() {
			if !definition.ExactDisplay {
				t.Errorf("tool %s is effectful or requires tainted approval without ExactDisplay", definition.Key())
			}
			if err := tools.CheckDisplaySchema(definition.Display, definition.Schema); err != nil {
				t.Errorf("tool %s display schema mismatch: %v", definition.Key(), err)
			}
		}
		catalog.Definitions = append(catalog.Definitions, catalogDefinition{
			Key:                  definition.Key(),
			Name:                 definition.Name,
			Version:              definition.Version,
			Server:               definition.Server,
			Plugin:               definition.Plugin != nil,
			Description:          definition.Description,
			Schema:               definition.Schema,
			RequiredCapabilities: definition.RequiredCapabilities,
			RequiresApproval:     definition.RequiresApproval,
			Effectful:            definition.Effectful,
			OptIn:                definition.OptIn,
			OwnerOptIn:           definition.OwnerOptIn,
			ExternalSink:         definition.ExternalSink,
			StateChanging:        definition.StateChanging,
			NoStandingGrant:      definition.NoStandingGrant,
			ExactDisplay:         definition.ExactDisplay,
			Orchestration:        definition.Orchestration,
			Display:              definition.Display,
			HasValidator:         false,
			Risk:                 string(definition.Risk),
			Operation:            definition.Operation,
			FreshApproval:        definition.FreshApproval,
			OwnerNotice:          definition.OwnerNotice,
			UntrustedOutput:      definition.UntrustedOutput,
		})
	}
	slices.SortFunc(catalog.Definitions, func(a, b catalogDefinition) int {
		return cmp.Compare(a.Key, b.Key)
	})
	policy := broker.Policy()
	catalog.PolicyVersion = policy.Version
	for _, name := range slices.Sorted(maps.Keys(policy.Rules)) {
		rule := policy.Rules[name]
		catalog.Rules = append(catalog.Rules, catalogRule{
			ToolName:             rule.ToolName,
			ToolVersion:          rule.ToolVersion,
			RequiresApproval:     rule.RequiresApproval,
			RequiredCapabilities: rule.RequiredCapabilities,
			AllowedTrust:         rule.AllowedTrust,
			Constraints:          rule.Constraints,
		})
	}
	got, err := json.MarshalIndent(catalog, "", "  ")
	if err != nil {
		t.Fatalf("marshal catalog: %v", err)
	}
	got = append(got, '\n')
	goldenPath := filepath.Join("..", "platform", "toolbroker", "testdata", "golden", "tool-catalog.json")
	if *updateGolden {
		if err := os.WriteFile(goldenPath, got, 0o600); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		return
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("tool catalog drifted from golden file\n--- got ---\n%s--- want ---\n%s", got, want)
	}
}
