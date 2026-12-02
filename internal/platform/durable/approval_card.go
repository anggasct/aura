package durable

import "strings"

const scrubbedDigestPrefixLen = 12

func IsTerminalApprovalCardState(state string) bool {
	switch state {
	case ApprovalCardStateResolved, ApprovalCardStateExpired, ApprovalCardStateCancelled:
		return true
	default:
		return false
	}
}

func ScrubbedApprovalCardText(toolName, toolVersion, state, decision, argsDigest, previewDigest string) string {
	tool := strings.TrimSpace(toolName)
	if tool == "" {
		tool = "tool"
	}
	if version := strings.TrimSpace(toolVersion); version != "" {
		tool += "@" + version
	}
	status := strings.TrimSpace(state)
	if status == "" {
		status = "closed"
	}
	if dec := strings.TrimSpace(decision); dec != "" {
		status += " (" + dec + ")"
	}
	parts := []string{tool, status}
	if ad := shortApprovalDigest(argsDigest); ad != "" {
		parts = append(parts, "sha256:"+ad)
	}
	if pd := shortApprovalDigest(previewDigest); pd != "" {
		parts = append(parts, "preview:sha256:"+pd)
	}
	return strings.Join(parts, " · ")
}

func shortApprovalDigest(digest string) string {
	trimmed := strings.TrimSpace(digest)
	if len(trimmed) > scrubbedDigestPrefixLen {
		return trimmed[:scrubbedDigestPrefixLen]
	}
	return trimmed
}
