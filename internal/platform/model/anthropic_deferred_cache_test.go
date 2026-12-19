package model

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/platform/llm"
)

func TestAnthropicCacheBreakpointPinnedToLastCoreTool(t *testing.T) {
	t.Parallel()

	t.Run("CloneCanonicalRequest preserves Core marker and isolates mutations", func(t *testing.T) {
		t.Parallel()
		orig := &llm.LLMRequest{
			Model: "claude-sonnet-4-6",
			Config: &llm.GenerateContentConfig{
				Tools: []*llm.Tool{{
					FunctionDeclarations: []*llm.FunctionDeclaration{
						{Name: "read_file", Description: "read", Core: true},
						{Name: "mcp_github_list", Description: "list", Core: false},
					},
				}},
			},
		}
		cloned := CloneCanonicalRequest(orig)
		if cloned == nil || cloned.Config == nil || len(cloned.Config.Tools) != 1 || len(cloned.Config.Tools[0].FunctionDeclarations) != 2 {
			t.Fatalf("unexpected cloned structure: %+v", cloned)
		}
		if !cloned.Config.Tools[0].FunctionDeclarations[0].Core {
			t.Fatal("cloned core declaration lost Core=true")
		}
		if cloned.Config.Tools[0].FunctionDeclarations[1].Core {
			t.Fatal("cloned deferred declaration gained Core=true")
		}
		cloned.Config.Tools[0].FunctionDeclarations[0].Core = false
		if !orig.Config.Tools[0].FunctionDeclarations[0].Core {
			t.Fatal("mutating cloned declaration mutated original")
		}
	})

	coreDecls := func() []*llm.FunctionDeclaration {
		return []*llm.FunctionDeclaration{
			{Name: "exec", Description: "run shell command", Core: true},
			{Name: "read_file", Description: "read a file", Core: true},
			{Name: "tool_search", Description: "search deferred tools", Core: true},
		}
	}
	hydratedDecl := &llm.FunctionDeclaration{
		Name:        "mcp_github_create_issue",
		Description: "create github issue",
		Core:        false,
	}

	assertCoreBreakpoint := func(t *testing.T, raw []byte, wantPinnedName string, wantCount int) []anthropicTool {
		t.Helper()
		var parsed anthropicRequest
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("unmarshal anthropic request: %v", err)
		}
		if len(parsed.Tools) != wantCount {
			t.Fatalf("tools count = %d, want %d", len(parsed.Tools), wantCount)
		}
		var pinned []string
		for _, tool := range parsed.Tools {
			if tool.CacheControl != nil && tool.CacheControl.Type == "ephemeral" {
				pinned = append(pinned, tool.Name)
			}
		}
		if len(pinned) != 1 || pinned[0] != wantPinnedName {
			t.Fatalf("cache_control pinned on %v, want [%s]", pinned, wantPinnedName)
		}
		return parsed.Tools
	}

	t.Run("portable append mode keeps breakpoint pinned to last core tool before and after hydration", func(t *testing.T) {
		t.Parallel()
		step1Req := &llm.LLMRequest{
			Model: "claude-sonnet-4-6",
			Config: &llm.GenerateContentConfig{
				SystemInstruction: llm.NewContentFromText("system instructions", llm.RoleUser),
				Tools:             []*llm.Tool{{FunctionDeclarations: coreDecls()}},
			},
			Contents: []*llm.Content{llm.NewContentFromText("find github tool", llm.RoleUser)},
		}
		step1Raw, err := buildAnthropicRequest(t.Context(), step1Req, false, false, false, true)
		if err != nil {
			t.Fatalf("buildAnthropicRequest step 1: %v", err)
		}
		step1Tools := assertCoreBreakpoint(t, step1Raw, "tool_search", 3)

		step2Decls := append(coreDecls(), hydratedDecl)
		step2Req := &llm.LLMRequest{
			Model: "claude-sonnet-4-6",
			Config: &llm.GenerateContentConfig{
				SystemInstruction: llm.NewContentFromText("system instructions", llm.RoleUser),
				Tools:             []*llm.Tool{{FunctionDeclarations: step2Decls}},
			},
			Contents: []*llm.Content{llm.NewContentFromText("create issue", llm.RoleUser)},
		}
		step2Raw, err := buildAnthropicRequest(t.Context(), step2Req, false, false, false, true)
		if err != nil {
			t.Fatalf("buildAnthropicRequest step 2: %v", err)
		}
		step2Tools := assertCoreBreakpoint(t, step2Raw, "tool_search", 4)

		prefix1, err := json.Marshal(step1Tools)
		if err != nil {
			t.Fatalf("marshal step1 tools: %v", err)
		}
		prefix2, err := json.Marshal(step2Tools[:3])
		if err != nil {
			t.Fatalf("marshal step2 core prefix: %v", err)
		}
		if !bytes.Equal(prefix1, prefix2) {
			t.Fatalf("core tool prefix drifted after hydration:\nstep1=%s\nstep2=%s", prefix1, prefix2)
		}
	})

	t.Run("native defer_loading mode keeps breakpoint pinned to last core tool before and after hydration", func(t *testing.T) {
		t.Parallel()
		deferredCatalog := []*llm.FunctionDeclaration{
			{Name: "mcp_github_create_issue", Description: "create github issue"},
			{Name: "mcp_slack_post", Description: "post slack message"},
		}
		ctx1 := WithDeferredTools(t.Context(), &DeferredTools{
			SearchToolName: "tool_search",
			Catalog:        deferredCatalog,
		})
		step1Req := &llm.LLMRequest{
			Model: "claude-sonnet-4-6",
			Config: &llm.GenerateContentConfig{
				SystemInstruction: llm.NewContentFromText("system instructions", llm.RoleUser),
				Tools:             []*llm.Tool{{FunctionDeclarations: coreDecls()}},
			},
			Contents: []*llm.Content{llm.NewContentFromText("find github tool", llm.RoleUser)},
		}
		step1Raw, err := buildAnthropicRequest(ctx1, step1Req, false, true, false, true)
		if err != nil {
			t.Fatalf("buildAnthropicRequest native step 1: %v", err)
		}
		step1Tools := assertCoreBreakpoint(t, step1Raw, "tool_search", 5)

		ctx2 := WithDeferredTools(t.Context(), &DeferredTools{
			SearchToolName: "tool_search",
			Catalog:        deferredCatalog,
			SearchCallIDs:  map[string]struct{}{"call_1": {}},
			LoadedByCallID: map[string][]string{"call_1": {"mcp_github_create_issue"}},
		})
		step2Decls := append(coreDecls(), hydratedDecl)
		step2Req := &llm.LLMRequest{
			Model: "claude-sonnet-4-6",
			Config: &llm.GenerateContentConfig{
				SystemInstruction: llm.NewContentFromText("system instructions", llm.RoleUser),
				Tools:             []*llm.Tool{{FunctionDeclarations: step2Decls}},
			},
			Contents: []*llm.Content{llm.NewContentFromText("create issue", llm.RoleUser)},
		}
		step2Raw, err := buildAnthropicRequest(ctx2, step2Req, false, true, false, true)
		if err != nil {
			t.Fatalf("buildAnthropicRequest native step 2: %v", err)
		}
		step2Tools := assertCoreBreakpoint(t, step2Raw, "tool_search", 5)

		prefix1, err := json.Marshal(step1Tools[:3])
		if err != nil {
			t.Fatalf("marshal native step1 core prefix: %v", err)
		}
		prefix2, err := json.Marshal(step2Tools[:3])
		if err != nil {
			t.Fatalf("marshal native step2 core prefix: %v", err)
		}
		if !bytes.Equal(prefix1, prefix2) {
			t.Fatalf("native core tool prefix drifted:\nstep1=%s\nstep2=%s", prefix1, prefix2)
		}
	})
}
