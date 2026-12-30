package agent

import (
	"reflect"
	"slices"
	"strings"
)

// retiredBuiltins are personas that used to ship with Aura. They are kept only to
// turn an owner's customised copy into an own persona and to recognise old names.
var retiredBuiltins = []Persona{
	{
		ID:           "engineer",
		Name:         "Engineer",
		Description:  "Software engineering agent for inspecting, modifying, and validating source repositories.",
		Instructions: "You are a software engineering agent. Inspect the repository before changing it, keep edits scoped to the task, and validate your work with the project's own build and test commands before reporting done.",
		Tools:        []string{"read_file", "write_file", "edit_file", "multi_edit", "delete_file", "move_file", "list_dir", "grep_search", "find_files", "exec", "todo_update", "plan_submit", "plan_step"},
		RoutingTags:  []string{RoutingTagRepositoryRead, RoutingTagRepositoryWrite, RoutingTagShellExecute, RoutingTagGitDiff},
	},
	{
		ID:           "reviewer",
		Name:         "Reviewer",
		Description:  "Code review agent for reading changes and reporting defects and risks.",
		Instructions: "You are a code review agent. Read the change under review in full, report concrete defects with file and line references, and rank findings by severity. You do not modify code.",
		Tools:        []string{"read_file", "list_dir", "grep_search", "find_files"},
		RoutingTags:  []string{RoutingTagRepositoryRead, RoutingTagCodeReview, RoutingTagGitDiff},
	},
	{
		ID:           "researcher",
		Name:         "Researcher",
		Description:  "Research agent for gathering and summarizing sources from the web and local documents.",
		Instructions: "You are a research agent. Gather sources before concluding, attribute every claim to a source, and distinguish verified facts from inference.",
		Tools:        []string{"web_fetch", "web_search", "read_file"},
		RoutingTags:  []string{RoutingTagWebSearch, RoutingTagWebRead, RoutingTagDocumentRead},
	},
}

// RetiredIDs lists the personas that no longer ship.
func RetiredIDs() []string {
	ids := make([]string, len(retiredBuiltins))
	for i := range retiredBuiltins {
		ids[i] = retiredBuiltins[i].ID
	}
	return ids
}

// RetiredName is the name a retired persona was shown under.
func RetiredName(id string) string {
	old, _ := retiredByID(id)
	return old.Name
}

// IsRetiredBuiltinID reports whether id names a persona that no longer ships.
func IsRetiredBuiltinID(id string) bool {
	_, ok := retiredByID(id)
	return ok
}

func retiredByID(id string) (Persona, bool) {
	for i := range retiredBuiltins {
		if retiredBuiltins[i].ID == id {
			return retiredBuiltins[i], true
		}
	}
	return Persona{}, false
}

// AdoptRetired returns the own persona that replaces a configured retired
// built-in. keep is false when the entry only switched the built-in on or off.
func AdoptRetired(override *Persona, knownTools []string) (adopted Persona, keep bool) {
	old, ok := retiredByID(override.ID)
	if !ok {
		return *override, true
	}
	rest := *override
	rest.ID, rest.Enabled = "", nil
	if len(rest.Tools) == 0 {
		rest.Tools = nil
	}
	if len(rest.RoutingTags) == 0 {
		rest.RoutingTags = nil
	}
	if reflect.ValueOf(rest).IsZero() {
		return Persona{}, false
	}
	adopted = *override
	if strings.TrimSpace(adopted.Name) == "" {
		adopted.Name = old.Name
	}
	if strings.TrimSpace(adopted.Description) == "" {
		adopted.Description = old.Description
	}
	if strings.TrimSpace(adopted.Instructions) == "" && adopted.Soul == "" && adopted.SoulFile == "" {
		adopted.Instructions = old.Instructions
	}
	if adopted.ToolsPolicy == "" && len(adopted.Tools) == 0 {
		adopted.ToolsPolicy = ToolsPolicyListed
		adopted.Tools = slices.DeleteFunc(slices.Clone(old.Tools), func(name string) bool {
			return !slices.Contains(knownTools, name)
		})
	}
	if adopted.RoutingTags == nil {
		adopted.RoutingTags = slices.Clone(old.RoutingTags)
	}
	if adopted.ShowInChat == nil {
		adopted.ShowInChat = new(bool)
	}
	return adopted, true
}
