package security

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	SourceConfig   = "config"
	SourceOverride = "override"
)

type EffectiveModes struct {
	ApprovalMode     ApprovalMode
	ApprovalSource   string
	SandboxMode      SandboxMode
	SandboxSource    string
	SandboxExpiresAt *time.Time
}

type Status struct {
	ApprovalMode           ApprovalMode `json:"approval_mode"`
	ApprovalSource         string       `json:"approval_source"`
	ConfiguredApprovalMode ApprovalMode `json:"configured_approval_mode"`
	SandboxMode            SandboxMode  `json:"sandbox_mode"`
	SandboxSource          string       `json:"sandbox_source"`
	ConfiguredSandboxMode  SandboxMode  `json:"configured_sandbox_mode"`
	SandboxExpiresAt       string       `json:"sandbox_expires_at,omitempty"`
	UpdatedAt              string       `json:"updated_at,omitempty"`
	UpdatedBy              string       `json:"updated_by,omitempty"`
}

type Policy struct {
	configured    Config
	store         *Store
	scopeResolver ScopeResolver
	now           func() time.Time

	mu       sync.RWMutex
	override Override
}

func NewPolicy(cfg Config, store *Store, now func() time.Time) (*Policy, error) {
	return NewPolicyWithScope(cfg, store, nil, now)
}

func NewPolicyWithScope(cfg Config, store *Store, resolver ScopeResolver, now func() time.Time) (*Policy, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Policy{
		configured:    cfg,
		store:         store,
		scopeResolver: resolver,
		now:           now,
	}, nil
}

func OwnerEligible(class principal.Class, origin turn.Origin) bool {
	if class != principal.ClassOwner {
		return false
	}
	switch origin {
	case turn.OriginWebhook, turn.OriginSchedule, turn.OriginProactive:
		return false
	default:
		return true
	}
}

func (p *Policy) configuredSnapshot() Config {
	p.mu.RLock()
	cfg := p.configured
	p.mu.RUnlock()
	return cfg
}

func (p *Policy) ApplyConfigured(cfg Config) error {
	if p == nil {
		return Errorf(ErrorCodeInvalidArgument, "security policy must not be nil")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	p.mu.Lock()
	p.configured = cfg
	p.mu.Unlock()
	return nil
}

func (p *Policy) Effective(ctx context.Context, class principal.Class, origin turn.Origin) EffectiveModes {
	if p == nil {
		return EffectiveModes{
			ApprovalMode:   ApprovalModeAutoSafe,
			ApprovalSource: SourceConfig,
			SandboxMode:    SandboxModeEnforce,
			SandboxSource:  SourceConfig,
		}
	}
	snap := p.LoadBaseSnapshot(ctx)
	if snap.failedClosed {
		return failClosedModes(snap.configured)
	}
	var scoped ScopedOverrides
	if scope, ok := ScopeFromContext(ctx); ok && p.scopeResolver != nil {
		var err error
		scoped, err = p.scopeResolver.LoadScopeOverrides(ctx, scope)
		if err != nil {
			return failClosedModes(snap.configured)
		}
	}
	return p.ResolveEffective(&snap, class, origin, scoped)
}

type BaseSnapshot struct {
	configured   Config
	override     Override
	hasOverride  bool
	failedClosed bool
}

func (p *Policy) LoadBaseSnapshot(ctx context.Context) BaseSnapshot {
	if p == nil {
		return BaseSnapshot{configured: Default()}
	}
	p.mu.RLock()
	configured := p.configured
	memOverride := p.override
	p.mu.RUnlock()

	if p.store != nil {
		override, found, err := p.store.Load(ctx)
		if err != nil {
			return BaseSnapshot{configured: configured, failedClosed: true}
		}
		return BaseSnapshot{
			configured:  configured,
			override:    override,
			hasOverride: found,
		}
	}
	return BaseSnapshot{
		configured:  configured,
		override:    memOverride,
		hasOverride: memOverride.ApprovalMode != "" || memOverride.SandboxMode != "",
	}
}

func (p *Policy) ResolveEffective(snap *BaseSnapshot, class principal.Class, origin turn.Origin, scoped ScopedOverrides) EffectiveModes {
	if snap == nil {
		configured := Default()
		if p != nil {
			configured = p.configuredSnapshot()
		}
		return failClosedModes(configured)
	}
	if snap.failedClosed {
		return failClosedModes(snap.configured)
	}
	now := time.Now().UTC()
	if p != nil && p.now != nil {
		now = p.now().UTC()
	}

	approvalMode := snap.configured.ApprovalMode
	approvalSource := SourceConfig
	sandboxMode := snap.configured.SandboxMode
	sandboxSource := SourceConfig
	var sandboxExpiresAt *time.Time

	if snap.hasOverride {
		if snap.override.ApprovalMode.Valid() {
			approvalMode = snap.override.ApprovalMode
			approvalSource = SourceOverride
		}
		if snap.override.SandboxMode.Valid() {
			if snap.override.SandboxMode == SandboxModeNone && isExpiredAt(now, snap.override.SandboxExpiresAt) {
				sandboxMode = SandboxModeEnforce
				sandboxSource = SourceConfig
				sandboxExpiresAt = nil
			} else {
				sandboxMode = snap.override.SandboxMode
				sandboxSource = SourceOverride
				if sandboxMode == SandboxModeNone {
					sandboxExpiresAt = cloneTimePtr(snap.override.SandboxExpiresAt)
				}
			}
		}
	}

	if scoped.ProjectApprovalMode.Valid() {
		approvalMode = scoped.ProjectApprovalMode
		approvalSource = SourceProject
	}
	if scoped.ProjectSandboxMode.Valid() {
		sandboxMode = scoped.ProjectSandboxMode
		sandboxSource = SourceProject
		sandboxExpiresAt = nil
	}
	if scoped.SessionApprovalMode.Valid() {
		approvalMode = scoped.SessionApprovalMode
		approvalSource = SourceSession
	}
	if scoped.SessionSandboxMode.Valid() {
		if scoped.SessionSandboxMode != SandboxModeNone || !isExpiredAt(now, scoped.SessionSandboxExpiresAt) {
			sandboxMode = scoped.SessionSandboxMode
			sandboxSource = SourceSession
			if sandboxMode == SandboxModeNone {
				sandboxExpiresAt = cloneTimePtr(scoped.SessionSandboxExpiresAt)
			} else {
				sandboxExpiresAt = nil
			}
		}
	}

	if !approvalMode.Valid() {
		approvalMode = ApprovalModeAutoSafe
		approvalSource = SourceConfig
	}
	if !sandboxMode.Valid() {
		sandboxMode = SandboxModeEnforce
		sandboxSource = SourceConfig
		sandboxExpiresAt = nil
	}

	if !OwnerEligible(class, origin) {
		if approvalMode == ApprovalModeBypass {
			approvalMode = ApprovalModeAutoSafe
			approvalSource = SourceConfig
		}
		sandboxMode = SandboxModeEnforce
		sandboxSource = SourceConfig
		sandboxExpiresAt = nil
	}
	return EffectiveModes{
		ApprovalMode:     approvalMode,
		ApprovalSource:   approvalSource,
		SandboxMode:      sandboxMode,
		SandboxSource:    sandboxSource,
		SandboxExpiresAt: sandboxExpiresAt,
	}
}

func (p *Policy) EffectiveForScope(ctx context.Context, class principal.Class, origin turn.Origin, scope Scope) EffectiveModes {
	return p.Effective(WithScope(ctx, scope), class, origin)
}

func failClosedModes(configured Config) EffectiveModes {
	approvalMode := ApprovalModeAutoSafe
	if configured.ApprovalMode == ApprovalModeStrict {
		approvalMode = ApprovalModeStrict
	}
	return EffectiveModes{
		ApprovalMode:   approvalMode,
		ApprovalSource: SourceConfig,
		SandboxMode:    SandboxModeEnforce,
		SandboxSource:  SourceConfig,
	}
}

func (p *Policy) ApprovalModeFor(ctx context.Context, class principal.Class, origin turn.Origin) ApprovalMode {
	return p.Effective(ctx, class, origin).ApprovalMode
}

func (p *Policy) UnconfinedFor(ctx context.Context, class principal.Class, origin turn.Origin) bool {
	return p.Effective(ctx, class, origin).SandboxMode == SandboxModeNone
}

func (p *Policy) Status(ctx context.Context) (Status, error) {
	if p == nil {
		return Status{}, Errorf(ErrorCodeInvalidArgument, "security policy must not be nil")
	}
	var override Override
	var found bool
	if p.store != nil {
		var err error
		override, found, err = p.store.Load(ctx)
		if err != nil {
			return Status{}, err
		}
	} else {
		p.mu.RLock()
		override = p.override
		found = override.ApprovalMode != "" || override.SandboxMode != ""
		p.mu.RUnlock()
	}
	return p.buildStatus(&override, found), nil
}

func (p *Policy) SetApprovalMode(ctx context.Context, mode ApprovalMode, updatedBy string) (Status, error) {
	if p == nil {
		return Status{}, Errorf(ErrorCodeInvalidArgument, "security policy must not be nil")
	}
	if !mode.Valid() {
		return Status{}, Errorf(ErrorCodeInvalidArgument, "approval mode must be strict, auto_safe, or bypass")
	}
	if p.store != nil {
		override, err := p.store.SetApprovalMode(ctx, mode, updatedBy)
		if err != nil {
			return Status{}, err
		}
		return p.buildStatus(&override, true), nil
	}
	actor := strings.TrimSpace(updatedBy)
	if actor == "" {
		actor = "owner"
	}
	p.mu.Lock()
	p.override.ApprovalMode = mode
	p.override.UpdatedAt = p.now().UTC()
	p.override.UpdatedBy = actor
	override := p.override
	p.mu.Unlock()
	return p.buildStatus(&override, true), nil
}

func (p *Policy) SetSandboxMode(ctx context.Context, mode SandboxMode, updatedBy string) (Status, error) {
	return p.SetSandboxModeWithTTL(ctx, mode, 0, updatedBy)
}

func (p *Policy) SetSandboxModeWithTTL(ctx context.Context, mode SandboxMode, ttl time.Duration, updatedBy string) (Status, error) {
	if p == nil {
		return Status{}, Errorf(ErrorCodeInvalidArgument, "security policy must not be nil")
	}
	if !mode.Valid() {
		return Status{}, Errorf(ErrorCodeInvalidArgument, "sandbox mode must be enforce or none")
	}
	if err := ValidateSandboxTTL(ttl); err != nil {
		return Status{}, err
	}
	var expiresAt *time.Time
	if mode == SandboxModeNone && ttl > 0 {
		exp := p.now().UTC().Add(ttl)
		expiresAt = &exp
	}
	if p.store != nil {
		override, err := p.store.SetSandboxModeWithExpiry(ctx, mode, expiresAt, updatedBy)
		if err != nil {
			return Status{}, err
		}
		return p.buildStatus(&override, true), nil
	}
	actor := strings.TrimSpace(updatedBy)
	if actor == "" {
		actor = "owner"
	}
	p.mu.Lock()
	p.override.SandboxMode = mode
	p.override.SandboxExpiresAt = cloneTimePtr(expiresAt)
	p.override.UpdatedAt = p.now().UTC()
	p.override.UpdatedBy = actor
	override := p.override
	p.mu.Unlock()
	return p.buildStatus(&override, true), nil
}

func (p *Policy) Reset(ctx context.Context) (Status, error) {
	if p == nil {
		return Status{}, Errorf(ErrorCodeInvalidArgument, "security policy must not be nil")
	}
	if p.store != nil {
		if err := p.store.Reset(ctx); err != nil {
			return Status{}, err
		}
	} else {
		p.mu.Lock()
		p.override = Override{}
		p.mu.Unlock()
	}
	return p.buildStatus(&Override{}, false), nil
}

func (p *Policy) buildStatus(override *Override, found bool) Status {
	now := p.now().UTC()
	configured := p.configuredSnapshot()
	status := Status{
		ApprovalMode:           configured.ApprovalMode,
		ApprovalSource:         SourceConfig,
		ConfiguredApprovalMode: configured.ApprovalMode,
		SandboxMode:            configured.SandboxMode,
		SandboxSource:          SourceConfig,
		ConfiguredSandboxMode:  configured.SandboxMode,
	}
	if found && override != nil {
		if override.ApprovalMode.Valid() {
			status.ApprovalMode = override.ApprovalMode
			status.ApprovalSource = SourceOverride
		}
		if override.SandboxMode.Valid() {
			if override.SandboxMode == SandboxModeNone && isExpiredAt(now, override.SandboxExpiresAt) {
				status.SandboxMode = SandboxModeEnforce
				status.SandboxSource = SourceConfig
				status.SandboxExpiresAt = ""
			} else {
				status.SandboxMode = override.SandboxMode
				status.SandboxSource = SourceOverride
				if status.SandboxMode == SandboxModeNone && override.SandboxExpiresAt != nil && !override.SandboxExpiresAt.IsZero() {
					status.SandboxExpiresAt = override.SandboxExpiresAt.UTC().Format(time.RFC3339Nano)
				}
			}
		}
		if !override.UpdatedAt.IsZero() {
			status.UpdatedAt = override.UpdatedAt.UTC().Format(time.RFC3339Nano)
		}
		status.UpdatedBy = override.UpdatedBy
	}
	return status
}
