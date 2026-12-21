package security

import (
	"context"
	"time"
)

const (
	SourceSession = "session"
	SourceProject = "project"

	MinSandboxTTL = time.Minute
	MaxSandboxTTL = 24 * time.Hour
)

type Scope struct {
	SessionID string
	OwnerID   string
	ProjectID string
}

type ScopedOverrides struct {
	SessionApprovalMode     ApprovalMode
	SessionSandboxMode      SandboxMode
	SessionSandboxExpiresAt *time.Time
	ProjectApprovalMode     ApprovalMode
	ProjectSandboxMode      SandboxMode
}

type ScopeResolver interface {
	LoadScopeOverrides(ctx context.Context, scope Scope) (ScopedOverrides, error)
}

type scopeContextKey struct{}

func WithScope(ctx context.Context, scope Scope) context.Context {
	if ctx == nil {
		return nil
	}
	return context.WithValue(ctx, scopeContextKey{}, scope)
}

func ScopeFromContext(ctx context.Context) (Scope, bool) {
	if ctx == nil {
		return Scope{}, false
	}
	scope, ok := ctx.Value(scopeContextKey{}).(Scope)
	if !ok {
		return Scope{}, false
	}
	if scope.SessionID == "" && scope.ProjectID == "" {
		return Scope{}, false
	}
	return scope, true
}

func ValidateSandboxTTL(ttl time.Duration) error {
	if ttl == 0 {
		return nil
	}
	if ttl < MinSandboxTTL || ttl > MaxSandboxTTL {
		return Errorf(ErrorCodeInvalidArgument, "sandbox ttl must be between 1m and 24h")
	}
	return nil
}

func ValidateBoundedSandboxTTL(ttl time.Duration) error {
	if ttl < MinSandboxTTL || ttl > MaxSandboxTTL {
		return Errorf(ErrorCodeInvalidArgument, "sandbox ttl must be between 1m and 24h")
	}
	return nil
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	cp := t.UTC()
	return &cp
}

func isExpiredAt(now time.Time, expiresAt *time.Time) bool {
	if expiresAt == nil || expiresAt.IsZero() {
		return false
	}
	return !now.UTC().Before(expiresAt.UTC())
}
