package shellexec

import (
	"encoding/json"
	"errors"
	"math"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	ToolName           = "exec"
	maxTimeoutSeconds  = 86400
	maxWaitSeconds     = 15
	maxExecWakeupDepth = 2
)

func ToolDefinition() tools.Definition {
	return tools.Definition{
		Name:                    ToolName,
		Version:                 tools.Version,
		Description:             "Run a command in the Linux workspace sandbox. Set background=true (with optional timeout_seconds and wait_seconds) for long-running commands, and use aura_operation_search for exec jobs-list, jobs-status, and jobs-stop.",
		Schema:                  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/exec/v1","type":"object","properties":{"folder":{"type":"string","minLength":1,"maxLength":64},"command":{"type":"array","items":{"type":"string"},"minItems":1},"shell":{"type":"boolean"},"cwd":{"type":"string","minLength":1},"background":{"type":"boolean"},"timeout_seconds":{"type":"integer","minimum":1,"maximum":86400},"wait_seconds":{"type":"integer","minimum":0,"maximum":15}},"required":["command"],"additionalProperties":false}`),
		RequiredCapabilities:    []string{"exec-linux"},
		RequiresApproval:        true,
		Effectful:               true,
		ExternalSink:            true,
		ExactDisplay:            true,
		SafetyGroup:             tools.SafetyGroupCommands,
		Display:                 []string{"folder", "cwd", "shell", "background", "timeout_seconds", "wait_seconds", "command"},
		InvalidatesCacheDomains: []string{"workspace"},
		Validator:               validateArguments,
	}
}

func ToolRule() approval.Rule {
	definition := ToolDefinition()
	return toolbroker.DefaultRule(&definition)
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

func validateArguments(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "folder", "command", "shell", "cwd", "background", "timeout_seconds", "wait_seconds"); err != nil {
		return nil, err
	}
	if rawFolder, ok := value["folder"]; ok {
		s, ok := rawFolder.(string)
		if !ok || s == "" || len(s) > 64 {
			return nil, errors.New(`argument "folder" must be a non-empty string up to 64 bytes`)
		}
	}
	if err := tools.ValidateStringArray(value, "command", true); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "shell"); err != nil {
		return nil, err
	}
	if err := tools.ValidateOptionalBool(value, "background"); err != nil {
		return nil, err
	}
	if rawCwd, ok := value["cwd"]; ok {
		s, ok := rawCwd.(string)
		if !ok || s == "" {
			return nil, errors.New(`argument "cwd" must be a non-empty string`)
		}
	}
	bg, _ := value["background"].(bool)
	if rawTimeout, ok := value["timeout_seconds"]; ok {
		if !bg {
			return nil, errors.New(`argument "timeout_seconds" requires background=true`)
		}
		v, ok := decodeIntArg(rawTimeout)
		if !ok || v < 1 || v > maxTimeoutSeconds {
			return nil, errors.New(`argument "timeout_seconds" must be an integer between 1 and 86400`)
		}
	}
	if rawWait, ok := value["wait_seconds"]; ok {
		if !bg {
			return nil, errors.New(`argument "wait_seconds" requires background=true`)
		}
		v, ok := decodeIntArg(rawWait)
		if !ok || v < 0 || v > maxWaitSeconds {
			return nil, errors.New(`argument "wait_seconds" must be an integer between 0 and 15`)
		}
	}
	return json.Marshal(value)
}

func decodeIntArg(raw any) (int, bool) {
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return 0, false
		}
		if v < math.MinInt32 || v > math.MaxInt32 {
			return 0, false
		}
		return int(v), true
	case json.Number:
		n, err := v.Int64()
		if err != nil || n < math.MinInt32 || n > math.MaxInt32 {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}
