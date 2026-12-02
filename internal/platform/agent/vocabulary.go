package agent

import "slices"

const (
	RoutingTagRepositoryRead    = "repository.read"
	RoutingTagRepositoryWrite   = "repository.write"
	RoutingTagShellExecute      = "shell.execute"
	RoutingTagGitDiff           = "git.diff"
	RoutingTagCodeReview        = "code.review"
	RoutingTagWebSearch         = "web.search"
	RoutingTagWebRead           = "web.read"
	RoutingTagDocumentRead      = "document.read"
	RoutingTagObservabilityRead = "observability.read"
)

var knownRoutingTags = []string{
	RoutingTagRepositoryRead,
	RoutingTagRepositoryWrite,
	RoutingTagShellExecute,
	RoutingTagGitDiff,
	RoutingTagCodeReview,
	RoutingTagWebSearch,
	RoutingTagWebRead,
	RoutingTagDocumentRead,
	RoutingTagObservabilityRead,
}

func knownRoutingTag(name string) bool {
	return slices.Contains(knownRoutingTags, name)
}
