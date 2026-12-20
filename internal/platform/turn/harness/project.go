package harness

import (
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	projectContextHeader = "[project context: active owner project, trusted]"
	projectContextFooter = "[/project context]"
)

func renderProjectContext(req *turn.TurnRequest) string {
	if req == nil || req.WebOnly || req.PrincipalClass != principal.ClassOwner {
		return ""
	}
	target := req.ExecutionTarget
	if !target.HasProject() {
		return ""
	}
	name := strings.TrimSpace(target.ProjectName)
	if name == "" {
		name = strings.TrimSpace(target.ProjectID)
	}
	slug := strings.TrimSpace(target.ProjectSlug)
	headerLine := "Active Project: " + name
	if slug != "" {
		headerLine = fmt.Sprintf("Active Project: %s (%s)", name, slug)
	}
	if len(target.Folders) == 0 {
		headerLine += " — Folders: none"
	} else {
		folderParts := make([]string, 0, len(target.Folders))
		for i := range target.Folders {
			f := target.Folders[i]
			access := "rw"
			if f.ReadOnly {
				access = "ro"
			}
			flags := access
			if f.IsPrimary {
				flags = "primary, " + access
			}
			loc := f.RootPath
			if f.Location == turn.ExecutionTargetModeNode {
				loc = fmt.Sprintf("node:%s/%s", f.DeviceID, f.WorkspaceAlias)
			}
			folderParts = append(folderParts, fmt.Sprintf("[%s (%s): %s]", f.Alias, flags, loc))
		}
		headerLine += " — Folders: " + strings.Join(folderParts, ", ")
	}
	lines := []string{projectContextHeader, headerLine}
	if inst := strings.TrimSpace(target.ProjectInstructions); inst != "" {
		lines = append(lines, "Project Instructions:", inst)
	}
	lines = append(lines, projectContextFooter)
	return strings.Join(lines, "\n")
}
