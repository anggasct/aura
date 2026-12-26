package securityops

import (
	"context"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/turn"
)

type Options struct {
	OnChange      func(ctx context.Context, st security.Status)
	OwnerLocation func() *time.Location
}

type Operations struct {
	policy        *security.Policy
	onChange      func(ctx context.Context, st security.Status)
	ownerLocation func() *time.Location
}

func NewOperations(policy *security.Policy) *Operations {
	return NewOperationsWithOptions(policy, nil)
}

func NewOperationsWithOnChange(policy *security.Policy, onChange func(ctx context.Context, st security.Status)) *Operations {
	return NewOperationsWithOptions(policy, &Options{OnChange: onChange})
}

func NewOperationsWithOptions(policy *security.Policy, opts *Options) *Operations {
	out := &Operations{policy: policy}
	if opts != nil {
		out.onChange = opts.OnChange
		out.ownerLocation = opts.OwnerLocation
	}
	return out
}

func (o *Operations) effectiveLocation() *time.Location {
	if o != nil && o.ownerLocation != nil {
		if loc := o.ownerLocation(); loc != nil {
			return loc
		}
	}
	return time.UTC
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{
			ID:     operationSecurityStatus,
			Handle: o.status,
		},
		{
			ID:     operationSecurityApproval,
			Handle: o.setApproval,
		},
		{
			ID:     operationSecuritySandbox,
			Handle: o.setSandbox,
		},
		{
			ID:     operationSecurityReset,
			Handle: o.reset,
		},
	}
}

func isMessengerCaller(caller *operation.Caller) bool {
	if caller == nil || caller.Surface == operation.SurfaceCLI {
		return false
	}
	ch := strings.ToLower(strings.TrimSpace(caller.Channel))
	if ch == "telegram" || ch == "discord" {
		return true
	}
	origin := turn.Origin(strings.TrimSpace(caller.Origin))
	return origin.OnChannel("telegram") || origin.OnChannel("discord")
}

func statusResult(st *security.Status) (operation.Result, error) {
	return operation.JSONResult(map[string]any{
		"approval_mode":            string(st.ApprovalMode),
		"approval_label":           st.ApprovalMode.Label(),
		"approval_source":          st.ApprovalSource,
		"approval_expires_at":      st.ApprovalExpiresAt,
		"configured_approval_mode": string(st.ConfiguredApprovalMode),
		"sandbox_mode":             string(st.SandboxMode),
		"sandbox_label":            st.SandboxMode.Label(),
		"sandbox_source":           st.SandboxSource,
		"configured_sandbox_mode":  string(st.ConfiguredSandboxMode),
		"sandbox_expires_at":       st.SandboxExpiresAt,
		"updated_at":               st.UpdatedAt,
		"updated_by":               st.UpdatedBy,
	})
}

func (o *Operations) status(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	if o == nil || o.policy == nil {
		return operation.Result{}, operation.ModuleFailure[security.ErrorCode](fault.New(security.ErrorCodeStorageFailed, "security policy is unavailable"))
	}
	st, err := o.policy.Status(ctx)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[security.ErrorCode](err)
	}
	return statusResult(&st)
}

func (o *Operations) setApproval(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil {
		return operation.Result{}, notPerformed(fault.New(security.ErrorCodeInvalidArgument, "operation call must not be nil"))
	}
	if o == nil || o.policy == nil {
		return operation.Result{}, notPerformed(fault.New(security.ErrorCodeStorageFailed, "security policy is unavailable"))
	}
	var in struct {
		Mode string `json:"mode"`
		TTL  string `json:"ttl"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	mode := security.ApprovalMode(in.Mode)
	if !mode.Valid() {
		return operation.Result{}, notPerformed(fault.New(security.ErrorCodeInvalidArgument, "approval mode must be strict, auto_safe, or bypass"))
	}
	if isMessengerCaller(&call.Caller) {
		cur, err := o.policy.Status(ctx)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[security.ErrorCode](err)
		}
		if mode == security.ApprovalModeBypass || security.IsApprovalLoosening(cur.ApprovalMode, mode) {
			return operation.Result{}, refuseMessengerLoosening("switching to a freer safety level is not allowed from Telegram or Discord; use the Aura app or the server terminal")
		}
	}
	var expiresAt *time.Time
	if mode == security.ApprovalModeBypass {
		rawTTL := strings.TrimSpace(in.TTL)
		if rawTTL != "" {
			parsedExp, _, err := security.ParseApprovalExpiry(rawTTL, time.Now().UTC(), o.effectiveLocation())
			if err != nil {
				return operation.Result{}, notPerformed(err)
			}
			expiresAt = parsedExp
		} else if call.Caller.Surface != operation.SurfaceCLI {
			exp := time.Now().UTC().Add(security.DefaultBypassTTL)
			expiresAt = &exp
		}
	}
	actor := call.Caller.PrincipalID
	if actor == "" {
		actor = principal.OwnerID
	}
	var updatedStatus security.Status
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		st, err := o.policy.SetApprovalModeWithExpiry(ctx, mode, expiresAt, actor)
		if err != nil {
			return operation.Result{}, err
		}
		updatedStatus = st
		return statusResult(&st)
	})
	if err != nil {
		if fault.HasCode(err, security.ErrorCodeInvalidArgument) {
			return operation.Result{}, notPerformed(err)
		}
		return operation.Result{}, operation.ModuleFailure[security.ErrorCode](err)
	}
	if o.onChange != nil {
		o.onChange(ctx, updatedStatus)
	}
	return committed, nil
}

func (o *Operations) setSandbox(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil {
		return operation.Result{}, notPerformed(fault.New(security.ErrorCodeInvalidArgument, "operation call must not be nil"))
	}
	if o == nil || o.policy == nil {
		return operation.Result{}, notPerformed(fault.New(security.ErrorCodeStorageFailed, "security policy is unavailable"))
	}
	var in struct {
		Mode string `json:"mode"`
		TTL  string `json:"ttl"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	mode := security.SandboxMode(in.Mode)
	if !mode.Valid() {
		return operation.Result{}, notPerformed(fault.New(security.ErrorCodeInvalidArgument, "sandbox mode must be enforce or none"))
	}
	if isMessengerCaller(&call.Caller) && mode == security.SandboxModeNone {
		return operation.Result{}, refuseMessengerLoosening("turning on full access is not allowed from Telegram or Discord; use the Aura app or the server terminal")
	}
	var ttl time.Duration
	if rawTTL := strings.TrimSpace(in.TTL); rawTTL != "" && mode == security.SandboxModeNone {
		parsed, err := time.ParseDuration(rawTTL)
		if err != nil {
			return operation.Result{}, notPerformed(fault.New(security.ErrorCodeInvalidArgument, "sandbox ttl must be a valid duration such as 15m, 30m, or 1h"))
		}
		if err := security.ValidateSandboxTTL(parsed); err != nil {
			return operation.Result{}, notPerformed(err)
		}
		ttl = parsed
	}
	actor := call.Caller.PrincipalID
	if actor == "" {
		actor = principal.OwnerID
	}
	var updatedStatus security.Status
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		st, err := o.policy.SetSandboxModeWithTTL(ctx, mode, ttl, actor)
		if err != nil {
			return operation.Result{}, err
		}
		updatedStatus = st
		return statusResult(&st)
	})
	if err != nil {
		if fault.HasCode(err, security.ErrorCodeInvalidArgument) {
			return operation.Result{}, notPerformed(err)
		}
		return operation.Result{}, operation.ModuleFailure[security.ErrorCode](err)
	}
	if o.onChange != nil {
		o.onChange(ctx, updatedStatus)
	}
	return committed, nil
}

func (o *Operations) reset(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil {
		return operation.Result{}, notPerformed(fault.New(security.ErrorCodeInvalidArgument, "operation call must not be nil"))
	}
	if o == nil || o.policy == nil {
		return operation.Result{}, notPerformed(fault.New(security.ErrorCodeStorageFailed, "security policy is unavailable"))
	}
	if isMessengerCaller(&call.Caller) {
		cur, err := o.policy.Status(ctx)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[security.ErrorCode](err)
		}
		if security.IsApprovalLoosening(cur.ApprovalMode, cur.ConfiguredApprovalMode) ||
			security.IsSandboxLoosening(cur.SandboxMode, cur.ConfiguredSandboxMode) {
			return operation.Result{}, refuseMessengerLoosening("resetting to a freer safety level is not allowed from Telegram or Discord; use the Aura app or the server terminal")
		}
	}
	var updatedStatus security.Status
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		st, err := o.policy.Reset(ctx)
		if err != nil {
			return operation.Result{}, err
		}
		updatedStatus = st
		return statusResult(&st)
	})
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[security.ErrorCode](err)
	}
	if o.onChange != nil {
		o.onChange(ctx, updatedStatus)
	}
	return committed, nil
}

func refuseMessengerLoosening(detail string) error {
	return fault.Wrap(operation.ErrorCodePolicyDenied, detail, fault.New(security.ErrorCodeLooseningRefused, detail))
}

func notPerformed(err error) error {
	if code, ok := fault.CodeOf[security.ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[security.ErrorCode](err))
	}
	return operation.NotPerformed(security.ErrorCodeStorageFailed, operation.RenderedOnce[security.ErrorCode](err))
}
