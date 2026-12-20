package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	RunScriptToolName       = "skill_run_script"
	DefaultScriptCapability = "shell.execute"

	maxScriptIDBytes    = 256
	maxScriptPathBytes  = 256
	maxScriptArgs       = 64
	maxScriptArgBytes   = 4096
	maxScriptCwdBytes   = 4096
	maxScriptStdinBytes = 65536
)

const runScriptSchema = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/skill_run_script/v1","type":"object","properties":{"skill_id":{"type":"string","minLength":1,"maxLength":256},"script":{"type":"string","minLength":1,"maxLength":256},"args":{"type":"array","maxItems":64,"items":{"type":"string","maxLength":4096}},"cwd":{"type":"string","minLength":1,"maxLength":4096},"stdin":{"type":"string","maxLength":65536}},"required":["skill_id","script"],"additionalProperties":false}`

type runScriptArguments struct {
	SkillID string   `json:"skill_id"`
	Script  string   `json:"script"`
	Args    []string `json:"args,omitempty"`
	Cwd     string   `json:"cwd,omitempty"`
	Stdin   string   `json:"stdin,omitempty"`
}

func ToolDefinition() tools.Definition {
	return tools.Definition{
		Name:                    RunScriptToolName,
		Version:                 tools.Version,
		Description:             "Execute a bundled script from an active, script-granted skill inside the Linux sandbox.",
		Schema:                  []byte(runScriptSchema),
		RequiredCapabilities:    []string{"exec-linux"},
		RequiresApproval:        true,
		NoStandingGrant:         true,
		Effectful:               true,
		ExternalSink:            true,
		ExactDisplay:            true,
		UntrustedOutput:         true,
		Display:                 []string{"skill_id", "script", "cwd", "args", "stdin"},
		InvalidatesCacheDomains: []string{"workspace"},
		Validator:               validateRunScriptArguments,
	}
}

func ToolRule() approval.Rule {
	def := ToolDefinition()
	return toolbroker.DefaultRule(&def)
}

func ToolRegistration(adapter toolbroker.Adapter) toolbroker.ToolRegistration {
	return toolbroker.ToolRegistration{
		Definition: ToolDefinition(),
		Adapter:    adapter,
		Rule:       ToolRule(),
	}
}

type toolProvider struct {
	adapter toolbroker.Adapter
}

func NewToolProvider(adapter toolbroker.Adapter) toolbroker.ToolProvider {
	return &toolProvider{adapter: adapter}
}

func (p *toolProvider) Tools() []toolbroker.ToolRegistration {
	if p == nil || p.adapter == nil {
		return nil
	}
	return []toolbroker.ToolRegistration{ToolRegistration(p.adapter)}
}

func validateRunScriptArguments(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "skill_id", "script", "args", "cwd", "stdin"); err != nil {
		return nil, err
	}
	if err := tools.ValidateString(value, "skill_id"); err != nil {
		return nil, err
	}
	skillID, _ := value["skill_id"].(string)
	if len(skillID) > maxScriptIDBytes || hasWhitespaceOrControl(skillID) {
		return nil, fmt.Errorf("argument %q must be a non-empty identifier at most %d bytes without whitespace or control characters", "skill_id", maxScriptIDBytes)
	}
	if err := tools.ValidateString(value, "script"); err != nil {
		return nil, err
	}
	scriptPath, _ := value["script"].(string)
	if err := validateScriptRelPath(scriptPath); err != nil {
		return nil, err
	}
	if rawArgs, present := value["args"]; present {
		arr, ok := rawArgs.([]any)
		if !ok {
			return nil, fmt.Errorf("argument %q must be an array of strings", "args")
		}
		if len(arr) > maxScriptArgs {
			return nil, fmt.Errorf("argument %q must have at most %d items", "args", maxScriptArgs)
		}
		for i, item := range arr {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("argument %q[%d] must be a string", "args", i)
			}
			if len(s) > maxScriptArgBytes || strings.IndexByte(s, 0) >= 0 {
				return nil, fmt.Errorf("argument %q[%d] exceeds %d bytes or contains NUL", "args", i, maxScriptArgBytes)
			}
		}
	}
	if rawCwd, present := value["cwd"]; present {
		cwd, ok := rawCwd.(string)
		if !ok || cwd == "" || len(cwd) > maxScriptCwdBytes || strings.IndexByte(cwd, 0) >= 0 {
			return nil, fmt.Errorf("argument %q must be a non-empty relative path at most %d bytes", "cwd", maxScriptCwdBytes)
		}
	}
	if rawStdin, present := value["stdin"]; present {
		stdin, ok := rawStdin.(string)
		if !ok {
			return nil, fmt.Errorf("argument %q must be a string", "stdin")
		}
		if len(stdin) > maxScriptStdinBytes {
			return nil, fmt.Errorf("argument %q must be at most %d bytes", "stdin", maxScriptStdinBytes)
		}
	}
	return json.Marshal(value)
}

func validateScriptRelPath(rel string) error {
	if rel == "" || len(rel) > maxScriptPathBytes {
		return fmt.Errorf("argument %q must be between 1 and %d bytes", "script", maxScriptPathBytes)
	}
	if strings.ContainsAny(rel, "\\\x00") || path.IsAbs(rel) {
		return fmt.Errorf("argument %q must be a relative path under scripts/", "script")
	}
	cleaned := path.Clean(rel)
	if cleaned != rel || !strings.HasPrefix(cleaned, "scripts/") || cleaned == "scripts/" {
		return fmt.Errorf("argument %q must name a clean file path under scripts/", "script")
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if !validComponent(seg) {
			return fmt.Errorf("argument %q contains an invalid path segment", "script")
		}
	}
	return nil
}

func hasWhitespaceOrControl(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
}

func (m *Module) scriptAdapter(ctx context.Context, req *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
	if req == nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil"))
	}
	if m == nil || m.engine == nil || m.activations == nil || m.scriptBroker == nil || m.scriptStagingDir == "" {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(sandbox.ErrorCodeSandboxUnavailable), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "skill script execution is not configured"))
	}
	if req.PrincipalClass != principal.ClassOwner {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeSkillUnavailable), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "skill_run_script is restricted to the owner"))
	}
	canonicalArgs, err := validateRunScriptArguments(req.Arguments)
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", err.Error()))
	}
	var args runScriptArguments
	if err := json.Unmarshal(canonicalArgs, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid skill_run_script arguments"))
	}
	if strings.TrimSpace(req.SessionID) == "" {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeSkillUnavailable), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "skill_run_script requires an active session"))
	}
	history, err := m.activations.Activations(ctx, req.SessionID, MaxSessionActivations)
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeSkillUnavailable), toolbroker.Errorf(toolbroker.ResultExecutionFailed, "failed to read session skill activations"))
	}
	pin, found := latestSessionActivation(history, args.SkillID)
	if !found {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeSkillUnavailable), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "skill %q is not activated in this session", args.SkillID))
	}
	activation, acceptedTaint, err := m.engine.ResolveSessionActivation(ctx, pin.SkillID, pin.Digest, pin.PolicyVersion)
	if err != nil {
		return toolbroker.ToolResult{}, mapAdapterError(err)
	}
	meta := &scriptExecutionMeta{
		SessionID:           req.SessionID,
		Tainted:             req.Tainted,
		TaintSource:         req.TaintSource,
		AcceptedTaintSource: acceptedTaint,
		Cwd:                 args.Cwd,
		Stdin:               args.Stdin,
		Deadline:            req.Deadline,
		Constraints:         constraints,
		ExecutionTarget:     req.ExecutionTarget.Clone(),
		Delegation:          req.Delegation.Clone(),
	}
	res, err := m.engine.RunScript(ctx, m.scriptBroker, &activation, args.Script, args.Args, m.scriptStagingDir, meta)
	if err != nil {
		return toolbroker.ToolResult{}, mapAdapterError(err)
	}
	class := toolbroker.ResultClass(res.Class)
	if class == "" {
		class = toolbroker.ResultOK
	}
	return toolbroker.ToolResult{
		Class:            class,
		Output:           res.Output,
		Truncated:        res.Truncated,
		Untrusted:        true,
		WorkspaceTainted: res.WorkspaceTainted,
	}, nil
}

func latestSessionActivation(history []turn.SkillActivation, skillID string) (turn.SkillActivation, bool) {
	for i := range history {
		if history[i].SkillID == skillID {
			return history[i], true
		}
	}
	return turn.SkillActivation{}, false
}

func mapAdapterError(err error) error {
	if err == nil {
		return nil
	}
	var np *toolbroker.NotPerformedError
	if errors.As(err, &np) {
		return err
	}
	if _, ok := fault.CodeOf[toolbroker.ResultClass](err); ok {
		return err
	}
	if fault.HasCode(err, sandbox.ErrorCodeSandboxUnavailable) {
		return toolbroker.NotPerformed(string(sandbox.ErrorCodeSandboxUnavailable), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "skill script execution requires Linux sandbox confinement"))
	}
	if fault.HasCode(err, ErrorCodeSkillDigestChanged) {
		return toolbroker.NotPerformed(string(ErrorCodeSkillDigestChanged), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", detailOf(err)))
	}
	if fault.HasCode(err, ErrorCodeSkillInvalid) {
		return toolbroker.NotPerformed(string(ErrorCodeSkillInvalid), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", detailOf(err)))
	}
	if fault.HasCode(err, ErrorCodeSkillUnavailable) {
		return toolbroker.NotPerformed(string(ErrorCodeSkillUnavailable), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", detailOf(err)))
	}
	if fault.HasCode(err, ErrorCodeInvalidArgument) {
		return toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", detailOf(err)))
	}
	return toolbroker.NotPerformed(string(ErrorCodeSkillUnavailable), toolbroker.Errorf(toolbroker.ResultExecutionFailed, "%s", detailOf(err)))
}

func detailOf(err error) string {
	var fe *fault.Error[ErrorCode]
	if errors.As(err, &fe) && fe != nil && fe.Detail != "" {
		return fe.Detail
	}
	return err.Error()
}
