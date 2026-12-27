package delegation

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type callerContextKey struct{}

func WithCaller(ctx context.Context, caller *operation.Caller) context.Context {
	if caller == nil {
		return ctx
	}
	return context.WithValue(ctx, callerContextKey{}, *caller)
}

func CallerFromContext(ctx context.Context) (operation.Caller, bool) {
	caller, ok := ctx.Value(callerContextKey{}).(operation.Caller)
	return caller, ok
}

type Verifier interface {
	VerifyAndConsume(ctx context.Context, rawToken, expectedAudience, requiredScope string) (VerifiedToken, error)
}

type FallbackAuthFunc func(ctx context.Context, rawBearer string) (operation.Caller, error)

type BearerMiddlewareOptions struct {
	Verifier         Verifier
	ExpectedAudience func(r *http.Request) string
	RequiredScope    func(r *http.Request) string
	Fallback         FallbackAuthFunc
}

func BearerMiddleware(opts BearerMiddlewareOptions) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := extractBearer(r)
			if !ok {
				writeMiddlewareError(w, http.StatusUnauthorized, "invalid_api_key", "missing bearer token")
				return
			}
			if strings.HasPrefix(token, CapabilityPrefix) {
				if opts.Verifier == nil {
					writeMiddlewareError(w, http.StatusUnauthorized, "delegation_unavailable", "delegation verifier unavailable")
					return
				}
				var aud, scope string
				if opts.ExpectedAudience != nil {
					aud = opts.ExpectedAudience(r)
				}
				if opts.RequiredScope != nil {
					scope = opts.RequiredScope(r)
				}
				verified, err := opts.Verifier.VerifyAndConsume(r.Context(), token, aud, scope)
				if err != nil {
					if fault.HasCode(err, ErrorCodeHalted) {
						writeMiddlewareError(w, http.StatusForbidden, string(ErrorCodeHalted), "owner constitution halt is active")
						return
					}
					writeMiddlewareError(w, http.StatusUnauthorized, "delegation_token_invalid", "capability token rejected")
					return
				}
				caller := operation.Caller{
					Surface:     operation.SurfaceChat,
					PrincipalID: verified.OwnerID,
					Class:       principal.ClassTrusted,
					TurnID:      verified.TurnID,
					Tainted:     verified.Tainted,
					TaintSource: verified.TaintSource,
					ActorChain:  slices.Clone(verified.ActorChain),
					TaskID:      verified.TaskID,
					GrantID:     verified.GrantID,
				}
				ctx := WithCaller(r.Context(), &caller)
				ctx = WithDelegationContext(ctx, &DelegationContext{
					OwnerID:    verified.OwnerID,
					GrantID:    verified.GrantID,
					ActorChain: slices.Clone(verified.ActorChain),
					Scopes:     slices.Clone(verified.Scopes),
				})
				ctx = toolbroker.WithDelegatedScopes(ctx, verified.Scopes)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			if opts.Fallback == nil {
				writeMiddlewareError(w, http.StatusUnauthorized, "invalid_api_key", "invalid bearer credential")
				return
			}
			caller, err := opts.Fallback(r.Context(), token)
			if err != nil {
				writeMiddlewareError(w, http.StatusUnauthorized, "invalid_api_key", "invalid bearer credential")
				return
			}
			next.ServeHTTP(w, r.WithContext(WithCaller(r.Context(), &caller)))
		})
	}
}

func extractBearer(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	scheme, token, found := strings.Cut(values[0], " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return "", false
	}
	return token, true
}

type middlewareErrorBody struct {
	Error middlewareErrorDetail `json:"error"`
}

type middlewareErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeMiddlewareError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	raw, err := json.Marshal(middlewareErrorBody{
		Error: middlewareErrorDetail{
			Code:    code,
			Message: message,
		},
	})
	if err != nil {
		return
	}
	_, _ = w.Write(raw)
}
