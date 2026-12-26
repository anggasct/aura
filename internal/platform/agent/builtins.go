package agent

import (
	"slices"

	"github.com/anggasct/aura/internal/platform/tools"
)

const DefaultID = "main"

const DefaultName = "Aura"

const defaultModelRoute = "primary"

var builtins = []Definition{
	{
		ID:             DefaultID,
		Name:           DefaultName,
		IsBuiltin:      true,
		Enabled:        true,
		ShowInChat:     true,
		ToolsInherited: true,
		Tools:          []string{"read_file", "write_file", "edit_file", "multi_edit", "delete_file", "move_file", "list_dir", "grep_search", "find_files", "exec", "web_fetch", "web_search", "todo_update", "plan_submit", "plan_step", tools.OperationSearchToolName},
	},
	{
		ID:             "engineer",
		Name:           "Engineer",
		IsBuiltin:      true,
		Enabled:        true,
		ShowInChat:     false,
		ToolsInherited: true,
		Description:    "Software engineering agent for inspecting, modifying, and validating source repositories.",
		Instructions:   "You are a software engineering agent. Inspect the repository before changing it, keep edits scoped to the task, and validate your work with the project's own build and test commands before reporting done.",
		Tools:          []string{"read_file", "write_file", "edit_file", "multi_edit", "delete_file", "move_file", "list_dir", "grep_search", "find_files", "exec", "todo_update", "plan_submit", "plan_step"},
		RoutingTags:    []string{RoutingTagRepositoryRead, RoutingTagRepositoryWrite, RoutingTagShellExecute, RoutingTagGitDiff},
		ModelRoute:     defaultModelRoute,
	},
	{
		ID:             "reviewer",
		Name:           "Reviewer",
		IsBuiltin:      true,
		Enabled:        true,
		ShowInChat:     false,
		ToolsInherited: true,
		Description:    "Code review agent for reading changes and reporting defects and risks.",
		Instructions:   "You are a code review agent. Read the change under review in full, report concrete defects with file and line references, and rank findings by severity. You do not modify code.",
		Tools:          []string{"read_file", "list_dir", "grep_search", "find_files"},
		RoutingTags:    []string{RoutingTagRepositoryRead, RoutingTagCodeReview, RoutingTagGitDiff},
		ModelRoute:     defaultModelRoute,
	},
	{
		ID:             "researcher",
		Name:           "Researcher",
		IsBuiltin:      true,
		Enabled:        true,
		ShowInChat:     false,
		ToolsInherited: true,
		Description:    "Research agent for gathering and summarizing sources from the web and local documents.",
		Instructions:   "You are a research agent. Gather sources before concluding, attribute every claim to a source, and distinguish verified facts from inference.",
		Tools:          []string{"web_fetch", "web_search", "read_file"},
		RoutingTags:    []string{RoutingTagWebSearch, RoutingTagWebRead, RoutingTagDocumentRead},
		ModelRoute:     defaultModelRoute,
	},
}

func IsBuiltinID(id string) bool {
	_, ok := builtinByID(id)
	return ok
}

func BuiltinToolsFor(id, audience string, knownTools []string, catalog []tools.Definition) ([]string, bool) {
	builtin, ok := builtinByID(id)
	if !ok {
		return nil, false
	}
	if id == DefaultID {
		return defaultMainTools(knownTools, catalog, audience), true
	}
	return inheritedTools(builtin.Tools, audience), true
}

func builtinByID(id string) (Definition, bool) {
	for i := range builtins {
		if builtins[i].ID == id {
			return builtins[i], true
		}
	}
	return Definition{}, false
}

func defaultMainTools(knownTools []string, catalog []tools.Definition, audience string) []string {
	result := inheritedTools(builtins[0].Tools, audience)
	seen := make(map[string]struct{}, len(result)+len(catalog))
	for _, name := range result {
		seen[name] = struct{}{}
	}
	for i := range catalog {
		def := &catalog[i]
		name := def.Name
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		if def.Channel != "" || tools.IsKnowledgeTool(name) {
			continue
		}
		if tools.IsOperationEntry(name) && name != tools.OperationSearchToolName {
			continue
		}
		if def.OptIn && (audience != AudienceOwner || !def.OwnerOptIn) {
			continue
		}
		if audience != AudienceOwner && tools.IsOperationEntry(name) {
			continue
		}
		if len(knownTools) > 0 && !slices.Contains(knownTools, name) {
			continue
		}
		seen[name] = struct{}{}
		result = append(result, name)
	}
	return result
}
