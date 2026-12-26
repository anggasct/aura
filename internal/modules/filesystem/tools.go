package filesystem

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/vision"
)

const (
	ReadFileToolName     = "read_file"
	WriteFileToolName    = "write_file"
	EditFileToolName     = "edit_file"
	MultiEditToolName    = "multi_edit"
	DeleteFileToolName   = "delete_file"
	MoveFileToolName     = "move_file"
	ListDirToolName      = "list_dir"
	GrepSearchToolName   = "grep_search"
	FindFilesToolName    = "find_files"
	InspectImageToolName = "inspect_image"

	maxArtifactIDLength = 128

	maxGrepPatternBytes = 512
	maxGlobPatternBytes = 128
	maxGrepMatches      = 500
	defaultGrepMatches  = 100
	maxFindDepth        = 32
	defaultFindDepth    = 16
	maxFindResults      = 500
	defaultFindResults  = 200
	maxMultiEdits       = 50
)

func ToolDefinitions() []tools.Definition {
	return []tools.Definition{
		{
			Name:                 ReadFileToolName,
			Version:              tools.Version,
			Description:          "Read a file in the workspace with optional start_line, end_line, and max_bytes limits.",
			Schema:               []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/read_file/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1},"start_line":{"type":"integer","minimum":1},"end_line":{"type":"integer","minimum":1},"max_bytes":{"type":"integer","minimum":1}},"required":["path"],"additionalProperties":false}`),
			RequiredCapabilities: []string{"workspace-read"},
			ReadCache:            &tools.ReadCachePolicy{Cacheable: true, Domain: "workspace", DefaultTTL: 15 * time.Second},
			Validator:            validateReadFile,
		},
		{
			Name:                    WriteFileToolName,
			Version:                 tools.Version,
			Description:             "Create, overwrite, or append to a file in the workspace. Prefer edit_file for targeted changes to existing files.",
			Schema:                  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/write_file/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1},"content":{"type":"string","minLength":1},"overwrite":{"type":"boolean"},"append":{"type":"boolean"}},"required":["path","content"],"additionalProperties":false}`),
			RequiredCapabilities:    []string{"workspace-write"},
			Effectful:               true,
			StateChanging:           true,
			ExactDisplay:            true,
			SafetyGroup:             tools.SafetyGroupExternalFiles,
			Display:                 []string{"folder", "path", "overwrite", "append", "content"},
			InvalidatesCacheDomains: []string{"workspace"},
			Validator:               validateWriteFile,
		},
		{
			Name:                    EditFileToolName,
			Version:                 tools.Version,
			Description:             "Replace an exact target substring in a workspace file with replacement, optionally scoped by start_line/end_line or replace_all.",
			Schema:                  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/edit_file/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1},"target":{"type":"string","minLength":1},"replacement":{"type":"string"},"start_line":{"type":"integer","minimum":1},"end_line":{"type":"integer","minimum":1},"replace_all":{"type":"boolean"}},"required":["path","target","replacement"],"additionalProperties":false}`),
			RequiredCapabilities:    []string{"workspace-write"},
			Effectful:               true,
			StateChanging:           true,
			ExactDisplay:            true,
			SafetyGroup:             tools.SafetyGroupExternalFiles,
			Display:                 []string{"folder", "path", "replace_all", "start_line", "end_line", "target", "replacement"},
			InvalidatesCacheDomains: []string{"workspace"},
			Validator:               validateEditFile,
		},
		{
			Name:                    MultiEditToolName,
			Version:                 tools.Version,
			Description:             "Atomically validate and apply multiple exact text replacements across one or more workspace files in a single call. All edits are verified before any file is written; if any edit fails, zero files are modified.",
			Schema:                  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/multi_edit/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"edits":{"type":"array","minItems":1,"maxItems":50,"items":{"type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1},"target":{"type":"string","minLength":1},"replacement":{"type":"string"},"start_line":{"type":"integer","minimum":1},"end_line":{"type":"integer","minimum":1},"replace_all":{"type":"boolean"}},"required":["path","target","replacement"],"additionalProperties":false}}},"required":["edits"],"additionalProperties":false}`),
			RequiredCapabilities:    []string{"workspace-write"},
			Effectful:               true,
			StateChanging:           true,
			ExactDisplay:            true,
			SafetyGroup:             tools.SafetyGroupExternalFiles,
			Display:                 []string{"folder", "edits"},
			InvalidatesCacheDomains: []string{"workspace"},
			Validator:               validateMultiEdit,
		},
		{
			Name:                    DeleteFileToolName,
			Version:                 tools.Version,
			Description:             "Delete a single regular file in the workspace. Refuses directories and symlinks.",
			Schema:                  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/delete_file/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1}},"required":["path"],"additionalProperties":false}`),
			RequiredCapabilities:    []string{"workspace-write"},
			RequiresApproval:        true,
			Effectful:               true,
			StateChanging:           true,
			ExactDisplay:            true,
			SafetyGroup:             tools.SafetyGroupDeletion,
			Display:                 []string{"folder", "path"},
			InvalidatesCacheDomains: []string{"workspace"},
			Validator:               validateDeleteFile,
		},
		{
			Name:                    MoveFileToolName,
			Version:                 tools.Version,
			Description:             "Move or rename a file or directory within the workspace. Refuses overwriting an existing destination unless overwrite is true.",
			Schema:                  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/move_file/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"source":{"type":"string","minLength":1},"destination":{"type":"string","minLength":1},"overwrite":{"type":"boolean"}},"required":["source","destination"],"additionalProperties":false}`),
			RequiredCapabilities:    []string{"workspace-write"},
			Effectful:               true,
			StateChanging:           true,
			ExactDisplay:            true,
			SafetyGroup:             tools.SafetyGroupExternalFiles,
			Display:                 []string{"folder", "source", "destination", "overwrite"},
			InvalidatesCacheDomains: []string{"workspace"},
			Validator:               validateMoveFile,
		},
		{
			Name:                 ListDirToolName,
			Version:              tools.Version,
			Description:          "List entries in a workspace directory, optionally recursively.",
			Schema:               []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/list_dir/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1},"recursive":{"type":"boolean"}},"required":["path"],"additionalProperties":false}`),
			RequiredCapabilities: []string{"workspace-read"},
			ReadCache:            &tools.ReadCachePolicy{Cacheable: true, Domain: "workspace", DefaultTTL: 15 * time.Second},
			Validator:            validateListDir,
		},
		{
			Name:                 GrepSearchToolName,
			Version:              tools.Version,
			Description:          "Search text or regex patterns across workspace files with optional path, glob include, case_sensitive, respect_gitignore (default true), and max_matches filters.",
			Schema:               []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/grep_search/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1},"pattern":{"type":"string","minLength":1,"maxLength":512},"regex":{"type":"boolean"},"case_sensitive":{"type":"boolean"},"include":{"type":"string","minLength":1,"maxLength":128},"max_matches":{"type":"integer","minimum":1,"maximum":500},"respect_gitignore":{"type":"boolean"}},"required":["pattern"],"additionalProperties":false}`),
			RequiredCapabilities: []string{"workspace-read"},
			ReadCache:            &tools.ReadCachePolicy{Cacheable: true, Domain: "workspace", DefaultTTL: 15 * time.Second},
			Validator:            validateGrepSearch,
		},
		{
			Name:                 FindFilesToolName,
			Version:              tools.Version,
			Description:          "Find workspace files by optional path, glob pattern, max_depth, max_results, and respect_gitignore (default true).",
			Schema:               []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/find_files/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1},"pattern":{"type":"string","minLength":1,"maxLength":128},"max_depth":{"type":"integer","minimum":0,"maximum":32},"max_results":{"type":"integer","minimum":1,"maximum":500},"respect_gitignore":{"type":"boolean"}},"additionalProperties":false}`),
			RequiredCapabilities: []string{"workspace-read"},
			ReadCache:            &tools.ReadCachePolicy{Cacheable: true, Domain: "workspace", DefaultTTL: 15 * time.Second},
			Validator:            validateFindFiles,
		},
		{
			Name:                 InspectImageToolName,
			Version:              tools.Version,
			Description:          "Inspect a local image file in the workspace or a current-session artifact using vision. Validates format and strips metadata before attaching it to the turn.",
			Schema:               []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/inspect_image/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1},"artifact_id":{"type":"string","minLength":1,"maxLength":128},"detail":{"type":"string","enum":["auto","low","high"]}},"additionalProperties":false}`),
			RequiredCapabilities: []string{"workspace-read"},
			UntrustedOutput:      true,
			Validator:            validateInspectImage,
		},
	}
}

func ToolRules() []approval.Rule {
	definitions := ToolDefinitions()
	rules := make([]approval.Rule, len(definitions))
	for i := range definitions {
		rules[i] = toolbroker.DefaultRule(&definitions[i])
	}
	return rules
}

func ToolRegistrations(adapters map[string]toolbroker.Adapter) []toolbroker.ToolRegistration {
	if len(adapters) == 0 {
		return nil
	}
	definitions := ToolDefinitions()
	registrations := make([]toolbroker.ToolRegistration, 0, len(definitions))
	for i := range definitions {
		definition := definitions[i]
		adapter, ok := adapters[definition.Key()]
		if !ok || adapter == nil {
			continue
		}
		registrations = append(registrations, toolbroker.ToolRegistration{
			Definition: definition,
			Adapter:    adapter,
			Rule:       toolbroker.DefaultRule(&definition),
		})
	}
	return registrations
}

type toolProvider struct {
	adapters map[string]toolbroker.Adapter
}

func NewToolProvider(adapters map[string]toolbroker.Adapter) toolbroker.ToolProvider {
	return &toolProvider{adapters: adapters}
}

func (p *toolProvider) Tools() []toolbroker.ToolRegistration {
	if p == nil {
		return nil
	}
	return ToolRegistrations(p.adapters)
}

func validateReadFile(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "path", "start_line", "end_line", "max_bytes"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "folder", 64); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "path"); err != nil {
		return nil, err
	}
	if err := validateOptionalLineRange(value); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalInteger(value, "max_bytes", 1); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateWriteFile(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "path", "content", "overwrite", "append"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "folder", 64); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "path"); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "content"); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "overwrite"); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "append"); err != nil {
		return nil, err
	}
	overwrite, _ := value["overwrite"].(bool)
	appendMode, _ := value["append"].(bool)
	if overwrite && appendMode {
		return nil, errors.New(`arguments "overwrite" and "append" cannot both be true`)
	}
	return json.Marshal(value)
}

func validateEditEntry(value map[string]any) error {
	if err := tools.RejectUnknown(value, "folder", "path", "target", "replacement", "start_line", "end_line", "replace_all"); err != nil {
		return err
	}
	if err := validateOptionalNonEmptyString(value, "folder", 64); err != nil {
		return err
	}
	if err := tools.ValidateString(value, "path"); err != nil {
		return err
	}
	if err := tools.ValidateString(value, "target"); err != nil {
		return err
	}
	rawReplacement, ok := value["replacement"]
	if !ok {
		return errors.New(`argument "replacement" is required`)
	}
	if _, ok := rawReplacement.(string); !ok {
		return errors.New(`argument "replacement" must be a string`)
	}
	if err := validateOptionalLineRange(value); err != nil {
		return err
	}
	return tools.ValidateOptionalBool(value, "replace_all")
}

func validateEditFile(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := validateEditEntry(value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateMultiEdit(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "edits"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "folder", 64); err != nil {
		return nil, err
	}
	rawEdits, ok := value["edits"]
	if !ok {
		return nil, errors.New(`argument "edits" is required`)
	}
	list, ok := rawEdits.([]any)
	if !ok || len(list) == 0 {
		return nil, errors.New(`argument "edits" must be a non-empty array`)
	}
	if len(list) > maxMultiEdits {
		return nil, fmt.Errorf(`argument "edits" must contain at most %d items`, maxMultiEdits)
	}
	for i, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("edits[%d] must be an object", i)
		}
		if err := validateEditEntry(entry); err != nil {
			return nil, fmt.Errorf("edits[%d]: %w", i, err)
		}
	}
	return json.Marshal(value)
}

func validateDeleteFile(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "path"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "folder", 64); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "path"); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateMoveFile(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "source", "destination", "overwrite"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "folder", 64); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "source"); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "destination"); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "overwrite"); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateListDir(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "path", "recursive"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "folder", 64); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "path"); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "recursive"); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateGrepSearch(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "path", "pattern", "regex", "case_sensitive", "include", "max_matches", "respect_gitignore"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "folder", 64); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "path", 0); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "pattern"); err != nil {
		return nil, err
	}
	pattern, ok := value["pattern"].(string)
	if !ok || len(pattern) > maxGrepPatternBytes {
		return nil, fmt.Errorf(`argument "pattern" must be at most %d bytes`, maxGrepPatternBytes)
	}
	if err := tools.ValidateOptionalBool(value, "regex"); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "case_sensitive"); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "respect_gitignore"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "include", maxGlobPatternBytes); err != nil {
		return nil, err
	}
	if err := validateOptionalBoundedInteger(value, "max_matches", 1, maxGrepMatches); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateFindFiles(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "path", "pattern", "max_depth", "max_results", "respect_gitignore"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "folder", 64); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "path", 0); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "pattern", maxGlobPatternBytes); err != nil {
		return nil, err
	}
	if err := validateOptionalBoundedInteger(value, "max_depth", 0, maxFindDepth); err != nil {
		return nil, err
	}
	if err := validateOptionalBoundedInteger(value, "max_results", 1, maxFindResults); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "respect_gitignore"); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateOptionalLineRange(value map[string]any) error {
	if err := tools.ValidateOptionalInteger(value, "start_line", 1); err != nil {
		return err
	}
	if err := tools.ValidateOptionalInteger(value, "end_line", 1); err != nil {
		return err
	}
	rawStart, hasStart := value["start_line"]
	rawEnd, hasEnd := value["end_line"]
	if hasStart && hasEnd {
		startNum, ok := rawStart.(json.Number)
		if !ok {
			return errors.New(`argument "start_line" must be an integer`)
		}
		start, err := startNum.Int64()
		if err != nil {
			return errors.New(`argument "start_line" must be an integer`)
		}
		endNum, ok := rawEnd.(json.Number)
		if !ok {
			return errors.New(`argument "end_line" must be an integer`)
		}
		end, err := endNum.Int64()
		if err != nil {
			return errors.New(`argument "end_line" must be an integer`)
		}
		if end < start {
			return errors.New(`argument "end_line" must be greater than or equal to "start_line"`)
		}
	}
	return nil
}

func validateOptionalNonEmptyString(value map[string]any, key string, maxBytes int) error {
	raw, ok := value[key]
	if !ok {
		return nil
	}
	s, ok := raw.(string)
	if !ok || s == "" {
		return fmt.Errorf("argument %q must be a non-empty string", key)
	}
	if maxBytes > 0 && len(s) > maxBytes {
		return fmt.Errorf("argument %q must be at most %d bytes", key, maxBytes)
	}
	return nil
}

func validateOptionalBoundedInteger(value map[string]any, key string, minimum, maximum int64) error {
	if err := tools.ValidateOptionalInteger(value, key, minimum); err != nil {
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
	if err != nil || v > maximum {
		return fmt.Errorf("argument %q must be at most %d", key, maximum)
	}
	return nil
}

func validateInspectImage(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "path", "artifact_id", "detail"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyString(value, "folder", 64); err != nil {
		return nil, err
	}
	_, hasPath := value["path"]
	_, hasArtifact := value["artifact_id"]
	if hasPath == hasArtifact {
		return nil, errors.New(`exactly one of "path" or "artifact_id" is required`)
	}
	if hasPath {
		if err := tools.ValidateString(value, "path"); err != nil {
			return nil, err
		}
	}
	if hasArtifact {
		if err := tools.ValidateString(value, "artifact_id"); err != nil {
			return nil, err
		}
		artifactID, _ := value["artifact_id"].(string)
		if !isValidArtifactID(artifactID) {
			return nil, errors.New(`argument "artifact_id" must match ^[A-Za-z0-9_-]{1,128}$`)
		}
	}
	if rawDetail, ok := value["detail"]; ok {
		detail, ok := rawDetail.(string)
		if !ok || !vision.ValidDetail(detail) {
			return nil, errors.New(`argument "detail" must be one of "auto", "low", or "high"`)
		}
	}
	return json.Marshal(value)
}

func isValidArtifactID(s string) bool {
	if s == "" || len(s) > maxArtifactIDLength {
		return false
	}
	for i := range s {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}
