package runtimeadk

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"testing"
	"time"

	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func TestRepoToolsVisibilityInADKExecutor(t *testing.T) {
	executor := &ADKExecutor{
		tools: []tool.Tool{
			namedToolStub{name: "read_file"},
			namedToolStub{name: auratools.RepoReadFileToolName},
			namedToolStub{name: auratools.RepoListDirToolName},
			namedToolStub{name: auratools.RepoGrepToolName},
			namedToolStub{name: auratools.RepoFindToolName},
		},
	}
	names := func(list []tool.Tool) []string {
		out := make([]string, 0, len(list))
		for _, item := range list {
			out = append(out, item.Name())
		}
		return out
	}

	ownerWithRepos := &auraagent.Definition{
		Audience: auraagent.AudienceOwner,
		Tools:    []string{"read_file"},
		Repos:    []string{"aura"},
	}
	ownerWithoutRepos := &auraagent.Definition{
		Audience: auraagent.AudienceOwner,
		Tools:    []string{"read_file"},
	}
	trustedWithRepos := &auraagent.Definition{
		Audience:       auraagent.AudienceTrusted,
		PrincipalTools: []string{"read_file"},
		Repos:          []string{"aura"},
	}

	cases := map[string]struct {
		def     *auraagent.Definition
		class   principal.Class
		webOnly string
		want    []string
	}{
		"owner with repos auto-offers repo tools": {
			def:   ownerWithRepos,
			class: principal.ClassOwner,
			want:  []string{"read_file", "repo_read_file", "repo_list_dir", "repo_grep_search", "repo_find_files"},
		},
		"owner without repos hides repo tools": {
			def:   ownerWithoutRepos,
			class: principal.ClassOwner,
			want:  []string{"read_file"},
		},
		"trusted principal never sees repo tools": {
			def:   ownerWithRepos,
			class: principal.ClassTrusted,
			want:  nil,
		},
		"trusted audience never sees repo tools": {
			def:   trustedWithRepos,
			class: principal.ClassOwner,
			want:  []string{"read_file"},
		},
		"web_only turn never sees repo tools": {
			def:     ownerWithRepos,
			class:   principal.ClassOwner,
			webOnly: "public web only",
			want:    nil,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			extra := &turnContext{webOnly: tc.webOnly}
			if tc.webOnly != "" {
				extra.restriction = &turn.ToolRestriction{Allowed: []string{"web_search", "web_fetch"}}
			}
			got := names(executor.toolsFor(tc.def, tc.class, "", extra))
			if len(got) != len(tc.want) || (len(got) > 0 && !slices.Equal(got, tc.want)) {
				t.Fatalf("toolsFor = %v, want %v", got, tc.want)
			}
		})
	}

	repoToolDef := &auratools.Definition{Name: auratools.RepoReadFileToolName, Version: auratools.Version, UntrustedOutput: true}
	if ownerWithRepos.StepToolAllowed(principal.ClassOwner, repoToolDef) {
		t.Fatal("StepToolAllowed(owner, explicit tools without repo_read_file) = true, want false")
	}
	ownerImplicit := &auraagent.Definition{Audience: auraagent.AudienceOwner, Repos: []string{"aura"}}
	if !ownerImplicit.StepToolAllowed(principal.ClassOwner, repoToolDef) {
		t.Fatal("StepToolAllowed(owner, implicit tools, with repos) = false, want true")
	}
	if ownerWithoutRepos.StepToolAllowed(principal.ClassOwner, repoToolDef) {
		t.Fatal("StepToolAllowed(owner without repos) = true, want false")
	}
	if ownerImplicit.StepToolAllowed(principal.ClassTrusted, repoToolDef) {
		t.Fatal("StepToolAllowed(trusted) = true, want false")
	}
}

func TestRepoToolCallThroughADKExecutorRecordsTurnAndSessionTaint(t *testing.T) {
	db, sessions, events := newSessionTestDB(t)
	mustCreateSession(t, db, "session-repo-taint")

	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	repoDef := auratools.Definition{
		Name:            auratools.RepoReadFileToolName,
		Version:         auratools.Version,
		UntrustedOutput: true,
		Schema:          json.RawMessage(`{"type":"object","properties":{"repo":{"type":"string"},"path":{"type":"string"}},"required":["repo","path"],"additionalProperties":false}`),
		Validator:       func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	rule := toolbroker.DefaultRule(&repoDef)
	if err := broker.RegisterTool(&repoDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{
			Output:    json.RawMessage(`{"repo":"aura","path":"README.md","content":"hello"}`),
			Untrusted: true,
		}, nil
	}, &rule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	builtins, err := NewBrokerExecutor(broker, capabilitytest.Host(t))
	if err != nil {
		t.Fatalf("NewBrokerExecutor: %v", err)
	}
	registry, err := auraagent.Build([]auraagent.Persona{{
		ID:       "main",
		Audience: auraagent.AudienceOwner,
		Tools:    []string{"read_file"},
		Repos:    []string{"aura"},
	}}, []string{"read_file", auratools.RepoReadFileToolName}, []auratools.Definition{repoDef}, nil, "")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	model := &scriptedStepsModel{steps: [][]*genai.Part{
		{{FunctionCall: &genai.FunctionCall{ID: "call-repo-1", Name: auratools.RepoReadFileToolName, Args: map[string]any{"repo": "aura", "path": "README.md"}}}},
		{{Text: "reviewed"}},
	}}
	executor, err := NewADKExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, builtins, nil, slog.New(slog.DiscardHandler), WithBuiltinToolExecutor(builtins), WithAgentResolver(registry, nil))
	if err != nil {
		t.Fatalf("NewADKExecutor: %v", err)
	}

	acceptedPayload, err := turn.AcceptedPayload(string(turn.OriginTerminal), principal.OwnerID, "main", nil)
	if err != nil {
		t.Fatalf("AcceptedPayload: %v", err)
	}
	if _, err := events.AppendSequenced(t.Context(), "session-repo-taint", &turn.Event{
		ID:            "turn-repo-accepted",
		SessionID:     "session-repo-taint",
		TurnID:        "turn-repo-1",
		Author:        principal.OwnerID,
		Kind:          turn.EventKindTurnAccepted,
		SchemaVersion: 1,
		Payload:       acceptedPayload,
		CreatedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("AppendSequenced: %v", err)
	}

	var observed []turn.Event
	for ev, err := range executor.Execute(t.Context(), &turn.TurnRequest{
		TurnID:         "turn-repo-1",
		SessionID:      "session-repo-taint",
		AgentID:        "main",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "inspect README.md"}},
	}) {
		if err != nil {
			t.Fatalf("executor.Execute: %v", err)
		}
		observed = append(observed, ev)
	}

	foundTaint := false
	for i := range observed {
		if observed[i].Kind != turn.EventKindSessionTainted {
			continue
		}
		mark, ok := turn.DecodeTaintMark(observed[i].Payload)
		if !ok {
			t.Fatalf("failed to decode taint mark payload: %s", observed[i].Payload)
		}
		if mark.Source == turn.TaintSourceToolResult && mark.Detail == auratools.RepoReadFileToolName {
			foundTaint = true
		}
	}
	if !foundTaint {
		t.Fatalf("expected EventKindSessionTainted with source=%q detail=%q, got events=%+v", turn.TaintSourceToolResult, auratools.RepoReadFileToolName, observed)
	}
}
