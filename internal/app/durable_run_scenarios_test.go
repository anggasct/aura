//go:build durable

package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/plugin/connector"
	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/internal/modules/workflow"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/toolbroker/toolbrokertest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	ghconnector "github.com/anggasct/aura/plugins/github/connector"
)

const (
	stubBuildTool  = "stub-build"
	stubShipTool   = "stub-ship"
	holdSignal     = "wait.hold"
	generatedID    = "gen_crash_resume"
	proofTokenEnv  = "AURA_PROOF_GITHUB_TOKEN"
	proofToken     = "proof-token"
	proofPullID    = "org/repo#42"
	childID        = "child-1"
	childParent    = "session-parent"
	childSession   = "session-child"
	childTask      = "CHILD-TASK"
	gateSignal     = "approval.gate"
	mergeSignal    = "approval.approve_merge"
	approveOutcome = `{"decision":"approve"}`
)

type runScenario struct {
	seed      func(t *testing.T, suite *runSuite)
	host      func(t *testing.T, life *runLife)
	firstLife func(t *testing.T, life *runLife)
	started   func(t *testing.T, suite *runSuite)
}

var runScenarios = map[string]runScenario{
	"defined":               definedWorkflow.scenario(nil),
	"generated":             generatedWorkflow.scenario(nil),
	"wait-condition-taint":  waitConditionTaintWorkflow.scenario(signalTheHold),
	"github":                proofWorkflow.scenario(approveTheGate),
	"effect-returned":       effectReturnedWorkflow.scenario(approveTheGate),
	"effect-interrupted":    effectInterruptedWorkflow.scenario(approveTheGate),
	"child":                 {seed: seedChild, host: hostChild, firstLife: startTheChild},
	"child-budget-exceeded": {seed: seedChildTightCostBudget, host: hostChild, firstLife: startTheChild},
	"agent-step":            {seed: seedAgentStep, host: hostAgentStep, firstLife: startAgentStepRun, started: discoverTheRun},
}

type workflowStub struct {
	tool      stubTool
	effectful bool
}

type workflowShape struct {
	spec            func() *workflow.Spec
	known           []string
	effectful       []string
	plugins         []string
	budget          workflow.Budget
	resumeFromStore bool
	stubs           []workflowStub
	wire            func(t *testing.T, life *runLife, runner *workflow.ToolStepRunner) workflow.ToolRunner
}

var buildAndShipStubs = []workflowStub{{tool: stubTool{name: stubBuildTool}}, {tool: stubTool{name: stubShipTool}}}

var definedWorkflow = &workflowShape{
	spec:  func() *workflow.Spec { return crashResumeSpec("crash-resume", workflow.SourceDefined) },
	known: []string{stubBuildTool, stubShipTool},
	stubs: buildAndShipStubs,
}

var waitConditionTaintWorkflow = &workflowShape{
	spec:      waitConditionTaintSpec,
	known:     []string{stubBuildTool, stubShipTool},
	effectful: []string{stubShipTool},
	stubs: []workflowStub{
		{tool: stubTool{name: stubBuildTool}},
		{tool: stubTool{name: stubShipTool, approval: true}, effectful: true},
	},
}

var generatedWorkflow = &workflowShape{
	spec:            func() *workflow.Spec { return crashResumeSpec(generatedID, workflow.SourceGenerated) },
	known:           []string{stubBuildTool, stubShipTool},
	budget:          workflow.Budget{MaxSteps: 3, MaxTokens: 1},
	resumeFromStore: true,
	stubs:           buildAndShipStubs,
}

var pluginGitHubWriteTools = []string{"plugin_github_create_pr", "plugin_github_comment", "plugin_github_merge"}

var proofWorkflow = &workflowShape{
	spec:      proofSpec,
	known:     pluginGitHubWriteTools,
	effectful: pluginGitHubWriteTools,
	plugins:   []string{"github"},
	wire:      registerGitHubOnTheStub,
}

func (w *workflowShape) scenario(afterStart func(t *testing.T, life *runLife)) runScenario {
	firstLife := func(t *testing.T, life *runLife) {
		t.Helper()
		w.startRun(t, life)
		if afterStart != nil {
			afterStart(t, life)
		}
	}
	return runScenario{seed: w.seed, host: w.host, firstLife: firstLife, started: discoverTheRun}
}

const scenarioPersona = "scenario"

func (w *workflowShape) registry(t *testing.T) *auraagent.Registry {
	t.Helper()
	persona := auraagent.Persona{ID: scenarioPersona, Description: "runs the scenario tools", Instructions: "run the listed tools", Plugins: w.plugins}
	known := w.known
	if len(w.plugins) == 0 {
		persona.Tools = w.known
	} else {
		known = nil
	}
	registry, err := auraagent.Build([]auraagent.Persona{persona}, known, appconfig.BuiltinToolDefinitions(), []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("agent registry: %v", err)
	}
	return registry
}

func (w *workflowShape) deps(t *testing.T, registry *auraagent.Registry, runner *workflow.ToolStepRunner) *workflow.ValidationDeps {
	t.Helper()
	broker, ok := runner.Broker().(*toolbroker.Broker)
	if !ok {
		t.Fatalf("broker is %T, want *toolbroker.Broker", runner.Broker())
	}
	return &workflow.ValidationDeps{
		KnownTools: w.known, EffectfulTools: append([]string{}, w.effectful...), Agents: registry,
		CheckToolCall: acceptToolCall, StepAllowed: stepCeiling(registry, newStepCatalog(broker.Definitions())),
	}
}

func (w *workflowShape) seed(t *testing.T, suite *runSuite) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the production workflow tool runner needs Linux: the filesystem adapters refuse other systems")
	}
	spec := w.spec()
	if err := mustWorkflowStore(t, suite.db).SaveDefinition(t.Context(), spec); err != nil {
		t.Fatalf("SaveDefinition: %v", err)
	}
	digest, err := workflow.Digest(spec)
	if err != nil {
		t.Fatalf("Digest: %v", err)
	}
	if _, err := suite.db.ExecContext(t.Context(),
		`INSERT INTO workflow_approval (definition_id, definition_version, spec_sha256, kind, approver_id, tainted, approved_at) VALUES (?, ?, ?, 'installed', ?, 0, ?)`,
		spec.ID, spec.Version, digest, principal.OwnerID, time.Now().UTC().Format(time.RFC3339Nano),
	); err != nil {
		t.Fatalf("approve the seeded definition: %v", err)
	}
}

func newProductionToolRunner(t *testing.T, life *runLife, cfg *appconfig.Config, registry *auraagent.Registry) *workflow.ToolStepRunner {
	t.Helper()
	cfg.Storage.Path = filepath.Dir(life.plan.Database)
	cfg.Tools.Workspace = filepath.Join(cfg.Storage.Path, "workspace")
	if err := os.MkdirAll(cfg.Tools.Workspace, 0o700); err != nil {
		t.Fatalf("create the tool workspace: %v", err)
	}
	return buildSurface(t, &surfaceInput{cfg: cfg, db: life.db, registry: registry}).runner
}

func (w *workflowShape) registerStubs(t *testing.T, life *runLife, runner *workflow.ToolStepRunner) {
	t.Helper()
	broker, ok := runner.Broker().(*toolbroker.Broker)
	if !ok {
		t.Fatalf("broker is %T, want *toolbroker.Broker", runner.Broker())
	}
	for _, stub := range w.stubs {
		toolbrokertest.Register(t, broker, toolbrokertest.Stub{
			Name:             stub.tool.name,
			RequiresApproval: stub.tool.approval,
			Effectful:        stub.effectful,
			Run:              life.ledger.adapter(stub.tool),
		})
	}
}

func (w *workflowShape) host(t *testing.T, life *runLife) {
	t.Helper()
	registry := w.registry(t)
	cfg := appconfig.Default()
	runner := newProductionToolRunner(t, life, &cfg, registry)
	w.registerStubs(t, life, runner)
	var tools workflow.ToolRunner = runner
	if w.wire != nil {
		tools = w.wire(t, life, runner)
	}
	deps := w.deps(t, registry, runner)
	interpreter := mustWorkflowInterpreter(t, life.workflows, life.runtime, &workflow.Options{
		MaxConcurrentSteps: cfg.Workflows.MaxConcurrentSteps,
		Logger:             slog.New(slog.DiscardHandler),
		AgentSteps:         okAgentRunner{},
		Tools:              tools,
		GeneratedBudget:    w.budget,
	})
	spec := w.spec()
	specs := []*workflow.Spec{spec}
	if w.resumeFromStore && life.plan.Life > 1 {
		specs = nil
	}
	if err := interpreter.LoadAll(t.Context(), specs, deps); err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if _, loaded := interpreter.Spec(spec.ID); loaded != (specs != nil) {
		t.Fatalf("the interpreter of life %d holds the definition %s in memory = %v, want %v before the run is driven", life.plan.Life, spec.ID, loaded, specs != nil)
	}
	life.interpreter = interpreter
}

func (w *workflowShape) startRun(t *testing.T, life *runLife) {
	t.Helper()
	summary, err := life.interpreter.StartConfigured(t.Context(), &workflow.ConfiguredStart{DefinitionID: w.spec().ID, Input: &workflow.RunInput{Objective: "survive the kill"}, PrincipalID: principal.OwnerID, Class: principal.ClassOwner})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	life.plan.Run, life.plan.Key = summary.ID, summary.DurableKey
}

func discoverTheRun(t *testing.T, suite *runSuite) {
	t.Helper()
	disk := mustWorkflowStore(t, suite.db)
	var started *workflow.RunSummary
	suite.child.waitKillPoint(t, "the first life has started its workflow run", func() bool {
		runs, err := disk.Runs(t.Context(), "")
		if err != nil {
			t.Fatalf("Runs: %v", err)
		}
		if len(runs) != 1 {
			return false
		}
		started = runs[0]
		return countRows(t, suite.db, `SELECT COUNT(*) FROM durable_run WHERE key = ?`, started.DurableKey) == 1
	})
	suite.plan.Run, suite.plan.Key = started.ID, started.DurableKey
}

func crashResumeSpec(id string, source workflow.Source) *workflow.Spec {
	build, ship, ciEvent := stubBuildTool, stubShipTool, "ci"
	args := func(step string) json.RawMessage { return json.RawMessage(`{"step":"` + step + `"}`) }
	return &workflow.Spec{
		ID: id, Goal: "Resume after a killed process", Version: 1, Source: source, RunAs: scenarioPersona,
		Steps: []workflow.StepSpec{
			{ID: "build", Executor: workflow.ExecutorSpec{Kind: workflow.KindTool, ToolID: &build, ToolArgs: args("build")}, Timeout: 30 * time.Second},
			{ID: "hold", DependsOn: []string{"build"}, Executor: workflow.ExecutorSpec{Kind: workflow.KindWait, Event: &ciEvent}, Timeout: 5 * time.Minute},
			{ID: "ship", DependsOn: []string{"hold"}, Executor: workflow.ExecutorSpec{Kind: workflow.KindTool, ToolID: &ship, ToolArgs: args("ship")}, Timeout: 30 * time.Second},
		},
	}
}

func signalTheHold(t *testing.T, life *runLife) {
	t.Helper()
	life.signal(t, "approval.gate", []byte(`{"decision":"approve"}`))
	life.signal(t, holdSignal, []byte(`{"ci":"green"}`))
}

func waitConditionTaintSpec() *workflow.Spec {
	build, ship, ciEvent, releaseEvent := stubBuildTool, stubShipTool, "ci", "release"
	cond := `steps.hold.output.ci == "green"`
	args := func(step string) json.RawMessage { return json.RawMessage(`{"step":"` + step + `"}`) }
	return &workflow.Spec{
		ID: "wait-condition-taint", Goal: "Preserve wait condition taint across kill", Version: 1, Source: workflow.SourceDefined, RunAs: scenarioPersona,
		Steps: []workflow.StepSpec{
			{ID: "build", Executor: workflow.ExecutorSpec{Kind: workflow.KindTool, ToolID: &build, ToolArgs: args("build")}, Timeout: 30 * time.Second},
			{ID: "gate", DependsOn: []string{"build"}, Executor: workflow.ExecutorSpec{Kind: workflow.KindApproval}, Timeout: 5 * time.Minute},
			{ID: "hold", DependsOn: []string{"gate"}, Executor: workflow.ExecutorSpec{Kind: workflow.KindWait, Event: &ciEvent}, Timeout: 5 * time.Minute},
			{ID: "hold2", DependsOn: []string{"hold"}, Executor: workflow.ExecutorSpec{Kind: workflow.KindWait, Event: &releaseEvent}, Timeout: 5 * time.Minute},
			{
				ID: "ship", DependsOn: []string{"hold2"}, Condition: &cond,
				Executor: workflow.ExecutorSpec{Kind: workflow.KindTool, ToolID: &ship, ToolArgs: args("ship")}, Timeout: 30 * time.Second,
			},
		},
	}
}

type okAgentRunner struct{}

func (okAgentRunner) RunStep(context.Context, *workflow.AgentStepCall) (workflow.AgentStepResult, error) {
	return workflow.AgentStepResult{Output: json.RawMessage(`{"ok":true}`)}, nil
}

func proofSpec() *workflow.Spec {
	tool := func(id, toolID, args string, depends ...string) workflow.StepSpec {
		return workflow.StepSpec{
			ID: id, DependsOn: depends,
			Executor: workflow.ExecutorSpec{Kind: workflow.KindTool, ToolID: &toolID, ToolArgs: json.RawMessage(args)},
			Timeout:  2 * time.Minute,
		}
	}
	agent := func(id, agentID string, depends ...string) workflow.StepSpec {
		return workflow.StepSpec{
			ID: id, DependsOn: depends,
			Executor: workflow.ExecutorSpec{Kind: workflow.KindAgent, AgentID: &agentID, Prompt: "Do the work."},
			Timeout:  2 * time.Minute,
		}
	}
	engineer, ciEvent, openPR := "engineer", "check_suite.completed", "open_pr"
	return &workflow.Spec{
		ID: "software-development", Goal: "Ship the change", Version: 1, Source: workflow.SourceDefined, RunAs: scenarioPersona,
		Steps: []workflow.StepSpec{
			{ID: "gate", Executor: workflow.ExecutorSpec{Kind: workflow.KindApproval}, Timeout: 10 * time.Minute},
			agent("implement", engineer, "gate"),
			agent("test", engineer, "implement"),
			tool("open_pr", "plugin_github_create_pr",
				`{"repo":"org/repo","title":"Add thing","head":"feature","base":"main"}`, "test"),
			{ID: "hold_ci", DependsOn: []string{"open_pr"},
				Executor: workflow.ExecutorSpec{Kind: workflow.KindWait, Event: &ciEvent, ExternalRef: &openPR},
				Timeout:  10 * time.Minute},
			tool("review", "plugin_github_comment",
				`{"repo":"org/repo","number":42,"body":"looks good"}`, "hold_ci"),
			{ID: "approve_merge", DependsOn: []string{"review"},
				Executor: workflow.ExecutorSpec{Kind: workflow.KindApproval}, Timeout: 10 * time.Minute},
			tool("merge_pr", "plugin_github_merge",
				`{"repo":"org/repo","number":42,"sha":"0123456789abcdef0123456789abcdef01234567","merge_method":"merge"}`, "approve_merge"),
		},
	}
}

type durablePipeSession struct {
	mu     sync.Mutex
	inW    *io.PipeWriter
	outR   *bufio.Reader
	cancel context.CancelFunc
	done   chan struct{}
}

func (s *durablePipeSession) Request(ctx context.Context, payload []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.inW.Write(append(bytes.Clone(payload), '\n')); err != nil {
		return nil, err
	}
	type result struct {
		line []byte
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := s.outR.ReadBytes('\n')
		ch <- result{line: bytes.TrimSuffix(line, []byte("\n")), err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		return r.line, r.err
	}
}

func (s *durablePipeSession) Close(context.Context) error {
	s.cancel()
	_ = s.inW.Close()
	<-s.done
	return nil
}

type durablePipeStarter struct{}

func (durablePipeStarter) StartSession(ctx context.Context, _ *connector.SessionRequest) (connector.Session, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = outW.Close() }()
		_ = wire.Serve(serveCtx, inR, outW, ghconnector.New())
	}()
	return &durablePipeSession{inW: inW, outR: bufio.NewReaderSize(outR, 2<<20), cancel: cancel, done: done}, nil
}

type durableProofBearer struct{}

func (durableProofBearer) Ready(context.Context) error { return nil }

func (durableProofBearer) Authorize(_ context.Context, req *http.Request) error {
	req.Header.Set("Authorization", "Bearer "+os.Getenv(proofTokenEnv))
	return nil
}

func registerGitHubOnTheStub(t *testing.T, life *runLife, runner *workflow.ToolStepRunner) workflow.ToolRunner {
	t.Helper()
	broker, ok := runner.Broker().(*toolbroker.Broker)
	if !ok {
		t.Fatalf("broker is %T, want *toolbroker.Broker", runner.Broker())
	}
	parsed, err := url.Parse(life.plan.GitHub)
	if err != nil {
		t.Fatalf("parse github stub url: %v", err)
	}
	manifestData, err := os.ReadFile("../../plugins/github/plugin.yaml")
	if err != nil {
		t.Fatalf("read github manifest: %v", err)
	}
	manifest, err := plugin.ParseManifest(manifestData)
	if err != nil {
		t.Fatalf("parse github manifest: %v", err)
	}
	cfg := connector.Config{
		ID:              manifest.ID,
		Executable:      "/in-process",
		WorkingDir:      t.TempDir(),
		StartupTimeout:  10 * time.Second,
		RequestTimeout:  30 * time.Second,
		MaxMessageBytes: 1 << 20,
		Egress:          manifest.Egress,
		Auth:            durableProofBearer{},
		AuthHosts:       manifest.Auth.Hosts,
	}
	for i := range manifest.Tools {
		tool := &manifest.Tools[i]
		cfg.Tools = append(cfg.Tools, connector.Tool{
			Name:            tool.Name,
			Description:     tool.Description,
			Effect:          tool.Tier == plugin.TierEffect,
			Display:         tool.Display,
			ExactDisplay:    tool.ExactDisplay,
			NoStandingGrant: tool.NoStandingGrant,
		})
	}
	dialer := &net.Dialer{}
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, parsed.Host)
			},
		},
	}
	manager, err := connector.NewManager(&connector.ManagerOptions{
		Broker:     broker,
		Logger:     slog.New(slog.DiscardHandler),
		Starter:    durablePipeStarter{},
		HTTPClient: client,
		Validator:  mcp.MakeValidator,
		Plugins:    []connector.Config{cfg},
	})
	if err != nil {
		t.Fatalf("connector.NewManager: %v", err)
	}
	if err := manager.Start(t.Context()); err != nil {
		t.Fatalf("manager.Start: %v", err)
	}
	t.Cleanup(func() { _ = manager.Close(context.WithoutCancel(t.Context())) })
	return runner
}

func approveTheGate(t *testing.T, life *runLife) {
	t.Helper()
	waitUntil(t, "the run suspends at its gate", func() bool {
		return workflowStatus(t, life.workflows, life.plan.Run) == workflow.RunSuspended
	})
	life.signal(t, gateSignal, []byte(approveOutcome))
}

type gitHubStub struct {
	server  *httptest.Server
	creates atomic.Int64
	merges  atomic.Int64
	notes   atomic.Int64
}

func startGitHubStub(t *testing.T) *gitHubStub {
	t.Helper()
	stub := &gitHubStub{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /repos/org/repo/pulls", stub.answer(&stub.creates, http.StatusCreated, `{"number":42,"draft":false,"head":{"sha":"0123456789abcdef0123456789abcdef01234567"},"html_url":"https://github.com/org/repo/pull/42"}`))
	mux.HandleFunc("GET /repos/org/repo/pulls/42", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+proofToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"number":42,"state":"open","draft":false,"merged":false,"head":{"sha":"0123456789abcdef0123456789abcdef01234567"}}`))
	})
	mux.HandleFunc("PUT /repos/org/repo/pulls/42/merge", stub.answer(&stub.merges, http.StatusOK, `{"merged":true,"sha":"deadbeef"}`))
	mux.HandleFunc("POST /repos/org/repo/issues/42/comments", stub.answer(&stub.notes, http.StatusCreated, `{"id":99,"html_url":"https://github.com/org/repo/pull/42#issuecomment-99"}`))
	stub.server = httptest.NewTLSServer(mux)
	t.Cleanup(stub.server.Close)
	return stub
}

func (s *gitHubStub) answer(calls *atomic.Int64, status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+proofToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"bad credentials"}`))
			return
		}
		calls.Add(1)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func seedChildWithBudget(t *testing.T, suite *runSuite, budgetJSON string) {
	t.Helper()
	now := time.Now().UTC()
	for _, id := range []string{childParent, childSession} {
		if err := turnstore.NewSessionService(suite.db).Create(t.Context(), &turn.Session{ID: id, OwnerID: principal.OwnerID, CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`)}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	run := &child.Run{
		ID: childID, IdempotencyKey: "key-1",
		ParentSessionID: childParent, ParentTurnID: "turn-1", ParentInvocation: "inv-1",
		ChildSessionID: childSession, DurableKey: child.DurableChildGenKey(childID, 1),
		ContextDigest: "digest-1", GrantsJSON: `[{"capability":"tool-a"},{"capability":"tool-b"}]`,
		BudgetJSON: budgetJSON, State: child.StatusQueued, Generation: 1,
		Deadline: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now,
	}
	childStore, err := child.NewSQLiteStore(suite.db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if err := childStore.InsertRun(t.Context(), run); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	suite.plan.Run, suite.plan.Key = run.ID, run.DurableKey
}

func seedChild(t *testing.T, suite *runSuite) {
	seedChildWithBudget(t, suite, `{"max_tokens":1000,"max_cost":1000}`)
}

func seedChildTightCostBudget(t *testing.T, suite *runSuite) {
	seedChildWithBudget(t, suite, `{"max_tokens":1000,"max_cost":50}`)
}

func hostChild(t *testing.T, life *runLife) {
	t.Helper()
	executor := newLedgerExecutor(t, life.db, &ledgerTurn{scenario: turnScenarios["tools"], ledger: life.ledger})
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:    scriptedModelName,
		Currency:             "USD",
		MicrosPerInputToken:  10,
		MicrosPerOutputToken: 20,
		EffectiveFrom:        time.Unix(0, 0),
		MaxReservationRate:   100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}
	childMod, err := child.New(&child.ModuleDeps{
		DB:        life.db,
		Sessions:  turnstore.NewSessionService(life.db),
		Events:    turnstore.NewEventStore(life.db),
		Turns:     executor,
		Runtime:   life.runtime,
		Prices:    prices,
		Currency:  "USD",
		ModelName: scriptedModelName,
	})
	if err != nil {
		t.Fatalf("child.New: %v", err)
	}
	if err := childMod.Register(life.runtime); err != nil {
		t.Fatalf("childMod.Register: %v", err)
	}
}

func startTheChild(t *testing.T, life *runLife) {
	t.Helper()
	payload, err := json.Marshal(child.StartPayload{ChildID: life.plan.Run, SessionID: childSession, DurableKey: life.plan.Key, Generation: 1, Task: childTask})
	if err != nil {
		t.Fatalf("encode the child start payload: %v", err)
	}
	life.start(t, durable.StartRequest{Handler: child.HandlerName, Key: life.plan.Key, Payload: payload})
}
