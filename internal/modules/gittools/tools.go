package gittools

import (
	"time"

	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	StatusToolName = "git_status"
	DiffToolName   = "git_diff"
	LogToolName    = "git_log"
	BranchToolName = "git_branch"
	CommitToolName = "git_commit"
	PushToolName   = "git_push"
)

func ToolDefinitions() []tools.Definition {
	return []tools.Definition{
		{
			Name:                 StatusToolName,
			Version:              tools.Version,
			Description:          "Inspect the git working tree status, branch, ahead/behind counts, and staged/unstaged/untracked paths in a workspace repository.",
			Schema:               []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/git_status/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"repo_path":{"type":"string","minLength":1},"include_untracked":{"type":"boolean"}},"additionalProperties":false}`),
			RequiredCapabilities: []string{"workspace-read", "exec-linux"},
			ReadCache:            &tools.ReadCachePolicy{Cacheable: true, Domain: "workspace", DefaultTTL: 15 * time.Second},
			Validator:            validateGitStatusArgs,
		},
		{
			Name:                 DiffToolName,
			Version:              tools.Version,
			Description:          "Inspect a bounded git diff in a workspace repository for unstaged changes, staged changes, or a ref range.",
			Schema:               []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/git_diff/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"repo_path":{"type":"string","minLength":1},"staged":{"type":"boolean"},"base_ref":{"type":"string","minLength":1},"head_ref":{"type":"string","minLength":1},"paths":{"type":"array","items":{"type":"string","minLength":1},"minItems":1,"maxItems":32},"max_bytes":{"type":"integer","minimum":1,"maximum":262144},"max_lines":{"type":"integer","minimum":1,"maximum":5000}},"additionalProperties":false}`),
			RequiredCapabilities: []string{"workspace-read", "exec-linux"},
			ReadCache:            &tools.ReadCachePolicy{Cacheable: true, Domain: "workspace", DefaultTTL: 15 * time.Second},
			Validator:            validateGitDiffArgs,
		},
		{
			Name:                 LogToolName,
			Version:              tools.Version,
			Description:          "List recent git commits in a workspace repository with optional ref, limit, and path filters.",
			Schema:               []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/git_log/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"repo_path":{"type":"string","minLength":1},"ref":{"type":"string","minLength":1},"limit":{"type":"integer","minimum":1,"maximum":200},"path":{"type":"string","minLength":1}},"additionalProperties":false}`),
			RequiredCapabilities: []string{"workspace-read", "exec-linux"},
			ReadCache:            &tools.ReadCachePolicy{Cacheable: true, Domain: "workspace", DefaultTTL: 15 * time.Second},
			Validator:            validateGitLogArgs,
		},
		{
			Name:                    BranchToolName,
			Version:                 tools.Version,
			Description:             "Create a new local git branch or check out an existing local branch in a workspace repository.",
			Schema:                  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/git_branch/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"repo_path":{"type":"string","minLength":1},"action":{"type":"string","enum":["create","checkout"]},"name":{"type":"string","minLength":1},"from_ref":{"type":"string","minLength":1}},"required":["action","name"],"additionalProperties":false}`),
			RequiredCapabilities:    []string{"workspace-write", "exec-linux"},
			RequiresApproval:        true,
			Effectful:               true,
			StateChanging:           true,
			ExactDisplay:            true,
			SafetyGroup:             tools.SafetyGroupCommands,
			Display:                 []string{"folder", "repo_path", "action", "name", "from_ref"},
			InvalidatesCacheDomains: []string{"workspace"},
			Validator:               validateGitBranchArgs,
		},
		{
			Name:                    CommitToolName,
			Version:                 tools.Version,
			Description:             "Create a git commit in a workspace repository for either explicit paths or already-staged changes.",
			Schema:                  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/git_commit/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"repo_path":{"type":"string","minLength":1},"message":{"type":"string","minLength":1,"maxLength":4096},"paths":{"type":"array","items":{"type":"string","minLength":1},"minItems":1,"maxItems":64},"staged_only":{"type":"boolean"}},"required":["message"],"additionalProperties":false}`),
			RequiredCapabilities:    []string{"workspace-write", "exec-linux"},
			RequiresApproval:        true,
			Effectful:               true,
			StateChanging:           true,
			ExactDisplay:            true,
			SafetyGroup:             tools.SafetyGroupCommands,
			Display:                 []string{"folder", "repo_path", "message", "paths", "staged_only"},
			InvalidatesCacheDomains: []string{"workspace"},
			Validator:               validateGitCommitArgs,
		},
		{
			Name:                    PushToolName,
			Version:                 tools.Version,
			Description:             "Push a local branch to an egress-validated remote without force-pushing.",
			Schema:                  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/git_push/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"repo_path":{"type":"string","minLength":1},"remote":{"type":"string","minLength":1},"branch":{"type":"string","minLength":1},"set_upstream":{"type":"boolean"}},"required":["remote","branch"],"additionalProperties":false}`),
			RequiredCapabilities:    []string{"workspace-write", "exec-linux"},
			RequiresApproval:        true,
			Effectful:               true,
			StateChanging:           true,
			ExternalSink:            true,
			ReachesNetwork:          true,
			NoStandingGrant:         true,
			ExactDisplay:            true,
			UntrustedOutput:         true,
			SafetyGroup:             tools.SafetyGroupCommands,
			Display:                 []string{"folder", "repo_path", "remote", "branch", "set_upstream"},
			InvalidatesCacheDomains: []string{"workspace"},
			Validator:               validateGitPushArgs,
		},
	}
}
