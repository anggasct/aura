package auth

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"unicode"
)

type basicAuth struct {
	registry    *Registry
	usernameRef string
	passwordRef string
}

func TrimBasicCredential(raw string) string {
	return strings.TrimRight(raw, "\r\n")
}

func BasicSecretValues(rawUsername, rawPassword string) (encoded string, redactValues []string, err error) {
	user := TrimBasicCredential(rawUsername)
	pass := TrimBasicCredential(rawPassword)
	if user == "" || pass == "" {
		return "", nil, Errorf(ErrRequired, "basic auth username and password secrets must not be empty")
	}
	if strings.ContainsRune(user, ':') || hasBasicControlChar(user) {
		return "", nil, Errorf(ErrInvalid, "basic auth username contains disallowed characters")
	}
	if hasBasicControlChar(pass) {
		return "", nil, Errorf(ErrInvalid, "basic auth password contains disallowed characters")
	}
	encoded = base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
	redactValues = make([]string, 0, 3)
	redactValues = append(redactValues, encoded, "Basic "+encoded)
	if len(pass) >= MinBrowserSecretLen {
		redactValues = append(redactValues, pass)
	}
	return encoded, redactValues, nil
}

func hasBasicControlChar(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return r < 0x20 || r == 0x7f || unicode.IsControl(r)
	})
}

func newBasic(r *Registry, spec *Spec) (Strategy, error) {
	if spec.UsernameSecretRef == "" || spec.PasswordSecretRef == "" {
		return nil, Errorf(ErrInvalid, "basic auth needs username and password secret references")
	}
	return &basicAuth{
		registry:    r,
		usernameRef: spec.UsernameSecretRef,
		passwordRef: spec.PasswordSecretRef,
	}, nil
}

func (b *basicAuth) resolve(ctx context.Context) (string, error) {
	rawUser, err := b.registry.secrets.ResolveSecret(ctx, b.usernameRef)
	if err != nil {
		return "", Errorf(ErrRequired, "the basic auth username secret is unavailable")
	}
	rawPass, err := b.registry.secrets.ResolveSecret(ctx, b.passwordRef)
	if err != nil {
		return "", Errorf(ErrRequired, "the basic auth password secret is unavailable")
	}
	encoded, redactValues, err := BasicSecretValues(rawUser, rawPass)
	if err != nil {
		return "", err
	}
	b.registry.register(redactValues...)
	return encoded, nil
}

func (b *basicAuth) Ready(ctx context.Context) error {
	_, err := b.resolve(ctx)
	return err
}

func (b *basicAuth) Authorize(ctx context.Context, req *http.Request) error {
	if req == nil {
		return Errorf(ErrInvalid, "a request is required")
	}
	encoded, err := b.resolve(ctx)
	if err != nil {
		return err
	}
	req.Header.Set(DefaultHeader, "Basic "+encoded)
	return nil
}
