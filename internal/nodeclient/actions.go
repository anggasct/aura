package nodeclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	actionIDRule = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	argTokenRule = regexp.MustCompile(`^\{\{([a-z][a-z0-9_]{0,31})\}\}$`)
)

type ActionsFile struct {
	Actions []ActionDef `yaml:"actions" json:"actions"`
}

type ActionDef struct {
	ActionID    string         `yaml:"action_id" json:"action_id"`
	Summary     string         `yaml:"summary" json:"summary"`
	RiskClass   string         `yaml:"risk_class" json:"risk_class"`
	HazardClass string         `yaml:"hazard_class" json:"hazard_class"`
	Argv        []string       `yaml:"argv" json:"argv"`
	ArgsSchema  map[string]any `yaml:"args_schema,omitempty" json:"args_schema,omitempty"`
}

func isForbiddenShell(bin string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(bin)))
	switch base {
	case "sh", "bash", "zsh", "dash", "fish", "ksh", "cmd", "cmd.exe", "powershell", "powershell.exe", "pwsh":
		return true
	}
	return false
}

func LoadActions(path string) (*ActionsFile, error) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" || cleaned == "." {
		return nil, newErr(ErrorCodeInvalidArgument, "actions path is required")
	}
	dir := filepath.Dir(cleaned)
	base := filepath.Base(cleaned)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "open actions directory", err)
	}
	defer func() { _ = root.Close() }()

	info, err := root.Stat(base)
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "stat actions file", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, newErr(ErrorCodePermissionDenied, "actions file must have owner-only 0600 permissions")
	}
	raw, err := root.ReadFile(base)
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "read actions file", err)
	}
	var cfg ActionsFile
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, wrapErr(ErrorCodeInvalidConfig, "parse actions yaml", err)
	}
	if err := ValidateActions(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func ValidateActions(cfg *ActionsFile) error {
	if cfg == nil {
		return newErr(ErrorCodeInvalidConfig, "actions config must not be nil")
	}
	seen := make(map[string]bool, len(cfg.Actions))
	var errs []error
	for i := range cfg.Actions {
		a := &cfg.Actions[i]
		if !actionIDRule.MatchString(a.ActionID) {
			errs = append(errs, errorf(ErrorCodeInvalidConfig, "invalid action_id %q", a.ActionID))
		}
		if seen[a.ActionID] {
			errs = append(errs, errorf(ErrorCodeInvalidConfig, "duplicate action_id %q", a.ActionID))
		}
		seen[a.ActionID] = true
		if strings.TrimSpace(a.Summary) == "" {
			errs = append(errs, errorf(ErrorCodeInvalidConfig, "action %q requires a summary", a.ActionID))
		}
		switch a.RiskClass {
		case "read", "change", "destructive":
		default:
			errs = append(errs, errorf(ErrorCodeInvalidConfig, "action %q has invalid risk_class %q", a.ActionID, a.RiskClass))
		}
		switch a.HazardClass {
		case "informational", "reversible_env", "security_critical", "physical_irreversible":
		default:
			errs = append(errs, errorf(ErrorCodeInvalidConfig, "action %q has invalid hazard_class %q", a.ActionID, a.HazardClass))
		}
		if len(a.Argv) == 0 || strings.TrimSpace(a.Argv[0]) == "" {
			errs = append(errs, errorf(ErrorCodeInvalidConfig, "action %q requires non-empty argv", a.ActionID))
		} else if isForbiddenShell(a.Argv[0]) {
			errs = append(errs, errorf(ErrorCodeInvalidConfig, "action %q must not invoke a shell binary (%s)", a.ActionID, filepath.Base(a.Argv[0])))
		}
	}
	return errors.Join(errs...)
}

const maxActionOutputBytes = 64 * 1024

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	rem := l.limit - l.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = l.buf.Write(p)
		} else {
			_, _ = l.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

func ExecuteAction(ctx context.Context, action *ActionDef, params json.RawMessage) (string, error) {
	if action == nil {
		return "", newErr(ErrorCodeActionNotFound, "action must not be nil")
	}
	if len(action.Argv) == 0 || isForbiddenShell(action.Argv[0]) {
		return "", newErr(ErrorCodeInvalidConfig, "action binary is not permitted")
	}
	var values map[string]any
	if len(params) > 0 && strings.TrimSpace(string(params)) != "" {
		if err := json.Unmarshal(params, &values); err != nil {
			return "", newErr(ErrorCodeInvalidArgument, "action params must be a JSON object")
		}
	}
	if values == nil {
		values = map[string]any{}
	}
	if err := validateActionParams(action, values); err != nil {
		return "", err
	}
	expanded := make([]string, len(action.Argv))
	expanded[0] = action.Argv[0]
	for i := 1; i < len(action.Argv); i++ {
		tok := action.Argv[i]
		if m := argTokenRule.FindStringSubmatch(tok); len(m) == 2 {
			val, ok := values[m[1]]
			if !ok {
				return "", errorf(ErrorCodeInvalidArgument, "missing parameter %q for action %q", m[1], action.ActionID)
			}
			formatted, err := formatArgValue(val)
			if err != nil {
				return "", err
			}
			expanded[i] = formatted
		} else {
			expanded[i] = tok
		}
	}
	cmd := exec.CommandContext(ctx, expanded[0], expanded[1:]...)
	out := &limitedBuffer{limit: maxActionOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Run(); err != nil {
		return "", wrapErr(ErrorCodeExecutionFailed, fmt.Sprintf("action %q failed", action.ActionID), err)
	}
	return out.buf.String(), nil
}

func formatArgValue(v any) (string, error) {
	switch x := v.(type) {
	case string:
		if strings.ContainsRune(x, 0) {
			return "", newErr(ErrorCodeInvalidArgument, "argument contains null byte")
		}
		return x, nil
	case bool:
		return strconv.FormatBool(x), nil
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	default:
		return "", newErr(ErrorCodeInvalidArgument, "argument must be scalar string, boolean, or number")
	}
}

func validateActionParams(action *ActionDef, values map[string]any) error {
	if len(action.ArgsSchema) == 0 {
		return nil
	}
	if reqRaw, ok := action.ArgsSchema["required"].([]any); ok {
		for _, r := range reqRaw {
			if key, ok := r.(string); ok {
				if _, exists := values[key]; !exists {
					return errorf(ErrorCodeInvalidArgument, "missing required parameter %q", key)
				}
			}
		}
	}
	props, _ := action.ArgsSchema["properties"].(map[string]any)
	if addl, ok := action.ArgsSchema["additionalProperties"].(bool); ok && !addl {
		for k := range values {
			if _, allowed := props[k]; !allowed {
				return errorf(ErrorCodeInvalidArgument, "unexpected parameter %q", k)
			}
		}
	}
	for k, v := range values {
		propMap, ok := props[k].(map[string]any)
		if !ok {
			continue
		}
		if enumVals, ok := propMap["enum"].([]any); ok && len(enumVals) > 0 {
			if !slices.Contains(enumVals, v) {
				return errorf(ErrorCodeInvalidArgument, "parameter %q not in allowed enum", k)
			}
		}
	}
	return nil
}
