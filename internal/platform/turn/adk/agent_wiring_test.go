package runtimeadk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"database/sql"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/turn/store"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
)

type stubResolver struct {
	definition auraagent.Definition
	err        error
	resolved   *string
}

func (s *stubResolver) Resolve(required []string, preferID *string) (auraagent.Definition, error) {
	s.resolved = preferID
	if s.err != nil {
		return auraagent.Definition{}, s.err
	}
	return s.definition, nil
}

type namedToolStub struct{ name string }

func (t namedToolStub) Name() string        { return t.name }
func (t namedToolStub) Description() string { return "" }
func (t namedToolStub) IsLongRunning() bool { return false }

func newAgentTestExecutor(t *testing.T, modelName string, models auramodel.Set, opts ...ExecutorOption) (*ADKExecutor, *stubResolver, *sql.DB) {
	t.Helper()
	db, sessions, _ := newSessionTestDB(t)
	t.Cleanup(func() { _ = db.Close() })
	resolver := &stubResolver{definition: auraagent.Definition{ID: auraagent.DefaultID}}
	opts = append([]ExecutorOption{WithAgentResolver(resolver, nil)}, opts...)
	executor, err := NewADKExecutor("aura", modelName, models, sessions, &fakeBroker{}, nil, nil, opts...)
	if err != nil {
		t.Fatalf("NewADKExecutor: %v", err)
	}
	return executor, resolver, db
}

func TestADKExecutorRunsTurnThroughResolvedDefinition(t *testing.T) {
	model := &fakeADKModel{answer: "final answer", tokens: 5}
	modelName, models := fakeModelSet(model)
	executor, _, db := newAgentTestExecutor(t, modelName, models)
	mustCreateSession(t, db, "session-1")

	req := &turn.TurnRequest{
		TurnID:      "turn-1",
		SessionID:   "session-1",
		PrincipalID: "user-1",
		Origin:      turn.OriginTerminal,
		Parts:       []runtimeingress.InputPart{{Text: "hello"}},
	}
	var final string
	for ev, err := range executor.Execute(context.Background(), req) {
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if ev.Kind == turnstore.EventKindADK {
			final = string(ev.Payload)
		}
	}
	if !strings.Contains(final, "final answer") {
		t.Fatalf("payload = %s, want the model answer", final)
	}
}

func TestADKExecutorResolutionFailsClosedBeforeWork(t *testing.T) {
	model := &fakeADKModel{answer: "unused", tokens: 1}
	modelName, models := fakeModelSet(model)
	db, sessions, _ := newSessionTestDB(t)
	t.Cleanup(func() { _ = db.Close() })
	resolver := &stubResolver{err: fault.New(auraagent.ErrorCodeResolutionFailed, "no agent covers required capabilities")}
	executor, err := NewADKExecutor("aura", modelName, models, sessions, &fakeBroker{}, nil, nil, WithAgentResolver(resolver, nil))
	if err != nil {
		t.Fatalf("NewADKExecutor: %v", err)
	}
	req := &turn.TurnRequest{
		TurnID:      "turn-fail",
		SessionID:   "session-missing",
		PrincipalID: "user-1",
		Origin:      turn.OriginTerminal,
		Parts:       []runtimeingress.InputPart{{Text: "hello"}},
	}
	produced := false
	for _, err := range executor.Execute(context.Background(), req) {
		if err != nil {
			code, ok := fault.CodeOf[auraagent.ErrorCode](err)
			if !ok || code != auraagent.ErrorCodeResolutionFailed {
				t.Fatalf("error = %v, want agent_resolution_failed", err)
			}
			break
		}
		produced = true
	}
	if produced {
		t.Fatal("executor produced events despite resolution failure")
	}
}

func TestResolveDefinitionPassesRequestedID(t *testing.T) {
	executor := &ADKExecutor{}
	resolver := &stubResolver{definition: auraagent.Definition{ID: "reviewer"}}
	executor.agents = resolver
	definition, err := executor.resolveDefinition(&turn.TurnRequest{AgentID: "reviewer"})
	if err != nil {
		t.Fatalf("resolveDefinition: %v", err)
	}
	if definition.ID != "reviewer" {
		t.Fatalf("definition = %q, want reviewer", definition.ID)
	}
	if resolver.resolved == nil || *resolver.resolved != "reviewer" {
		t.Fatalf("preferID = %v, want reviewer", resolver.resolved)
	}
	if _, err := executor.resolveDefinition(&turn.TurnRequest{}); err != nil {
		t.Fatalf("default resolution: %v", err)
	}
	if resolver.resolved != nil {
		t.Fatalf("default resolution passed a preference %q", *resolver.resolved)
	}
}

func TestToolsForNarrowsToDeclaredTools(t *testing.T) {
	executor := &ADKExecutor{}
	executor.catalog.Store(&toolCatalogSnapshot{tools: []tool.Tool{namedToolStub{name: "read_file"}, namedToolStub{name: "web_fetch"}}})
	narrowed := executor.toolsFor(&auraagent.Definition{Tools: []string{"web_fetch"}}, principal.ClassOwner, "", &turnContext{})
	if len(narrowed) != 1 || narrowed[0].Name() != "web_fetch" {
		t.Fatalf("tools = %v, want only web_fetch", narrowed)
	}
	full := executor.toolsFor(&auraagent.Definition{}, principal.ClassOwner, "", &turnContext{})
	if len(full) != 2 {
		t.Fatalf("tools = %d, want the full set when no tools are declared", len(full))
	}
}

func TestResolveModelUsesDefinitionRoute(t *testing.T) {
	model := &fakeADKModel{answer: "route answer", tokens: 1}
	routeModelName, models := fakeModelSet(model)
	executor := &ADKExecutor{modelName: "never-registered-default", models: models, modelForRoute: func(route string) (string, error) {
		if route != "primary" {
			return "", errors.New("unknown route " + route)
		}
		return routeModelName, nil
	}}
	resolved, err := executor.resolveModel(context.Background(), &auraagent.Definition{ModelRoute: "primary"})
	if err != nil {
		t.Fatalf("resolveModel: %v", err)
	}
	if resolved.Name() != model.Name() {
		t.Fatalf("resolved model %q, want the route model", resolved.Name())
	}
	if _, err := executor.resolveModel(context.Background(), &auraagent.Definition{ModelRoute: "auxiliary"}); err == nil {
		t.Fatal("unknown route did not fail")
	}
}

func TestBuildAgentCarriesDefinitionSurface(t *testing.T) {
	definition := auraagent.Definition{
		ID:           "engineer",
		Description:  "Engineering agent",
		Instructions: "Inspect before editing",
	}
	built, err := buildAgent("aura", &definition, &fakeADKModel{answer: "x"}, nil, func(agent.Context, tool.Tool, map[string]any) (map[string]any, error) {
		return map[string]any{}, nil
	}, false, "", &turnContext{})
	if err != nil {
		t.Fatalf("buildAgent: %v", err)
	}
	if built == nil {
		t.Fatal("buildAgent returned nil")
	}
}

func TestRegistryBuiltinsResolvePerCapability(t *testing.T) {
	registry, err := auraagent.Build(nil, []string{"read_file", "write_file", "list_dir", "exec", "web_fetch", "web_search"}, nil, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	definitions := registry.Definitions()
	if len(definitions) != 4 {
		t.Fatalf("definitions = %d, want the four builtins", len(definitions))
	}
	definition, err := registry.Resolve([]string{auraagent.CapabilityRepositoryWrite}, nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if definition.ID != "engineer" {
		t.Fatalf("resolved %q, want engineer", definition.ID)
	}
	if !slices.Contains(definitions[0].Tools, "read_file") {
		t.Fatal("main does not declare the builtin tool set")
	}
}

func TestToolsForOffersOptInToolsOnlyWhenListedForNonOwners(t *testing.T) {
	executor := &ADKExecutor{}
	executor.catalog.Store(&toolCatalogSnapshot{
		tools: []tool.Tool{namedToolStub{name: "read_file"}, namedToolStub{name: "handoff_to_owner"}},
		optIn: map[string]bool{"handoff_to_owner": true},
	})
	names := func(tools []tool.Tool) []string {
		out := make([]string, 0, len(tools))
		for _, t := range tools {
			out = append(out, t.Name())
		}
		return out
	}
	listed := &auraagent.Definition{
		Audience: "public", Tools: []string{"read_file", "handoff_to_owner"},
		PrincipalTools: []string{"read_file", "handoff_to_owner"}, PublicTools: []string{"handoff_to_owner"},
	}
	cases := map[string]struct {
		definition *auraagent.Definition
		class      principal.Class
		want       []string
	}{
		"implicit full set skips opt-in tools": {&auraagent.Definition{}, principal.ClassOwner, []string{"read_file"}},
		"owner never gets handoff":             {listed, principal.ClassOwner, []string{"read_file"}},
		"unclassified turns never get handoff": {listed, "", []string{"read_file"}},
		"trusted gets the listed handoff":      {listed, principal.ClassTrusted, []string{"read_file", "handoff_to_owner"}},
		"public gets the listed handoff":       {listed, principal.ClassPublic, []string{"handoff_to_owner"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := names(executor.toolsFor(tc.definition, tc.class, "", &turnContext{})); !slices.Equal(got, tc.want) {
				t.Fatalf("tools = %v, want %v", got, tc.want)
			}
		})
	}
}

var workflowToolNames = []string{"workflow_list", "workflow_start", "workflow_status", "workflow_cancel", "workflow_propose", "workflow_save_routine"}

func toolNames(tools []tool.Tool) []string {
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		out = append(out, t.Name())
	}
	return out
}

func ownerListableToolSet() (tools []tool.Tool, optIn, ownerOptIn map[string]bool) {
	tools = []tool.Tool{namedToolStub{name: "read_file"}}
	optIn = map[string]bool{}
	ownerOptIn = map[string]bool{}
	for _, name := range workflowToolNames {
		tools = append(tools, namedToolStub{name: name})
		optIn[name] = true
		ownerOptIn[name] = true
	}
	for _, name := range []string{"workflow_future", "handoff_to_owner", "email_send"} {
		tools = append(tools, namedToolStub{name: name})
		optIn[name] = true
	}
	return tools, optIn, ownerOptIn
}

func TestToolsForOffersOwnerOptInToolsOnlyToListedOwnerServerTurns(t *testing.T) {
	tools, optIn, ownerOptIn := ownerListableToolSet()
	executor := &ADKExecutor{}
	executor.catalog.Store(&toolCatalogSnapshot{
		tools:        tools,
		optIn:        optIn,
		ownerOptIn:   ownerOptIn,
		channelTools: map[string]string{"email_send": "email"},
	})
	withRead := func(names ...string) []string { return append([]string{"read_file"}, names...) }
	allSix := &auraagent.Definition{Tools: withRead(workflowToolNames...), PrincipalTools: withRead(), PublicTools: nil}
	mixed := &auraagent.Definition{Tools: withRead(append(slices.Clone(workflowToolNames), "workflow_future", "handoff_to_owner", "email_send")...)}
	cases := map[string]struct {
		definition *auraagent.Definition
		class      principal.Class
		origin     turn.Origin
		want       []string
	}{
		"owner on a discord turn gets the six listed workflow tools":    {allSix, principal.ClassOwner, "discord:main", withRead(workflowToolNames...)},
		"owner on a telegram turn gets the six listed workflow tools":   {allSix, principal.ClassOwner, "telegram:pocket", withRead(workflowToolNames...)},
		"owner gets only the workflow tools the persona lists":          {&auraagent.Definition{Tools: withRead("workflow_list", "workflow_status")}, principal.ClassOwner, "discord:main", withRead("workflow_list", "workflow_status")},
		"owner with a mixed list never gets handoff, github or email":   {mixed, principal.ClassOwner, "discord:main", withRead(workflowToolNames...)},
		"owner with a mixed list gets email_send only on an email turn": {mixed, principal.ClassOwner, "email:work", withRead(append(slices.Clone(workflowToolNames), "email_send")...)},
		"owner with an implicit tool list gets no opt-in workflow tool": {&auraagent.Definition{}, principal.ClassOwner, "discord:main", withRead()},
		"owner never gets an opt-in tool that is not owner opt-in":      {&auraagent.Definition{Tools: withRead("workflow_future")}, principal.ClassOwner, "discord:main", withRead()},
		"unclassified turn never gets the listed workflow tools":        {allSix, "", "discord:main", withRead()},
		"trusted turn whose ceiling omits the workflow tools gets none": {allSix, principal.ClassTrusted, "discord:main", withRead()},
		"public turn whose ceiling omits the workflow tools gets none":  {allSix, principal.ClassPublic, "discord:main", nil},
		"owner child turn never gets the listed workflow tools":         {allSix, principal.ClassOwner, turn.OriginChild, withRead()},
		"owner on a terminal turn gets the six listed workflow tools":   {allSix, principal.ClassOwner, turn.OriginTerminal, withRead(workflowToolNames...)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := toolNames(executor.toolsFor(tc.definition, tc.class, tc.origin, &turnContext{}))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("tools = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWithBuiltinToolExecutorOffersOwnerOptInDefinitionsToListedOwners(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	builtin := &fakeBuiltinExecutor{definitions: []BuiltinToolDefinition{
		{Name: "read_file", Version: "v1", Description: "read", Schema: schema},
		{Name: "workflow_list", Version: "v1", Description: "list", Schema: schema, OptIn: true, OwnerOptIn: true},
		{Name: "workflow_future", Version: "v1", Description: "future", Schema: schema, OptIn: true},
		{Name: "handoff_to_owner", Version: "v1", Description: "handoff", Schema: schema, OptIn: true},
	}}
	modelName, models := fakeModelSet(&fakeADKModel{})
	executor, _, _ := newAgentTestExecutor(t, modelName, models, WithBuiltinToolExecutor(builtin))
	listed := &auraagent.Definition{Tools: []string{"read_file", "workflow_list", "workflow_future", "handoff_to_owner"}}
	cases := map[string]struct {
		class  principal.Class
		origin turn.Origin
		want   []string
	}{
		"owner on a discord turn gets the owner opt-in tool only": {principal.ClassOwner, "discord:main", []string{"read_file", "workflow_list"}},
		"owner child turn gets none of the opt-in tools":          {principal.ClassOwner, turn.OriginChild, []string{"read_file"}},
		"unclassified turn gets none of the opt-in tools":         {"", "discord:main", []string{"read_file"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := toolNames(executor.toolsFor(listed, tc.class, tc.origin, &turnContext{}))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("tools = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestToolsForOffersChannelBoundToolsOnlyOnTheirChannel(t *testing.T) {
	executor := &ADKExecutor{}
	executor.catalog.Store(&toolCatalogSnapshot{
		tools:        []tool.Tool{namedToolStub{name: "read_file"}, namedToolStub{name: "email_send"}},
		optIn:        map[string]bool{"email_send": true},
		channelTools: map[string]string{"email_send": "email"},
	})
	names := func(tools []tool.Tool) []string {
		out := make([]string, 0, len(tools))
		for _, t := range tools {
			out = append(out, t.Name())
		}
		return out
	}
	listed := &auraagent.Definition{
		Tools: []string{"read_file", "email_send"}, PrincipalTools: []string{"read_file", "email_send"},
	}
	cases := map[string]struct {
		definition *auraagent.Definition
		class      principal.Class
		origin     turn.Origin
		want       []string
	}{
		"owner on an email turn gets the listed tool":           {listed, principal.ClassOwner, "email:work", []string{"read_file", "email_send"}},
		"trusted on an email turn gets the listed tool":         {listed, principal.ClassTrusted, "email:work", []string{"read_file", "email_send"}},
		"owner on a discord turn never gets it":                 {listed, principal.ClassOwner, "discord:main", []string{"read_file"}},
		"trusted on a telegram turn never gets it":              {listed, principal.ClassTrusted, "telegram:pocket", []string{"read_file"}},
		"turns without an origin never get it":                  {listed, principal.ClassOwner, "", []string{"read_file"}},
		"an origin that only starts with the channel is no hit": {listed, principal.ClassOwner, "emailer:work", []string{"read_file"}},
		"an unlisted tool stays hidden on the email channel":    {&auraagent.Definition{Tools: []string{"read_file"}}, principal.ClassOwner, "email:work", []string{"read_file"}},
		"implicit full set skips the opt-in tool":               {&auraagent.Definition{}, principal.ClassOwner, "email:work", []string{"read_file"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := names(executor.toolsFor(tc.definition, tc.class, tc.origin, &turnContext{})); !slices.Equal(got, tc.want) {
				t.Fatalf("tools = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestToolsForExposesExternalToolsOnlyToListedOwnerPersonas(t *testing.T) {
	executor := &ADKExecutor{}
	executor.catalog.Store(&toolCatalogSnapshot{
		tools: []tool.Tool{namedToolStub{name: "read_file"}, namedToolStub{name: "mcp_docs_search"}, namedToolStub{name: "mcp_docs_write"}, namedToolStub{name: "mcp_files_ls"}},
		externalServers: map[string]string{
			"mcp_docs_search": "docs", "mcp_docs_write": "docs", "mcp_files_ls": "files",
		},
	})
	names := func(tools []tool.Tool) []string {
		out := make([]string, 0, len(tools))
		for _, t := range tools {
			out = append(out, t.Name())
		}
		return out
	}
	cases := map[string]struct {
		definition *auraagent.Definition
		class      principal.Class
		want       []string
	}{
		"persona without a tools list sees no mcp tool":  {&auraagent.Definition{}, principal.ClassOwner, []string{"read_file"}},
		"persona without mcp entries sees no mcp tool":   {&auraagent.Definition{Tools: []string{"read_file"}}, principal.ClassOwner, []string{"read_file"}},
		"server entry exposes every tool of that server": {&auraagent.Definition{Tools: []string{"mcp_docs"}}, principal.ClassOwner, []string{"mcp_docs_search", "mcp_docs_write"}},
		"tool entry exposes exactly that tool":           {&auraagent.Definition{Tools: []string{"mcp_docs_search", "mcp_files_ls"}}, principal.ClassOwner, []string{"mcp_docs_search", "mcp_files_ls"}},
		"unclassified turns follow the owner rule":       {&auraagent.Definition{Tools: []string{"mcp_docs"}}, "", []string{"mcp_docs_search", "mcp_docs_write"}},
		"trusted principal sees only the mcp tools in principal_tools": {
			&auraagent.Definition{Tools: []string{"read_file", "mcp_docs"}, PrincipalTools: []string{"read_file", "mcp_docs_search"}},
			principal.ClassTrusted, []string{"read_file", "mcp_docs_search"},
		},
		"trusted principal with a server entry sees every tool of that server": {
			&auraagent.Definition{Tools: []string{"read_file", "mcp_docs"}, PrincipalTools: []string{"mcp_docs"}},
			principal.ClassTrusted, []string{"mcp_docs_search", "mcp_docs_write"},
		},
		"trusted principal without mcp entries in principal_tools sees none": {
			&auraagent.Definition{Tools: []string{"read_file", "mcp_docs"}, PrincipalTools: []string{"read_file"}},
			principal.ClassTrusted, []string{"read_file"},
		},
		"public principals never see mcp tools": {
			&auraagent.Definition{Tools: []string{"read_file", "mcp_docs"}, PublicTools: []string{"read_file", "mcp_docs_search"}, PrincipalTools: []string{"mcp_docs"}},
			principal.ClassPublic, []string{"read_file"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := names(executor.toolsFor(tc.definition, tc.class, "", &turnContext{})); !slices.Equal(got, tc.want) {
				t.Fatalf("tools = %v, want %v", got, tc.want)
			}
		})
	}
}
