package desktop

import (
	"slices"
	"strings"
)

var commitKeywords = []string{
	"submit", "send", "pay", "buy", "purchase", "order", "checkout",
	"delete", "remove", "erase", "confirm", "approve", "grant", "allow",
	"authorize", "install", "uninstall", "save", "overwrite", "export",
	"publish", "share", "post", "sign", "transfer", "wire", "reset",
	"format", "shutdown", "reboot",
}

var sensitiveAppTokens = []string{
	"terminal", "iterm", "kitty", "alacritty", "konsole", "gnome-terminal",
	"powershell", "cmd", "xterm", "wezterm", "foot",
	"settings", "systemsettings", "system preferences", "control panel",
	"keychain", "keepass", "1password", "bitwarden", "gnome-keyring", "seahorse",
	"polkit", "securityagent", "uac", "sudo", "pkexec", "gksudo",
}

var sensitiveRoleTokens = []string{
	"file_chooser", "filechooser", "file-chooser", "upload", "password",
}

type DefaultCommitClassifier struct{}

func NewCommitClassifier() *DefaultCommitClassifier {
	return &DefaultCommitClassifier{}
}

func (c *DefaultCommitClassifier) Classify(req *ActionRequest, snap *AccessibilitySnapshot) CommitClassification {
	if req == nil {
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "nil_action_request",
			Summary:      "missing action request requires owner confirmation",
		}
	}
	if snap == nil {
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "missing_accessibility_snapshot",
			Summary:      "missing accessibility snapshot requires owner confirmation",
		}
	}
	if snap.UnexpectedModal {
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "unexpected_modal_dialog",
			Summary:      "unexpected modal dialog requires owner confirmation",
		}
	}
	if matchesSensitiveApp(snap.FocusedAppID) || matchesSensitiveApp(snap.FocusedWindow) || matchesSensitiveApp(req.TargetAppID) {
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "sensitive_application",
			Summary:      "action inside terminal, system settings, keychain, or elevation dialog requires owner confirmation",
		}
	}

	if isCommitKeyCombo(req.KeyCombo, snap) {
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "commit_key_combo",
			Summary:      "consequential key shortcut requires owner confirmation",
		}
	}

	if strings.TrimSpace(req.NodeRefID) == "" {
		if req.ActionKind == "scroll" || req.ActionKind == "hover" || req.ActionKind == "focus" {
			if req.X == 0 && req.Y == 0 {
				return CommitClassification{IsCommitStep: false}
			}
		}
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "raw_coordinates",
			Summary:      "coordinate action without verified accessibility node requires owner confirmation",
		}
	}

	node, found := findA11yNode(snap.Nodes, req.NodeRefID)
	if !found {
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "unresolved_node_ref",
			Summary:      "unverified accessibility node requires owner confirmation",
		}
	}

	if node.PasswordField {
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "password_field",
			Summary:      "interaction with password field requires owner confirmation",
		}
	}
	if matchesSensitiveApp(node.AppID) || matchesSensitiveApp(node.WindowTitle) {
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "sensitive_application",
			Summary:      "action inside sensitive application requires owner confirmation",
		}
	}
	if matchesSensitiveRole(node.Role) || matchesSensitiveRole(node.Name) {
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "file_chooser_or_upload",
			Summary:      "file chooser or upload control requires owner confirmation",
		}
	}
	if kw, matched := matchCommitKeyword(node.Name); matched {
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "commit_keyword:" + kw,
			Summary:      "element label matches commit action and requires owner confirmation",
		}
	}
	if kw, matched := matchCommitKeyword(node.Role); matched {
		return CommitClassification{
			IsCommitStep: true,
			ReasonCode:   "commit_role:" + kw,
			Summary:      "element role matches commit action and requires owner confirmation",
		}
	}
	return CommitClassification{IsCommitStep: false}
}

func findA11yNode(nodes []A11yNode, refID string) (A11yNode, bool) {
	for i := range nodes {
		if nodes[i].RefID == refID {
			return nodes[i], true
		}
		if len(nodes[i].Children) > 0 {
			if found, ok := findA11yNode(nodes[i].Children, refID); ok {
				return found, true
			}
		}
	}
	return A11yNode{}, false
}

func matchesSensitiveApp(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return false
	}
	for _, tok := range sensitiveAppTokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

func matchesSensitiveRole(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return false
	}
	for _, tok := range sensitiveRoleTokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

func matchCommitKeyword(raw string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return "", false
	}
	fields := strings.FieldsFunc(lower, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	for _, f := range fields {
		if slices.Contains(commitKeywords, f) {
			return f, true
		}
	}
	return "", false
}

func isCommitKeyCombo(combo string, snap *AccessibilitySnapshot) bool {
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(combo), " ", ""))
	if norm == "" {
		return false
	}
	if norm == "ctrl+enter" || norm == "cmd+enter" || norm == "meta+enter" || norm == "super+enter" ||
		norm == "ctrl+return" || norm == "cmd+return" {
		return true
	}
	if norm == "enter" || norm == "return" {
		if snap != nil && snap.FocusedRefID != "" {
			if node, ok := findA11yNode(snap.Nodes, snap.FocusedRefID); ok {
				role := strings.ToLower(node.Role)
				if node.Editable || strings.Contains(role, "form") || strings.Contains(role, "entry") ||
					strings.Contains(role, "text") || strings.Contains(role, "button") {
					return true
				}
			}
		}
		return true
	}
	if norm == "delete" || norm == "backspace" {
		if snap == nil || snap.FocusedRefID == "" {
			return true
		}
		node, ok := findA11yNode(snap.Nodes, snap.FocusedRefID)
		if !ok || !node.Editable {
			return true
		}
	}
	return false
}
