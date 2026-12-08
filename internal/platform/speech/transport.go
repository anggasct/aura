package speech

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/platform/egress"
)

func buildProviderHTTPClient(cfg *ProviderConfig, override *http.Client) (*http.Client, string, error) {
	if cfg == nil {
		return nil, "", errorf(ErrorCodeInvalidArgument, "provider config must not be nil")
	}
	var (
		endpoint egress.ServiceEndpoint
		err      error
	)
	if cfg.AllowPrivateEndpoint {
		endpoint, err = egress.ParsePrivateServiceEndpoint(cfg.BaseURL)
	} else {
		endpoint, err = egress.ParseServiceEndpoint(cfg.BaseURL)
	}
	if err != nil {
		return nil, "", wrapf(ErrorCodeInvalidArgument, err, "invalid speech provider endpoint")
	}

	baseURL := strings.TrimRight(endpoint.URL(), "/")
	if override != nil {
		clone := *override
		clone.Timeout = 0
		return &clone, baseURL, nil
	}

	var client *http.Client
	if cfg.AllowPrivateEndpoint {
		if endpoint.Loopback {
			client, err = egress.NewLoopbackClient(endpoint.Authority())
			if err != nil {
				return nil, "", wrapf(ErrorCodeInvalidArgument, err, "build loopback speech client")
			}
			client.CheckRedirect = func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}
		} else {
			client, err = egress.NewPrivateServiceClient(endpoint, nil)
			if err != nil {
				return nil, "", wrapf(ErrorCodeInvalidArgument, err, "build private speech client")
			}
		}
	} else {
		client = egress.NewAPIClient(nil)
	}
	client.Timeout = 0
	if tr, ok := client.Transport.(*http.Transport); ok && tr != nil {
		cloned := tr.Clone()
		cloned.ResponseHeaderTimeout = cfg.effectiveTimeout()
		client.Transport = cloned
	}
	return client, baseURL, nil
}

func resolveProviderCredential(cfg *ProviderConfig) (string, error) {
	if cfg == nil || cfg.Auth == AuthNone {
		return "", nil
	}
	val, err := cfg.CredentialRef.Reference().Resolve()
	if err != nil {
		return "", errorf(ErrorCodeAuthFailed, "speech provider credential unavailable")
	}
	trimmed := strings.TrimRight(val, "\r\n")
	if strings.TrimSpace(trimmed) == "" {
		return "", errorf(ErrorCodeAuthFailed, "speech provider credential is empty")
	}
	return trimmed, nil
}

func applyProviderAuth(req *http.Request, cfg *ProviderConfig) error {
	if cfg == nil || cfg.Auth == AuthNone {
		return nil
	}
	cred, err := resolveProviderCredential(cfg)
	if err != nil {
		return err
	}
	switch cfg.Auth {
	case AuthBearer:
		req.Header.Set("Authorization", "Bearer "+cred)
	case AuthXIAPIKey:
		req.Header.Set("xi-api-key", cred)
	case AuthGoogHeader:
		req.Header.Set("x-goog-api-key", cred)
	default:
		return errorf(ErrorCodeAuthFailed, "unsupported speech auth mode")
	}
	return nil
}

func mapHTTPStatusError(status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return errorf(ErrorCodeAuthFailed, "speech provider authentication failed (status %d)", status)
	case status == http.StatusRequestTimeout:
		return errorf(ErrorCodeTimeout, "speech provider request timed out (status 408)")
	case status == http.StatusTooManyRequests:
		return errorf(ErrorCodeRateLimited, "speech provider rate limited")
	case status == http.StatusRequestEntityTooLarge:
		return errorf(ErrorCodeAudioTooLarge, "speech provider rejected payload size")
	case status == http.StatusUnsupportedMediaType:
		return errorf(ErrorCodeUnsupportedMedia, "speech provider rejected media type")
	case status >= 300 && status < 400:
		return errorf(ErrorCodeInvalidArgument, "speech provider redirect refused (status %d)", status)
	case status >= 400 && status < 500:
		return errorf(ErrorCodeInvalidAudio, "speech provider rejected request (status %d)", status)
	case status >= 500:
		return errorf(ErrorCodeProviderUnavailable, "speech provider upstream error (status %d)", status)
	default:
		return errorf(ErrorCodeProviderUnavailable, "unexpected speech provider status %d", status)
	}
}

func mapTransportError(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errorf(ErrorCodeTimeout, "speech provider request timed out")
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	return errorf(ErrorCodeProviderUnavailable, "speech provider transport failed")
}
