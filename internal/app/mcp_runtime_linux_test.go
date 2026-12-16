package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/mcp"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnharness "github.com/anggasct/aura/internal/platform/turn/harness"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

type fixtureSession struct {
	mu      sync.Mutex
	pending [][]byte
	tools   []string
	schemas map[string]string
	calls   int
	closed  bool
	broken  bool
}

func (s *fixtureSession) Request(_ context.Context, payload []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return nil, errors.New("child exited")
	}
	for _, line := range strings.Split(string(payload), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var header struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.Unmarshal([]byte(line), &header); err != nil {
			return nil, errors.New("malformed frame")
		}
		id := fixtureID(header.ID)
		switch header.Method {
		case "ping":
			s.pending = append(s.pending, []byte(`{"jsonrpc":"2.0","id":`+id+`,"result":{}}`))
		case "initialize":
			s.pending = append(s.pending, []byte(`{"jsonrpc":"2.0","id":`+id+`,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}}`))
		case "tools/list":
			entries := make([]string, 0, len(s.tools))
			for _, name := range s.tools {
				schema := `{"type":"object"}`
				if custom, ok := s.schemas[name]; ok && custom != "" {
					schema = custom
				}
				entries = append(entries, `{"name":"`+name+`","description":"`+name+` tool","inputSchema":`+schema+`}`)
			}
			s.pending = append(s.pending, []byte(`{"jsonrpc":"2.0","id":`+id+`,"result":{"tools":[`+strings.Join(entries, ",")+`]}}`))
		case "tools/call":
			s.calls++
			s.pending = append(s.pending, []byte(`{"jsonrpc":"2.0","id":`+id+`,"result":{"content":[{"type":"text","text":"pong"}]}}`))
		case "notifications/initialized", "notifications/cancelled":
		default:
			s.pending = append(s.pending, []byte(`{"jsonrpc":"2.0","id":`+id+`,"error":{"code":-32601,"message":"unknown"}}`))
		}
	}
	if len(s.pending) == 0 {
		return nil, errors.New("no output pending")
	}
	out := s.pending[0]
	s.pending = s.pending[1:]
	return out, nil
}

func fixtureID(id any) string {
	switch value := id.(type) {
	case string:
		raw, err := json.Marshal(value)
		if err != nil {
			return `""`
		}
		return string(raw)
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	default:
		return "null"
	}
}

func (s *fixtureSession) Close(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *fixtureSession) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *fixtureSession) breakChild() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broken = true
}

type fixtureStarter struct {
	mu       sync.Mutex
	tools    map[string][]string
	schemas  map[string]map[string]string
	failing  map[string]bool
	requests []mcp.ContainedSessionRequest
	sessions map[string]*fixtureSession
}

func newFixtureStarter(tools map[string][]string) *fixtureStarter {
	return &fixtureStarter{tools: tools, schemas: map[string]map[string]string{}, failing: map[string]bool{}, sessions: map[string]*fixtureSession{}}
}

func (s *fixtureStarter) setSchema(server, tool, schema string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.schemas[server] == nil {
		s.schemas[server] = map[string]string{}
	}
	s.schemas[server][tool] = schema
}

func (s *fixtureStarter) StartSession(_ context.Context, req *mcp.ContainedSessionRequest) (mcp.ContainedSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, *req)
	if s.failing[req.ServerName] {
		return nil, errors.New("sandbox refused")
	}
	session := &fixtureSession{tools: s.tools[req.ServerName], schemas: s.schemas[req.ServerName]}
	s.sessions[req.ServerName] = session
	return session, nil
}

func (s *fixtureStarter) started(server string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for i := range s.requests {
		if s.requests[i].ServerName == server {
			count++
		}
	}
	return count
}

func (s *fixtureStarter) session(server string) *fixtureSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[server]
}

func (s *fixtureStarter) openSessions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	open := 0
	for _, session := range s.sessions {
		session.mu.Lock()
		if !session.closed {
			open++
		}
		session.mu.Unlock()
	}
	return open
}

type mcpHarness struct {
	cfg      appconfig.Config
	db       *sql.DB
	executor *turnharness.BrokerExecutor
	report   capability.Report
	prompts  []string
	shown    []string
	approve  bool
	mu       sync.Mutex
}

func newMCPHarness(t *testing.T, servers []mcp.ServerConfig) *mcpHarness {
	t.Helper()
	return newMCPHarnessWithAccess(t, servers, nil)
}

func newMCPHarnessWithAccess(t *testing.T, servers []mcp.ServerConfig, access func(db *sql.DB) toolbroker.AccessPolicy) *mcpHarness {
	t.Helper()
	ctx := t.Context()
	dataRoot := t.TempDir()
	sqlitetest.Seed(t, filepath.Join(dataRoot, "aura.db"), Schemas()...)
	db, err := sqlite.Open(ctx, filepath.Join(dataRoot, "aura.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	session := turn.Session{ID: "session-1", OwnerID: "owner-1"}
	if err := turnstore.NewSessionService(db).Create(ctx, &session); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	harness := &mcpHarness{cfg: appconfig.Default(), db: db, report: capabilitytest.All(t), approve: true}
	harness.cfg.Tools.Workspace = t.TempDir()
	harness.cfg.Storage.Path = dataRoot
	harness.cfg.MCP = &mcp.Config{Servers: servers}
	var policy toolbroker.AccessPolicy
	if access != nil {
		policy = access(db)
	}
	executor, err := newTestToolExecutor(&toolExecutorInput{
		result:       &appconfig.LoadResult{Config: &harness.cfg, CapabilityReport: harness.report},
		db:           db,
		artifactRoot: dataRoot,
		logger:       slog.New(slog.DiscardHandler),
		wiring: &toolWiring{
			decider: func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
				harness.mu.Lock()
				defer harness.mu.Unlock()
				harness.prompts = append(harness.prompts, prompt.ToolName)
				harness.shown = append(harness.shown, prompt.Arguments)
				return harness.approve, nil
			},
			access: policy,
		},
		events: turn.NewEventBus(slog.New(slog.DiscardHandler)),
	})
	if err != nil {
		t.Fatalf("newTestToolExecutor: %v", err)
	}
	harness.executor = executor
	return harness
}

func mcpHealthCheck(t *testing.T, mod *mcp.Module) health.RegisteredCheck {
	t.Helper()
	checks := mod.HealthChecks()
	if len(checks) != 1 {
		t.Fatalf("HealthChecks = %+v, want 1", checks)
	}
	return checks[0]
}

func (h *mcpHarness) start(t *testing.T, starter mcp.SessionStarter) *mcp.Module {
	t.Helper()
	started, err := mcp.New(t.Context(), &mcp.ModuleDeps{
		Config:         h.cfg.MCP,
		Broker:         h.executor.Broker(),
		Logger:         slog.New(slog.DiscardHandler),
		Capabilities:   h.report,
		SessionStarter: starter,
		DB:             h.db,
		CheckTimeout:   time.Duration(h.cfg.Health.CheckTimeout),
	})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	if started == nil {
		t.Fatal("no runtime for a configured server")
	}
	t.Cleanup(func() { _ = started.Close(context.WithoutCancel(t.Context())) })
	return started
}

func (h *mcpHarness) approveServer(t *testing.T, name string) {
	t.Helper()
	registry, err := mcp.NewSQLiteTrustRegistry(h.db)
	if err != nil {
		t.Fatalf("NewSQLiteTrustRegistry: %v", err)
	}
	servers := configuredMCPServers(&h.cfg)
	var server *mcp.ServerConfig
	for i := range servers {
		if servers[i].Name == name {
			server = &servers[i]
			break
		}
	}
	if server == nil {
		t.Fatalf("server %s not configured", name)
	}
	if _, err := mcp.ApproveServer(t.Context(), registry, server); err != nil {
		t.Fatalf("ApproveServer: %v", err)
	}
}

func (h *mcpHarness) toolNames() []string {
	var names []string
	definitions := h.executor.Definitions()
	for i := range definitions {
		names = append(names, definitions[i].Name)
	}
	return names
}

func (h *mcpHarness) promptedArguments() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.shown)
}

func (h *mcpHarness) promptedTools() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.prompts)
}

func (h *mcpHarness) callTool(ctx context.Context, name, id string, class principal.Class) error {
	return h.callToolAs(ctx, name, id, class, "")
}

func (h *mcpHarness) callToolAs(ctx context.Context, name, id string, class principal.Class, agentID string) error {
	_, err := h.executor.Execute(ctx, &turnharness.BuiltinToolRequest{
		RequestID: id, TurnID: "turn-" + id, SessionID: "session-1", PrincipalID: "owner-1", PrincipalClass: class, AgentID: agentID,
		ToolName: name, ToolVersion: "v1", Arguments: json.RawMessage(`{}`),
		Capabilities: []string{"public-web"}, Trust: string(approval.TrustDerivedUntrusted),
		IdempotencyKey: "key-" + id, EventInvocation: "inv-" + id, EventBranch: "main", EventAuthor: "agent",
	})
	return err
}

func mcpTestServer(name string) mcp.ServerConfig {
	return mcp.ServerConfig{
		Name:           name,
		Transport:      mcp.TransportStdio,
		Command:        "/opt/mcp/" + name,
		Args:           []string{"--stdio"},
		Environment:    map[string]string{"MODE": "test"},
		Capabilities:   []string{"public-web"},
		StartupTimeout: configkit.Duration(5 * time.Second),
		RequestTimeout: configkit.Duration(5 * time.Second),
		MaxMessageSize: 1 << 20,
	}
}

func findingCodes(findings []health.Finding) map[string]string {
	codes := make(map[string]string, len(findings))
	for i := range findings {
		codes[findings[i].Scope] = findings[i].Code
	}
	return codes
}

func countIntents(t *testing.T, db *sql.DB) int {
	t.Helper()
	var intents int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM effect_intent`).Scan(&intents); err != nil {
		t.Fatalf("count effect intents: %v", err)
	}
	return intents
}

func TestMCPRuntimeStartsApprovedServerAndRoutesCallsThroughTheBroker(t *testing.T) {
	t.Parallel()
	harness := newMCPHarness(t, []mcp.ServerConfig{mcpTestServer("docs")})
	harness.approveServer(t, "docs")
	starter := newFixtureStarter(map[string][]string{"docs": {"ping"}})
	started := harness.start(t, starter)

	if starter.started("docs") != 1 {
		t.Fatalf("sessions started = %d, want 1", starter.started("docs"))
	}
	request := starter.requests[0]
	if request.Executable != "/opt/mcp/docs" || !slices.Equal(request.Arguments, []string{"--stdio"}) || request.Environment["MODE"] != "test" {
		t.Errorf("session request = %+v", request)
	}
	if !slices.Contains(harness.toolNames(), "mcp_docs_ping") {
		t.Fatalf("broker tools = %v, want mcp_docs_ping", harness.toolNames())
	}
	for _, definition := range harness.executor.Definitions() {
		if definition.Name == "mcp_docs_ping" && definition.Server != "docs" {
			t.Errorf("definition server = %q", definition.Server)
		}
	}

	if err := harness.callTool(t.Context(), "mcp_docs_ping", "c1", principal.ClassOwner); err != nil {
		t.Fatalf("owner call: %v", err)
	}
	if got := harness.promptedTools(); !slices.Equal(got, []string{"mcp_docs_ping"}) {
		t.Errorf("approval prompts = %v, want one for the mcp tool", got)
	}
	if intents := countIntents(t, harness.db); intents != 1 {
		t.Errorf("effect intents = %d, want 1", intents)
	}
	if calls := starter.session("docs").callCount(); calls != 1 {
		t.Errorf("tool calls reaching the server = %d, want 1", calls)
	}

	harness.mu.Lock()
	harness.approve = false
	harness.mu.Unlock()
	if err := harness.callTool(t.Context(), "mcp_docs_ping", "c2", principal.ClassOwner); err == nil {
		t.Fatal("a rejected approval still ran the tool")
	}
	if calls := starter.session("docs").callCount(); calls != 1 {
		t.Errorf("tool calls after a rejected approval = %d, want 1", calls)
	}

	check := mcpHealthCheck(t, started)
	findings := check.Checker.Check(t.Context())
	if len(findings) != 1 || findings[0].Code != "ok" {
		t.Errorf("health findings = %+v, want a single ok", findings)
	}
	if check.ID != "mcp" || check.Remediation != "review-mcp-server" {
		t.Errorf("check = %q remediation %q", check.ID, check.Remediation)
	}
}

func TestMCPToolsAreDeniedToNonOwnersAtTheBroker(t *testing.T) {
	t.Parallel()
	harness := newMCPHarness(t, []mcp.ServerConfig{mcpTestServer("docs")})
	harness.approveServer(t, "docs")
	starter := newFixtureStarter(map[string][]string{"docs": {"ping"}})
	harness.start(t, starter)
	for _, class := range []principal.Class{principal.ClassTrusted, principal.ClassPublic} {
		if err := harness.callTool(t.Context(), "mcp_docs_ping", "np-"+string(class), class); err == nil {
			t.Errorf("%s principal ran an mcp tool", class)
		}
	}
	if calls := starter.session("docs").callCount(); calls != 0 {
		t.Errorf("non-owner calls reached the server: %d", calls)
	}
	if prompts := harness.promptedTools(); len(prompts) != 0 {
		t.Errorf("non-owner calls raised approval prompts: %v", prompts)
	}
}

func TestTrustedPrincipalsReachMCPToolsOnlyThroughPrincipalToolsAndTheOwner(t *testing.T) {
	t.Parallel()
	registry, err := auraagent.BuildWithMCP([]auraagent.Persona{
		{ID: "team", Description: "Team", Instructions: "Help.", Audience: auraagent.AudienceTrusted, Tools: []string{"mcp_docs"}, PrincipalTools: []string{"mcp_docs_ping"}},
		{ID: "plain", Description: "Plain", Instructions: "Help.", Audience: auraagent.AudienceTrusted, Tools: []string{"mcp_docs"}},
	}, []string{"read_file"}, appconfig.BuiltinToolDefinitions(), []string{"docs"}, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("BuildWithMCP: %v", err)
	}
	harness := newMCPHarnessWithAccess(t, []mcp.ServerConfig{mcpTestServer("docs")}, func(db *sql.DB) toolbroker.AccessPolicy {
		return newAccessPolicy(registry, db, nil)
	})
	harness.approveServer(t, "docs")
	starter := newFixtureStarter(map[string][]string{"docs": {"ping"}})
	harness.start(t, starter)

	if err := harness.callToolAs(t.Context(), "mcp_docs_ping", "t1", principal.ClassTrusted, "team"); err != nil {
		t.Fatalf("trusted call through principal_tools: %v", err)
	}
	if got := harness.promptedTools(); !slices.Equal(got, []string{"mcp_docs_ping"}) {
		t.Errorf("approval prompts = %v, want one owner card for the mcp tool", got)
	}
	if intents := countIntents(t, harness.db); intents != 1 {
		t.Errorf("effect intents = %d, want 1", intents)
	}
	if calls := starter.session("docs").callCount(); calls != 1 {
		t.Errorf("tool calls reaching the server = %d, want 1", calls)
	}

	harness.mu.Lock()
	harness.approve = false
	harness.mu.Unlock()
	if err := harness.callToolAs(t.Context(), "mcp_docs_ping", "t2", principal.ClassTrusted, "team"); err == nil {
		t.Fatal("a rejected owner approval still ran the tool")
	}
	if calls := starter.session("docs").callCount(); calls != 1 {
		t.Errorf("tool calls after a rejected approval = %d, want 1", calls)
	}

	prompts := len(harness.promptedTools())
	denied := map[string]struct {
		class   principal.Class
		agentID string
	}{
		"persona without a principal entry": {principal.ClassTrusted, "plain"},
		"unknown persona":                   {principal.ClassTrusted, "ghost"},
		"public principal":                  {principal.ClassPublic, "team"},
	}
	for name, tc := range denied {
		if err := harness.callToolAs(t.Context(), "mcp_docs_ping", "d-"+name, tc.class, tc.agentID); err == nil {
			t.Errorf("%s ran an mcp tool", name)
		}
	}
	if calls := starter.session("docs").callCount(); calls != 1 {
		t.Errorf("denied calls reached the server: %d", calls)
	}
	if got := len(harness.promptedTools()); got != prompts {
		t.Errorf("denied calls raised %d approval prompts", got-prompts)
	}
}

func TestMCPRuntimeNeverStartsUnapprovedOrChangedServers(t *testing.T) {
	t.Parallel()
	harness := newMCPHarness(t, []mcp.ServerConfig{mcpTestServer("docs")})
	starter := newFixtureStarter(map[string][]string{"docs": {"ping"}})
	started := harness.start(t, starter)

	if starter.started("docs") != 0 {
		t.Fatalf("an unapproved server was started %d times", starter.started("docs"))
	}
	if slices.Contains(harness.toolNames(), "mcp_docs_ping") {
		t.Error("tools of an unapproved server are registered")
	}
	if got := findingCodes(mcpHealthCheck(t, started).Checker.Check(t.Context())); got["docs"] != "mcp_trust_required" {
		t.Fatalf("findings = %v, want mcp_trust_required for docs", got)
	}
	_ = started.Close(t.Context())

	harness.approveServer(t, "docs")
	harness.cfg.MCP.Servers[0].Args = []string{"--stdio", "--extra"}
	changed := harness.start(t, starter)
	if starter.started("docs") != 0 {
		t.Fatal("a server whose configuration changed after approval was started")
	}
	if got := findingCodes(mcpHealthCheck(t, changed).Checker.Check(t.Context())); got["docs"] != "mcp_trust_required" {
		t.Fatalf("findings after change = %v", got)
	}
	_ = changed.Close(t.Context())

	harness.approveServer(t, "docs")
	approved := harness.start(t, starter)
	if starter.started("docs") != 1 {
		t.Fatalf("an approved server was started %d times, want 1", starter.started("docs"))
	}
	if got := mcpHealthCheck(t, approved).Checker.Check(t.Context()); len(got) != 1 || got[0].Code != "ok" {
		t.Fatalf("findings after approval = %+v", got)
	}
}

func TestMCPRuntimeIsolatesFailingServers(t *testing.T) {
	t.Parallel()
	servers := []mcp.ServerConfig{mcpTestServer("crashy"), mcpTestServer("steady"), mcpTestServer("stranger")}
	harness := newMCPHarness(t, servers)
	harness.approveServer(t, "crashy")
	harness.approveServer(t, "steady")
	starter := newFixtureStarter(map[string][]string{"steady": {"ping"}, "stranger": {"ping"}})
	starter.failing["crashy"] = true
	started := harness.start(t, starter)

	got := findingCodes(mcpHealthCheck(t, started).Checker.Check(t.Context()))
	want := map[string]string{"crashy": "mcp_server_unavailable", "stranger": "mcp_trust_required"}
	if len(got) != len(want) || got["crashy"] != want["crashy"] || got["stranger"] != want["stranger"] {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	if !slices.Contains(harness.toolNames(), "mcp_steady_ping") {
		t.Fatal("a healthy server lost its tools because a sibling failed")
	}
	if err := harness.callTool(t.Context(), "mcp_steady_ping", "iso-1", principal.ClassOwner); err != nil {
		t.Fatalf("healthy server call: %v", err)
	}

	starter.session("steady").breakChild()
	if err := harness.callTool(t.Context(), "mcp_steady_ping", "iso-2", principal.ClassOwner); err == nil {
		t.Fatal("call to a crashed server succeeded")
	}
	got = findingCodes(mcpHealthCheck(t, started).Checker.Check(t.Context()))
	if got["steady"] != "mcp_server_unavailable" {
		t.Fatalf("findings after crash = %v, want mcp_server_unavailable for steady", got)
	}
	if !slices.Contains(harness.toolNames(), "read_file") {
		t.Error("built-in tools disappeared")
	}
}

func TestMCPRuntimeCloseLeavesNoSessionOrGoroutine(t *testing.T) {
	t.Parallel()
	servers := []mcp.ServerConfig{mcpTestServer("one"), mcpTestServer("two")}
	harness := newMCPHarness(t, servers)
	harness.approveServer(t, "one")
	harness.approveServer(t, "two")
	baseline := runtime.NumGoroutine()
	starter := newFixtureStarter(map[string][]string{"one": {"ping"}, "two": {"ping"}})
	started := harness.start(t, starter)
	if starter.openSessions() != 2 {
		t.Fatalf("open sessions = %d, want 2", starter.openSessions())
	}
	if err := started.Close(t.Context()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if starter.openSessions() != 0 {
		t.Errorf("open sessions after Close = %d", starter.openSessions())
	}
	for _, name := range harness.toolNames() {
		if strings.HasPrefix(name, "mcp_") {
			t.Errorf("tool %s outlived Close", name)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > baseline+2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > baseline+2 {
		t.Errorf("goroutines after Close = %d, baseline %d", got, baseline)
	}
	var nilRuntime *mcp.Module
	if err := nilRuntime.Close(t.Context()); err != nil {
		t.Errorf("nil runtime Close: %v", err)
	}
}

func TestMCPRuntimeRequiresInputs(t *testing.T) {
	t.Parallel()
	if _, err := mcp.New(t.Context(), nil); err == nil {
		t.Error("nil options accepted")
	}
	if _, err := mcp.New(t.Context(), &mcp.ModuleDeps{}); err == nil {
		t.Error("empty options accepted")
	}
}

func TestMCPServerDeclaringACapabilityOutsideTheRegistryRegistersNoTools(t *testing.T) {
	t.Parallel()
	server := mcpTestServer("docs")
	server.Capabilities = []string{"fs.read"}
	harness := newMCPHarness(t, []mcp.ServerConfig{server})
	harness.approveServer(t, "docs")
	starter := newFixtureStarter(map[string][]string{"docs": {"ping"}})
	started := harness.start(t, starter)

	if starter.started("docs") != 0 {
		t.Fatalf("sessions started = %d, want the server refused before any session", starter.started("docs"))
	}
	if slices.Contains(harness.toolNames(), "mcp_docs_ping") {
		t.Fatalf("broker tools = %v, want no tool from a server with an unregistered capability", harness.toolNames())
	}
	statuses := started.Manager().Statuses()
	if len(statuses) != 1 || statuses[0].Code != mcp.ErrCapabilityUnavailable {
		t.Fatalf("statuses = %+v, want the server marked capability_unavailable", statuses)
	}
}

func TestMCPCapabilityCheckerRejectsCapabilitiesOutsideTheRegistry(t *testing.T) {
	t.Parallel()
	check := capabilitytest.Report(t, "workspace-read").Require
	if err := check([]string{"workspace-read"}); err != nil {
		t.Errorf("available capability rejected: %v", err)
	}
	if err := check([]string{"fs.read"}); err == nil {
		t.Error("capability outside the registry accepted")
	}
}

func mcpPersonaConfig(t *testing.T, tools string) *appconfig.Config {
	t.Helper()
	path := writeAgentsConfig(t, "storage:\n  path: "+t.TempDir()+"\n"+mcpServersYAML("--x")+`agents:
  definitions:
    - id: main
      tools: `+tools+`
`)
	result, err := appconfig.Load(path)
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	return result.Config
}

func TestPersonasSeeMCPToolsOnlyWhenTheyListThem(t *testing.T) {
	registry, err := buildAgentRegistry(mcpPersonaConfig(t, "[read_file, mcp_docs, mcp_remote_search]"))
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	main, _ := registry.Lookup("main")
	if !slices.Equal(main.Tools, []string{"read_file", "mcp_docs", "mcp_remote_search"}) {
		t.Fatalf("main tools = %v", main.Tools)
	}
	engineer, _ := registry.Lookup("engineer")
	for _, tool := range engineer.Tools {
		if strings.HasPrefix(tool, "mcp_") {
			t.Errorf("persona without mcp entries lists %s", tool)
		}
	}

	out, err := execute(t, "agents", "show", "main", "--config", writeShowConfig(t, "[read_file, mcp_docs]"))
	if err != nil || !strings.Contains(out, "- read_file\n  - mcp_docs\n") {
		t.Fatalf("agents show = %q, %v", out, err)
	}
}

func writeShowConfig(t *testing.T, tools string) string {
	t.Helper()
	return writeAgentsConfig(t, "storage:\n  path: "+t.TempDir()+"\n"+mcpServersYAML("--x")+`agents:
  definitions:
    - id: main
      tools: `+tools+`
`)
}

func TestUnknownMCPServerInPersonaFailsBootWithPersonaInvalid(t *testing.T) {
	t.Parallel()
	for _, tools := range []string{"[mcp_ghost]", "[read_file, mcp_ghost_search]"} {
		_, err := buildAgentRegistry(mcpPersonaConfig(t, tools))
		if !fault.HasCode(err, auraagent.ErrorCodePersonaInvalid) {
			t.Errorf("tools %s: error = %v, want persona_invalid", tools, err)
		}
	}
}

func mcpTierConfig(t *testing.T, section string) *appconfig.Config {
	t.Helper()
	path := writeAgentsConfig(t, "storage:\n  path: "+t.TempDir()+"\n"+mcpServersYAML("--x")+`agents:
  definitions:
    - id: lobby
      description: Front desk
      instructions: Help visitors.
      audience: trusted
      tools: [read_file, mcp_docs]
      `+section+`
`)
	result, err := appconfig.Load(path)
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	return result.Config
}

func TestMCPEntriesInPublicToolsFailBoot(t *testing.T) {
	t.Parallel()
	for _, section := range []string{"public_tools: [mcp_docs]", "public_tools: [mcp_docs_search]"} {
		_, err := buildAgentRegistry(mcpTierConfig(t, section))
		if err == nil {
			t.Errorf("%s accepted", section)
		} else if !fault.HasCode(err, auraagent.ErrorCodePersonaInvalid) {
			t.Errorf("%s: error = %v, want persona_invalid", section, err)
		}
	}
}

func TestMCPEntriesInPrincipalToolsNeedToolsCoverageAtBoot(t *testing.T) {
	t.Parallel()
	for _, section := range []string{"principal_tools: [mcp_docs]", "principal_tools: [read_file, mcp_docs_search]"} {
		registry, err := buildAgentRegistry(mcpTierConfig(t, section))
		if err != nil {
			t.Errorf("%s rejected: %v", section, err)
			continue
		}
		if _, ok := registry.Lookup("lobby"); !ok {
			t.Errorf("%s: persona missing", section)
		}
	}
	for _, section := range []string{"principal_tools: [mcp_docs_search, mcp_files]", "principal_tools: [mcp_ghost]"} {
		_, err := buildAgentRegistry(mcpTierConfig(t, section))
		if !fault.HasCode(err, auraagent.ErrorCodePersonaInvalid) {
			t.Errorf("%s: error = %v, want persona_invalid", section, err)
		}
	}
}

func TestMCPWarnsAboutListedToolsAServerDoesNotExpose(t *testing.T) {
	t.Parallel()
	harness := newMCPHarness(t, []mcp.ServerConfig{mcpTestServer("docs")})
	harness.approveServer(t, "docs")
	var records []string
	logger := slog.New(&recordingHandler{records: &records})
	started, err := mcp.New(t.Context(), &mcp.ModuleDeps{
		Config:         harness.cfg.MCP,
		Broker:         harness.executor.Broker(),
		DB:             harness.db,
		SessionStarter: newFixtureStarter(map[string][]string{"docs": {"ping"}}),
		Capabilities:   harness.report,
		Personas: []auraagent.Definition{
			{ID: "ops", Tools: []string{"read_file", "mcp_docs", "mcp_docs_ping", "mcp_docs_missing"}},
		},
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	t.Cleanup(func() { _ = started.Close(context.WithoutCancel(t.Context())) })
	if len(records) != 1 || !strings.Contains(records[0], "persona=ops") || !strings.Contains(records[0], "tool=mcp_docs_missing") {
		t.Fatalf("warnings = %v, want one for mcp_docs_missing", records)
	}
}

type recordingHandler struct {
	records *[]string
	attrs   []slog.Attr
}

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingHandler) Handle(_ context.Context, record slog.Record) error {
	if record.Level != slog.LevelWarn {
		return nil
	}
	parts := []string{record.Message}
	record.Attrs(func(attr slog.Attr) bool {
		parts = append(parts, attr.Key+"="+attr.Value.String())
		return true
	})
	*h.records = append(*h.records, strings.Join(parts, " "))
	return nil
}

func (h *recordingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &recordingHandler{records: h.records, attrs: append(slices.Clone(h.attrs), attrs...)}
}

func (h *recordingHandler) WithGroup(string) slog.Handler { return h }

func TestConfigsWithoutMCPServersAreUnchanged(t *testing.T) {
	t.Parallel()
	for name, section := range map[string]string{"no section": "", "empty servers": "mcp:\n  servers: []\n"} {
		t.Run(name, func(t *testing.T) {
			path := writeAgentsConfig(t, "storage:\n  path: "+t.TempDir()+"\n"+section)
			result, err := appconfig.Load(path)
			if err != nil {
				t.Fatalf("appconfig.Load: %v", err)
			}
			cfg := result.Config

			registry, err := buildAgentRegistry(cfg)
			if err != nil {
				t.Fatalf("buildAgentRegistry: %v", err)
			}
			baseline, err := auraagent.Build(nil, definitionNames(), appconfig.BuiltinToolDefinitions(), []string{"primary"}, "en")
			if err != nil {
				t.Fatalf("auraagent.Build: %v", err)
			}
			got, want := registry.Definitions(), baseline.Definitions()
			if len(got) != len(want) {
				t.Fatalf("personas = %d, want %d", len(got), len(want))
			}
			for i := range got {
				if got[i].Fingerprint() != want[i].Fingerprint() || got[i].EvalDigest() != want[i].EvalDigest() || !slices.Equal(got[i].Tools, want[i].Tools) {
					t.Errorf("persona %s differs from the baseline", got[i].ID)
				}
			}

			harness := newMCPHarness(t, nil)
			harness.cfg.MCP = cfg.MCP
			if len(configuredMCPServers(&harness.cfg)) > 0 {
				t.Fatal("a config without enabled servers reports mcp servers")
			}
			wantTools := []string{"delete_file", "edit_file", "email_send", "exec", "find_files", "grep_search", "inspect_image", "list_dir", "move_file", "multi_edit", "read_file", "web_fetch", "web_search", "write_file"}
			if got := harness.toolNames(); !slices.Equal(got, wantTools) {
				t.Fatalf("broker tools = %v, want %v", got, wantTools)
			}

			healthRegistry, err := buildHealthRegistry(cfg, nil, func() (bool, string) { return true, "ok" }, func() (health.ProcessStatus, bool) { return health.ProcessStatus{}, false })
			if err != nil {
				t.Fatalf("buildHealthRegistry: %v", err)
			}
			for _, finding := range healthRegistry.Evaluate(t.Context()) {
				if strings.HasPrefix(finding.Component, "mcp") {
					t.Errorf("health reports %+v without any mcp server", finding)
				}
			}
		})
	}
}
