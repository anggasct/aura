package config

import (
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/modules/artifacts"
	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/clarify"
	"github.com/anggasct/aura/internal/modules/codeexec"
	"github.com/anggasct/aura/internal/modules/codemode"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/federation"
	"github.com/anggasct/aura/internal/modules/fetch"
	"github.com/anggasct/aura/internal/modules/filesystem"
	"github.com/anggasct/aura/internal/modules/gittools"
	"github.com/anggasct/aura/internal/modules/handoff"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/lsptools"
	"github.com/anggasct/aura/internal/modules/plan"
	"github.com/anggasct/aura/internal/modules/search"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/platform/tools"
)

func BuiltinToolDefinitions() []tools.Definition {
	definitions := make([]tools.Definition, 0, 24)
	definitions = append(definitions,
		shellexec.ToolDefinition(),
		codeexec.ToolDefinition(),
		skills.ToolDefinition(),
		codemode.ToolDefinition(),
		lsptools.ToolDefinition(),
	)
	definitions = append(definitions, filesystem.ToolDefinitions()...)
	definitions = append(definitions, artifacts.ToolDefinitions()...)
	definitions = append(definitions, gittools.ToolDefinitions()...)
	definitions = append(definitions,
		fetch.ToolDefinition(),
		search.ToolDefinition(),
		knowledge.SearchToolDefinition(),
		knowledge.ReadToolDefinition(),
		handoff.ToolDefinition(),
		clarify.ToolDefinition(),
		federation.ToolDefinition(),
		email.SendToolDefinition(),
	)
	definitions = append(definitions, workflow.ToolDefinitions()...)
	definitions = append(definitions, child.ToolDefinitions()...)
	definitions = append(definitions, commandcenter.ToolDefinitions()...)
	definitions = append(definitions, staff.ToolDefinitions()...)
	definitions = append(definitions, plan.ToolDefinitions()...)
	definitions = append(definitions, browser.ToolDefinitions()...)
	return definitions
}
