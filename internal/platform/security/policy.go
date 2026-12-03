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
	ApprovalMode ApprovalMode
	SandboxMode  SandboxMode
}

type Status struct {
	ApprovalMode           ApprovalMode `json:"approval_mode"`
	ApprovalSource         string       `json:"approval_source"`
	ConfiguredApprovalMode ApprovalMode `json:"configured_approval_mode"`
	SandboxMode            SandboxMode  `json:"sandbox_mode"`
	SandboxSource          string       `json:"sandbox_source"`
	ConfiguredSandboxMode  SandboxMode  `json:"configured_sandbox_mode"`
	UpdatedAt              string       `json:"updated_at,omitempty"`
	UpdatedBy              string       `json:"updated_by,omitempty"`
}

type Policy struct {
	configured Config
	store      *Store
	now        func() time.Time

	mu       sync.RWMutex
	override Override
}

func NewPolicy(cfg Config, store *Store, now func() time.Time) (*Policy, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Policy{
		configured: cfg,
		store:      store,
		now:        now,
	}, nil
}

func OwnerEligible(class principal.Class, origin turn.Origin) bool {
	return class == principal.ClassOwner && origin != turn.OriginWebhook
}

func (p *Policy) Effective(ctx context.Context, class principal.Class, origin turn.Origin) EffectiveModes {
	if p == nil {
		return EffectiveModes{
			ApprovalMode: ApprovalModeAutoSafe,
			SandboxMode:  SandboxModeEnforce,
		}
	}
	approvalMode := p.configured.ApprovalMode
	sandboxMode := p.configured.SandboxMode

	if p.store != nil {
		override, found, err := p.store.Load(ctx)
		if err != nil {
			return failClosedModes(p.configured)
		}
		if found {
			if override.ApprovalMode.Valid() {
				approvalMode = override.ApprovalMode
			}
			if override.SandboxMode.Valid() {
				sandboxMode = override.SandboxMode
			}
		}
	} else {
		p.mu.RLock()
		override := p.override
		p.mu.RUnlock()
		if override.ApprovalMode.Valid() {
			approvalMode = override.ApprovalMode
		}
		if override.SandboxMode.Valid() {
			sandboxMode = override.SandboxMode
		}
	}

	if !approvalMode.Valid() {
		approvalMode = ApprovalModeAutoSafe
	}
	if !sandboxMode.Valid() {
		sandboxMode = SandboxModeEnforce
	}

	if !OwnerEligible(class, origin) {
		if approvalMode == ApprovalModeBypass {
			approvalMode = ApprovalModeAutoSafe
		}
		sandboxMode = SandboxModeEnforce
	}
	return EffectiveModes{
		ApprovalMode: approvalMode,
		SandboxMode:  sandboxMode,
	}
}

func failClosedModes(configured Config) EffectiveModes {
	approvalMode := ApprovalModeAutoSafe
	if configured.ApprovalMode == ApprovalModeStrict {
		approvalMode = ApprovalModeStrict
	}
	return EffectiveModes{
		ApprovalMode: approvalMode,
		SandboxMode:  SandboxModeEnforce,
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
	if p == nil {
		return Status{}, Errorf(ErrorCodeInvalidArgument, "security policy must not be nil")
	}
	if !mode.Valid() {
		return Status{}, Errorf(ErrorCodeInvalidArgument, "sandbox mode must be enforce or none")
	}
	if p.store != nil {
		override, err := p.store.SetSandboxMode(ctx, mode, updatedBy)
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
	status := Status{
		ApprovalMode:           p.configured.ApprovalMode,
		ApprovalSource:         SourceConfig,
		ConfiguredApprovalMode: p.configured.ApprovalMode,
		SandboxMode:            p.configured.SandboxMode,
		SandboxSource:          SourceConfig,
		ConfiguredSandboxMode:  p.configured.SandboxMode,
	}
	if found && override != nil {
		if override.ApprovalMode.Valid() {
			status.ApprovalMode = override.ApprovalMode
			status.ApprovalSource = SourceOverride
		}
		if override.SandboxMode.Valid() {
			status.SandboxMode = override.SandboxMode
			status.SandboxSource = SourceOverride
		}
		if !override.UpdatedAt.IsZero() {
			status.UpdatedAt = override.UpdatedAt.UTC().Format(time.RFC3339Nano)
		}
		status.UpdatedBy = override.UpdatedBy
	}
	return status
}
