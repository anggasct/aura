package runtimeadk

import (
	"slices"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"google.golang.org/adk/v2/tool"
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
