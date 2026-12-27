package toolbroker

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/tools"
)

type delegatedScopesContextKey struct{}

func WithDelegatedScopes(ctx context.Context, scopes []string) context.Context {
	if len(scopes) == 0 {
		return ctx
	}
	return context.WithValue(ctx, delegatedScopesContextKey{}, slices.Clone(scopes))
}

func DelegatedScopesFrom(ctx context.Context) ([]string, bool) {
	scopes, ok := ctx.Value(delegatedScopesContextKey{}).([]string)
	return scopes, ok
}

const (
	a2aScopeInvoke          = "a2a:invoke"
	a2aScopeMessageLeave    = "a2a:message:leave"
	a2aScopeCalendarFree    = "a2a:calendar:freebusy"
	a2aScopeProjectReadPref = "a2a:project:read:"
	a2aScopeViewReadPref    = "a2a:view:read:"
)

func isRestrictedA2AScopeSet(scopes []string) bool {
	if len(scopes) == 0 {
		return false
	}
	hasRestricted := false
	for _, s := range scopes {
		if s == a2aScopeInvoke {
			return false
		}
		if s == a2aScopeMessageLeave || s == a2aScopeCalendarFree ||
			strings.HasPrefix(s, a2aScopeProjectReadPref) || strings.HasPrefix(s, a2aScopeViewReadPref) {
			hasRestricted = true
		} else {
			return false
		}
	}
	return hasRestricted
}

func enforceDelegatedA2AScopes(scopes []string, def *tools.Definition, rawArgs json.RawMessage) error {
	if !isRestrictedA2AScopeSet(scopes) {
		return nil
	}
	if def == nil {
		return errorf(ResultPolicyDenied, "external agent scope denies tool execution")
	}
	if def.Effectful || def.StateChanging || def.RequiresApproval || def.IsExternalSink() ||
		(def.Risk != "" && def.Risk != tools.RiskRead) {
		return errorf(ResultPolicyDenied, "external agent scope denies non-read tool %q", def.Name)
	}
	op := strings.ToLower(strings.TrimSpace(def.Operation))
	var args map[string]any
	if len(rawArgs) > 0 {
		_ = json.Unmarshal(rawArgs, &args)
	}
	switch {
	case strings.HasPrefix(op, "projects."):
		pid, _ := args["project_id"].(string)
		if pid == "" {
			pid, _ = args["id"].(string)
		}
		pid = strings.TrimSpace(pid)
		if pid != "" && hasExactScope(scopes, a2aScopeProjectReadPref+pid) {
			return nil
		}
		return errorf(ResultPolicyDenied, "external agent scope does not grant read access to project %q", pid)
	case strings.HasPrefix(op, "canvas."):
		vid, _ := args["view_id"].(string)
		if vid == "" {
			vid, _ = args["id"].(string)
		}
		vid = strings.TrimSpace(vid)
		if vid != "" && hasExactScope(scopes, a2aScopeViewReadPref+vid) {
			return nil
		}
		return errorf(ResultPolicyDenied, "external agent scope does not grant read access to view %q", vid)
	default:
		return errorf(ResultPolicyDenied, "external agent scope does not permit tool %q", def.Name)
	}
}

func hasExactScope(scopes []string, target string) bool {
	for _, s := range scopes {
		if s == target {
			return true
		}
	}
	return false
}
