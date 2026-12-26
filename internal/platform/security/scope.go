package security

import (
	"context"
	"strings"
	"time"
)

const (
	SourceSession = "session"
	SourceProject = "project"

	MinSandboxTTL    = time.Minute
	MaxSandboxTTL    = 24 * time.Hour
	MinApprovalTTL   = time.Minute
	MaxApprovalTTL   = 24 * time.Hour
	MaxNonAdminTTL   = time.Hour
	DefaultBypassTTL = time.Hour

	ApprovalTTLUntilTonight = "until_tonight"
	ApprovalTTLUntilChanged = "until_changed"
)

type Scope struct {
	SessionID string
	OwnerID   string
	ProjectID string
}

type ScopedOverrides struct {
	SessionApprovalMode      ApprovalMode
	SessionApprovalExpiresAt *time.Time
	SessionSandboxMode       SandboxMode
	SessionSandboxExpiresAt  *time.Time
	ProjectApprovalMode      ApprovalMode
	ProjectApprovalExpiresAt *time.Time
	ProjectSandboxMode       SandboxMode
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

func ValidateApprovalTTL(ttl time.Duration) error {
	if ttl == 0 {
		return nil
	}
	if ttl < MinApprovalTTL || ttl > MaxApprovalTTL {
		return Errorf(ErrorCodeInvalidArgument, "approval ttl must be between 1m and 24h")
	}
	return nil
}

func ValidateBoundedApprovalTTL(ttl time.Duration) error {
	if ttl < MinApprovalTTL || ttl > MaxApprovalTTL {
		return Errorf(ErrorCodeInvalidArgument, "approval ttl must be between 1m and 24h")
	}
	return nil
}

func ParseApprovalExpiry(raw string, now time.Time, loc *time.Location) (expiresAt *time.Time, permanent bool, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false, nil
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case ApprovalTTLUntilChanged, "permanent":
		return nil, true, nil
	case ApprovalTTLUntilTonight:
		if loc == nil {
			loc = time.UTC
		}
		localNow := now.In(loc)
		tonight := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 23, 59, 0, 0, loc)
		if !tonight.After(localNow) {
			tonight = tonight.AddDate(0, 0, 1)
		}
		exp := tonight.UTC()
		return &exp, false, nil
	}
	if parsedTime, tErr := time.Parse(time.RFC3339Nano, trimmed); tErr == nil {
		exp := parsedTime.UTC()
		if !exp.After(now.UTC()) {
			return nil, false, Errorf(ErrorCodeInvalidArgument, "approval expiry must be in the future")
		}
		return &exp, false, nil
	}
	d, dErr := time.ParseDuration(trimmed)
	if dErr != nil {
		return nil, false, Errorf(ErrorCodeInvalidArgument, "approval ttl must be a duration such as 1h, until_tonight, or until_changed")
	}
	if err := ValidateBoundedApprovalTTL(d); err != nil {
		return nil, false, err
	}
	exp := now.UTC().Add(d)
	return &exp, false, nil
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
