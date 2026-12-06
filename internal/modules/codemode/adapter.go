package codemode

import (
	"context"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

type codeModeContextKey struct{}

func withInCodeMode(ctx context.Context) context.Context {
	return context.WithValue(ctx, codeModeContextKey{}, true)
}

func inCodeMode(ctx context.Context) bool {
	v, ok := ctx.Value(codeModeContextKey{}).(bool)
	return ok && v
}

type Adapter struct {
	cfg    *Config
	runner *Runner
}

func NewAdapter(cfg *Config, runner *Runner) *Adapter {
	if cfg == nil {
		cfg = Default()
	}
	return &Adapter{cfg: cfg, runner: runner}
}

func (a *Adapter) Execute(ctx context.Context, req *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
	if a == nil || a.cfg == nil || !a.cfg.Enabled {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeDisabled), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "code mode is disabled"))
	}
	if req == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "tool request must not be nil")
	}
	if req.PrincipalClass != principal.ClassOwner || req.Origin == "" || req.Origin == turn.OriginChild || req.Origin == turn.OriginWorkflow || req.Origin == turn.OriginProactive {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultToolTierDenied, "code_mode_run is restricted to direct owner turns")
	}
	if inCodeMode(ctx) {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "recursive code_mode_run invocation is not permitted")
	}
	maxScriptBytes := a.cfg.MaxScriptBytes
	if maxScriptBytes <= 0 {
		maxScriptBytes = defaultMaxScriptBytes
	}
	maxTimeoutSec := int(time.Duration(a.cfg.MaxTimeout).Seconds())
	if maxTimeoutSec < minTimeoutSeconds {
		maxTimeoutSec = int(defaultMaxTimeout.Seconds())
	}
	args, err := decodeRunArguments(req.Arguments, maxScriptBytes, maxTimeoutSec)
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%v", err)
	}
	if a.runner == nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeUnavailable), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "code mode runner is unavailable"))
	}
	timeout := time.Duration(a.cfg.DefaultTimeout)
	if args.TimeoutSeconds != nil {
		timeout = time.Duration(*args.TimeoutSeconds) * time.Second
	}
	if maxT := time.Duration(a.cfg.MaxTimeout); maxT > 0 && timeout > maxT {
		timeout = maxT
	}
	if constraints.Timeout > 0 && timeout > constraints.Timeout {
		timeout = constraints.Timeout
	}
	if !req.Deadline.IsZero() {
		if remaining := time.Until(req.Deadline); remaining <= 0 {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultDeadlineExceeded, "code_mode_run deadline already expired")
		} else if remaining < timeout {
			timeout = remaining
		}
	}
	return a.runner.Run(ctx, req, args.Script, timeout)
}
