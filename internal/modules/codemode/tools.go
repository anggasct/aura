package codemode

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	ToolName             = "code_mode_run"
	minTimeoutSeconds    = 1
	maxTimeoutSecondsCap = 300
	minRuleTimeout       = 5 * time.Minute
	minRuleOutputBytes   = 64 * 1024
)

var toolSchema = json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/code_mode_run/v1","type":"object","properties":{"script":{"type":"string","minLength":1,"maxLength":262144},"timeout_seconds":{"type":"integer","minimum":1,"maximum":300}},"required":["script"],"additionalProperties":false}`)

type runArguments struct {
	Script         string `json:"script"`
	TimeoutSeconds *int   `json:"timeout_seconds,omitempty"`
}

func ToolDefinition() tools.Definition {
	return tools.Definition{
		Name:                 ToolName,
		Version:              tools.Version,
		Description:          "Execute a short Python 3 orchestration script inside the Linux sandbox to batch read-only Aura tool calls via aura.call(tool, args, timeout_seconds=None), aura.batch(calls), aura.budget(), aura.list_tools(), and aura.output(value) in a single turn. Default limits: aura.batch accepts 1-8 calls per batch (up to 4 run in parallel; split larger sets across sequential aura.batch calls; each call item may set optional timeout_seconds) and at most 20 total tool calls per run (configurable via code_mode.max_batch_size, max_parallel_calls, and max_tool_calls). aura.budget() reports remaining calls and milliseconds without consuming budget. aura.list_tools() returns only this persona's permitted read-only, host-active tools; write, approval-gated, orchestration, and host-only operations are excluded and fail closed.",
		Schema:               toolSchema,
		RequiredCapabilities: []string{"exec-linux"},
		OptIn:                true,
		OwnerOptIn:           true,
		Orchestration:        true,
		RequiresApproval:     false,
		Effectful:            false,
		StateChanging:        false,
		ExternalSink:         false,
		OutputTaint:          codeModeOutputTaints,
		Validator:            validateToolArguments,
	}
}

func ToolRule(cfg *Config) approval.Rule {
	if cfg == nil {
		cfg = Default()
	}
	def := ToolDefinition()
	rule := toolbroker.DefaultRule(&def)
	rule.Constraints.Timeout = max(time.Duration(cfg.MaxTimeout), minRuleTimeout)
	rule.Constraints.MaxOutputBytes = max(int64(minRuleOutputBytes), cfg.MaxOutputBytes)
	return rule
}

func codeModeOutputTaints(output json.RawMessage) bool {
	trimmed := bytes.TrimSpace(output)
	if len(trimmed) == 0 {
		return true
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return true
	}
	raw, ok := payload["tainted"]
	if !ok {
		return true
	}
	var tainted bool
	if err := json.Unmarshal(raw, &tainted); err != nil {
		return true
	}
	return tainted
}

func validateToolArguments(raw json.RawMessage) (json.RawMessage, error) {
	parsed, err := decodeRunArguments(raw, hardMaxScriptBytes, maxTimeoutSecondsCap)
	if err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(parsed)
	if err != nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "encode code_mode_run arguments")
	}
	return canonical, nil
}

func decodeRunArguments(raw json.RawMessage, maxScriptBytes int64, maxTimeoutSec int) (runArguments, error) {
	fields, err := tools.DecodeObject(raw)
	if err != nil {
		return runArguments{}, Errorf(ErrorCodeInvalidArgument, "code_mode_run arguments must be a JSON object")
	}
	if err := tools.RejectUnknown(fields, "script", "timeout_seconds"); err != nil {
		return runArguments{}, Errorf(ErrorCodeInvalidArgument, "%v", err)
	}
	scriptRaw, ok := fields["script"]
	if !ok {
		return runArguments{}, Errorf(ErrorCodeInvalidArgument, "script is required")
	}
	script, ok := scriptRaw.(string)
	if !ok {
		return runArguments{}, Errorf(ErrorCodeInvalidArgument, "script must be a string")
	}
	if script == "" || !utf8.ValidString(script) || strings.ContainsRune(script, 0) || int64(len(script)) > maxScriptBytes {
		return runArguments{}, Errorf(ErrorCodeInvalidArgument, "script is empty, invalid UTF-8, contains NUL, or exceeds max size")
	}
	out := runArguments{Script: script}
	if timeoutRaw, hasTimeout := fields["timeout_seconds"]; hasTimeout {
		num, ok := timeoutRaw.(json.Number)
		if !ok {
			return runArguments{}, Errorf(ErrorCodeInvalidArgument, "timeout_seconds must be an integer")
		}
		secs64, err := num.Int64()
		if err != nil || secs64 < minTimeoutSeconds || secs64 > int64(maxTimeoutSec) {
			return runArguments{}, Errorf(ErrorCodeInvalidArgument, "timeout_seconds out of range")
		}
		secs := int(secs64)
		out.TimeoutSeconds = &secs
	}
	return out, nil
}
