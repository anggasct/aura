package auth

import (
	"context"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/secret"
)

type loopbackAwareTransport struct {
	loopback http.RoundTripper
	external http.RoundTripper
}

func (t *loopbackAwareTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req != nil && req.URL != nil && egress.IsLoopbackBaseURL(req.URL.String()) {
		return t.loopback.RoundTrip(req)
	}
	return t.external.RoundTrip(req)
}

func (t *loopbackAwareTransport) CloseIdleConnections() {
	for _, next := range []http.RoundTripper{t.loopback, t.external} {
		if closer, ok := next.(interface{ CloseIdleConnections() }); ok {
			closer.CloseIdleConnections()
		}
	}
}

func NewHTTPClient(resolver egress.Resolver) *http.Client {
	external := egress.NewClient(resolver)
	return &http.Client{
		Transport: &loopbackAwareTransport{
			loopback: http.DefaultTransport,
			external: external.Transport,
		},
	}
}

type secretResolver struct{}

func NewSecretResolver() SecretResolver {
	return secretResolver{}
}

func VaultNameForSecretRef(raw string) string {
	ref, err := secret.ParseRef(strings.TrimSpace(raw))
	if err != nil || ref.IsZero() {
		return ""
	}
	r := ref.Reference()
	if r.Vault != "" {
		return r.Vault
	}
	if r.Env != "" {
		if r.Env == "AURA_GMAIL_CLIENT_ID" {
			return "aura_google_client_id"
		}
		if r.Env == "AURA_GMAIL_CLIENT_SECRET" {
			return "aura_google_client_secret"
		}
		lower := strings.ToLower(r.Env)
		if secret.ValidVaultName(lower) {
			return lower
		}
	}
	return ""
}

func (secretResolver) ResolveSecret(_ context.Context, raw string) (string, error) {
	ref, err := secret.ParseRef(raw)
	if err != nil || ref.IsZero() {
		return "", Errorf(ErrInvalid, "credential reference must use env://, file://, or vault://")
	}
	resolved := ref.Reference()
	if value, rerr := resolved.Resolve(); rerr == nil && strings.TrimSpace(value) != "" {
		return value, nil
	}
	if resolved.Env != "" {
		lower := strings.ToLower(resolved.Env)
		if secret.ValidVaultName(lower) {
			if value, verr := (secret.Reference{Vault: lower}).Resolve(); verr == nil && strings.TrimSpace(value) != "" {
				return value, nil
			}
		}
		if sharedEnv, ok := sharedGoogleFallbackEnv(resolved.Env); ok {
			if value, serr := (secret.Reference{Env: sharedEnv}).Resolve(); serr == nil && strings.TrimSpace(value) != "" {
				return value, nil
			}
			sharedVault := strings.ToLower(sharedEnv)
			if secret.ValidVaultName(sharedVault) {
				if value, verr := (secret.Reference{Vault: sharedVault}).Resolve(); verr == nil && strings.TrimSpace(value) != "" {
					return value, nil
				}
			}
		}
	}
	return "", Errorf(ErrRequired, "credential is unavailable")
}

func sharedGoogleFallbackEnv(envName string) (string, bool) {
	switch envName {
	case "AURA_GMAIL_CLIENT_ID":
		return "AURA_GOOGLE_CLIENT_ID", true
	case "AURA_GMAIL_CLIENT_SECRET":
		return "AURA_GOOGLE_CLIENT_SECRET", true
	case "AURA_GOOGLE_CLIENT_ID":
		return "AURA_GMAIL_CLIENT_ID", true
	case "AURA_GOOGLE_CLIENT_SECRET":
		return "AURA_GMAIL_CLIENT_SECRET", true
	default:
		return "", false
	}
}
