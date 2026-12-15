package app

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	approvalkit "github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/workflow"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	ghconnector "github.com/anggasct/aura/plugins/github/connector"
)

func TestGitHubManifestAgreesWithTheConnector(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(githubManifestSource)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	manifest, err := plugin.ParseManifest(data)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if manifest.ID != "github" || manifest.Backend.Kind != plugin.BackendConnector {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.Auth.Kind != plugin.AuthStaticSecret || !slices.Equal(manifest.Auth.Hosts, []string{"api.github.com"}) {
		t.Fatalf("auth = %+v", manifest.Auth)
	}
	if !slices.Equal(manifest.Egress, []string{"api.github.com"}) {
		t.Fatalf("egress = %v", manifest.Egress)
	}
	if manifest.ServerConfig("/tmp").MaxMessageSize < 1<<20 {
		t.Fatalf("max_message_size = %d, want >= 1MiB", manifest.ServerConfig("/tmp").MaxMessageSize)
	}

	connectorTools := ghconnector.New().Tools()
	if len(manifest.Tools) != len(connectorTools) || len(manifest.Tools) != 11 {
		t.Fatalf("manifest tools=%d connector tools=%d, want 11", len(manifest.Tools), len(connectorTools))
	}
	byName := make(map[string]plugin.Tool, len(manifest.Tools))
	for i := range manifest.Tools {
		byName[manifest.Tools[i].Name] = manifest.Tools[i]
	}
	readCount, effectCount := 0, 0
	for _, ct := range connectorTools {
		mt, ok := byName[ct.Name]
		if !ok {
			t.Fatalf("connector tool %q missing from manifest", ct.Name)
		}
		switch mt.Tier {
		case plugin.TierRead:
			readCount++
		case plugin.TierEffect:
			effectCount++
			if !mt.ExactDisplay || !mt.NoStandingGrant || len(mt.Display) == 0 {
				t.Errorf("effect tool %q missing exact_display/no_standing_grant/display: %+v", mt.Name, mt)
			}
		default:
			t.Errorf("tool %q unexpected tier %q", mt.Name, mt.Tier)
		}
	}
	if readCount != 8 || effectCount != 3 {
		t.Fatalf("tiers = %d read / %d effect, want 8 / 3", readCount, effectCount)
	}
}

func TestGitHubBundleInstallsReviewsAndApprovesShowingHostSecretAndPolicies(t *testing.T) {
	t.Parallel()
	bundle := buildGitHubBundle(t)
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	dataRoot := t.TempDir()
	svc, err := plugin.OpenService(db, dataRoot, nil, nil)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	installed, err := svc.Install(t.Context(), bundle)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if installed.ID != "github" || installed.State != plugin.StateQuarantined {
		t.Fatalf("installed = %+v, want quarantined github", installed)
	}
	review, err := svc.Review(t.Context(), "github")
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if !slices.Contains(review.Egress, "api.github.com") {
		t.Errorf("review egress = %v", review.Egress)
	}
	if len(review.Secrets) != 1 || review.Secrets[0].Name != "token" || review.Secrets[0].Ref != "env://AURA_GITHUB_TOKEN" {
		t.Errorf("review secrets = %+v", review.Secrets)
	}
	if len(review.Tools) != 11 {
		t.Fatalf("review tools = %d, want 11", len(review.Tools))
	}
	for _, tool := range review.Tools {
		if tool.Tier == plugin.TierEffect && (!tool.ExactDisplay || !tool.NoStandingGrant || len(tool.Display) == 0) {
			t.Errorf("review effect tool %+v missing exact_display/no_standing_grant/display", tool)
		}
	}
	approved, err := svc.Approve(t.Context(), "github", installed.Digest)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if approved.ID != "github" || len(approved.Tools) != 11 {
		t.Fatalf("approved = %+v, want github with 11 tools", approved)
	}
}

func TestGitHubReadToolsUseGetOnlyAndReturnBoundedUntrustedOutput(t *testing.T) {
	t.Parallel()
	f := newGitHubPluginFixture(t, nil)

	readCases := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"list_prs", map[string]any{"repo": "octo/repo"}, `"pull_requests"`},
		{"get_pr", map[string]any{"repo": "octo/repo", "number": 42}, `"Fix race"`},
		{"get_pr_diff", map[string]any{"repo": "octo/repo", "number": 42}, `"diff --git`},
		{"list_pr_files", map[string]any{"repo": "octo/repo", "number": 42}, `"a.go"`},
		{"list_pr_reviews", map[string]any{"repo": "octo/repo", "number": 42}, `"APPROVED"`},
		{"list_issues", map[string]any{"repo": "octo/repo"}, `"count":1`},
		{"get_issue", map[string]any{"repo": "octo/repo", "number": 5}, `"investigating"`},
		{"get_ci_status", map[string]any{"repo": "octo/repo", "ref": "main"}, `"combined_state":"success"`},
	}
	for _, tc := range readCases {
		t.Run(tc.tool, func(t *testing.T) {
			f.api.resetCalls()
			res, err := f.invoke(t, &githubCallReq{tool: tc.tool, id: "read-" + tc.tool, args: tc.args})
			if err != nil {
				t.Fatalf("%s: %v", tc.tool, err)
			}
			if !res.Untrusted {
				t.Errorf("%s result Untrusted = false, want true", tc.tool)
			}
			if !strings.Contains(string(res.Output), tc.want) {
				t.Errorf("%s output = %s, want %s", tc.tool, res.Output, tc.want)
			}
			for _, call := range f.api.recorded() {
				if call.Method != http.MethodGet {
					t.Errorf("%s sent %s, want GET", tc.tool, call.Method)
				}
				if call.Authorization != "Bearer "+githubPluginBearer {
					t.Errorf("%s missing host-injected bearer token: %q", tc.tool, call.Authorization)
				}
				if call.APIVersion != "2022-11-28" {
					t.Errorf("%s API version = %q", tc.tool, call.APIVersion)
				}
			}
		})
	}

	t.Run("oversized diff returns diff_too_large and keeps connector alive", func(t *testing.T) {
		f.api.setHandler(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Accept") == "application/vnd.github.diff" {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte(strings.Repeat("+", (1<<20)+1024)))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"number":42,"title":"Still alive","state":"open","head":{"ref":"f","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"base":{"ref":"m","sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}}`))
		})
		t.Cleanup(func() { f.api.setHandler(nil) })

		if _, err := f.invoke(t, &githubCallReq{tool: "get_pr_diff", id: "big-diff", args: map[string]any{"repo": "octo/repo", "number": 42}}); err == nil {
			t.Fatal("oversized diff succeeded")
		}
		res, err := f.invoke(t, &githubCallReq{tool: "get_pr", id: "after-big-diff", args: map[string]any{"repo": "octo/repo", "number": 42}})
		if err != nil || !strings.Contains(string(res.Output), "Still alive") {
			t.Fatalf("connector did not stay alive after oversized GET: %s (%v)", res.Output, err)
		}
	})
}

func TestGitHubWriteToolsEnforceExactDisplayNoStandingGrantAndJournalOnce(t *testing.T) {
	t.Parallel()
	f := newGitHubPluginFixture(t, nil)

	t.Run("oversized body refuses with approval_display_too_large before any HTTP call", func(t *testing.T) {
		f.api.resetCalls()
		_, err := f.invoke(t, &githubCallReq{
			tool: "comment",
			id:   "too-big-card",
			args: map[string]any{"repo": "octo/repo", "number": 42, "body": strings.Repeat("x", 1200)},
		})
		if !fault.HasCode(err, toolbroker.ResultApprovalDisplayTooLarge) {
			t.Fatalf("oversized comment err = %v, want %s", err, toolbroker.ResultApprovalDisplayTooLarge)
		}
		if len(f.api.recorded()) != 0 {
			t.Errorf("HTTP calls made on oversized card: %d", len(f.api.recorded()))
		}
	})

	t.Run("arguments carrying registered secret refuse with policy_denied before any HTTP call", func(t *testing.T) {
		f.api.resetCalls()
		_, err := f.invoke(t, &githubCallReq{
			tool: "comment",
			id:   "secret-leak",
			args: map[string]any{"repo": "octo/repo", "number": 42, "body": "token=" + githubPluginBearer},
		})
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("secret-carrying comment err = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}
		if len(f.api.recorded()) != 0 {
			t.Errorf("HTTP calls made on secret leak: %d", len(f.api.recorded()))
		}
	})

	t.Run("create_pr returns external_id journals once and sends deterministic X-Request-Id", func(t *testing.T) {
		f.api.resetCalls()
		res, err := f.invoke(t, &githubCallReq{
			tool: "create_pr",
			id:   "create-1",
			args: map[string]any{"repo": "octo/repo", "head": "feat", "base": "main", "title": "Fix race", "body": "Exact body"},
		})
		if err != nil {
			t.Fatalf("create_pr: %v", err)
		}
		if !strings.Contains(string(res.Output), `"external_id":"octo/repo#42"`) {
			t.Fatalf("create_pr output = %s, want external_id", res.Output)
		}
		calls := f.api.recorded()
		if len(calls) != 1 || calls[0].RequestID == "" || !strings.Contains(string(calls[0].Body), `"body":"Exact body"`) {
			t.Fatalf("calls = %+v", calls)
		}
		if countEffectsIn(t, f.h.db, "succeeded") != 1 {
			t.Fatal("create_pr was not journaled as succeeded")
		}
	})

	t.Run("plugin_github write tools use localized GitHub approval card actions", func(t *testing.T) {
		for _, tc := range []struct {
			tool string
			want string
		}{
			{"plugin_github_create_pr", "open a pull request"},
			{"plugin_github_merge", "merge a pull request"},
			{"plugin_github_comment", "post a comment on GitHub"},
		} {
			card := approvalkit.RenderCard(&approvalkit.Prompt{
				ToolName:  tc.tool,
				Arguments: "repo: octo/repo",
			}, approvalkit.CardOptions{})
			if !strings.Contains(card.Header, tc.want) {
				t.Errorf("card header for %s = %q, want %q", tc.tool, card.Header, tc.want)
			}
		}
	})
}

func TestGitHubMergeEnforcesHeadSHALockPreFlightAndAtomicPut(t *testing.T) {
	t.Parallel()
	f := newGitHubPluginFixture(t, nil)
	goodSHA := strings.Repeat("a", 40)
	staleSHA := strings.Repeat("b", 40)

	t.Run("stale sha fails on pre-flight GET without PUT and settles failed", func(t *testing.T) {
		f.api.resetCalls()
		_, err := f.invoke(t, &githubCallReq{
			tool: "merge",
			id:   "merge-stale",
			args: map[string]any{"repo": "octo/repo", "number": 42, "sha": staleSHA, "merge_method": "squash"},
		})
		if err == nil {
			t.Fatal("stale sha merge succeeded")
		}
		calls := f.api.recorded()
		if len(calls) != 1 || calls[0].Method != http.MethodGet {
			t.Fatalf("calls = %+v, want only pre-flight GET", calls)
		}
		if countEffectsIn(t, f.h.db, "failed") == 0 {
			t.Error("pre-flight refusal did not settle failed")
		}
	})

	t.Run("matching sha performs GET then PUT and settles succeeded", func(t *testing.T) {
		f.api.resetCalls()
		res, err := f.invoke(t, &githubCallReq{
			tool: "merge",
			id:   "merge-ok",
			args: map[string]any{"repo": "octo/repo", "number": 42, "sha": goodSHA, "merge_method": "squash"},
		})
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		if !strings.Contains(string(res.Output), `"merged":true`) {
			t.Fatalf("merge output = %s", res.Output)
		}
		calls := f.api.recorded()
		if len(calls) != 2 || calls[0].Method != http.MethodGet || calls[1].Method != http.MethodPut {
			t.Fatalf("calls = %+v, want GET then PUT", calls)
		}
	})
}

func TestGitHubRejectedInputAndPublicPrincipalsNeverReachAPI(t *testing.T) {
	t.Parallel()
	f := newGitHubPluginFixture(t, nil)
	f.api.resetCalls()

	if _, err := f.invoke(t, &githubCallReq{
		tool: "get_pr",
		id:   "bad-repo",
		args: map[string]any{"repo": "octo/..", "number": 1},
	}); err == nil {
		t.Fatal("path traversal repo succeeded")
	}

	if _, err := f.invoke(t, &githubCallReq{
		tool:  "list_prs",
		id:    "public-list",
		class: principal.ClassPublic,
		args:  map[string]any{"repo": "octo/repo"},
	}); !fault.HasCode(err, toolbroker.ResultToolTierDenied) {
		t.Fatalf("public list_prs err = %v, want %s", err, toolbroker.ResultToolTierDenied)
	}

	if len(f.api.recorded()) != 0 {
		t.Fatalf("HTTP calls made on rejected/public requests: %d", len(f.api.recorded()))
	}
}

func TestStepToolAllowedAndWorkflowValidationSupportActivePluginTools(t *testing.T) {
	bundle := buildGitHubBundle(t)
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	dataRoot := t.TempDir()
	t.Setenv("AURA_GITHUB_TOKEN", githubPluginBearer)

	svc, err := plugin.OpenService(db, dataRoot, nil, nil)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	installed, err := svc.Install(t.Context(), bundle)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, err := svc.Approve(t.Context(), "github", installed.Digest); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	cfg.Agents.Definitions = []auraagent.Persona{{
		ID:           auraagent.DefaultID,
		Name:         "Main",
		Description:  "default",
		Instructions: "work",
		Plugins:      []string{"github"},
	}}

	deps, err := workflowValidationDepsWithPlugins(t.Context(), &workflowToolsSource{cfg: &cfg, db: db})
	if err != nil {
		t.Fatalf("workflowValidationDepsWithPlugins(offline): %v", err)
	}
	if !slices.Contains(deps.KnownTools, "plugin_github_create_pr") || !slices.Contains(deps.EffectfulTools, "plugin_github_create_pr") || !slices.Contains(deps.SinkTools, "plugin_github_create_pr") {
		t.Fatalf("offline deps missing plugin_github_create_pr: known=%v effectful=%v sink=%v", deps.KnownTools, deps.EffectfulTools, deps.SinkTools)
	}
	if !slices.Contains(deps.KnownTools, "plugin_github_get_pr") || slices.Contains(deps.EffectfulTools, "plugin_github_get_pr") || !slices.Contains(deps.SinkTools, "plugin_github_get_pr") {
		t.Fatalf("offline deps wrong for read tool plugin_github_get_pr")
	}

	toolName := "plugin_github_comment"
	uncovered := &workflow.Spec{
		ID:      "gh-comment-flow",
		Version: 1,
		Source:  workflow.SourceDefined,
		Goal:    "Post a PR comment",
		RunAs:   auraagent.DefaultID,
		Steps: []workflow.StepSpec{{
			ID: "post",
			Executor: workflow.ExecutorSpec{
				Kind:     workflow.KindTool,
				ToolID:   &toolName,
				ToolArgs: json.RawMessage(`{"repo":"octo/repo","number":42,"body":"hi"}`),
			},
		}},
	}
	if err := workflow.Validate(uncovered, deps); err == nil || !strings.Contains(err.Error(), "workflow_dangerous_operation_uncovered") {
		t.Fatalf("workflow.Validate(uncovered plugin_github_comment) = %v, want workflow_dangerous_operation_uncovered", err)
	}

	covered := &workflow.Spec{
		ID:      "gh-comment-flow",
		Version: 1,
		Source:  workflow.SourceDefined,
		Goal:    "Post a PR comment",
		RunAs:   auraagent.DefaultID,
		Steps: []workflow.StepSpec{
			{
				ID:       "approve",
				Executor: workflow.ExecutorSpec{Kind: workflow.KindApproval},
				Timeout:  time.Minute,
			},
			{
				ID:        "post",
				DependsOn: []string{"approve"},
				Executor: workflow.ExecutorSpec{
					Kind:     workflow.KindTool,
					ToolID:   &toolName,
					ToolArgs: json.RawMessage(`{"repo":"octo/repo","number":42,"body":"hi"}`),
				},
			},
		},
	}
	if err := workflow.Validate(covered, deps); err != nil {
		t.Fatalf("workflow.Validate(covered plugin_github_comment): %v", err)
	}

	readTool := "plugin_github_get_pr"
	readSpec := &workflow.Spec{
		ID:      "gh-read-flow",
		Version: 1,
		Source:  workflow.SourceDefined,
		Goal:    "Read a PR",
		RunAs:   auraagent.DefaultID,
		Steps: []workflow.StepSpec{{
			ID: "fetch",
			Executor: workflow.ExecutorSpec{
				Kind:     workflow.KindTool,
				ToolID:   &readTool,
				ToolArgs: json.RawMessage(`{"repo":"octo/repo","number":42}`),
			},
		}},
	}
	if err := workflow.Validate(readSpec, deps); err != nil {
		t.Fatalf("workflow.Validate(plugin_github_get_pr): %v", err)
	}

	secrets := activePluginSecrets(t.Context(), &cfg, db)
	if !slices.Contains(secrets, githubPluginBearer) {
		t.Fatalf("activePluginSecrets = %v, want %q", secrets, githubPluginBearer)
	}

	def := &auraagent.Definition{ID: auraagent.DefaultID, Plugins: []string{"github"}}
	pluginTool := &tools.Definition{Name: "plugin_github_comment", Plugin: &tools.PluginRef{ID: "github"}}
	if !def.StepToolAllowed(principal.ClassOwner, pluginTool) {
		t.Error("StepToolAllowed denied owner for listed plugin")
	}
	if def.StepToolAllowed(principal.ClassPublic, pluginTool) {
		t.Error("StepToolAllowed allowed public for plugin")
	}
	if def.StepToolAllowed("", pluginTool) {
		t.Error("StepToolAllowed allowed empty class for plugin")
	}
}
