package coding

import (
	"context"
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	ReadFileToolName = tools.RepoReadFileToolName
	ListDirToolName  = tools.RepoListDirToolName
	GrepToolName     = tools.RepoGrepToolName
	FindToolName     = tools.RepoFindToolName
)

func ToolDefinitions() []tools.Definition {
	return []tools.Definition{
		{
			Name:            ReadFileToolName,
			Version:         tools.Version,
			Schema:          []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/repo_read_file/v1","type":"object","properties":{"repo":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1,"maxLength":1024},"start_line":{"type":"integer","minimum":1},"end_line":{"type":"integer","minimum":1},"max_bytes":{"type":"integer","minimum":1}},"required":["repo","path"],"additionalProperties":false}`),
			UntrustedOutput: true,
			Description:     "Read a bounded UTF-8 text file or line range from a mapped read-only repository.",
			Validator:       validateReadFileArgs,
		},
		{
			Name:            ListDirToolName,
			Version:         tools.Version,
			Schema:          []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/repo_list_dir/v1","type":"object","properties":{"repo":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1,"maxLength":1024},"max_entries":{"type":"integer","minimum":1}},"required":["repo"],"additionalProperties":false}`),
			UntrustedOutput: true,
			Description:     "List a single directory in a mapped read-only repository.",
			Validator:       validateListDirArgs,
		},
		{
			Name:            GrepToolName,
			Version:         tools.Version,
			Schema:          []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/repo_grep_search/v1","type":"object","properties":{"repo":{"type":"string","minLength":1,"maxLength":64},"query":{"type":"string","minLength":1,"maxLength":256},"path":{"type":"string","minLength":1,"maxLength":1024},"regex":{"type":"boolean"},"case_sensitive":{"type":"boolean"},"include":{"type":"string","minLength":1,"maxLength":128},"max_matches":{"type":"integer","minimum":1}},"required":["repo","query"],"additionalProperties":false}`),
			UntrustedOutput: true,
			Description:     "Search text or regular expressions inside a mapped read-only repository.",
			Validator:       validateGrepArgs,
		},
		{
			Name:            FindToolName,
			Version:         tools.Version,
			Schema:          []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/repo_find_files/v1","type":"object","properties":{"repo":{"type":"string","minLength":1,"maxLength":64},"path":{"type":"string","minLength":1,"maxLength":1024},"pattern":{"type":"string","minLength":1,"maxLength":128},"max_depth":{"type":"integer","minimum":1,"maximum":20},"max_results":{"type":"integer","minimum":1}},"required":["repo"],"additionalProperties":false}`),
			UntrustedOutput: true,
			Description:     "Find files by path or glob pattern inside a mapped read-only repository.",
			Validator:       validateFindFilesArgs,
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

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil {
		return nil
	}
	adapters := map[string]toolbroker.Adapter{
		ReadFileToolName + "@" + tools.Version: m.handleReadFile,
		ListDirToolName + "@" + tools.Version:  m.handleListDir,
		GrepToolName + "@" + tools.Version:     m.handleGrep,
		FindToolName + "@" + tools.Version:     m.handleFindFiles,
	}
	return ToolRegistrations(adapters)
}

func (m *Module) handleReadFile(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var params ReadFileParams
	if err := json.Unmarshal(req.Arguments, &params); err != nil {
		return toolbroker.ToolResult{}, fault.New(toolbroker.ResultInvalidArgument, "invalid repo_read_file arguments")
	}
	repo, err := m.resolveRepoForAgent(req, params.Repo)
	if err != nil {
		return toolbroker.ToolResult{}, mapBrokerError(err)
	}
	result, err := m.readFile(ctx, repo, &params)
	if err != nil {
		return toolbroker.ToolResult{}, mapBrokerError(err)
	}
	return marshalResult(result)
}

func (m *Module) handleListDir(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var params ListDirParams
	if err := json.Unmarshal(req.Arguments, &params); err != nil {
		return toolbroker.ToolResult{}, fault.New(toolbroker.ResultInvalidArgument, "invalid repo_list_dir arguments")
	}
	repo, err := m.resolveRepoForAgent(req, params.Repo)
	if err != nil {
		return toolbroker.ToolResult{}, mapBrokerError(err)
	}
	result, err := m.listDir(ctx, repo, &params)
	if err != nil {
		return toolbroker.ToolResult{}, mapBrokerError(err)
	}
	return marshalResult(result)
}

func (m *Module) handleGrep(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var params GrepParams
	if err := json.Unmarshal(req.Arguments, &params); err != nil {
		return toolbroker.ToolResult{}, fault.New(toolbroker.ResultInvalidArgument, "invalid repo_grep_search arguments")
	}
	repo, err := m.resolveRepoForAgent(req, params.Repo)
	if err != nil {
		return toolbroker.ToolResult{}, mapBrokerError(err)
	}
	result, err := m.grepSearch(ctx, repo, &params)
	if err != nil {
		return toolbroker.ToolResult{}, mapBrokerError(err)
	}
	return marshalResult(result)
}

func (m *Module) handleFindFiles(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var params FindFilesParams
	if err := json.Unmarshal(req.Arguments, &params); err != nil {
		return toolbroker.ToolResult{}, fault.New(toolbroker.ResultInvalidArgument, "invalid repo_find_files arguments")
	}
	repo, err := m.resolveRepoForAgent(req, params.Repo)
	if err != nil {
		return toolbroker.ToolResult{}, mapBrokerError(err)
	}
	result, err := m.findFiles(ctx, repo, &params)
	if err != nil {
		return toolbroker.ToolResult{}, mapBrokerError(err)
	}
	return marshalResult(result)
}

func marshalResult(value any) (toolbroker.ToolResult, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return toolbroker.ToolResult{}, fault.New(toolbroker.ResultExecutionFailed, "failed to encode tool result")
	}
	return toolbroker.ToolResult{Output: raw, Untrusted: true}, nil
}

func mapBrokerError(err error) error {
	code, ok := fault.CodeOf[ErrorCode](err)
	if !ok {
		return fault.New(toolbroker.ResultExecutionFailed, err.Error())
	}
	detail := err.Error()
	switch code {
	case ErrorCodeInvalidArgument:
		return fault.New(toolbroker.ResultInvalidArgument, detail)
	case ErrorCodeAccessDenied:
		return fault.New(toolbroker.ResultToolTierDenied, detail)
	case ErrorCodePolicyDenied:
		return fault.New(toolbroker.ResultPolicyDenied, detail)
	case ErrorCodeUnavailable:
		return fault.New(toolbroker.ResultCapabilityUnavailable, detail)
	case ErrorCodeTimeout:
		return fault.New(toolbroker.ResultDeadlineExceeded, detail)
	default:
		return fault.New(toolbroker.ResultExecutionFailed, detail)
	}
}

func validateBoundedString(value map[string]any, key string, required bool, maxLen int) error {
	raw, exists := value[key]
	if !exists {
		if required {
			return errorf(ErrorCodeInvalidArgument, "%s must be a non-empty string", key)
		}
		return nil
	}
	text, ok := raw.(string)
	if !ok || text == "" || len(text) > maxLen {
		return errorf(ErrorCodeInvalidArgument, "%s must be a non-empty string within length bounds", key)
	}
	return nil
}

func validatePositiveInt(value map[string]any, key string, maxVal int64) error {
	if err := tools.ValidateOptionalInteger(value, key, 1); err != nil {
		return err
	}
	raw, exists := value[key]
	if !exists || maxVal <= 0 {
		return nil
	}
	num, ok := raw.(json.Number)
	if !ok {
		return errorf(ErrorCodeInvalidArgument, "%s must be an integer", key)
	}
	parsed, err := num.Int64()
	if err != nil || parsed > maxVal {
		return errorf(ErrorCodeInvalidArgument, "%s exceeds maximum allowed value", key)
	}
	return nil
}

func validateReadFileArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "repo", "path", "start_line", "end_line", "max_bytes"); err != nil {
		return nil, err
	}
	if err := validateBoundedString(value, "repo", true, 64); err != nil {
		return nil, err
	}
	if err := validateBoundedString(value, "path", true, 1024); err != nil {
		return nil, err
	}
	if err := validatePositiveInt(value, "start_line", 0); err != nil {
		return nil, err
	}
	if err := validatePositiveInt(value, "end_line", 0); err != nil {
		return nil, err
	}
	if err := validatePositiveInt(value, "max_bytes", 0); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateListDirArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "repo", "path", "max_entries"); err != nil {
		return nil, err
	}
	if err := validateBoundedString(value, "repo", true, 64); err != nil {
		return nil, err
	}
	if err := validateBoundedString(value, "path", false, 1024); err != nil {
		return nil, err
	}
	if err := validatePositiveInt(value, "max_entries", 0); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateGrepArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "repo", "query", "path", "regex", "case_sensitive", "include", "max_matches"); err != nil {
		return nil, err
	}
	if err := validateBoundedString(value, "repo", true, 64); err != nil {
		return nil, err
	}
	if err := validateBoundedString(value, "query", true, 256); err != nil {
		return nil, err
	}
	if err := validateBoundedString(value, "path", false, 1024); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "regex"); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "case_sensitive"); err != nil {
		return nil, err
	}
	if err := validateBoundedString(value, "include", false, 128); err != nil {
		return nil, err
	}
	if err := validatePositiveInt(value, "max_matches", 0); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateFindFilesArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "repo", "path", "pattern", "max_depth", "max_results"); err != nil {
		return nil, err
	}
	if err := validateBoundedString(value, "repo", true, 64); err != nil {
		return nil, err
	}
	if err := validateBoundedString(value, "path", false, 1024); err != nil {
		return nil, err
	}
	if err := validateBoundedString(value, "pattern", false, 128); err != nil {
		return nil, err
	}
	if err := validatePositiveInt(value, "max_depth", maxFindMaxDepth); err != nil {
		return nil, err
	}
	if err := validatePositiveInt(value, "max_results", 0); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}
