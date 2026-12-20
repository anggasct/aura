package gittools

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	maxCommitMessageBytes = 4096
	maxDiffPaths          = 32
	maxCommitPaths        = 64
	defaultLogLimit       = 10
)

var (
	strictRefNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
	hexOIDPattern        = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
	ancestrySuffixRe     = regexp.MustCompile(`^([~^])(\d*)$`)
)

func validateRepoPathSyntax(raw string) error {
	if raw == "" {
		return nil
	}
	if !utf8.ValidString(raw) || containsControlOrNUL(raw) {
		return errors.New(`argument "repo_path" contains invalid characters`)
	}
	if strings.HasPrefix(raw, "-") || strings.HasPrefix(raw, ":") {
		return errors.New(`argument "repo_path" must not start with "-" or ":"`)
	}
	if strings.Contains(raw, `\`) {
		return errors.New(`argument "repo_path" must use forward slashes`)
	}
	return nil
}

func validateRepoPath(raw string) (string, error) {
	if raw == "" {
		return ".", nil
	}
	if err := validateRepoPathSyntax(raw); err != nil {
		return "", err
	}
	if err := workspace.ValidateRelative(raw); err != nil {
		return "", errors.New(`argument "repo_path" must be a relative path within the workspace`)
	}
	clean := filepath.ToSlash(filepath.Clean(raw))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errors.New(`argument "repo_path" must stay within the workspace`)
	}
	return clean, nil
}

func validatePathspec(raw, field string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("argument %q must not be empty", field)
	}
	if !utf8.ValidString(raw) || containsControlOrNUL(raw) {
		return "", fmt.Errorf("argument %q contains invalid characters", field)
	}
	if strings.HasPrefix(raw, "-") || strings.HasPrefix(raw, ":") {
		return "", fmt.Errorf(`argument %q must not start with "-" or ":"`, field)
	}
	if strings.Contains(raw, `\`) {
		return "", fmt.Errorf("argument %q must not contain backslashes", field)
	}
	if err := workspace.ValidateRelative(raw); err != nil {
		return "", fmt.Errorf("argument %q must be a relative path within the workspace", field)
	}
	clean := filepath.ToSlash(filepath.Clean(raw))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("argument %q must stay within the workspace", field)
	}
	return clean, nil
}

func validateBranchOrRemoteName(raw, field string) error {
	if raw == "" {
		return fmt.Errorf("argument %q is required", field)
	}
	if !utf8.ValidString(raw) || containsControlOrNUL(raw) {
		return fmt.Errorf("argument %q contains invalid characters", field)
	}
	if strings.HasPrefix(raw, "-") || strings.HasPrefix(raw, "+") || strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") || strings.HasSuffix(raw, ".") {
		return fmt.Errorf("argument %q is not a valid git name", field)
	}
	if !strictRefNamePattern.MatchString(raw) {
		return fmt.Errorf("argument %q must match [A-Za-z0-9][A-Za-z0-9._/-]{0,127}", field)
	}
	if strings.Contains(raw, "..") || strings.Contains(raw, "//") || strings.Contains(raw, "@{") {
		return fmt.Errorf("argument %q contains a disallowed sequence", field)
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") || strings.HasSuffix(seg, ".lock") {
			return fmt.Errorf("argument %q contains a disallowed ref segment", field)
		}
	}
	return nil
}

func validateReadRef(raw, field string) error {
	if raw == "" {
		return fmt.Errorf("argument %q must not be empty", field)
	}
	if !utf8.ValidString(raw) || containsControlOrNUL(raw) {
		return fmt.Errorf("argument %q contains invalid characters", field)
	}
	if strings.HasPrefix(raw, "-") || strings.HasPrefix(raw, "+") {
		return fmt.Errorf(`argument %q must not start with "-" or "+"`, field)
	}
	if strings.ContainsAny(raw, " \t\r\n:?*[\\") || strings.Contains(raw, "..") || strings.Contains(raw, "@{") || strings.Contains(raw, "//") {
		return fmt.Errorf("argument %q contains disallowed characters", field)
	}
	base := raw
	if idx := strings.IndexAny(raw, "~^"); idx >= 0 {
		base = raw[:idx]
		suffix := raw[idx:]
		if !ancestrySuffixRe.MatchString(suffix) {
			return fmt.Errorf("argument %q has an invalid ancestry suffix", field)
		}
	}
	if base == "HEAD" || hexOIDPattern.MatchString(base) {
		return nil
	}
	return validateBranchOrRemoteName(base, field)
}

func validateCommitMessage(raw string) error {
	if raw == "" || len(raw) > maxCommitMessageBytes {
		return fmt.Errorf(`argument "message" must be between 1 and %d bytes`, maxCommitMessageBytes)
	}
	if !utf8.ValidString(raw) {
		return errors.New(`argument "message" must be valid UTF-8`)
	}
	if strings.ContainsRune(raw, '\x00') {
		return errors.New(`argument "message" must not contain NUL bytes`)
	}
	if strings.TrimSpace(raw) == "" {
		return errors.New(`argument "message" must not be blank`)
	}
	return nil
}

func containsControlOrNUL(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validateOptionalFolderArg(value map[string]any) error {
	raw, ok := value["folder"]
	if !ok {
		return nil
	}
	s, ok := raw.(string)
	if !ok || strings.TrimSpace(s) == "" || len(s) > 64 {
		return errors.New(`argument "folder" must be a non-empty string up to 64 bytes`)
	}
	return nil
}

func validateOptionalRepoPathArg(value map[string]any) error {
	raw, ok := value["repo_path"]
	if !ok {
		return nil
	}
	s, ok := raw.(string)
	if !ok || s == "" {
		return errors.New(`argument "repo_path" must be a non-empty string`)
	}
	return validateRepoPathSyntax(s)
}

func validateCommitPathspec(raw, field string) (string, error) {
	clean, err := validatePathspec(raw, field)
	if err != nil {
		return "", err
	}
	if clean == "." {
		return "", fmt.Errorf(`argument %q must name specific files, not "."`, field)
	}
	if strings.ContainsAny(raw, "*?[]:") {
		return "", fmt.Errorf("argument %q must not contain glob or pathspec magic characters", field)
	}
	return clean, nil
}

func validateOptionalCommitPathspecsArg(value map[string]any, key string, maxItems int) (int, error) {
	raw, ok := value[key]
	if !ok {
		return 0, nil
	}
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return 0, fmt.Errorf("argument %q must be a non-empty string array", key)
	}
	if len(items) > maxItems {
		return 0, fmt.Errorf("argument %q must contain at most %d paths", key, maxItems)
	}
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			return 0, fmt.Errorf("argument %q must contain only strings", key)
		}
		if _, err := validateCommitPathspec(s, key); err != nil {
			return 0, err
		}
	}
	return len(items), nil
}

func validateOptionalPathspecsArg(value map[string]any, key string, maxItems int) (int, error) {
	raw, ok := value[key]
	if !ok {
		return 0, nil
	}
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return 0, fmt.Errorf("argument %q must be a non-empty string array", key)
	}
	if len(items) > maxItems {
		return 0, fmt.Errorf("argument %q must contain at most %d paths", key, maxItems)
	}
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			return 0, fmt.Errorf("argument %q must contain only strings", key)
		}
		if _, err := validatePathspec(s, key); err != nil {
			return 0, err
		}
	}
	return len(items), nil
}

func validateOptionalBoundedIntArg(value map[string]any, key string, minVal, maxVal int64) error {
	if err := tools.ValidateOptionalInteger(value, key, minVal); err != nil {
		return err
	}
	raw, ok := value[key]
	if !ok {
		return nil
	}
	num, ok := raw.(json.Number)
	if !ok {
		return fmt.Errorf("argument %q must be an integer", key)
	}
	v, err := num.Int64()
	if err != nil || v > maxVal {
		return fmt.Errorf("argument %q must be at most %d", key, maxVal)
	}
	return nil
}

func validateGitStatusArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "repo_path", "include_untracked"); err != nil {
		return nil, err
	}
	if err := validateOptionalFolderArg(value); err != nil {
		return nil, err
	}
	if err := validateOptionalRepoPathArg(value); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "include_untracked"); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateGitDiffArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "repo_path", "staged", "base_ref", "head_ref", "paths", "max_bytes", "max_lines"); err != nil {
		return nil, err
	}
	if err := validateOptionalFolderArg(value); err != nil {
		return nil, err
	}
	if err := validateOptionalRepoPathArg(value); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "staged"); err != nil {
		return nil, err
	}
	staged, _ := value["staged"].(bool)
	_, hasBase := value["base_ref"]
	_, hasHead := value["head_ref"]
	if hasBase {
		s, ok := value["base_ref"].(string)
		if !ok {
			return nil, errors.New(`argument "base_ref" must be a string`)
		}
		if err := validateReadRef(s, "base_ref"); err != nil {
			return nil, err
		}
	}
	if hasHead {
		if !hasBase {
			return nil, errors.New(`argument "head_ref" requires "base_ref"`)
		}
		s, ok := value["head_ref"].(string)
		if !ok {
			return nil, errors.New(`argument "head_ref" must be a string`)
		}
		if err := validateReadRef(s, "head_ref"); err != nil {
			return nil, err
		}
	}
	if staged && (hasBase || hasHead) {
		return nil, errors.New(`argument "staged" cannot be combined with "base_ref" or "head_ref"`)
	}
	if _, err := validateOptionalPathspecsArg(value, "paths", maxDiffPaths); err != nil {
		return nil, err
	}
	if err := validateOptionalBoundedIntArg(value, "max_bytes", 1, hardMaxDiffBytes); err != nil {
		return nil, err
	}
	if err := validateOptionalBoundedIntArg(value, "max_lines", 1, hardMaxDiffLines); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateGitLogArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "repo_path", "ref", "limit", "path"); err != nil {
		return nil, err
	}
	if err := validateOptionalFolderArg(value); err != nil {
		return nil, err
	}
	if err := validateOptionalRepoPathArg(value); err != nil {
		return nil, err
	}
	if rawRef, ok := value["ref"]; ok {
		s, ok := rawRef.(string)
		if !ok {
			return nil, errors.New(`argument "ref" must be a string`)
		}
		if err := validateReadRef(s, "ref"); err != nil {
			return nil, err
		}
	}
	if err := validateOptionalBoundedIntArg(value, "limit", 1, hardMaxLogEntries); err != nil {
		return nil, err
	}
	if rawPath, ok := value["path"]; ok {
		s, ok := rawPath.(string)
		if !ok {
			return nil, errors.New(`argument "path" must be a string`)
		}
		if _, err := validatePathspec(s, "path"); err != nil {
			return nil, err
		}
	}
	return json.Marshal(value)
}

func validateGitBranchArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "repo_path", "action", "name", "from_ref"); err != nil {
		return nil, err
	}
	if err := validateOptionalFolderArg(value); err != nil {
		return nil, err
	}
	if err := validateOptionalRepoPathArg(value); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "action"); err != nil {
		return nil, err
	}
	action, _ := value["action"].(string)
	if action != "create" && action != "checkout" {
		return nil, errors.New(`argument "action" must be "create" or "checkout"`)
	}
	if err := tools.ValidateString(value, "name"); err != nil {
		return nil, err
	}
	name, _ := value["name"].(string)
	if err := validateBranchOrRemoteName(name, "name"); err != nil {
		return nil, err
	}
	if rawFrom, ok := value["from_ref"]; ok {
		if action != "create" {
			return nil, errors.New(`argument "from_ref" is valid only when action is "create"`)
		}
		s, ok := rawFrom.(string)
		if !ok {
			return nil, errors.New(`argument "from_ref" must be a string`)
		}
		if err := validateReadRef(s, "from_ref"); err != nil {
			return nil, err
		}
	}
	return json.Marshal(value)
}

func validateGitCommitArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "repo_path", "message", "paths", "staged_only"); err != nil {
		return nil, err
	}
	if err := validateOptionalFolderArg(value); err != nil {
		return nil, err
	}
	if err := validateOptionalRepoPathArg(value); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "message"); err != nil {
		return nil, err
	}
	msg, _ := value["message"].(string)
	if err := validateCommitMessage(msg); err != nil {
		return nil, err
	}
	pathCount, err := validateOptionalCommitPathspecsArg(value, "paths", maxCommitPaths)
	if err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "staged_only"); err != nil {
		return nil, err
	}
	stagedOnly, _ := value["staged_only"].(bool)
	hasPaths := pathCount > 0
	if hasPaths == stagedOnly {
		return nil, errors.New(`exactly one of "paths" or "staged_only": true must be provided`)
	}
	return json.Marshal(value)
}

func validateGitPushArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "repo_path", "remote", "branch", "set_upstream"); err != nil {
		return nil, err
	}
	if err := validateOptionalFolderArg(value); err != nil {
		return nil, err
	}
	if err := validateOptionalRepoPathArg(value); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "remote"); err != nil {
		return nil, err
	}
	remote, _ := value["remote"].(string)
	if err := validateBranchOrRemoteName(remote, "remote"); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "branch"); err != nil {
		return nil, err
	}
	branch, _ := value["branch"].(string)
	if err := validateBranchOrRemoteName(branch, "branch"); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "set_upstream"); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}
