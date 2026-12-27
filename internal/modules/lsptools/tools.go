package lsptools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

const LSPQueryToolName = "lsp_query"

func ToolDefinition() tools.Definition {
	return tools.Definition{
		Name:                 LSPQueryToolName,
		Version:              tools.Version,
		Description:          "Query a reviewed language server for diagnostics, definition, references, or symbols. Language profile is auto-detected from file extension when omitted. Pass workspace as a subdirectory or (in owner unconfined mode) an absolute project root; omitting workspace with an absolute file path in unconfined mode infers the nearest project root. Read-only.",
		Schema:               []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/lsp_query/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"operation":{"type":"string","enum":["diagnostics","definition","references","symbols"]},"profile":{"type":"string","minLength":1},"workspace":{"type":"string","minLength":1,"description":"Workspace root directory (relative subdirectory or absolute project root in owner unconfined mode)."},"file":{"type":"string","minLength":1},"line":{"type":"integer","minimum":1},"column":{"type":"integer","minimum":1},"symbol":{"type":"string","maxLength":256},"max_results":{"type":"integer","minimum":1,"maximum":500}},"required":["operation"],"additionalProperties":false}`),
		RequiredCapabilities: []string{"exec-linux", "workspace-read"},
		UntrustedOutput:      true,
		Validator:            validateLSPQueryArgs,
	}
}

func ToolRule() approval.Rule {
	def := ToolDefinition()
	return toolbroker.DefaultRule(&def)
}

type toolProvider struct {
	manager *Manager
}

func NewToolProvider(manager *Manager) toolbroker.ToolProvider {
	return &toolProvider{manager: manager}
}

func (p *toolProvider) Tools() []toolbroker.ToolRegistration {
	def := ToolDefinition()
	return []toolbroker.ToolRegistration{
		{
			Definition: def,
			Adapter:    p.execute,
			Rule:       toolbroker.DefaultRule(&def),
		},
	}
}

func (p *toolProvider) execute(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if p == nil || p.manager == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "LSP tools are not enabled")
	}
	if req == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "tool request must not be nil")
	}
	var q QueryRequest
	if err := json.Unmarshal(req.Arguments, &q); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid lsp_query arguments")
	}
	q.OwnerID = req.PrincipalID
	q.SessionID = req.SessionID
	q.PrincipalClass = req.PrincipalClass
	q.Origin = req.Origin
	if req.Delegation != nil {
		if strings.TrimSpace(req.Delegation.WorkspaceRoot) != "" {
			q.DelegatedWorkspace = req.Delegation.WorkspaceRoot
		} else if strings.TrimSpace(req.Delegation.ConfinedWorkDir) != "" {
			folder, _, fErr := toolbroker.ResolveStationFolder(req, q.Folder, cmp.Or(q.Workspace, q.File))
			if fErr != nil {
				return toolbroker.ToolResult{}, fErr
			}
			q.DelegatedWorkspace = folder.RootPath
			if filepath.IsAbs(q.Workspace) {
				relWS, rErr := toolbroker.RelativePathInFolder(folder.RootPath, q.Workspace)
				if rErr != nil {
					return toolbroker.ToolResult{}, rErr
				}
				q.Workspace = relWS
			}
			if filepath.IsAbs(q.File) {
				relFile, rErr := toolbroker.RelativePathInFolder(folder.RootPath, q.File)
				if rErr != nil {
					return toolbroker.ToolResult{}, rErr
				}
				q.File = relFile
			}
		}
	}
	if strings.TrimSpace(q.DelegatedWorkspace) == "" {
		if req.ExecutionTarget != nil {
			if req.ExecutionTarget.HasProject() && !req.ExecutionTarget.HasFolders() {
				return toolbroker.ToolResult{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "project has no attached workspace folders"))
			}
			if req.ExecutionTarget.HasFolders() {
				folder, _, fErr := toolbroker.ResolveStationFolder(req, q.Folder, cmp.Or(q.Workspace, q.File))
				if fErr != nil {
					return toolbroker.ToolResult{}, fErr
				}
				q.DelegatedWorkspace = folder.RootPath
				if filepath.IsAbs(q.Workspace) {
					relWS, rErr := toolbroker.RelativePathInFolder(folder.RootPath, q.Workspace)
					if rErr != nil {
						return toolbroker.ToolResult{}, rErr
					}
					q.Workspace = relWS
				}
				if filepath.IsAbs(q.File) {
					relFile, rErr := toolbroker.RelativePathInFolder(folder.RootPath, q.File)
					if rErr != nil {
						return toolbroker.ToolResult{}, rErr
					}
					q.File = relFile
				}
			} else if strings.TrimSpace(p.manager.workspace) == "" {
				return toolbroker.ToolResult{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "lsp_query requires a project with an attached folder"))
			}
		} else if strings.TrimSpace(p.manager.workspace) == "" {
			return toolbroker.ToolResult{}, toolbroker.NotPerformed(toolbroker.ErrorCodeProjectNoWorkspace, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "lsp_query requires a project with an attached folder"))
		}
	}
	res, err := p.manager.Query(ctx, &q)
	if err != nil {
		return toolbroker.ToolResult{}, mapLSPError(err)
	}
	out, err := json.Marshal(res)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return toolbroker.ToolResult{
		Class:     toolbroker.ResultOK,
		Untrusted: true,
		Output:    out,
	}, nil
}

func mapLSPError(err error) error {
	switch {
	case fault.HasCode(err, ErrorCodeInvalidArgument):
		return toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", err.Error())
	case fault.HasCode(err, ErrorCodePolicyDenied), fault.HasCode(err, ErrorCodeResultInvalid), fault.HasCode(err, ErrorCodeResultTooLarge):
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", err.Error())
	case fault.HasCode(err, ErrorCodeCapabilityUnavailable):
		return toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "%s", err.Error())
	case fault.HasCode(err, ErrorCodeRequestTimeout):
		return toolbroker.Errorf(toolbroker.ResultDeadlineExceeded, "%s", err.Error())
	default:
		return toolbroker.Errorf(toolbroker.ResultExecutionFailed, "%s", err.Error())
	}
}

func validateLSPQueryArgs(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "operation", "profile", "workspace", "file", "line", "column", "symbol", "max_results"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyStr(value, "folder"); err != nil {
		return nil, err
	}
	if rawFolder, ok := value["folder"]; ok {
		if s, ok := rawFolder.(string); ok && len(s) > 64 {
			return nil, errors.New(`argument "folder" must be at most 64 bytes`)
		}
	}
	if err := tools.ValidateString(value, "operation"); err != nil {
		return nil, err
	}
	op, _ := value["operation"].(string)
	switch op {
	case OpDiagnostics, OpDefinition, OpReferences, OpSymbols:
	default:
		return nil, errors.New(`argument "operation" must be diagnostics, definition, references, or symbols`)
	}
	if err := validateOptionalNonEmptyStr(value, "profile"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyStr(value, "workspace"); err != nil {
		return nil, err
	}
	if err := validateOptionalNonEmptyStr(value, "file"); err != nil {
		return nil, err
	}
	if rawSym, ok := value["symbol"]; ok {
		s, ok := rawSym.(string)
		if !ok || len(s) > maxSymbolNameRunes {
			return nil, fmt.Errorf(`argument "symbol" must be a string of at most %d bytes`, maxSymbolNameRunes)
		}
	}
	if err := tools.ValidateOptionalInteger(value, "line", 1); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalInteger(value, "column", 1); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalInteger(value, "max_results", MinMaxResults); err != nil {
		return nil, err
	}
	if rawMax, ok := value["max_results"]; ok {
		if num, ok := rawMax.(json.Number); ok {
			if v, err := num.Int64(); err != nil || v > MaxMaxResults {
				return nil, fmt.Errorf(`argument "max_results" must be at most %d`, MaxMaxResults)
			}
		}
	}
	_, hasFile := value["file"]
	_, hasLine := value["line"]
	_, hasCol := value["column"]
	switch op {
	case OpDiagnostics:
		if !hasFile {
			return nil, errors.New(`operation "diagnostics" requires "file"`)
		}
	case OpDefinition, OpReferences:
		if !hasFile || !hasLine || !hasCol {
			return nil, fmt.Errorf(`operation %q requires "file", "line", and "column"`, op)
		}
	}
	return json.Marshal(value)
}

func validateOptionalNonEmptyStr(value map[string]any, key string) error {
	raw, ok := value[key]
	if !ok {
		return nil
	}
	s, ok := raw.(string)
	if !ok || s == "" {
		return fmt.Errorf("argument %q must be a non-empty string", key)
	}
	return nil
}
