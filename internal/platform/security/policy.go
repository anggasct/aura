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
	ApprovalMode      ApprovalMode
	ApprovalSource    string
	ApprovalExpiresAt *time.Time
	SandboxMode       SandboxMode
	SandboxSource     string
	SandboxExpiresAt  *time.Time
}

type Status struct {
	ApprovalMode           ApprovalMode `json:"approval_mode"`
	ApprovalLabel          string       `json:"approval_label,omitempty"`
	ApprovalSource         string       `json:"approval_source"`
	ApprovalExpiresAt      string       `json:"approval_expires_at,omitempty"`
	ConfiguredApprovalMode ApprovalMode `json:"configured_approval_mode"`
	SandboxMode            SandboxMode  `json:"sandbox_mode"`
	SandboxLabel           string       `json:"sandbox_label,omitempty"`
	SandboxSource          string       `json:"sandbox_source"`
	ConfiguredSandboxMode  SandboxMode  `json:"configured_sandbox_mode"`
	SandboxExpiresAt       string       `json:"sandbox_expires_at,omitempty"`
	UpdatedAt              string       `json:"updated_at,omitempty"`
	UpdatedBy              string       `json:"updated_by,omitempty"`
}

type ExpiredNotice struct {
	Scope        string
	SessionID    string
	ProjectID    string
	OwnerID      string
	Kind         string
	PreviousMode string
	FallbackMode string
	ExpiredAt    time.Time
}

type PolicyOptions struct {
	Configured Config
	Store      *Store
	Resolver   ScopeResolver
	Now        func() time.Time
	OnExpired  func(ctx context.Context, notice ExpiredNotice)
}

type expiredDedupeKey struct {
	scope     string
	sessionID string
	projectID string
	kind      string
	expiredAt int64
}

type Policy struct {
	configured    Config
	store         *Store
	scopeResolver ScopeResolver
	now           func() time.Time
	onExpired     func(ctx context.Context, notice ExpiredNotice)

	mu            sync.RWMutex
	override      Override
	emittedExpiry map[expiredDedupeKey]struct{}
}

func NewPolicy(cfg Config, store *Store, now func() time.Time) (*Policy, error) {
	return NewPolicyWithScope(cfg, store, nil, now)
}

func NewPolicyWithScope(cfg Config, store *Store, resolver ScopeResolver, now func() time.Time) (*Policy, error) {
	return NewPolicyWithOptions(PolicyOptions{
		Configured: cfg,
		Store:      store,
		Resolver:   resolver,
		Now:        now,
	})
}

func NewPolicyWithOptions(opts PolicyOptions) (*Policy, error) {
	if err := opts.Configured.Validate(); err != nil {
		return nil, err
	}
	now := opts.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Policy{
		configured:    opts.Configured,
		store:         opts.Store,
		scopeResolver: opts.Resolver,
		now:           now,
		onExpired:     opts.OnExpired,
		emittedExpiry: make(map[expiredDedupeKey]struct{}),
	}, nil
}

func OwnerEligible(class principal.Class, origin turn.Origin) bool {
	if class != principal.ClassOwner {
		return false
	}
	switch origin {
	case turn.OriginWebhook, turn.OriginSchedule, turn.OriginProactive,
		turn.OriginWorkflow, turn.OriginSelfImprove, turn.OriginChild:
		return false
	default:
		return !origin.Unattended()
	}
}

func OwnerEligibleWithParent(class principal.Class, origin, parentOrigin turn.Origin) bool {
	if !OwnerEligible(class, origin) {
		return false
	}
	if parentOrigin != "" {
		if parentOrigin == turn.Origin("goal") || parentOrigin == turn.OriginInternal || !OwnerEligible(class, parentOrigin) {
			return false
		}
	}
	return true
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
	scope, hasScope := ScopeFromContext(ctx)
	var scoped ScopedOverrides
	if hasScope && p.scopeResolver != nil {
		var err error
		scoped, err = p.scopeResolver.LoadScopeOverrides(ctx, scope)
		if err != nil {
			return failClosedModes(snap.configured)
		}
	}
	eff, expired := p.resolveEffectiveWithExpiry(&snap, class, origin, scope, &scoped)
	if len(expired) > 0 {
		p.emitExpired(ctx, expired)
	}
	return eff
}

func (p *Policy) emitExpired(ctx context.Context, notices []ExpiredNotice) {
	if p == nil || p.onExpired == nil || len(notices) == 0 {
		return
	}
	var toEmit []ExpiredNotice
	p.mu.Lock()
	if p.emittedExpiry == nil {
		p.emittedExpiry = make(map[expiredDedupeKey]struct{})
	}
	for i := range notices {
		n := &notices[i]
		key := expiredDedupeKey{
			scope:     n.Scope,
			sessionID: n.SessionID,
			projectID: n.ProjectID,
			kind:      n.Kind,
			expiredAt: n.ExpiredAt.UTC().UnixNano(),
		}
		if _, seen := p.emittedExpiry[key]; seen {
			continue
		}
		if len(p.emittedExpiry) > 1024 {
			clear(p.emittedExpiry)
		}
		p.emittedExpiry[key] = struct{}{}
		toEmit = append(toEmit, *n)
	}
	p.mu.Unlock()
	for i := range toEmit {
		p.onExpired(ctx, toEmit[i])
	}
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

func (p *Policy) ResolveEffective(snap *BaseSnapshot, class principal.Class, origin turn.Origin, scoped *ScopedOverrides) EffectiveModes {
	eff, _ := p.resolveEffectiveWithExpiry(snap, class, origin, Scope{}, scoped)
	return eff
}

func (p *Policy) resolveEffectiveWithExpiry(
	snap *BaseSnapshot,
	class principal.Class,
	origin turn.Origin,
	scope Scope,
	scopedPtr *ScopedOverrides,
) (EffectiveModes, []ExpiredNotice) {
	var scoped ScopedOverrides
	if scopedPtr != nil {
		scoped = *scopedPtr
	}
	if snap == nil {
		configured := Default()
		if p != nil {
			configured = p.configuredSnapshot()
		}
		return failClosedModes(configured), nil
	}
	if snap.failedClosed {
		return failClosedModes(snap.configured), nil
	}
	now := time.Now().UTC()
	if p != nil && p.now != nil {
		now = p.now().UTC()
	}

	approvalMode := snap.configured.ApprovalMode
	approvalSource := SourceConfig
	var approvalExpiresAt *time.Time
	sandboxMode := snap.configured.SandboxMode
	sandboxSource := SourceConfig
	var sandboxExpiresAt *time.Time
	var expired []ExpiredNotice

	if snap.hasOverride {
		if snap.override.ApprovalMode.Valid() {
			if snap.override.ApprovalMode == ApprovalModeBypass && isExpiredAt(now, snap.override.ApprovalExpiresAt) {
				fallback := snap.configured.ApprovalMode
				if !fallback.Valid() {
					fallback = ApprovalModeAutoSafe
				}
				approvalMode = fallback
				approvalSource = SourceConfig
				approvalExpiresAt = nil
				expired = append(expired, ExpiredNotice{
					Scope:        SourceOverride,
					OwnerID:      scope.OwnerID,
					Kind:         "approval",
					PreviousMode: string(ApprovalModeBypass),
					FallbackMode: string(fallback),
					ExpiredAt:    snap.override.ApprovalExpiresAt.UTC(),
				})
			} else {
				approvalMode = snap.override.ApprovalMode
				approvalSource = SourceOverride
				if approvalMode == ApprovalModeBypass {
					approvalExpiresAt = cloneTimePtr(snap.override.ApprovalExpiresAt)
				}
			}
		}
		if snap.override.SandboxMode.Valid() {
			if snap.override.SandboxMode == SandboxModeNone && isExpiredAt(now, snap.override.SandboxExpiresAt) {
				sandboxMode = SandboxModeEnforce
				sandboxSource = SourceConfig
				sandboxExpiresAt = nil
				expired = append(expired, ExpiredNotice{
					Scope:        SourceOverride,
					OwnerID:      scope.OwnerID,
					Kind:         "sandbox",
					PreviousMode: string(SandboxModeNone),
					FallbackMode: string(SandboxModeEnforce),
					ExpiredAt:    snap.override.SandboxExpiresAt.UTC(),
				})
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
		if scoped.ProjectApprovalMode == ApprovalModeBypass && isExpiredAt(now, scoped.ProjectApprovalExpiresAt) {
			expired = append(expired, ExpiredNotice{
				Scope:        SourceProject,
				ProjectID:    scope.ProjectID,
				SessionID:    scope.SessionID,
				OwnerID:      scope.OwnerID,
				Kind:         "approval",
				PreviousMode: string(ApprovalModeBypass),
				FallbackMode: string(approvalMode),
				ExpiredAt:    scoped.ProjectApprovalExpiresAt.UTC(),
			})
		} else {
			approvalMode = scoped.ProjectApprovalMode
			approvalSource = SourceProject
			if approvalMode == ApprovalModeBypass {
				approvalExpiresAt = cloneTimePtr(scoped.ProjectApprovalExpiresAt)
			} else {
				approvalExpiresAt = nil
			}
		}
	}
	if scoped.ProjectSandboxMode.Valid() {
		sandboxMode = scoped.ProjectSandboxMode
		sandboxSource = SourceProject
		sandboxExpiresAt = nil
	}
	if scoped.SessionApprovalMode.Valid() {
		if scoped.SessionApprovalMode == ApprovalModeBypass && isExpiredAt(now, scoped.SessionApprovalExpiresAt) {
			expired = append(expired, ExpiredNotice{
				Scope:        SourceSession,
				SessionID:    scope.SessionID,
				ProjectID:    scope.ProjectID,
				OwnerID:      scope.OwnerID,
				Kind:         "approval",
				PreviousMode: string(ApprovalModeBypass),
				FallbackMode: string(approvalMode),
				ExpiredAt:    scoped.SessionApprovalExpiresAt.UTC(),
			})
		} else {
			approvalMode = scoped.SessionApprovalMode
			approvalSource = SourceSession
			if approvalMode == ApprovalModeBypass {
				approvalExpiresAt = cloneTimePtr(scoped.SessionApprovalExpiresAt)
			} else {
				approvalExpiresAt = nil
			}
		}
	}
	if scoped.SessionSandboxMode.Valid() {
		if scoped.SessionSandboxMode == SandboxModeNone && isExpiredAt(now, scoped.SessionSandboxExpiresAt) {
			expired = append(expired, ExpiredNotice{
				Scope:        SourceSession,
				SessionID:    scope.SessionID,
				ProjectID:    scope.ProjectID,
				OwnerID:      scope.OwnerID,
				Kind:         "sandbox",
				PreviousMode: string(SandboxModeNone),
				FallbackMode: string(sandboxMode),
				ExpiredAt:    scoped.SessionSandboxExpiresAt.UTC(),
			})
		} else {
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
		approvalExpiresAt = nil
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
			approvalExpiresAt = nil
		}
		sandboxMode = SandboxModeEnforce
		sandboxSource = SourceConfig
		sandboxExpiresAt = nil
		expired = nil
	}
	return EffectiveModes{
		ApprovalMode:      approvalMode,
		ApprovalSource:    approvalSource,
		ApprovalExpiresAt: approvalExpiresAt,
		SandboxMode:       sandboxMode,
		SandboxSource:     sandboxSource,
		SandboxExpiresAt:  sandboxExpiresAt,
	}, expired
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
	return p.SetApprovalModeWithExpiry(ctx, mode, nil, updatedBy)
}

func (p *Policy) SetApprovalModeWithTTL(ctx context.Context, mode ApprovalMode, ttl time.Duration, updatedBy string) (Status, error) {
	if err := ValidateApprovalTTL(ttl); err != nil {
		return Status{}, err
	}
	var expiresAt *time.Time
	if mode == ApprovalModeBypass && ttl > 0 {
		exp := p.now().UTC().Add(ttl)
		expiresAt = &exp
	}
	return p.SetApprovalModeWithExpiry(ctx, mode, expiresAt, updatedBy)
}

func (p *Policy) SetApprovalModeWithExpiry(ctx context.Context, mode ApprovalMode, expiresAt *time.Time, updatedBy string) (Status, error) {
	if p == nil {
		return Status{}, Errorf(ErrorCodeInvalidArgument, "security policy must not be nil")
	}
	if !mode.Valid() {
		return Status{}, Errorf(ErrorCodeInvalidArgument, "approval mode must be strict, auto_safe, or bypass")
	}
	var cleanExpiry *time.Time
	if mode == ApprovalModeBypass {
		cleanExpiry = cloneTimePtr(expiresAt)
	}
	if p.store != nil {
		override, err := p.store.SetApprovalModeWithExpiry(ctx, mode, cleanExpiry, updatedBy)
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
	p.override.ApprovalExpiresAt = cleanExpiry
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
		ApprovalLabel:          configured.ApprovalMode.Label(),
		ApprovalSource:         SourceConfig,
		ConfiguredApprovalMode: configured.ApprovalMode,
		SandboxMode:            configured.SandboxMode,
		SandboxLabel:           configured.SandboxMode.Label(),
		SandboxSource:          SourceConfig,
		ConfiguredSandboxMode:  configured.SandboxMode,
	}
	if found && override != nil {
		if override.ApprovalMode.Valid() {
			if override.ApprovalMode == ApprovalModeBypass && isExpiredAt(now, override.ApprovalExpiresAt) {
				status.ApprovalMode = configured.ApprovalMode
				status.ApprovalSource = SourceConfig
				status.ApprovalExpiresAt = ""
			} else {
				status.ApprovalMode = override.ApprovalMode
				status.ApprovalSource = SourceOverride
				if status.ApprovalMode == ApprovalModeBypass && override.ApprovalExpiresAt != nil && !override.ApprovalExpiresAt.IsZero() {
					status.ApprovalExpiresAt = override.ApprovalExpiresAt.UTC().Format(time.RFC3339Nano)
				}
			}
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
	status.ApprovalLabel = status.ApprovalMode.Label()
	status.SandboxLabel = status.SandboxMode.Label()
	return status
}
